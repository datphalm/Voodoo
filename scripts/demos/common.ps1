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

function Exit-VoodooDemo {
    param([Parameter(Mandatory)][string] $Message)
    Write-Host "voodoo demo: $Message"
    exit 1
}

function Add-VoodooWin32Helper {
    if ('VoodooDemoWin32' -as [type]) { return }
    Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Text;

public sealed class VoodooWindowInfo {
    public int Pid;
    public long Hwnd;
    public string Title;
    public string ClassName;
}

public static class VoodooDemoWin32 {
    private delegate bool EnumWindowsProc(IntPtr hwnd, IntPtr lParam);

    [DllImport("user32.dll")]
    private static extern bool EnumWindows(EnumWindowsProc lpEnumFunc, IntPtr lParam);

    [DllImport("user32.dll")]
    private static extern bool IsWindowVisible(IntPtr hwnd);

    [DllImport("user32.dll")]
    private static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint processId);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetWindowTextW(IntPtr hwnd, StringBuilder text, int maxCount);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetClassNameW(IntPtr hwnd, StringBuilder text, int maxCount);

    public static VoodooWindowInfo[] ListVisible(int[] pids) {
        HashSet<int> wanted = new HashSet<int>();
        if (pids != null) {
            foreach (int id in pids) { wanted.Add(id); }
        }
        List<VoodooWindowInfo> found = new List<VoodooWindowInfo>();
        if (wanted.Count == 0) { return found.ToArray(); }
        EnumWindows(delegate(IntPtr hwnd, IntPtr lParam) {
            if (!IsWindowVisible(hwnd)) { return true; }
            uint pid;
            GetWindowThreadProcessId(hwnd, out pid);
            if (!wanted.Contains((int)pid)) { return true; }
            StringBuilder title = new StringBuilder(512);
            GetWindowTextW(hwnd, title, title.Capacity);
            StringBuilder cls = new StringBuilder(256);
            GetClassNameW(hwnd, cls, cls.Capacity);
            VoodooWindowInfo info = new VoodooWindowInfo();
            info.Pid = (int)pid;
            info.Hwnd = hwnd.ToInt64();
            info.Title = title.ToString();
            info.ClassName = cls.ToString();
            found.Add(info);
            return true;
        }, IntPtr.Zero);
        return found.ToArray();
    }
}
'@
}

function Clear-VoodooLocalDemo {
    param([Parameter(Mandatory)][string] $Voodoo)
    $sc = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('sidecar', 'status')
    if (!$sc.running) { return }
    $top = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('top')
    $layer = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('layer', 'list')
    $graft = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('graft', 'list')
    $relay = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('relay', 'status')
    $expose = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('expose', 'status')
    $demoMods = @('window-portal', 'notepad-multiplayer')
    $local = @($top.targets | Where-Object { $_.id -eq 'local' })
    $activeMods = @()
    if ($local.Count -gt 0) {
        $drivers = @($local[0].drivers | Where-Object { $_ })
        if ($drivers.Count -gt 0) {
            Exit-VoodooDemo ("active VDP driver on local (" + ($drivers -join ', ') + "); run 'voodoo undo' first.")
        }
        $activeMods = @($local[0].mods | Where-Object { $_ })
        foreach ($m in $activeMods) {
            if ($m -notin $demoMods) {
                Exit-VoodooDemo "active mod '$m' on local; run 'voodoo undo $m' first."
            }
        }
    }
    if ($layer.hwnd -and ($layer.owner -notin $demoMods)) {
        Exit-VoodooDemo "active local overlay detected; run 'voodoo undo local' first."
    }
    if ($graft.mirror -and ($graft.owner -notin $demoMods)) {
        Exit-VoodooDemo "active local DWM graft detected; run 'voodoo undo local' first."
    }
    if ($relay.running -and ($relay.owner -notin $demoMods)) {
        Exit-VoodooDemo "active local relay room detected; run 'voodoo undo local' first."
    }
    if ($expose.running) {
        Exit-VoodooDemo "active local expose gateway detected; run 'voodoo undo local' first."
    }
    foreach ($m in $activeMods) {
        $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo', '--mod', $m, '--app', 'local')
    }
}

