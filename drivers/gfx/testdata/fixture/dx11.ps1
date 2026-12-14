param([Parameter(Mandatory = $true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$bin = 'C:\msys64\ucrt64\bin'
$out = Join-Path -Path $OutDir -ChildPath 'dx11-fixture.exe'
$source = Join-Path -Path $PSScriptRoot -ChildPath 'dx11.cpp'
# Pull the archive into the executable before g++ appends its default libraries.
& "$bin\g++.exe" -std=c++20 -Wall -Wextra -Werror -O2 -static-libgcc -static-libstdc++ $source -o $out -ld3d11 -ldxgi -ld3dcompiler_47 -luser32 '-Wl,-Bstatic,--whole-archive' -lwinpthread '-Wl,--no-whole-archive,-Bdynamic'
if ($LASTEXITCODE) { throw "DX11 build failed with exit code $LASTEXITCODE" }
$imports = & "$bin\objdump.exe" -p $out
if ($LASTEXITCODE) { throw "DX11 objdump failed with exit code $LASTEXITCODE" }
$names = @($imports | Select-String 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if ($names -match 'libgcc_s_|libstdc\+\+|libwinpthread') { throw "MSYS2 runtime in DX11 fixture $names" }
if (!($names -match 'd3dcompiler_47\.dll') -or !($names -match 'd3d11\.dll')) { throw "Missing DirectX imports $names" }
$names
