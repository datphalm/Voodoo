# Exercise the actual launcher in a child shell with fake CLI and Code processes.
param([Parameter(Mandatory)][string]$Fixture)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
$script = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'demo-vscode-coop.ps1'))
$body = $script.Substring($script.IndexOf('function Select-PairProfile'))
$body = $body.Replace('Get-Process -Id $attached.pid', 'Get-FixtureProcess $attached.pid')
$launcher = [scriptblock]::Create($body)
$Code = Join-Path $Fixture 'Code.exe'
$Voodoo = 'Invoke-FixtureAttach'
$mod = 'fixture'
$Verify = $true
$LASTEXITCODE = 0
$outer = @{}
foreach ($variable in 'HOME','USERPROFILE','TMP','TEMP','APPDATA','LOCALAPPDATA','COPILOT_HOME') {
    $outer[$variable] = (New-Item -ItemType Directory -Path (Join-Path $Fixture "outer-$variable")).FullName
    [Environment]::SetEnvironmentVariable($variable, $outer[$variable])
}

function Invoke-FixtureAttach {
    $peer = Split-Path -Leaf $env:LOCALAPPDATA
    $peerHome = Join-Path $env:LOCALAPPDATA 'home'
    $scratch = Join-Path $env:LOCALAPPDATA 'tmp'
    if ($peer -notin 'left','right' -or $env:HOME -ne $peerHome -or $env:USERPROFILE -ne $peerHome -or
        $env:COPILOT_HOME -ne (Join-Path $peerHome '.copilot') -or $env:TEMP -ne $scratch -or $env:TMP -ne $scratch) {
        throw 'Peer environment escaped its private directories'
    }
    [IO.File]::WriteAllText((Join-Path $peerHome '.vscode/argv.json'), '{}')
    [IO.File]::WriteAllText((Join-Path $env:COPILOT_HOME 'fixture.log'), $peer)
    [IO.File]::WriteAllText((Join-Path $scratch 'cache'), $peer)
    if ($fail -and $peer -eq 'right') { throw 'Simulated second launch failure' }
    @{isolated=$true; userDataDir=(Join-Path $env:LOCALAPPDATA 'voodoo\profiles\code')
      appId='code'; pid=($clients.Count+1); port=50000} | ConvertTo-Json -Compress
}
function Get-FixtureProcess($id) {
    $p = [pscustomobject]@{Id=$id; Path=$Code; Handle=1; HasExited=$false; Disposed=$false}
    $p | Add-Member ScriptMethod Refresh {}
    $p | Add-Member ScriptMethod CloseMainWindow { $this.HasExited=$true }
    $p | Add-Member ScriptMethod Dispose { $this.Disposed=$true }
    $clients[(Split-Path -Leaf $env:LOCALAPPDATA)] = $p
    return $p
}
function Invoke-Voodoo($Voodoo, $Arguments) {
    $peer = Split-Path -Leaf $env:LOCALAPPDATA
    switch ($Arguments[0]) {
        'relay' { return @{url='ws://127.0.0.1:54321';code='TEST12';roomToken=('v1.' + ('p'*43))} }
        'apply' { return @{targets=@(@{pid=$clients[$peer].Id; pages=@('pad')})} }
        'graph' { if (!$rolledBack[$peer]) { return @{name='Live'} } }
        'undo' { $rolledBack[$peer]=$true; return @{restored=@('code:isolated')} }
    }
}

foreach ($fail in $false,$true) {
    $clients = @{}
    $rolledBack = @{}
    try { & $launcher; if ($fail) { throw 'Expected failed launch' } }
    catch { if (!$fail -or $_.Exception.Message -ne 'Simulated second launch failure') { throw } }
    foreach ($variable in $outer.Keys) {
        if ([Environment]::GetEnvironmentVariable($variable) -ne $outer[$variable] -or
            (Get-ChildItem -LiteralPath $outer[$variable] -Force)) { throw "Leaked into $variable" }
    }
    if ($clients.Count -ne (2 - [int]$fail) -or $rolledBack.Count -ne $clients.Count -or
        ($clients.Values | Where-Object { !$_.HasExited -or !$_.Disposed })) { throw 'Incomplete teardown' }
}
