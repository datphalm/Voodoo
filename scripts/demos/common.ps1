#requires -Version 5.1

function ConvertTo-VoodooSha256Hex {
    param([Parameter(Mandatory)][byte[]] $Bytes)
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        return ([BitConverter]::ToString($sha.ComputeHash($Bytes))).Replace('-', '')
    } finally { $sha.Dispose() }
}

function ConvertTo-VoodooLF {
    param([AllowEmptyString()][string] $Value = '')
    return ($Value -replace "`r`n", "`n" -replace "`r", "`n")
}

function Initialize-VoodooDemo {
    param([string] $Voodoo)
    $ErrorActionPreference = 'Stop'
    if (!$Voodoo) {
        $root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
        $Voodoo = Join-Path $root 'voodoo.exe'
        if (!(Test-Path -LiteralPath $Voodoo -PathType Leaf)) {
            Push-Location -LiteralPath $root
            try {
                & go build -o $Voodoo ./cmd/voodoo
                if ($LASTEXITCODE) { throw 'Could not build voodoo.exe' }
            } finally { Pop-Location }
        }
    }
    return (Get-Command -Name $Voodoo -CommandType Application -ErrorAction Stop).Source
}

function Invoke-Voodoo {
    param([Parameter(Mandatory)][string] $Voodoo, [Parameter(Mandatory)][string[]] $Arguments)
    $lines = & $Voodoo @Arguments --json
    if ($LASTEXITCODE) { throw "voodoo $($Arguments[0]) exited with status $LASTEXITCODE" }
    if ($null -ne $lines) {
        $raw = ($lines -join [Environment]::NewLine).Trim()
        if ($raw) {
            if ($PSVersionTable.PSVersion.Major -ge 6) { return ($raw | ConvertFrom-Json -Depth 64) }
            return ($raw | ConvertFrom-Json)
        }
    }
}

function Start-VoodooPage {
    param([Parameter(Mandatory)][string] $Voodoo, [Parameter(Mandatory)][uri] $Url, [string] $Mod, [switch] $Headless)
    $serve = $false
    try {
        if ($Url.IsFile) {
            $path = $Url.LocalPath
            $query = $Url.Query
            if (!$query) {
                $qIndex = $path.IndexOf('?')
                if ($qIndex -ge 0) {
                    $query = $path.Substring($qIndex)
                    $path = $path.Substring(0, $qIndex)
                }
            }
            if ($Url.IsUnc -or [IO.Path]::GetExtension($path) -ne '.html') { throw 'Expected a local HTML fixture' }
            $tapePath = [IO.Path]::GetTempFileName()
            try {
                $exchange = @{ method = 'GET'; path = '/'; status = 200; contentType = 'text/html; charset=utf-8'
                    body = [Convert]::ToBase64String([IO.File]::ReadAllBytes($path)) }
                if ($query) {
                    $bytes = [Text.Encoding]::UTF8.GetBytes($query.Substring(1))
                    $exchange.queryHash = (ConvertTo-VoodooSha256Hex $bytes).ToLowerInvariant()
                }
                [IO.File]::WriteAllText($tapePath, (@{exchanges = @($exchange)} | ConvertTo-Json -Depth 4 -Compress))
                $server = Invoke-Voodoo $Voodoo @('replay', 'serve', $tapePath)
                $serve = $true
                $Url = [uri]($server.url + '/' + $query + $Url.Fragment)
            } finally { Remove-Item -LiteralPath $tapePath -Force -ErrorAction SilentlyContinue }
        }
        $flags = @('attach', 'chrome', '--isolated', '--url', $Url.AbsoluteUri, '--json', '--',
                   '--disable-backgrounding-occluded-windows', '--disable-features=CalculateNativeWinOcclusion')
        if ($Headless) { $flags += '--headless=new' }
        $output = & $Voodoo @flags
        if ($LASTEXITCODE) { throw 'Could not attach an isolated Chrome tab' }
        $result = $output -join [Environment]::NewLine | ConvertFrom-Json
        if (!$result.isolated -or @($result.targets).Count -ne 1) { throw 'Expected one isolated tab' }
        if ($Mod) {
            $null = Invoke-Voodoo $Voodoo @('apply', $Mod, 'chrome', '--lock', '--isolated', '--tab', $result.targets[0].id)
        }
        return [pscustomobject]@{ Tab = $result.targets[0].id; Pid = $result.pid; Url = $Url.AbsoluteUri }
    } finally {
        if ($serve) { $null = Invoke-Voodoo $Voodoo @('replay', 'stop') }
    }
}

function Start-VoodooDocument {
    param([AllowEmptyString()][string] $Text = '', [string] $Executable = $Voodoo)
    if (Get-Process -Name Notepad -ErrorAction SilentlyContinue) {
        throw 'Close Notepad first. The demo needs a private process for its temporary document.'
    }
    $name = 'Voodoo-' + [guid]::NewGuid().ToString('N')
    $file = Join-Path ([IO.Path]::GetTempPath()) ($name + '.txt')
    [IO.File]::WriteAllText($file, $Text)
    Start-Process -FilePath notepad.exe -ArgumentList ('"' + $file + '"') -WindowStyle Normal
    $until = [datetime]::UtcNow.AddSeconds(15)
    do {
        Start-Sleep -Milliseconds 120
        $pads = @(Get-Process -Name Notepad -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowTitle.Contains($name) })
        if ($pads.Count -ne 1) { continue }
        $win = $pads[0]
        $nodes = Invoke-Voodoo $Executable @('uia', 'tree', '--pid', $win.Id, '--depth', '12', '--limit', '512', '--values')
        $edit = @($nodes | Where-Object {
            $_.role -in 'document','edit' -and @($_.cells | Where-Object { $_.name -eq 'value' -and (ConvertTo-VoodooLF ([string]$_.value)).TrimEnd() -ceq (ConvertTo-VoodooLF $Text).TrimEnd() }).Count -gt 0
        })
        if ($edit.Count -eq 1) {
            return [pscustomobject]@{ Pid = $win.Id; Hwnd = $win.MainWindowHandle.ToInt64(); Path = $file; Node = $edit[0].id }
        }
    } until ([datetime]::UtcNow -gt $until)
    throw "Could not identify the private editor for $name."
}
