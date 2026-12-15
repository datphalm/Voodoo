param([Parameter(Mandatory = $true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$out = (Resolve-Path -LiteralPath $OutDir).Path
if ($out -ne $PSScriptRoot -and !$out.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'JVM output must be within testdata\fixture'
}
$bin = 'C:\msys64\ucrt64\bin'
$jdk = $env:JAVA_HOME
if (!$jdk) { throw 'Set JAVA_HOME to a JDK 17 installation' }
$inc = Join-Path $jdk 'include'
foreach ($file in 'jvmti.h','jni.h','win32\jni_md.h') {
    if (!(Test-Path -LiteralPath (Join-Path $inc $file))) { throw "Missing JDK header $inc\$file" }
}
# javac emits Fixture.h, binding the C prototypes to this fixture's native methods.
& "$jdk\bin\javac.exe" --release 17 -encoding UTF-8 -proc:none -Xlint:all -Werror -d $out -h $out "$PSScriptRoot\Fixture.java"
if ($LASTEXITCODE) { throw "javac failed with exit code $LASTEXITCODE" }
$dll = Join-Path $out 'jvm-agent.dll'
& "$bin\gcc.exe" -std=c17 -Wall -Wextra -Wshadow -Werror -O2 -shared -static-libgcc "-I$out" "-I$inc" "-I$inc\win32" "$PSScriptRoot\jvm_agent.c" -o $dll
if ($LASTEXITCODE) { throw "JVMTI agent build failed with exit code $LASTEXITCODE" }
$info = & "$bin\objdump.exe" -p $dll
if ($LASTEXITCODE) { throw "objdump failed for $dll" }
$imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) {
    throw "Unexpected JVMTI agent dependencies $imports"
}
Write-Output "jvm-agent.dll $($imports -join ', ')"
