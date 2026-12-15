param([Parameter(Mandatory)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'OpenSSL output must be inside testdata\fixture'
}
$bin = 'C:\msys64\ucrt64\bin'
$exe = Join-Path $dir 'openssl-fixture.exe'
foreach ($dep in 'libssl-3-x64.dll','libcrypto-3-x64.dll') {
    if (!(Test-Path -LiteralPath "$bin\$dep")) { throw "Missing $bin\$dep" }
    $audit = & "$bin\objdump.exe" -p "$bin\$dep"
    if ($LASTEXITCODE -or ($audit -match 'DLL Name: (libgcc_s_|libstdc\+\+|libwinpthread)')) {
        throw "OpenSSL dependency audit failed for $dep"
    }
}
# Resolve SSL_read/write from the same dynamic OpenSSL instance as SSL_connect.
# Keep the MinGW language and pthread runtimes statically linked.
$flags = @('-static-libgcc','-static-libstdc++','-Wl,-Bstatic,--whole-archive','-lwinpthread','-Wl,--no-whole-archive,-Bdynamic')
& "$bin\g++.exe" -std=c++20 -O2 -Wall -Wextra -Wshadow -Werror "$PSScriptRoot\openssl.cpp" "$PSScriptRoot\client.cpp" -o $exe @flags '-lssl' '-lcrypto' '-lws2_32'
if ($LASTEXITCODE) { throw "OpenSSL client build failed ($LASTEXITCODE)" }
$info = & "$bin\objdump.exe" -p $exe
if ($LASTEXITCODE) { throw 'OpenSSL client objdump failed' }
$imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if (!($imports -match 'libssl-3-x64\.dll$') -or !($imports -match 'libcrypto-3-x64\.dll$') -or
    ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread') -or ($info -match '\sSSL_(read|write)$')) {
    throw "Unexpected OpenSSL fixture imports $imports"
}
Write-Output "openssl-fixture.exe $($imports -join ', ')"
