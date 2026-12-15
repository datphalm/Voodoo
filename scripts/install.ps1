# Windows PowerShell 5.1 and PowerShell 7. A custom -BinDir never edits PATH.
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne 'Win32NT') { throw 'Use install.sh on macOS or Linux.' }
# PowerShell treats GNU-style flags as positional strings in an interactive shell.
function Get-VoodooArgument([string]$Value) {
    if (!$Value -or $Value.StartsWith('-')) { throw 'Expected a non-empty option value.' }
    return $Value
}
$Version = 'latest'
$BinDir = $From = $null
$Uninstall = $DryRun = $false
for ($i = 0; $i -lt $args.Count; $i++) {
    switch -Regex ($args[$i]) {
        '^--?version$' { $Version = Get-VoodooArgument $args[++$i] }
        '^--?bin-?dir$' { $BinDir = Get-VoodooArgument $args[++$i] }
        '^--?from$' { $From = Get-VoodooArgument $args[++$i] }
        '^--?uninstall$' { $Uninstall = $true }
        '^--?dry-?run$' { $DryRun = $true }
        '^--?help$' { 'install.ps1 [-Version vX.Y.Z] [-BinDir DIR] [-From DIR] [-DryRun] [-Uninstall]'; return }
        default { throw "Unknown option $_. Run install.ps1 -Help." }
    }
}
if ($Version -notmatch '^(latest|v?(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2})\z') {
    throw 'Expected a stable version such as v1.0.0.'
}
$custom = $null -ne $BinDir
if (!$custom) { $BinDir = Join-Path $env:LOCALAPPDATA 'Programs\voodoo\bin' }
if ($BinDir -notmatch '^[A-Za-z]:[\\/]' -or $BinDir.Contains(';')) {
    throw 'Use an absolute local -BinDir without semicolons.'
}
$BinDir = [IO.Path]::GetFullPath($BinDir)
$archive = 'voodoo-windows-amd64.zip'
$legacy = @('voodoo.exe', 'voodoo-driver-android.exe', 'voodoo-driver-audio.exe',
            'voodoo-driver-fsclip.exe', 'voodoo-driver-sysmon.exe')
$tools = $legacy + @('voodoo-driver-native.exe', 'voodoo-driver-gfx.exe',
                     'voodoo-driver-vm.exe', 'voodoo-driver-net.exe')
