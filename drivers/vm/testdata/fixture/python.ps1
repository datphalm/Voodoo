param([Parameter(Mandatory)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Output must be inside the VM fixture directory'
}
$bin = 'C:\msys64\ucrt64\bin'
$py = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs\Python\Python314'
foreach ($file in 'python.exe','include\Python.h','python314.dll') {
    if (!(Test-Path -LiteralPath (Join-Path $py $file))) { throw "Missing $py\$file" }
}
$adapter = Join-Path $dir 'python-adapter.dll'
& "$bin\gcc.exe" -std=c17 -O2 -Wall -Wextra -Wshadow -Werror -shared -static-libgcc -isystem "$py\include" "$PSScriptRoot\python_adapter.c" -o $adapter
if ($LASTEXITCODE) { throw "CPython adapter build failed with exit code $LASTEXITCODE" }
$info = & "$bin\objdump.exe" -p $adapter
if ($LASTEXITCODE) { throw 'CPython adapter objdump failed' }
$imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread|python.*\.dll')) {
    throw "Unexpected CPython adapter dependencies $imports"
}
Write-Output "python-adapter.dll $($imports -join ', ')"
if ($dir -ne $PSScriptRoot) {
    Copy-Item -LiteralPath "$PSScriptRoot\python_fixture.py" -Destination $dir
}