function Clear-VoodooChromeDemo {
    param([Parameter(Mandatory)][string] $Voodoo)
    $sc = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('sidecar', 'status')
    if (!$sc.running) { return }
    $top = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('top')
    $demoChromeMods = @('dino-multiverse', 'canvas-xray-shader', 'studio-wish-demo')
    $chrome = @($top.targets | Where-Object { $_.id -eq 'chrome:isolated' })
    if ($chrome.Count -eq 0) { return }
    $drivers = @($chrome[0].drivers | Where-Object { $_ })
    if ($drivers.Count -gt 0) {
        Exit-VoodooDemo "active session on chrome:isolated; run 'voodoo undo chrome --isolated' first."
    }
    $activeMods = @($chrome[0].mods | Where-Object { $_ })
    foreach ($m in $activeMods) {
        if ($m -notin $demoChromeMods) {
            Exit-VoodooDemo "active session on chrome:isolated; run 'voodoo undo chrome --isolated' first."
        }
    }
    foreach ($m in $activeMods) {
        $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo', '--mod', $m, '--app', 'chrome', '--isolated')
    }
}

# Concurrent disposable launches can otherwise race for the first default port.
# The CLI also checks availability and ownership after the browser starts.
function Get-VoodooDemoPort {
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try {
        $listener.Start()
        return $listener.LocalEndpoint.Port
    } finally { $listener.Stop() }
}

function Start-VoodooPage {
    param([Parameter(Mandatory)][string] $Voodoo, [Parameter(Mandatory)][uri] $Url, [string] $Mod,
        [switch] $Headless, [int] $Port = 0)
    if ($Mod) {
        Clear-VoodooChromeDemo -Voodoo $Voodoo
    }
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
                if ($server.url -notmatch '^http://127\.0\.0\.1:\d+$') { throw 'Expected a local replay server.' }
                $Url = [uri]($server.url + '/' + $query + $Url.Fragment)
            } finally { Remove-Item -LiteralPath $tapePath -Force -ErrorAction SilentlyContinue }
        }
        $flags = @('attach', 'chrome', '--isolated', '--port', $Port, '--url', $Url.AbsoluteUri, '--json', '--',
                   '--disable-backgrounding-occluded-windows', '--disable-features=CalculateNativeWinOcclusion')
        if ($Headless) { $flags += '--headless=new' }
        $output = & $Voodoo @flags
        if ($LASTEXITCODE) { throw 'Could not attach an isolated Chrome tab' }
        $result = $output -join [Environment]::NewLine | ConvertFrom-Json
        if (!$result.isolated -or @($result.targets).Count -ne 1) { throw 'Expected one isolated tab' }
        if ($Mod) {
            $null = Invoke-Voodoo $Voodoo @('apply', $Mod, 'chrome', '--lock', '--isolated', '--tab', $result.targets[0].id)
        }
        return [pscustomobject]@{ Tab = $result.targets[0].id; Pid = $result.pid; Url = $Url.AbsoluteUri; Reused = [bool]$result.reused }
    } finally {
        if ($serve) { $null = Invoke-Voodoo $Voodoo @('replay', 'stop') }
    }
}

