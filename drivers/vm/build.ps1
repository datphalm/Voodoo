param(
    [ValidatePattern('^e2e-[0-9]+$')][string]$TestRun,
    [ValidateSet('all','jvm','python','dotnet','unreal','unity')][string]$Backend = 'all'
)
$ErrorActionPreference = 'Stop'
Push-Location -LiteralPath $PSScriptRoot
try {
    $out = $PSScriptRoot
    if ($TestRun) { $out = Join-Path $PSScriptRoot "testdata\fixture\$TestRun" }
    $fixtureDir = Join-Path $out 'testdata\fixture'
    New-Item -ItemType Directory -Force -Path $fixtureDir | Out-Null
    $outputs = [ordered]@{
        jvm = @('Fixture.class','jvm-agent.dll')
        python = @('python_fixture.py','python-adapter.dll')
        dotnet = @('dotnet-fixture.dll','dotnet-fixture.runtimeconfig.json')
        unreal = @('unreal-fixture.exe')
        unity = @('unity-fixture.exe')
    }
    foreach ($name in $outputs.Keys) {
        if ($Backend -ne 'all' -and $Backend -ne $name) { continue }
        if ($name -in @('unreal','unity')) {
            & "$PSScriptRoot\testdata\fixture\abi.ps1" -OutDir $fixtureDir -Backend $name
        } else {
            & "$PSScriptRoot\testdata\fixture\$name.ps1" -OutDir $fixtureDir
        }
        foreach ($file in $outputs[$name]) {
            $path = Join-Path $fixtureDir $file
            if (!(Test-Path -LiteralPath $path -PathType Leaf)) { throw "Missing fixture component $path" }
            if ($file -notmatch '\.(exe|dll)$') { continue }
            $info = & 'C:\msys64\ucrt64\bin\objdump.exe' -p $path
            if ($LASTEXITCODE) { throw "objdump failed for $path" }
            $imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
            if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) { throw "Unexpected imports in $file $imports" }
            Write-Output "$file $($imports -join ', ')"
        }
    }
    & go build -mod=readonly -o (Join-Path $out 'voodoo-driver-vm.exe') .
    if ($LASTEXITCODE) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}
