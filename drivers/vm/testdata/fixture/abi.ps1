param(
    [Parameter(Mandatory=$true)][string]$OutDir,
    [Parameter(Mandatory=$true)][ValidateSet('unreal','unity')][string]$Backend
)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'ABI harness output must stay in testdata\fixture'
}
$bin = 'C:\msys64\ucrt64\bin'
$target = Join-Path $dir "$Backend-fixture.exe"
$source = Join-Path $PSScriptRoot "$Backend.cpp"
$flags = @('-static-libgcc','-static-libstdc++','-Wl,-Bstatic,--whole-archive','-lwinpthread','-Wl,--no-whole-archive,-Bdynamic')
& "$bin\g++.exe" -std=c++20 -Wall -Wextra -Wshadow -Werror -O2 $source -o $target @flags
if ($LASTEXITCODE) { throw "$Backend ABI harness compilation failed with code $LASTEXITCODE" }
$imports = & "$bin\objdump.exe" -p $target
if ($LASTEXITCODE) { throw "objdump failed on $target" }
$names = @($imports | Select-String 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if (!$names.Count -or ($names -match 'libgcc_s_|libstdc\+\+|libwinpthread')) {
    throw "Unexpected ABI fixture dependencies $names"
}
Write-Output "$Backend-fixture.exe $($names -join ', ')"