$receipt = '.voodoo-install.json'
if ($Uninstall) {
    Write-Output "Uninstall voodoo from $BinDir"
    if (![IO.Directory]::Exists($BinDir)) { return }
} else {
    $arch = $env:PROCESSOR_ARCHITEW6432
    if (!$arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
    if ($arch -ne 'AMD64') { throw "No Windows build for $arch. Choose Windows x64." }
    $base = 'https://github.com/datphalm/Voodoo/releases'
    if ($Version -eq 'latest') { $base += '/latest/download' }
    else { $base += '/download/v' + ($Version -replace '^v', '') }
    if ($From) { $base = [IO.Path]::GetFullPath($From) }
    Write-Output "Install $base/$archive to $BinDir"
}
if ($DryRun) { return }

function Receive-VoodooAsset([string]$Name) {
    $out = Join-Path $stage $Name
    if ($From) { [IO.File]::Copy((Join-Path $base $Name), $out) }
    else {
        $ProgressPreference = 'SilentlyContinue'
        try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$Name" -TimeoutSec 120 -OutFile $out }
        catch { throw "Could not download $base/$Name. Check connectivity and choose a release with archives and SHA256SUMS. $_" }
    }
}

function Get-VoodooDigest([string]$File) {
    $stream = [IO.File]::OpenRead($File)
    try {
        $sha = [Security.Cryptography.SHA256]::Create()
        try { return [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-', '') }
        finally { $sha.Dispose() }
    } finally { $stream.Dispose() }
}

function Test-VoodooHash([string]$Name, [string]$File) {
    $pattern = '^[a-f0-9]{64} [ *]' + [regex]::Escape($Name) + '$'
    $lines = @($checksums -cmatch $pattern)
    if ($lines.Count -ne 1) { throw "Missing or ambiguous checksum for $Name" }
    $hash = Get-VoodooDigest $File
    if ($hash -ne $lines[0].Substring(0, 64)) { throw "SHA256 mismatch for $Name" }
    return $hash
}

function Update-VoodooPath([string]$Value, [bool]$Remove) {
    $entries = @($Value -split ';')
    if ($Remove) {
        return ($entries | Where-Object { $_ -ne $BinDir }) -join ';'
    }
    foreach ($entry in $entries) {
        if ([Environment]::ExpandEnvironmentVariables($entry).TrimEnd('\') -eq $BinDir) { return $Value }
    }
    if (!$Value) { return $BinDir }
    return "$Value;$BinDir"
}

# Check every ancestor before creating a child. Compare attributes on the
# actual directory so short names and case differences need no exceptions.
$dir = [IO.Path]::GetPathRoot($BinDir)
foreach ($component in $BinDir.Substring($dir.Length).Split('\')) {
    if (!$component) { continue }
    $dir = [IO.Path]::Combine($dir, $component)
    if (![IO.Directory]::Exists($dir)) {
        if ($Uninstall) { throw 'Bin directory changed during uninstall.' }
        [IO.Directory]::CreateDirectory($dir) | Out-Null
    }
    if ([IO.File]::GetAttributes($dir) -band [IO.FileAttributes]::ReparsePoint) {
        throw "Refusing a redirected bin directory $dir"
    }
}
$stage = Join-Path $BinDir ('.voodoo-' + [guid]::NewGuid().ToString('N'))
$lock = [IO.FileStream]::new((Join-Path $BinDir '.voodoo-install.lock'), [IO.FileMode]::CreateNew,
    [IO.FileAccess]::ReadWrite, [IO.FileShare]::None, 4096, [IO.FileOptions]::DeleteOnClose)
try {
    $state = Join-Path $BinDir $receipt
    $owned = [IO.File]::Exists($state)
    $pathAdded = $false
    $installed = @()
    if ($owned) {
        if ([IO.File]::GetAttributes($state) -band [IO.FileAttributes]::ReparsePoint) {
            throw "Refusing redirected receipt $state"
        }
        $priorText = [IO.File]::ReadAllText($state)
        $prior = $priorText | ConvertFrom-Json
        # Only complete, known layouts confer ownership. Never interpret a
        # receipt key as a path, or claim a new driver on a legacy install.
        $installed = if ($prior.schema -eq 1) { $legacy } elseif ($prior.schema -eq 2) { $tools }
        $names = @($prior.files.PSObject.Properties.Name)
        if (!$installed -or $names.Count -ne $installed.Count -or $prior.pathAdded -isnot [bool]) {
            throw "Unknown receipt at $state"
        }
        foreach ($name in $installed) {
            if ($names -cnotcontains $name -or $prior.files.$name -notmatch '^[0-9a-f]{64}\z') {
                throw "Invalid receipt at $state"
            }
        }
        $pathAdded = $prior.pathAdded
        if ($Uninstall) { $tools = $installed }
    }
    foreach ($name in $tools + $receipt) {
        $file = Join-Path $BinDir $name
        if ([IO.Directory]::Exists($file) -or ([IO.File]::Exists($file) -and
            (!$owned -or ($name -ne $receipt -and $installed -cnotcontains $name) -or
             ([IO.File]::GetAttributes($file) -band [IO.FileAttributes]::ReparsePoint)))) {
            throw "Refusing unmanaged file or link $file"
        }
    }
    if (!$owned -and $Uninstall) { return }

    [IO.Directory]::CreateDirectory($stage) | Out-Null
    $key = $null
    $publishing = $false
    $complete = $false
    try {
        if (!$Uninstall) {
            Receive-VoodooAsset 'SHA256SUMS'
            Receive-VoodooAsset $archive
            $checksums = [IO.File]::ReadAllLines((Join-Path $stage 'SHA256SUMS'))
            $bundle = Join-Path $stage $archive
            Test-VoodooHash $archive $bundle | Out-Null
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            $zip = [IO.Compression.ZipFile]::OpenRead($bundle)
            $files = @{}
            try {
                foreach ($item in $zip.Entries) {
                    $name = $item.FullName
                    if ($name -cin @('THIRD_PARTY_NOTICES.txt', 'LICENSE')) { continue }
                    if ($tools -cnotcontains $name -or $files.ContainsKey($name)) {
                        throw "Unexpected archive member $name"
                    }
                    $file = Join-Path $stage $name
                    [IO.Compression.ZipFileExtensions]::ExtractToFile($item, $file)
                    $raw = $name.Replace('.exe', '-windows-amd64.exe')
                    $files[$name] = Test-VoodooHash $raw $file
                }
                if ($files.Count -ne $tools.Count) { throw 'Incomplete release archive' }
            } finally { $zip.Dispose() }
        }
        if (!$custom) {
            # Preserve existing unexpanded variables and the registry value type.
            $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
            $oldPath = $key.GetValue('Path', $null, 'DoNotExpandEnvironmentNames')
            $kind = if ($null -eq $oldPath) { 'ExpandString' } else { $key.GetValueKind('Path') }
            $newPath = $oldPath
            if (!$Uninstall -or $pathAdded) {
                $newPath = Update-VoodooPath $oldPath $Uninstall
                if ($newPath -cne $oldPath) { $pathAdded = $true }
            }
        }
        if (!$Uninstall) {
            $json = @{schema=2; pathAdded=$pathAdded; files=$files} | ConvertTo-Json
            [IO.File]::WriteAllText((Join-Path $stage $receipt), $json)
            $files[$receipt] = Get-VoodooDigest (Join-Path $stage $receipt)
        }

        if ($owned) {
            foreach ($name in $installed + $receipt) {
                [IO.File]::Move((Join-Path $BinDir $name), (Join-Path $stage "$name.old"))
            }
            $savedReceipt = Join-Path $stage "$receipt.old"
            if (([IO.File]::GetAttributes($savedReceipt) -band [IO.FileAttributes]::ReparsePoint) -or
                ![string]::Equals([IO.File]::ReadAllText($savedReceipt), $priorText, [StringComparison]::Ordinal)) {
                throw 'Installation receipt changed during update.'
            }
            foreach ($name in $installed) {
                $old = Join-Path $stage "$name.old"
                if (([IO.File]::GetAttributes($old) -band [IO.FileAttributes]::ReparsePoint) -or
                    (Get-VoodooDigest $old) -ne $prior.files.$name) {
                    throw "Installed file changed. Leaving $name untouched."
                }
            }
        }
        if (!$Uninstall) {
            $publishing = $true
            foreach ($name in $tools + $receipt) {
                [IO.File]::Move((Join-Path $stage $name), (Join-Path $BinDir $name))
            }
        }
        if (!$custom) {
            if ($newPath -cne $oldPath) { $key.SetValue('Path', $newPath, $kind) }
            if (!$Uninstall -or $pathAdded) { $env:Path = Update-VoodooPath $env:Path $Uninstall }
        }
        $complete = $true
    } finally {
        if ($key) { $key.Dispose() }
        $keep = $false
        if (!$complete) {
            foreach ($name in $tools + $receipt) {
                $dest = Join-Path $BinDir $name
                $new = Join-Path $stage $name
                $old = Join-Path $stage "$name.old"
                try {
                    # A move may have completed just before an interruption.
                    # Move back before hashing so we never delete a live path.
                    if ($publishing -and ![IO.File]::Exists($new) -and [IO.File]::Exists($dest)) {
                        [IO.File]::Move($dest, $new)
                        $ours = $false
                        try {
                            $ours = !([IO.File]::GetAttributes($new) -band [IO.FileAttributes]::ReparsePoint) -and
                                    (Get-VoodooDigest $new) -eq $files[$name]
                        } finally {
                            if (!$ours) { [IO.File]::Move($new, $dest) }
                        }
                    }
                    if ([IO.File]::Exists($old)) { [IO.File]::Move($old, $dest) }
                } catch {
                    # A collision must not prevent rollback of independent files.
                    $keep = $true
                }
            }
        }
        if ($keep -or (!$complete -and [IO.Directory]::GetFiles($stage, '*.old').Count)) {
            Write-Warning "Could not restore every file. Kept backups in $stage"
        } else {
            foreach ($file in [IO.Directory]::GetFiles($stage)) { [IO.File]::Delete($file) }
            [IO.Directory]::Delete($stage)
        }
    }
} finally { $lock.Dispose() }
if (!$custom) { Write-Output 'PATH updated for this shell. Sign back in to refresh other apps.' }
