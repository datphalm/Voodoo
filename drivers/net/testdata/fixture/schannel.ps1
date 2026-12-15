param([Parameter(Mandatory=$true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Schannel output must stay within testdata\fixture'
}
$bin = 'C:\msys64\ucrt64\bin'
$flags = @('-static-libgcc','-static-libstdc++','-Wl,-Bstatic,--whole-archive','-lwinpthread','-Wl,--no-whole-archive,-Bdynamic')
foreach ($file in 'schannel-fixture.exe','voodoo-net-rt.dll') {
    $out = Join-Path $dir $file
    $mode = @()
    if ($file.EndsWith('.dll')) { $mode = @('-shared','-DNET_EXTENSION') }
    & "$bin\g++.exe" -std=c++20 -O2 -Wall -Wextra -Wshadow -Werror @mode "$PSScriptRoot\client.cpp" "$PSScriptRoot\schannel.cpp" -o $out @flags -lsecur32 -lcrypt32 -lws2_32
    if ($LASTEXITCODE) { throw "Schannel client build failed for $file ($LASTEXITCODE)" }
    $info = & "$bin\objdump.exe" -p $out
    if ($LASTEXITCODE) { throw "Schannel objdump failed for $file" }
    $imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
    if (!$imports.Count -or ($imports -match 'libgcc_s|libstdc\+\+|libwinpthread')) {
        throw "Unexpected Schannel dependencies in $file $imports"
    }
    Write-Output "$file $($imports -join ', ')"
}
