# Rebuild the four fixture trees, test the real host, and compare every saved
# document to a fresh export before running it against a different process.
[CmdletBinding()]
param([switch]$RaceChildren)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
$before = @{}
foreach ($key in 'GOPROXY','VOODOO_SDK_REQUIRED','GOFLAGS','GORACE','GOTOOLCHAIN') {
    $before[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}

function Invoke-WaveGo {
    param([Parameter(Mandatory)][string[]]$Arguments)
    & go @Arguments
    if ($LASTEXITCODE) { throw "go $($Arguments -join ' ') failed ($LASTEXITCODE)" }
}

Push-Location -LiteralPath $root
try {
    $env:GOPROXY = 'off'
    $env:GOTOOLCHAIN = 'local'
    $env:VOODOO_SDK_REQUIRED = '1'
    $env:GOFLAGS = '-mod=readonly'
    & "$PSScriptRoot\audit.ps1" -Checkpoints 4
    foreach ($driver in 'native','gfx','vm','net') {
        Write-Output "Building $driver"
        & "./drivers/$driver/build.ps1" | Out-Null
    }
    Invoke-WaveGo -Arguments @('vet','./drivers/...','./.swarm/waves/...')
    Invoke-WaveGo -Arguments @('vet','./drivers/net/testdata/fixture/server.go')
    # All five reference SDKs must be present. Their example builds use the
    # flags expected by the frozen suite, independently of our child builds.
    Invoke-WaveGo -Arguments @('test','-race','-count=1','./sdk/vdp/conformance')
    if ($RaceChildren) {
        $env:GOFLAGS = '-race -mod=readonly'
        $env:GORACE = 'atexit_sleep_ms=0 halt_on_error=1'
    }
    Invoke-WaveGo -Arguments @('test','-race','-count=1','./drivers/...','./.swarm/waves/...')
    $env:GOFLAGS = '-mod=readonly'
    $cases = @('native','gfx-dx11','gfx-vulkan','gfx-opengl','vm-jvm','vm-python','vm-dotnet','vm-unreal','vm-unity','net')
    foreach ($case in $cases) {
        $demo = @('run','./.swarm/waves/demo')
        $argv = $case -split '-'
        $file = Join-Path $PSScriptRoot "recipes\$case\mod.toml"
        $expected = [IO.File]::ReadAllText($file).Replace("`r`n","`n")
        $export = Invoke-WaveGo -Arguments ($demo + @('-export') + $argv)
        if ((($export -join "`n") + "`n") -cne $expected) { throw "Recipe drift for $case" }
        $result = Invoke-WaveGo -Arguments ($demo + @('-replay') + $argv)
        $result | Where-Object { $_ -match '^(Replaying |Before |Applied |Restored )' }
    }
    & "$PSScriptRoot\audit.ps1" -Checkpoints 4 -RequireBuild
    Write-Output "Verified all $($cases.Count) recipe exports and replays."
} finally {
    foreach ($key in $before.Keys) {
        [Environment]::SetEnvironmentVariable($key, $before[$key], 'Process')
    }
    Pop-Location
}
