param([Parameter(Mandatory)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Output must be inside the VM fixture directory'
}
$csc = "$env:WINDIR\Microsoft.NET\Framework64\v4.0.30319\csc.exe"
$hostExe = "$env:ProgramFiles\dotnet\dotnet.exe"
$runtimes = & $hostExe --list-runtimes
if ($LASTEXITCODE) { throw "dotnet --list-runtimes failed ($LASTEXITCODE)" }
$major = @(10,8) | Where-Object { $runtimes -match "^Microsoft\.NETCore\.App $_\.0\." } | Select-Object -First 1
if (!$major) { throw "Expected .NET Core 10.0 or 8.0, found $runtimes" }
$assembly = Join-Path $dir 'dotnet-fixture.dll'
& $csc /nologo /target:exe /platform:anycpu /optimize+ /warnaserror+ "/out:$assembly" "$PSScriptRoot\dotnet_fixture.cs"
if ($LASTEXITCODE) { throw "CLR fixture compilation failed with code $LASTEXITCODE" }
$config = @{ runtimeOptions = @{ tfm = "net$major.0"; framework = @{ name = 'Microsoft.NETCore.App'; version = "$major.0.0" } } }
$config | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $dir 'dotnet-fixture.runtimeconfig.json') -Encoding Ascii
$info = & 'C:\msys64\ucrt64\bin\objdump.exe' -p $assembly
if ($LASTEXITCODE) { throw 'CLR assembly objdump failed' }
$imports = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
if (!$imports.Count -or ($imports -match 'libgcc_s_|libstdc\+\+|libwinpthread')) { throw "Unexpected imports $imports" }
Write-Output "dotnet-fixture.dll net$major.0 $($imports -join ', ')"