function Start-VoodooDocument {
    param([AllowEmptyString()][string] $Text = '', [string] $Executable = $Voodoo)
    Add-VoodooWin32Helper
    $name = 'Voodoo-' + [guid]::NewGuid().ToString('N')
    $file = Join-Path ([IO.Path]::GetTempPath()) ($name + '.txt')
    [IO.File]::WriteAllText($file, $Text)
    $null = Start-Process -FilePath notepad.exe -ArgumentList ('"' + $file + '"') -WindowStyle Normal
    $expected = (ConvertTo-VoodooLF $Text).TrimEnd()
    $until = [datetime]::UtcNow.AddSeconds(20)
    do {
        Start-Sleep -Milliseconds 150
        $pids = @(Get-Process -Name Notepad -ErrorAction SilentlyContinue | ForEach-Object { [int]$_.Id })
        if ($pids.Count -eq 0) { continue }
        $wins = @([VoodooDemoWin32]::ListVisible([int[]]$pids))
        if ($wins.Count -eq 0) { continue }
        $titleWins = @($wins | Where-Object { $_.Title -and $_.Title.IndexOf($name, [StringComparison]::OrdinalIgnoreCase) -ge 0 })
        # Never read values from unrelated Notepad windows while looking for
        # the one opened for this randomly named temporary document.
        foreach ($w in $titleWins) {
            $nodes = @()
            $prevEap = $ErrorActionPreference
            try {
                $ErrorActionPreference = 'Continue'
                $rawLines = & $Executable uia tree --pid $w.Pid --hwnd $w.Hwnd --depth 12 --limit 2048 --values --json 2>$null
                if ($LASTEXITCODE) { continue }
                $rawText = ($rawLines -join [Environment]::NewLine).Trim()
                if (!$rawText) { continue }
                $parsed = if ($PSVersionTable.PSVersion.Major -ge 6) { $rawText | ConvertFrom-Json -Depth 64 } else { $rawText | ConvertFrom-Json }
                if ($parsed -is [array]) { $nodes = $parsed } elseif ($null -ne $parsed) { $nodes = @($parsed) }
            } catch {
                continue
            } finally {
                $ErrorActionPreference = $prevEap
            }
            if ($nodes.Count -eq 0) { continue }
            $titleMatch = $w.Title -and ($w.Title.IndexOf($name, [StringComparison]::OrdinalIgnoreCase) -ge 0)
            $rootMatch = @($nodes | Where-Object { !$_.parent -and $_.name -and $_.name.IndexOf($name, [StringComparison]::OrdinalIgnoreCase) -ge 0 }).Count -gt 0
            $selectedTab = @($nodes | Where-Object {
                $_.role -eq 'tabitem' -and $_.name -and $_.name.IndexOf($name, [StringComparison]::OrdinalIgnoreCase) -ge 0 -and
                $_.attributes -and ($_.attributes.selected -eq $true)
            }).Count -gt 0
            if (!$titleMatch -and !$rootMatch -and !$selectedTab) { continue }
            $editors = @($nodes | Where-Object {
                $_.role -in 'document','edit' -and !($_.attributes -and $_.attributes.protected) -and
                @($_.cells | Where-Object {
                    $_.name -eq 'value' -and
                    (ConvertTo-VoodooLF ([string]$_.value)).TrimEnd() -ceq $expected
                }).Count -gt 0
            })
            $docs = @($editors | Where-Object { $_.role -eq 'document' })
            $edit = @(if ($docs.Count -gt 0) { $docs } else { $editors })
            if ($edit.Count -eq 1) {
                return [pscustomobject]@{ Pid = [int]$w.Pid; Hwnd = [long]$w.Hwnd; Path = $file; Node = [string]$edit[0].id }
            }
        }
    } until ([datetime]::UtcNow -gt $until)
    throw "Could not identify the Notepad editor for $name. Close the temporary tab and remove $file."
}

function Remove-VoodooDemoDirectory {
    param([Parameter(Mandatory)][string] $Path)
    $temp = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).Path.TrimEnd('\','/')
    $target = (Resolve-Path -LiteralPath $Path).Path
    if ((Split-Path -Parent $target) -ne $temp -or (Split-Path -Leaf $target) -cnotmatch '^voodoo-(code|wish-data|studio-wish)-[a-f0-9]{32}$') {
        throw "Unexpected demo directory $target"
    }
    # Windows PowerShell 5 can follow directory junctions while recursing.
    # A helper process may briefly keep a profile log open during shutdown.
    for ($retry = 0; Test-Path -LiteralPath $target; $retry++) {
        try {
            $dirs = [Collections.Generic.Stack[string]]::new()
            $dirs.Push($target)
            while ($dirs.Count) {
                $dir = $dirs.Pop()
                if ([IO.File]::GetAttributes($dir) -band [IO.FileAttributes]::ReparsePoint) { throw "Linked demo directory $dir" }
                foreach ($child in [IO.Directory]::EnumerateDirectories($dir)) { $dirs.Push($child) }
            }
            Remove-Item -LiteralPath $target -Recurse -Force -ErrorAction Stop
        } catch [IO.IOException] {
            if ($retry -ge 90) { throw }
            Start-Sleep -Milliseconds 500
        }
    }
}
