param([Parameter(Mandatory=$true)][string]$OutDir)

$ErrorActionPreference = 'Stop'
$bin = 'C:\msys64\ucrt64\bin'
$output = Join-Path $OutDir 'opengl-fixture.exe'
$source = Join-Path $PSScriptRoot 'gl.cpp'
# UCRT64 links libstdc++ after command-line libraries. Retain the whole
# pthread archive to resolve the static C++ runtime's later references.
& "$bin\g++.exe" -std=c++20 -O2 -Wall -Wextra -Wshadow -Werror $source -o $output -lopengl32 -lgdi32 -luser32 -static-libgcc -static-libstdc++ '-Wl,-Bstatic,--whole-archive' -lwinpthread '-Wl,--no-whole-archive,-Bdynamic'
if ($LASTEXITCODE) { throw "OpenGL fixture compilation failed ($LASTEXITCODE)" }
$imports = & "$bin\objdump.exe" -p $output
if ($LASTEXITCODE) { throw "OpenGL fixture objdump failed ($LASTEXITCODE)" }
$libs = $imports | Select-String -Pattern 'DLL Name:'
if (!$libs -or ($libs -match 'libgcc_s_|libstdc\+\+|libwinpthread')) {
    throw "Unexpected OpenGL fixture dependencies $libs"
}
$libs | ForEach-Object { $_.Line.Trim() }
