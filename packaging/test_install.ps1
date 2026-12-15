# Offline smoke tests. Always use disposable -BinDir, never the real user PATH.
param([string]$Dist, [string]$Bin)
$ErrorActionPreference = 'Stop'
$installer = Join-Path $Dist 'install.ps1'
$before = $env:Path
$cli = Join-Path $Bin 'voodoo.exe'
$archive = Join-Path $Dist 'voodoo-windows-amd64.zip'
$sums = Join-Path $Dist 'SHA256SUMS'

function Get-InstalledDigest([string]$File) {
    # Windows PowerShell 5.1 can inherit a PSModulePath without its utility
    # modules from a pwsh parent. Read the actual bytes with .NET directly.
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return [BitConverter]::ToString($sha.ComputeHash([IO.File]::ReadAllBytes($File))).Replace('-', '') }
    finally { $sha.Dispose() }
}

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

$outside = [IO.Directory]::CreateDirectory("$Bin-external")
$aliasDir = New-Item -ItemType Junction -Path "$Bin-alias" -Target $outside.FullName
try {
    $nested = Join-Path $aliasDir.FullName 'new\bin'
    Assert-Failure { & $installer -From $Dist -BinDir $nested } 'redirected bin directory'
    if ($outside.GetFileSystemInfos().Count) { throw 'Wrote through parent junction' }
} finally { [IO.Directory]::Delete($aliasDir.FullName) }

$locked = [IO.Directory]::CreateDirectory("$Bin-locked")
$pending = Join-Path $locked.FullName '.voodoo-install.lock'
[IO.File]::WriteAllText($pending, 'pending')
Assert-Failure { & $installer -From $Dist -BinDir $locked.FullName } ''
Assert-Failure { & $installer -Uninstall -BinDir $locked.FullName } ''
if ([IO.File]::ReadAllText($pending) -cne 'pending' -or $locked.GetFileSystemInfos().Count -ne 1) {
    throw 'An existing lock must be left intact'
}

# Recreate the original schema using actual release executables. An unrelated
# file with a new driver name must never become installer-owned on upgrade.
$legacyBin = "$Bin-legacy"
[IO.Directory]::CreateDirectory($legacyBin) | Out-Null
$legacy = @{}
foreach ($tool in 'voodoo','voodoo-driver-android','voodoo-driver-audio','voodoo-driver-fsclip','voodoo-driver-sysmon') {
    $sourceFile = Join-Path $Dist "$tool-windows-amd64.exe"
    [IO.File]::Copy($sourceFile, (Join-Path $legacyBin "$tool.exe"))
    $legacy["$tool.exe"] = Get-InstalledDigest $sourceFile
}
$legacyReceipt = Join-Path $legacyBin '.voodoo-install.json'
$legacyState = @{schema=1;pathAdded=$false;files=$legacy} | ConvertTo-Json
[IO.File]::WriteAllText($legacyReceipt, $legacyState)
$unmanaged = Join-Path $legacyBin 'voodoo-driver-gfx.exe'
[IO.File]::WriteAllText($unmanaged, 'preserve')
Assert-Failure { & $installer -From $Dist -BinDir $legacyBin } 'unmanaged'
if ([IO.File]::ReadAllText($unmanaged) -cne 'preserve' -or [IO.File]::ReadAllText($legacyReceipt) -cne $legacyState) {
    throw 'Changed a legacy installation on collision'
}
[IO.File]::Delete($unmanaged)
& $installer -From $Dist -BinDir $legacyBin
$receipt = [IO.File]::ReadAllText($legacyReceipt) | ConvertFrom-Json
if ($receipt.schema -ne 2 -or @($receipt.files.PSObject.Properties.Name).Count -ne 9) {
    throw 'Missing or incomplete upgraded receipt'
}
& $installer -BinDir $legacyBin -Uninstall
if ([IO.Directory]::GetFileSystemEntries($legacyBin).Count) { throw 'Incomplete upgraded uninstall' }

