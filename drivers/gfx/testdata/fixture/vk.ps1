param([Parameter(Mandatory)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Vulkan output must be inside testdata\fixture'
}
$bin = 'C:\msys64\ucrt64\bin'
$glslc = if ($env:VULKAN_SDK -and (Test-Path -LiteralPath "$env:VULKAN_SDK\Bin\glslc.exe")) {
    "$env:VULKAN_SDK\Bin\glslc.exe"
} else { "$bin\glslc.exe" }
foreach ($stage in @('vert','frag')) {
    & $glslc '--target-env=vulkan1.0' "$PSScriptRoot\vk.$stage" -o "$dir\vk.$stage.spv"
    if ($LASTEXITCODE) { throw "glslc failed for vk.$stage with code $LASTEXITCODE" }
}
$dll = Join-Path $dir 'VK_LAYER_VOODOO_live.dll'
$exe = Join-Path $dir 'vulkan-fixture.exe'
& "$bin\gcc.exe" -std=c17 -O2 -Wall -Wextra -Wshadow -Werror -shared -static-libgcc "$PSScriptRoot\vk_layer.c" -o $dll
if ($LASTEXITCODE) { throw "Vulkan layer build failed with code $LASTEXITCODE" }
# libstdc++ comes after user options in g++'s final link command. Include
# the pthread archive now so later references never import libwinpthread.
$flags = @('-static-libgcc','-static-libstdc++','-Wl,-Bstatic','-Wl,--whole-archive','-lwinpthread','-Wl,--no-whole-archive','-Wl,-Bdynamic')
& "$bin\g++.exe" -std=c++20 -O2 -Wall -Wextra -Wshadow -Werror "$PSScriptRoot\vk_fixture.cpp" -o $exe @flags '-lvulkan-1'
if ($LASTEXITCODE) { throw "Vulkan fixture build failed with code $LASTEXITCODE" }
if ($dir -ne $PSScriptRoot) {
    Copy-Item -LiteralPath "$PSScriptRoot\VK_LAYER_VOODOO_live.json" -Destination $dir
}
foreach ($file in @($dll,$exe)) {
    $output = & "$bin\objdump.exe" -p $file
    if ($LASTEXITCODE) { throw "objdump failed for $file" }
    $imports = @($output | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
    if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) {
        throw "Invalid static dependency audit for $file $imports"
    }
    Write-Output "$(Split-Path -Leaf $file) $($imports -join ', ')"
}
