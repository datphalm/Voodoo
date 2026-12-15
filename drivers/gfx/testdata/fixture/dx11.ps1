param([Parameter(Mandatory = $true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$bin = 'C:\msys64\ucrt64\bin'
$source = Join-Path -Path $PSScriptRoot -ChildPath 'dx11.cpp'
# Pull the archive into both outputs before g++ appends its default libraries.
foreach ($file in 'dx11-fixture.exe','voodoo-gfx-dx11-rt.dll') {
    $out = Join-Path -Path $OutDir -ChildPath $file
    $flags = @()
    if ($file.EndsWith('.dll')) { $flags = @('-shared','-DDX11_EXTENSION') }
    & "$bin\g++.exe" -std=c++20 -Wall -Wextra -Wshadow -Werror -O2 -static-libgcc -static-libstdc++ @flags $source -o $out -ld3d11 -ldxgi -ld3dcompiler_47 -luser32 '-Wl,-Bstatic,--whole-archive' -lwinpthread '-Wl,--no-whole-archive,-Bdynamic'
    if ($LASTEXITCODE) { throw "DX11 build failed for $file ($LASTEXITCODE)" }
    $imports = & "$bin\objdump.exe" -p $out
    if ($LASTEXITCODE) { throw "DX11 objdump failed for $file ($LASTEXITCODE)" }
    $names = @($imports | Select-String 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
    if ($names -match 'libgcc_s|libstdc\+\+|libwinpthread') { throw "MSYS2 runtime in $file $names" }
    if (!($names -match 'd3dcompiler_47\.dll') -or !($names -match 'd3d11\.dll')) { throw "Missing DirectX imports $names" }
    Write-Output "$file $($names -join ', ')"
}
