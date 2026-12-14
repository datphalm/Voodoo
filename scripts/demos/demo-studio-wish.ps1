#requires -Version 5.1
[CmdletBinding()]
param(
    [string]$Voodoo = '',
    [switch]$Headless,
    [switch]$AutoUndo,
    [switch]$Verify
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
$Voodoo = Initialize-VoodooDemo -Voodoo $Voodoo

$workDir = Join-Path ([IO.Path]::GetTempPath()) ('voodoo-studio-wish-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $workDir -Force
$fixturePath = Join-Path $workDir 'index.html'
$valueFile = Join-Path $workDir 'value.json'
$traceFile = Join-Path $workDir 'trace.json'
$wishDir = Join-Path $workDir 'studio-wish-demo'

$origLocal = $env:LOCALAPPDATA
$origApp = $env:APPDATA
$verifyRoot = ''
$page = $null
$studio = $null
$applied = $false
$appliedText = ''
$restored = $false
$sessionOwned = $false
$completed = $false

try {
    if ($Verify) {
        $verifyRoot = Join-Path ([IO.Path]::GetTempPath()) ('voodoo-wish-data-' + [guid]::NewGuid().ToString('N'))
        $null = New-Item -ItemType Directory -Path $verifyRoot -Force
        $env:LOCALAPPDATA = $verifyRoot
        $env:APPDATA = $verifyRoot
    } else {
        $sidecar = Invoke-Voodoo $Voodoo @('sidecar','status')
        if ($sidecar.running) {
            $targets = (Invoke-Voodoo $Voodoo @('top')).targets
            if ($targets | Where-Object id -eq 'chrome:isolated') {
                throw 'The Wish recording needs a free isolated Chrome session. Finish the current session first.'
            }
        }
    }
    $html = '<!doctype html><meta charset="utf-8"><title>Voodoo Studio Wish</title><main><button id="deploy-btn">Deploy release</button></main>'
    [IO.File]::WriteAllText($fixturePath, $html, [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($valueFile, '"Shipped (0 tokens)"', [Text.UTF8Encoding]::new($false))

    $port = if ($Verify) { Get-VoodooDemoPort } else { 0 }
    $page = Start-VoodooPage -Voodoo $Voodoo -Url ([uri]::new($fixturePath)) -Headless:($Headless -or $Verify) -Port $port
    Remove-Item -LiteralPath $fixturePath -Force -ErrorAction SilentlyContinue
    $target = @('--app', 'chrome', '--isolated', '--tab', $page.Tab)

    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('trace', 'start') + $target)
    $sessionOwned = $true
    $nodes = @(Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('graph', 'query', '#deploy-btn') + $target))
    if ($nodes.Count -ne 1) { throw "Expected 1 #deploy-btn node, got $($nodes.Count)" }
    $btn = [string]$nodes[0].id

    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('graph', 'write', $btn, 'text', '--value', "@$valueFile") + $target)
    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('trace', 'stop', '--out', $traceFile) + $target)
    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo', 'chrome', '--isolated')
    $sessionOwned = $false

    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('wish', 'compile', '--from-trace', $traceFile, '--id', 'studio-wish-demo', '--out', $wishDir)
    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('wish', 'verify', $wishDir) + $target)
    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('apply', $wishDir, 'chrome', '--isolated', '--tab', $page.Tab, '--lock')
    $applied = $true

    $cell = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('graph', 'read', $btn, 'text') + $target)
    $appliedText = [string]$cell.value
    if ($appliedText -ne 'Shipped (0 tokens)') { throw "Unexpected button text: $appliedText" }

    $studio = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('studio', 'start')
    if ($studio.url -notmatch '^http://127\.0\.0\.1:\d+$' -or !$studio.token) {
        throw 'Studio did not return a loopback URL and session token'
    }

    if ($AutoUndo -or $Verify) {
        $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo', '--mod', 'studio-wish-demo', '--app', 'chrome', '--isolated')
        $applied = $false
        $back = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('graph', 'read', $btn, 'text') + $target)
        if ([string]$back.value -ne 'Deploy release') { throw "Rollback did not restore button text: $($back.value)" }
        $restored = $true
    }
    $completed = $true
} finally {
    try {
        if ($Verify) {
            try { $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo') }
            finally {
                if ($page -and !$page.Reused -and $page.Pid -gt 0) {
                    $browser = Get-CimInstance -ClassName Win32_Process -Filter "ProcessId=$($page.Pid)"
                    if ($browser -and $browser.Name -eq 'chrome.exe' -and $browser.CommandLine.Contains($verifyRoot)) {
                        Stop-Process -Id $page.Pid -Force -ErrorAction Stop
                        Wait-Process -Id $page.Pid -Timeout 8 -ErrorAction SilentlyContinue
                    }
                }
            }
        } elseif ($sessionOwned) {
            $null = Invoke-Voodoo $Voodoo @('undo','chrome','--isolated')
        } elseif ($applied -and ($AutoUndo -or !$completed)) {
            $null = Invoke-Voodoo $Voodoo @('undo','--mod','studio-wish-demo','--app','chrome','--isolated')
        }
    } finally {
        try {
            if ($verifyRoot) {
                $env:LOCALAPPDATA = $origLocal
                $env:APPDATA = $origApp
                Remove-VoodooDemoDirectory $verifyRoot
            }
        } finally { Remove-VoodooDemoDirectory $workDir }
    }
}

if ($Verify) {
    [ordered]@{mod = 'studio-wish-demo'; studio = $studio.url; text = $appliedText; restored = $restored} | ConvertTo-Json -Compress
} else {
    Write-Host "Applied locked 0-token Wish mod studio-wish-demo -> $appliedText"
    Write-Host "Studio $($studio.url). Run voodoo studio start privately for the local token."
    if (!$restored) { Write-Host 'Restore with voodoo undo --mod studio-wish-demo --app chrome --isolated.' }
}
