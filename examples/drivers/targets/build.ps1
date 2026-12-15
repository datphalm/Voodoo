param([Parameter(Mandatory)][string]$OutDir)

$ErrorActionPreference = 'Stop'
if ($OutDir -notmatch '^[a-zA-Z]:[\\/]') {
    throw 'Supply an absolute local output directory'
}
$dir = [IO.Path]::GetFullPath($OutDir)
if (Test-Path -LiteralPath $dir) {
    $item = Get-Item -LiteralPath $dir -Force
    if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
        (Get-ChildItem -LiteralPath $dir -Force | Select-Object -First 1)) {
        throw 'Supply a new or empty output directory'
    }
} else {
    [IO.Directory]::CreateDirectory($dir) | Out-Null
}

$bin = 'C:\msys64\ucrt64\bin'
$glslc = if ($env:VULKAN_SDK) { "$env:VULKAN_SDK\Bin\glslc.exe" } else { "$bin\glslc.exe" }
$javac = if ($env:JAVA_HOME) { "$env:JAVA_HOME\bin\javac.exe" } else { 'javac.exe' }

& $javac -proc:none --release 17 -encoding UTF-8 -d $dir "$PSScriptRoot\Counter.java"
if ($LASTEXITCODE) { throw "Counter.java compilation failed with exit $LASTEXITCODE" }
Copy-Item -LiteralPath "$PSScriptRoot\counter.py" -Destination $dir

foreach ($stage in 'vert', 'frag') {
    & $glslc '--target-env=vulkan1.0' "$PSScriptRoot\preview.$stage" -o "$dir\preview.$stage.spv"
    if ($LASTEXITCODE) { throw "preview.$stage compilation failed with exit $LASTEXITCODE" }
}

$flags = @('-std=c++20', '-Wall', '-Wextra', '-Wshadow', '-Werror', '-O2',
    '-static-libgcc', '-static-libstdc++', '-Wl,-Bstatic', '-Wl,--whole-archive',
    '-lwinpthread', '-Wl,--no-whole-archive', '-Wl,-Bdynamic')
foreach ($name in 'host', 'preview') {
    $exe = Join-Path $dir "$name.exe"
    $extra = if ($name -eq 'host') { '-municode' } else { '-lvulkan-1' }
    & "$bin\g++.exe" @flags "$PSScriptRoot\$name.cpp" -o $exe $extra
    if ($LASTEXITCODE) { throw "$name.cpp compilation failed with exit $LASTEXITCODE" }
    $info = & "$bin\objdump.exe" -p $exe
    if ($LASTEXITCODE) { throw "Failed to inspect $exe" }
    $imports = @($info | Select-String 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
    if (!$imports.Count -or ($imports -match 'libgcc_s|libstdc\+\+|libwinpthread')) {
        throw "Unexpected runtime imports for $exe $imports"
    }
    Write-Output "$name.exe $($imports -join ', ')"
}