# Inject a failure immediately after the real move, inside a separate scratch
# install. Exercise each boundary without adding hooks to the shipped script.
$source = [IO.File]::ReadAllText($installer)
$changing = "$Bin-changing"
& $installer -From $Dist -BinDir $changing
$moving = '[IO.File]::Move((Join-Path $BinDir $name), (Join-Path $stage "$name.old"))'
$edit = 'if ($name -eq $receipt) { [IO.File]::AppendAllText($state, " ") }'
$changed = [scriptblock]::Create($source.Replace($moving, $edit + [Environment]::NewLine + $moving))
Assert-Failure { & $changed -Uninstall -BinDir $changing } 'receipt changed'
if (![IO.File]::ReadAllText((Join-Path $changing '.voodoo-install.json')).EndsWith(' ') -or
    (Get-InstalledDigest (Join-Path $changing 'voodoo.exe')) -ne (Get-InstalledDigest (Join-Path $Dist 'voodoo-windows-amd64.exe'))) {
    throw 'Failed to restore a concurrent receipt edit and the CLI'
}
foreach ($scenario in 'backup', 'publish', 'replace') {
    $prefix = "$Bin-$scenario"
    & $installer -From $Dist -BinDir $prefix
    $priorFiles = @{}
    foreach ($file in [IO.Directory]::GetFiles($prefix)) {
        $priorFiles[$file] = Get-InstalledDigest $file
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
        $actual = Get-InstalledDigest $path
        if ($scenario -eq 'replace' -and $path -eq (Join-Path $prefix 'voodoo.exe')) {
            if ([IO.File]::ReadAllText($path) -cne 'external') { throw 'Lost external replacement' }
            $copies = [IO.Directory]::GetFiles($prefix, 'voodoo.exe.old', 'AllDirectories')
            if ($copies.Count -ne 1) { throw 'Missing original backup' }
            $actual = Get-InstalledDigest $copies[0]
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
    if ((Update-VoodooPath 'X:\existing' $false) -ne "X:\existing;$BinDir" -or
        (Update-VoodooPath "$BinDir;X:\existing" $false) -ne "$BinDir;X:\existing" -or
        (Update-VoodooPath "$BinDir;X:\existing" $true) -ne 'X:\existing') { throw 'PATH transform' }
}
& $installer --from $Dist --bin-dir $Bin
if ($env:Path -cne $before) { throw 'Changed PATH' }
$original = Get-InstalledDigest $cli
foreach ($tool in 'voodoo','voodoo-driver-android','voodoo-driver-audio','voodoo-driver-fsclip','voodoo-driver-sysmon',
                  'voodoo-driver-native','voodoo-driver-gfx','voodoo-driver-vm','voodoo-driver-net') {
    if ((Get-InstalledDigest (Join-Path $Bin "$tool.exe")) -ne (Get-InstalledDigest (Join-Path $Dist "$tool-windows-amd64.exe"))) {
        throw "Installed wrong $tool bytes"
    }
}

$hashes = [IO.File]::ReadAllText($sums)
# Hold the second executable open so the first move must be rolled back.
$busy = [IO.File]::OpenRead((Join-Path $Bin 'voodoo-driver-android.exe'))
try { Assert-Failure { & $installer -BinDir $Bin -Uninstall } '' }
finally { $busy.Dispose() }
if ((Get-InstalledDigest $cli) -cne $original) { throw 'Did not restore CLI' }
[IO.File]::WriteAllText($cli, 'local changes')
Assert-Failure { & $installer -BinDir $Bin -Uninstall } 'Installed file changed'
if ([IO.File]::ReadAllText($cli) -cne 'local changes') { throw 'Overwrote local changes' }
[IO.File]::Copy((Join-Path $Dist 'voodoo-windows-amd64.exe'), $cli, $true)
$badRaw = $hashes -replace '(?m)^[a-f0-9]{64}(?=  voodoo-windows-amd64.exe)', ('0' * 64)
[IO.File]::WriteAllText($sums, $badRaw)
Assert-Failure { & $installer -From $Dist -BinDir $Bin } 'SHA256 mismatch for voodoo-windows-amd64.exe'
[IO.File]::WriteAllText($sums, $hashes + $hashes)
Assert-Failure { & $installer -From $Dist -BinDir $Bin } 'ambiguous checksum'
[IO.File]::WriteAllText($sums, $hashes)
[IO.File]::AppendAllText($archive, 'corrupt')
Assert-Failure { & $installer -From $Dist -BinDir $Bin } 'SHA256 mismatch'
if ((Get-InstalledDigest $cli) -ne $original) { throw 'Corrupted existing CLI' }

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
