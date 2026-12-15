param([Parameter(Mandatory = $true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$bin = 'C:\msys64\ucrt64\bin'
$source = Join-Path $PSScriptRoot '..\..\dx12\main.cpp'
$out = Join-Path $OutDir 'dx12-fixture.exe'
& "$bin\g++.exe" -std=c++17 -Wall -Wextra -Wshadow -Werror -O2 -static-libgcc -static-libstdc++ $source -o $out -ld3d12 -ldxgi -ld3dcompiler_47 '-Wl,-Bstatic,--whole-archive' -lwinpthread '-Wl,--no-whole-archive,-Bdynamic'
if ($LASTEXITCODE) { throw "DX12 build failed ($LASTEXITCODE)" }
$imports = & "$bin\objdump.exe" -p $out
if ($LASTEXITCODE) { throw "DX12 objdump failed ($LASTEXITCODE)" }
$names = @($imports | Select-String 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if ($names -match 'libgcc_s|libstdc\+\+|libwinpthread') { throw "MSYS2 runtime in $out $names" }
foreach ($required in 'd3dcompiler_47.dll','d3d12.dll','dxgi.dll') {
    if ("DLL Name: $required" -notin $names) { throw "Missing DX12 import $required in $out $names" }
}
Write-Output "$out $($names -join ', ')"
