#requires -Version 5.1
# Two temporary VS Code profiles, each with its own Sidecar and relay bridge.
[CmdletBinding()]
param(
    [string]$Voodoo = '',
    [string]$Code = '',
    [ValidateRange(1,3600)][int]$Seconds = 120,
    [switch]$Verify
)
$ErrorActionPreference = 'Stop'
if ($env:OS -ne 'Windows_NT') { throw 'This demo requires VS Code desktop on Windows.' }
. (Join-Path $PSScriptRoot 'common.ps1')
$Voodoo = Initialize-VoodooDemo -Voodoo $Voodoo
$mod = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../mods/vscode-live-coop')).Path
$null = Invoke-Voodoo $Voodoo @('verify', $mod)
if (!$Code) {
    $apps = @(Invoke-Voodoo $Voodoo @('scan') | Where-Object { $_.id -eq 'code' })
    if ($apps.Count -ne 1) { throw 'Install VS Code desktop or specify -Code with the full path to Code.exe.' }
    $Code = $apps[0].exePath
}
$Code = (Resolve-Path -LiteralPath $Code).Path
if ((Split-Path -Leaf $Code) -ne 'Code.exe' -or (Test-Path -LiteralPath (Join-Path (Split-Path -Parent $Code) 'data'))) {
    throw 'Use a non-portable installation of Microsoft VS Code desktop.'
}

function Select-PairProfile($pair) {
    $env:APPDATA = $env:LOCALAPPDATA = $pair.Root
    # Code also writes .vscode/argv.json and Copilot logs outside user-data-dir.
    $env:HOME = $env:USERPROFILE = Join-Path $pair.Root 'home'
    $env:COPILOT_HOME = Join-Path $env:HOME '.copilot'
    $env:TEMP = $env:TMP = Join-Path $pair.Root 'tmp'
}
function Open-PairWindow($pair) {
    Select-PairProfile $pair
    $null = New-Item -ItemType Directory -Path (Join-Path $env:HOME '.vscode'),$env:COPILOT_HOME,$env:TEMP
    $profile = Join-Path $pair.Root 'voodoo\profiles\code'
    $settings = Join-Path $profile 'User'
    $null = New-Item -ItemType Directory -Path $settings
    $prefs = @{
        'telemetry.telemetryLevel' = 'off'
        'update.mode' = 'none'
        'extensions.autoUpdate' = $false
        'extensions.autoCheckUpdates' = $false
        'workbench.startupEditor' = 'none'
        'window.restoreWindows' = 'none'
        'chat.disableAIFeatures' = $true
    }
    [IO.File]::WriteAllText((Join-Path $settings 'settings.json'), ($prefs | ConvertTo-Json))
    $extensions = Join-Path $pair.Root 'extensions'
    $argsList = @('attach', $Code, '--isolated', '--port', (Get-VoodooDemoPort), '--timeout', '30s', '--json', '--',
        '--new-window', '--disable-extensions', "--extensions-dir=$extensions", '--disable-telemetry',
        "--shared-data-dir=$($pair.Root)\shared", "--agent-plugins-dir=$($pair.Root)\plugins",
        "--agents-user-data-dir=$($pair.Root)\agents", "--agents-extensions-dir=$($pair.Root)\agent-extensions",
        '--disable-updates', '--disable-experiments', '--skip-welcome', '--skip-release-notes')
    $launch = & $Voodoo @argsList
    if ($LASTEXITCODE) { throw 'Could not start an isolated VS Code workbench.' }
    $attached = ($launch -join [Environment]::NewLine) | ConvertFrom-Json
    if ($attached.reused -or !$attached.isolated -or $attached.userDataDir -ne $profile -or $attached.appId -ne 'code') {
        throw 'Refusing to use an unexpected Code session.'
    }
    $pair.Process = Get-Process -Id $attached.pid
    $null = $pair.Process.Handle
    if ($pair.Process.Path -ne $Code) { $pair.Process = $null; throw 'Unexpected editor executable.' }
    $pair.Port = $attached.port
}
function Get-PairStatus($pair) {
    Select-PairProfile $pair
    $result = @(Invoke-Voodoo $Voodoo @('graph','query','#voodoo-pair-status','--app','code','--isolated','--tab','workbench.html'))
    if ($result.Count -eq 1) { return $result[0].name }
}
function Close-PairWindow($pair) {
    Select-PairProfile $pair
    $proc = $pair.Process
    try {
        if ($pair.Applied -and !$proc.HasExited) {
            $rollback = Invoke-Voodoo $Voodoo @('undo','--mod','vscode-live-coop','--app','code','--isolated')
            if ($rollback.restored -notcontains 'code:isolated' -or ($Verify -and (Get-PairStatus $pair))) {
                throw 'The scratchpad was not removed.'
            }
        }
    } finally {
        try {
            if ($pair.Started) { $null = Invoke-Voodoo $Voodoo @('undo') }
        } finally {
            if ($proc -and !$proc.HasExited) {
                $proc.Refresh()
                $null = $proc.CloseMainWindow()
            }
        }
    }
}

