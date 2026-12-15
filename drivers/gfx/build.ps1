param(
    [ValidatePattern('^e2e-[0-9]+$')][string]$TestRun,
    [ValidateSet('all','dx11','dx12','vulkan','opengl')][string]$Backend = 'all'
)
$ErrorActionPreference = 'Stop'
Push-Location -LiteralPath $PSScriptRoot
try {
    $out = $PSScriptRoot
    if ($TestRun) { $out = Join-Path $PSScriptRoot "testdata\fixture\$TestRun" }
    $fixtureDir = Join-Path $out 'testdata\fixture'
    New-Item -ItemType Directory -Force -Path $fixtureDir | Out-Null
    $scripts = [ordered]@{dx11='dx11'; dx12='dx12'; vulkan='vk'; opengl='gl'}
    $outputs = @()
    foreach ($name in $scripts.Keys) {
        if ($Backend -ne 'all' -and $Backend -ne $name) { continue }
        & (Join-Path $PSScriptRoot "testdata\fixture\$($scripts[$name]).ps1") -OutDir $fixtureDir
        if (!(Test-Path -LiteralPath (Join-Path $fixtureDir "$name-fixture.exe"))) { throw "Missing $name fixture" }
        $outputs += (Get-Item -LiteralPath (Join-Path $fixtureDir "$name-fixture.exe"))
        if ($name -eq 'dx11') {
            $outputs += (Get-Item -LiteralPath (Join-Path $fixtureDir 'voodoo-gfx-dx11-rt.dll'))
        }
        if ($name -eq 'vulkan') {
            $outputs += (Get-Item -LiteralPath (Join-Path $fixtureDir 'VK_LAYER_VOODOO_live.dll'))
            foreach ($file in @('VK_LAYER_VOODOO_live.dll','VK_LAYER_VOODOO_live.json','vk.vert.spv','vk.frag.spv')) {
                if (!(Test-Path -LiteralPath (Join-Path $fixtureDir $file))) { throw "Missing $file" }
            }
        }
    }
    foreach ($file in $outputs) {
        $info = & 'C:\msys64\ucrt64\bin\objdump.exe' -p $file.FullName
        if ($LASTEXITCODE) { throw "objdump failed for $file" }
        $imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
        if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) { throw "Unexpected dependencies in $file $imports" }
        Write-Output "$($file.Name) $($imports -join ', ')"
    }
    & go build -mod=readonly -o (Join-Path $out 'voodoo-driver-gfx.exe') .
    if ($LASTEXITCODE) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}
