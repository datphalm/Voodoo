param([Parameter(Mandatory=$true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Schannel output must stay within testdata\fixture'
}
$bin = 'C:\msys64\ucrt64\bin'
$exe = Join-Path $dir 'schannel-fixture.exe'
$flags = @('-static-libgcc','-static-libstdc++','-Wl,-Bstatic,--whole-archive','-lwinpthread','-Wl,--no-whole-archive,-Bdynamic')
& "$bin\g++.exe" -std=c++20 -O2 -Wall -Wextra -Werror "$PSScriptRoot\client.cpp" "$PSScriptRoot\schannel.cpp" -o $exe @flags -lsecur32 -lcrypt32 -lws2_32
if ($LASTEXITCODE) { throw "Schannel client build failed ($LASTEXITCODE)" }
$info = & "$bin\objdump.exe" -p $exe
if ($LASTEXITCODE) { throw 'Schannel objdump failed' }
$imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) {
    throw "Unexpected Schannel dependencies $imports"
}
Write-Output "$($exe | Split-Path -Leaf) $($imports -join ', ')"