$saved = @{}
foreach ($name in @('LOCALAPPDATA','APPDATA','HOME','USERPROFILE','COPILOT_HOME','TEMP','TMP',
                    'VOODOO_RELAY_TOKEN','VSCODE_IPC_HOOK_CLI','VSCODE_PORTABLE','ELECTRON_RUN_AS_NODE')) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
}
$root = Join-Path ([IO.Path]::GetTempPath()) ('voodoo-code-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $root
$pairs = @()
try {
    $env:VOODOO_RELAY_TOKEN = $env:VSCODE_IPC_HOOK_CLI = $env:VSCODE_PORTABLE = $env:ELECTRON_RUN_AS_NODE = $null
    foreach ($name in @('left','right')) {
        $pair = @{ Root = Join-Path $root $name }
        $pairs += $pair
        Open-PairWindow $pair
        $pair.Started = $true
        $null = Invoke-Voodoo $Voodoo @('sidecar','start')
        if ($pairs.Count -eq 1) {
            $invite = Invoke-Voodoo $Voodoo @('relay','serve')
            if ($invite.url -notmatch '^ws://127\.0\.0\.1:\d+$' -or $invite.code -cnotmatch '^[A-Z0-9]{6}$' -or
                $invite.roomToken -cnotmatch '^v1\.[a-zA-Z0-9_-]{43}$') { throw 'Expected a scoped local invitation.' }
        }
        try {
            $env:VOODOO_RELAY_TOKEN = $invite.roomToken
            $null = Invoke-Voodoo $Voodoo @('relay','join','--url',$invite.url,'--code',$invite.code,'--room','vscode-live-coop')
        } finally { $env:VOODOO_RELAY_TOKEN = $null }
    }
    foreach ($pair in $pairs) {
        Select-PairProfile $pair
        $installed = Invoke-Voodoo $Voodoo @('apply',$mod,$Code,'--isolated','--port',$pair.Port,'--tab','workbench.html','--lock')
        $pair.Applied = $true
        if ($installed.targets[0].pid -ne $pair.Process.Id -or $installed.targets[0].pages.Count -ne 1) {
            throw 'Expected one isolated workbench per relay peer.'
        }
    }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        if ((Get-PairStatus $pairs[0]) -eq 'Live' -and (Get-PairStatus $pairs[1]) -eq 'Live') { break }
        if ($clock.Elapsed.TotalSeconds -gt 20) { throw 'Both scratchpads must connect to the relay.' }
        Start-Sleep -Milliseconds 250
    } while ($true)
    if (!$Verify) {
        Write-Host "Two temporary scratchpads are live for $Seconds seconds. Copy what you need before time runs out."
        Write-Host 'Press Ctrl+C here to undo both mods and close the demo windows.'
        $clock.Restart()
        while ($clock.Elapsed.TotalSeconds -lt $Seconds -and !$pairs[0].Process.HasExited -and !$pairs[1].Process.HasExited) {
            Start-Sleep -Milliseconds 250
        }
    }
} finally {
    $failures = @()
    try {
        for ($i = $pairs.Count - 1; $i -ge 0; $i--) {
            try { Close-PairWindow $pairs[$i] } catch { $failures += $_.Exception.Message }
        }
    } finally {
        foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name, $saved[$name]) }
    }
    # Post both close requests before waiting. Code may drain background helpers
    # after the last window disappears. Keep the original process handle pinned.
    foreach ($pair in $pairs) {
        if (!$pair.Process) { continue }
        try {
            $until = [DateTime]::UtcNow.AddSeconds(90)
            while (!$pair.Process.HasExited -and !$pair.Process.WaitForExit(500)) {
                if ([DateTime]::UtcNow -ge $until) { throw 'Close the remaining demo window manually.' }
            }
        } catch {
            if (!$pair.Process.HasExited) { $failures += $_.Exception.Message }
        } finally { $pair.Process.Dispose() }
    }
    if ($failures) { throw "Cleanup failed. Retained $root. $($failures -join ' ')" }
    Remove-VoodooDemoDirectory $root
}
if ($Verify) { [ordered]@{mod='vscode-live-coop'; peers=2; restored=$true} | ConvertTo-Json -Compress }
