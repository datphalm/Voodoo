# Rebuild the four fixture trees, test the real host, and compare every saved
# document to a fresh export before running it against a different process.
[CmdletBinding()]
param([switch]$RaceChildren)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$before = @{}
foreach ($key in 'GOPROXY','VOODOO_SDK_REQUIRED','GOFLAGS','GORACE','GOTOOLCHAIN') {
    $before[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}

function Invoke-DriverGo {
    param([Parameter(Mandatory)][string[]]$Arguments)
    & go @Arguments
    if ($LASTEXITCODE) { throw "go $($Arguments -join ' ') failed ($LASTEXITCODE)" }
}

# go test can succeed when a toolchain check skips the live tests. Check
# named test events separately from packages with no test files.
function Test-DriverSuites {
    param([string[]]$Packages, [string[]]$Required)
    $lines = & go test -json -race -count=1 @Packages
    $exitCode = $LASTEXITCODE
    $events = @($lines | ForEach-Object { ConvertFrom-Json -InputObject $_ })
    if ($exitCode) {
        $events | Where-Object { $_.Output } | ForEach-Object { $_.Output.TrimEnd() }
        throw "go test $Packages failed ($exitCode)"
    }
    $skipped = @($events | Where-Object { $_.Action -eq 'skip' -and $_.Test })
    if ($skipped.Count) { throw "Skipped tests $($skipped.Test -join ', ')" }
    $passed = @($events | Where-Object { $_.Action -eq 'pass' -and $_.Test })
    foreach ($test in $Required) {
        if ($test -cnotin $passed.Test) { throw "Missing test result for $test" }
    }
    $events | Where-Object { $_.Action -eq 'pass' -and !$_.Test } | ForEach-Object {
        Write-Output "PASS $($_.Package) $($_.Elapsed)s"
    }
    Write-Output "$($passed.Count) passing test and subtest events, zero skipped tests."
}

Push-Location -LiteralPath $root
try {
    $env:GOPROXY = 'off'
    $env:GOTOOLCHAIN = 'local'
    $env:VOODOO_SDK_REQUIRED = '1'
    $env:GOFLAGS = '-mod=readonly'
    & "$PSScriptRoot\audit-drivers.ps1"
    foreach ($driver in 'native','gfx','vm','net') {
        Write-Output "Building $driver"
        & "./drivers/$driver/build.ps1" | Out-Null
    }
    Invoke-DriverGo -Arguments @('vet','./drivers/...','./examples/drivers/...')
    Invoke-DriverGo -Arguments @('vet','./drivers/net/testdata/fixture/server.go')
    # All five reference SDKs must be present. Their example builds use the
    # flags expected by the frozen suite, independently of our child builds.
    Test-DriverSuites -Packages './sdk/vdp/conformance' -Required @(
        'TestSDKs/Go','TestSDKs/Python','TestSDKs/TypeScript','TestSDKs/Rust','TestSDKs/C++20'
    )
    if ($RaceChildren) {
        $env:GOFLAGS = '-race -mod=readonly'
        $env:GORACE = 'atexit_sleep_ms=0 halt_on_error=1'
    }
    $contracts = @(
        'TestNativeContract','TestNetE2E','TestGfxE2E/dx11','TestGfxE2E/dx12','TestGfxE2E/vulkan','TestGfxE2E/opengl',
        'TestVME2E/jvm','TestVME2E/python','TestVME2E/dotnet','TestVME2E/unreal','TestVME2E/unity'
    )
    $cases = @('native','gfx-dx11','gfx-dx12','gfx-vulkan','gfx-opengl','vm-jvm','vm-python','vm-dotnet','vm-unreal','vm-unity','net')
    $required = @(
        'TestNativeE2E/scannerMCP','TestNativeE2E/fixtureEOF','TestNativeE2E/extensionEOF','TestNativeE2E/recovery',
        'TestNativeE2E/clock','TestNativeE2E/window','TestNativeE2E/recipe',
        'TestGfxE2E/vulkan/layerModes','TestGfxE2E/vulkan/failedInstance',
        'TestIsolatedHost','TestFixtureEnvironment','TestLaunchPin',
        'TestApprovedCounter/jvm','TestApprovedCounter/python'
        'TestNetE2E/mixedRuleUndo','TestHTTP2Transport','TestHTTP2Loopback','TestHTTP2StreamReset',
        'TestVME2E/python/transactions/setterFailure',
        'TestLocalDriverRecipes/studio',
        'TestVME2E/unreal/typedABI','TestVME2E/unity/typedABI'
    )
    foreach ($backend in 'jvm','python','dotnet','unreal','unity') {
        $required += "TestVME2E/$backend/transactions"
    }
    foreach ($backend in 'openssl','schannel') {
        foreach ($format in 'chunked','ws-fragmented','ws-binary','ws-binary-fragmented') {
            $required += "TestLoopbackFormats/$backend/$format"
        }
    }
    foreach ($mode in @('jvm','python','native','dx11','net','vulkan')) {
        $required += "TestExternalLaunch/$mode"
    }
    foreach ($scenario in ($cases + @('ownership','guardrails','wish','MCP','crashRecovery'))) {
        $required += "TestLocalDriverRecipes/$scenario"
    }
    foreach ($contract in $contracts) {
        $required += @("$contract/wire/brokenReply","$contract/registry")
    }
    Test-DriverSuites -Packages @('./drivers/...','./examples/drivers/...') -Required $required
    $env:GOFLAGS = '-mod=readonly'
    foreach ($case in $cases) {
        $demo = @('run','./examples/drivers/demo')
        $argv = $case -split '-'
        $file = Join-Path $root "examples\drivers\recipes\$case\mod.toml"
        $expected = [IO.File]::ReadAllText($file).Replace("`r`n","`n")
        $export = Invoke-DriverGo -Arguments ($demo + @('-export') + $argv)
        if ((($export -join "`n") + "`n") -cne $expected) { throw "Recipe drift for $case" }
        $result = Invoke-DriverGo -Arguments ($demo + @('-replay') + $argv)
        $result | Where-Object { $_ -match '^(Replaying |Before |Applied |Restored )' }
    }
    & "$PSScriptRoot\audit-drivers.ps1" -RequireBuild
    Write-Output "Verified all $($cases.Count) recipe exports and replays."
} finally {
    foreach ($key in $before.Keys) {
        [Environment]::SetEnvironmentVariable($key, $before[$key], 'Process')
    }
    Pop-Location
}
