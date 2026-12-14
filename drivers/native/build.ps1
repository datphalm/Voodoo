# By default build a manual demo. Tests supply a unique fixture-local build directory.
param(
    [ValidatePattern('^e2e-[0-9]+$')][string]$TestRun,
    [switch]$FixtureOnly
)
$ErrorActionPreference = 'Stop'
Push-Location -LiteralPath $PSScriptRoot
try {
    $out = $PSScriptRoot
    if ($TestRun) { $out = Join-Path $PSScriptRoot "testdata\fixture\$TestRun" }
    $fixtureDir = Join-Path $out 'testdata\fixture'
    New-Item -ItemType Directory -Force -Path $fixtureDir | Out-Null
    $fixture = Join-Path $fixtureDir 'native-fixture.exe'
    $bin = 'C:\msys64\ucrt64\bin'
    $sources = @(
        'testdata/fixture/main.c'
        'testdata/fixture/patch.c'
        'testdata/fixture/clock_input.c'
        'testdata/fixture/scan.c'
    )
    & "$bin\gcc.exe" -std=c17 -O2 -Wall -Wextra -Werror -static-libgcc @sources -luser32 -o $fixture
    if ($LASTEXITCODE) { throw "gcc failed with exit code $LASTEXITCODE" }
    $imports = & "$bin\objdump.exe" -p $fixture
    if ($LASTEXITCODE) { throw "objdump failed with exit code $LASTEXITCODE" }
    $dlls = $imports | Select-String -Pattern 'DLL Name:'
    if (-not $dlls) { throw 'objdump returned no DLL names for the native fixture' }
    $dlls | ForEach-Object { $_.Line.Trim() }
    if ($dlls -match 'libgcc_s_|libstdc\+\+|libwinpthread') {
        throw 'Unexpected MSYS2 runtime DLL in native fixture'
    }
    if (-not $FixtureOnly) {
        & go build -mod=readonly -o (Join-Path $out 'voodoo-driver-native.exe') .
        if ($LASTEXITCODE) { throw "go build failed with exit code $LASTEXITCODE" }
    }
} finally {
    Pop-Location
}
