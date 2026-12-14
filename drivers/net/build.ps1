param([ValidatePattern('^e2e-[0-9]+$')][string]$TestRun)
$ErrorActionPreference = 'Stop'
Push-Location -LiteralPath $PSScriptRoot
try {
    $out = $PSScriptRoot
    if ($TestRun) { $out = Join-Path $PSScriptRoot "testdata\fixture\$TestRun" }
    $fixtureDir = Join-Path $out 'testdata\fixture'
    New-Item -ItemType Directory -Force -Path $fixtureDir | Out-Null
    foreach ($target in 'server','schannel','openssl') {
        & "$PSScriptRoot\testdata\fixture\$target.ps1" -OutDir $fixtureDir
        $exe = Join-Path $fixtureDir "$target-fixture.exe"
        if (!(Test-Path -LiteralPath $exe -PathType Leaf)) { throw "Missing fixture $exe" }
        $info = & 'C:\msys64\ucrt64\bin\objdump.exe' -p $exe
        if ($LASTEXITCODE) { throw "objdump failed for $exe" }
        $imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
        if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) { throw "Unexpected imports $exe $imports" }
        Write-Output "$target $($imports -join ', ')"
    }
    & go build -mod=readonly -o (Join-Path $out 'voodoo-driver-net.exe') .
    if ($LASTEXITCODE) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}
