# Offline smoke tests. Always use disposable -BinDir, never the real user PATH.
param([string]$Dist, [string]$Bin)
$ErrorActionPreference = 'Stop'
$installer = Join-Path $Dist 'install.ps1'
$before = $env:Path
$cli = Join-Path $Bin 'voodoo.exe'
$archive = Join-Path $Dist 'voodoo-windows-amd64.zip'
$sums = Join-Path $Dist 'SHA256SUMS'

function Assert-Failure([scriptblock]$Action, [string]$Expected) {
    try { & $Action } catch {
        if ($_.Exception.Message -notlike "*$Expected*") { throw }
        return
    }
    throw "Expected failure containing $Expected"
}

$plan = & $installer --version 2.3.4 --dry-run --bin-dir $Bin
if ($plan -notlike '*/download/v2.3.4/voodoo-windows-amd64.zip *' -or [IO.Directory]::Exists($Bin)) {
    throw "Unexpected dry run $plan"
}
Assert-Failure { & $installer -Version '../bad' -DryRun -BinDir $Bin } 'stable version'
Assert-Failure { & $installer --bin-dir } 'option value'
$env:PROCESSOR_ARCHITEW6432 = 'arm64'
Assert-Failure { & $installer -BinDir $Bin -DryRun } 'No Windows build'
$env:PROCESSOR_ARCHITEW6432 = 'AMD64'

# Inject a failure immediately after the real move, inside a separate scratch
# install. Exercise each boundary without adding hooks to the shipped script.
$source = [IO.File]::ReadAllText($installer)
foreach ($scenario in 'backup', 'publish', 'replace') {
    $prefix = "$Bin-$scenario"
    & $installer -From $Dist -BinDir $prefix
    $priorFiles = @{}
    foreach ($file in [IO.Directory]::GetFiles($prefix)) {
        $priorFiles[$file] = [IO.File]::ReadAllText($file)
    }
    $move = if ($scenario -eq 'backup') {
        '[IO.File]::Move((Join-Path $BinDir $name), (Join-Path $stage "$name.old"))'
    } else {
        '[IO.File]::Move((Join-Path $stage $name), (Join-Path $BinDir $name))'
    }
    $fault = @'
if ($name -eq 'voodoo-driver-android.exe') {
    if ($scenario -eq 'replace') {
        $target = Join-Path $prefix 'voodoo.exe'
        [IO.File]::Delete($target)
        [IO.File]::WriteAllText($target, 'external')
    }
    throw 'injected stop after move'
}
'@
    if (!$source.Contains($move)) { throw 'Missing move boundary' }
    $interrupted = [scriptblock]::Create($source.Replace($move, $move + [Environment]::NewLine + $fault))
    Assert-Failure { & $interrupted -From $Dist -BinDir $prefix } 'injected stop after move'
    foreach ($path in $priorFiles.Keys) {
        $actual = [IO.File]::ReadAllText($path)
        if ($scenario -eq 'replace' -and $path -eq (Join-Path $prefix 'voodoo.exe')) {
            if ($actual -cne 'external') { throw 'Lost external replacement' }
            $copies = [IO.Directory]::GetFiles($prefix, 'voodoo.exe.old', 'AllDirectories')
            if ($copies.Count -ne 1) { throw 'Missing original backup' }
            $actual = [IO.File]::ReadAllText($copies[0])
        }
        if ($actual -cne $priorFiles[$path]) { throw "Rollback lost data for $path" }
    }
    if ($scenario -ne 'replace' -and [IO.Directory]::GetDirectories($prefix).Count) {
        throw 'Rollback left a staging directory'
    }
}

# Dot-source in the isolated child to exercise the PATH transform without registry writes.
& {
    . $installer -From $Dist -BinDir $Bin
    if ((Update-VoodooPath 'X:\existing' $false) -ne "X:\existing;$Bin" -or
        (Update-VoodooPath "$Bin;X:\existing" $false) -ne "$Bin;X:\existing" -or
        (Update-VoodooPath "$Bin;X:\existing" $true) -ne 'X:\existing') { throw 'PATH transform' }
}
& $installer --from $Dist --bin-dir $Bin
if ($env:Path -cne $before) { throw 'Changed PATH' }
$original = [IO.File]::ReadAllText($cli)
if ($original -ne [IO.File]::ReadAllText((Join-Path $Dist 'voodoo-windows-amd64.exe'))) {
    throw 'Installed wrong CLI bytes'
}

$hashes = [IO.File]::ReadAllText($sums)
# Hold the second executable open so the first move must be rolled back.
$busy = [IO.File]::OpenRead((Join-Path $Bin 'voodoo-driver-android.exe'))
try { Assert-Failure { & $installer -BinDir $Bin -Uninstall } '' }
finally { $busy.Dispose() }
if ([IO.File]::ReadAllText($cli) -cne $original) { throw 'Did not restore CLI' }
[IO.File]::WriteAllText($cli, 'local changes')
Assert-Failure { & $installer -BinDir $Bin -Uninstall } 'Installed file changed'
if ([IO.File]::ReadAllText($cli) -cne 'local changes') { throw 'Overwrote local changes' }
[IO.File]::WriteAllText($cli, $original)
$badRaw = $hashes -replace '(?m)^[a-f0-9]{64}(?=  voodoo-windows-amd64.exe)', ('0' * 64)
[IO.File]::WriteAllText($sums, $badRaw)
Assert-Failure { & $installer -From $Dist -BinDir $Bin } 'SHA256 mismatch for voodoo-windows-amd64.exe'
[IO.File]::WriteAllText($sums, $hashes + $hashes)
Assert-Failure { & $installer -From $Dist -BinDir $Bin } 'ambiguous checksum'
[IO.File]::WriteAllText($sums, $hashes)
[IO.File]::AppendAllText($archive, 'corrupt')
Assert-Failure { & $installer -From $Dist -BinDir $Bin } 'SHA256 mismatch'
if ([IO.File]::ReadAllText($cli) -ne $original) { throw 'Corrupted existing CLI' }

[IO.File]::WriteAllText((Join-Path $Bin 'mine.txt'), 'preserve')
& $installer --uninstall --bin-dir $Bin
& $installer -Uninstall -BinDir $Bin
if ([IO.Directory]::GetFiles($Bin).Count -ne 1 -or ![IO.File]::Exists((Join-Path $Bin 'mine.txt'))) {
    throw 'Unexpected uninstall contents'
}
[IO.File]::WriteAllText($cli, 'user owned')
Assert-Failure { & $installer -BinDir $Bin -From $Dist } 'unmanaged'
Assert-Failure { & $installer -BinDir $Bin -Uninstall } 'unmanaged'
if ([IO.File]::ReadAllText($cli) -cne 'user owned') { throw 'Changed unmanaged file' }
