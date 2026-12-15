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
    & "$bin\gcc.exe" -std=c17 -O2 -Wall -Wextra -Wshadow -Werror -static-libgcc @sources -luser32 -o $fixture
    if ($LASTEXITCODE) { throw "gcc failed with exit code $LASTEXITCODE" }
    # Only the bounded score protocol is linked into the host extension.
    $dll = Join-Path $fixtureDir 'voodoo-native-rt.dll'
    & "$bin\gcc.exe" -std=c17 -O2 -Wall -Wextra -Wshadow -Werror -static-libgcc -shared -DSCORE_EXTENSION testdata/fixture/main.c -o $dll
    if ($LASTEXITCODE) { throw "native extension build failed with exit code $LASTEXITCODE" }
    foreach ($file in @($fixture, $dll)) {
        $imports = & "$bin\objdump.exe" -p $file
        if ($LASTEXITCODE) { throw "objdump failed for $file" }
        $dlls = @($imports | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
        if (!$dlls.Count -or ($dlls -match 'libgcc_s|libstdc\+\+|libwinpthread')) {
            throw "Unexpected dependencies in $file $dlls"
        }
        Write-Output "$(Split-Path -Leaf $file) $($dlls -join ', ')"
    }
    if (-not $FixtureOnly) {
        & go build -mod=readonly -o (Join-Path $out 'voodoo-driver-native.exe') .
        if ($LASTEXITCODE) { throw "go build failed with exit code $LASTEXITCODE" }
    }
} finally {
    Pop-Location
}
