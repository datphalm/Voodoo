# Run from any directory after tests have returned. Never kill by name.
# Set -Checkpoints N to require the first N local v2 tags. Without it, the
# development branch audits all existing v2 tags, including between waves.
param([ValidateRange(0,9)][int]$Checkpoints = 0, [switch]$RequireBuild, [switch]$RequireClean)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
Push-Location -LiteralPath $root
try {
    $branch = git branch --show-current
    if ($LASTEXITCODE) { throw 'Unable to determine checkout' }
    $base = 'HEAD'
    $continuation = $branch -eq 'feat/v2-waves-4-to-9'
    if ($continuation -or $branch -eq 'feat/v2-universal-platform' -or $PSBoundParameters.ContainsKey('Checkpoints')) {
        if (!$continuation -and $branch -ne 'feat/v2-universal-platform') { throw 'Unexpected v2 branch' }
        $base = 'refs/heads/main'
        $expected = if ($continuation) { '9c3023fdd3995a21d4150d4e8607872e0cc9d067' } else { '92159c59483be954aba1b8f2cb6b84a0e4d3414a' }
        if ((git rev-parse --verify $base) -ne $expected) { throw 'main moved' }
        git merge-base --is-ancestor $base HEAD
        if ($LASTEXITCODE) { throw 'Unexpected v2 base' }
        if (!$PSBoundParameters.ContainsKey('Checkpoints')) {
            $tags = @(git tag --list 'checkpoint/v2-wave-*')
            if ($LASTEXITCODE) { throw 'Unable to enumerate v2 checkpoints' }
            $Checkpoints = $tags.Count
            if ($continuation -and $Checkpoints -lt 3) { throw 'Missing inherited v2 checkpoints' }
        }
    }
    git diff --exit-code $base -- go.mod go.sum
    if ($LASTEXITCODE) { throw 'Go module files changed' }
    $tracked = @(git ls-files -- .swarm)
    if ($LASTEXITCODE -or $tracked.Count) { throw "Unexpected tracked .swarm files $tracked" }
    $changed = @(git diff --name-only --diff-filter=ACMRT $base)
    if ($LASTEXITCODE) { throw 'Unable to list tracked changes' }
    $changed += @(git ls-files --others --exclude-standard)
    if ($LASTEXITCODE) { throw 'Unable to list untracked changes' }
    $binaries = @($changed | Where-Object { $_ -match '\.(exe|dll|spv|class|wal|obj|o|pdb|pyc|a|key|pem|pfx)$' })
    if ($binaries.Count) { throw "Unexpected generated artifacts $binaries" }
    git diff --check $base
    if ($LASTEXITCODE) { throw 'Patch whitespace check failed' }
    $tags = @(
        'v2-wave-1-hygiene','v2-wave-2-core-integration','v2-wave-3-decoupled-launch',
        'v2-wave-4-dx12','v2-wave-5-protocol-vm-depth','v2-wave-6-dx-packaging-docs',
        'v2-wave-7-audit-optimize-cleanup','v2-wave-8-reliability-bug-hunt','v2-wave-9-fix-all-golden-retest'
    )
    # Waves 1-3 precede the merge into main. Wave 4 must descend from the
    # merge itself, even though the merge and its second parent share a tree.
    $start = if ($continuation) { "$base^1" } else { $base }
    $previous = git rev-parse --verify $start
    if ($LASTEXITCODE) { throw 'Missing audit base' }
    for ($i=0; $i -lt $Checkpoints; $i++) {
        if ($continuation -and $i -eq 3) { $previous = $expected }
        $tag = 'checkpoint/' + $tags[$i]
        $commit = git rev-parse --verify "refs/tags/$tag^{commit}"
        if ($LASTEXITCODE -or $commit -eq $previous) { throw "Missing or duplicate checkpoint $tag" }
        git merge-base --is-ancestor $previous $commit
        if ($LASTEXITCODE) { throw "Unexpected checkpoint history $tag" }
        $tip = if ($continuation -and $i -lt 3) { "$base^2" } else { 'HEAD' }
        git merge-base --is-ancestor $commit $tip
        if ($LASTEXITCODE) { throw "Unrelated checkpoint $tag" }
        if ($continuation -and $i -eq 2 -and $commit -ne (git rev-parse --verify $tip)) { throw 'Incorrect wave 3 merge parent' }
        Write-Output "$tag $commit"
        $previous = $commit
    }
    $drivers = Join-Path $root 'drivers'
    $prefix = [regex]::Escape($root) + '\\'
    $left = @(Get-CimInstance -ClassName Win32_Process -Property ProcessId,Name,ExecutablePath,CommandLine | Where-Object {
        $_.ExecutablePath -match $prefix -or
        ($_.Name -in @('java.exe','python.exe','dotnet.exe','glslc.exe') -and $_.CommandLine -match $prefix)
    })
    if ($left.Count) { throw "Live processes in driver tree $($left.ProcessId)" }
    Write-Output 'No driver or fixture processes remain in this checkout.'
    $wal = @(Get-ChildItem -LiteralPath $root -Recurse -File -Filter '*.wal')
    if ($wal.Count) { throw "Leftover journals $($wal.FullName)" }
    $pending = @(Get-ChildItem -LiteralPath $drivers -Recurse -Directory -Filter 'e2e-*')
    if ($pending.Count) { throw "Leftover isolated test directories $($pending.FullName)" }
    $objdump = 'C:\msys64\ucrt64\bin\objdump.exe'
    $libraries = @(Get-ChildItem -LiteralPath $drivers -Recurse -File -Filter '*.dll')
    if ($RequireBuild) {
        foreach ($name in @('native','gfx','vm','net')) {
            if (!(Test-Path -LiteralPath "drivers/$name/voodoo-driver-$name.exe" -PathType Leaf)) { throw "Missing driver $name" }
        }
        foreach ($backend in 'dx11','dx12','opengl','vulkan') {
            $fixture = "drivers/gfx/testdata/fixture/$backend-fixture.exe"
            if (!(Test-Path -LiteralPath $fixture -PathType Leaf)) { throw "Missing graphics fixture $fixture" }
        }
        $required = @{
            native = @('voodoo-native-rt.dll')
            gfx = @('VK_LAYER_VOODOO_live.dll','voodoo-gfx-dx11-rt.dll')
            vm = @('jvm-agent.dll','python-adapter.dll','dotnet-fixture.dll')
            net = @('voodoo-net-rt.dll')
        }
        foreach ($provider in $required.Keys) {
            foreach ($name in $required[$provider]) {
                $path = Join-Path $drivers "$provider/testdata/fixture/$name"
                if ($path -notin $libraries.FullName) { throw "Missing expected DLL $path" }
            }
        }
    }
    foreach ($dll in $libraries) {
        $info = & $objdump -p $dll.FullName
        if ($LASTEXITCODE) { throw "objdump failed for $($dll.FullName)" }
        $names = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
        if (!$names.Count -or ($names -match 'libgcc_s|libstdc\+\+|libwinpthread')) { throw "Unexpected dependencies in $($dll.FullName) $names" }
        Write-Output "$($dll.Name) $($names -join ', ')"
    }
    Write-Output "Audited $($libraries.Count) built DLLs."
    if ($RequireClean) {
        $status = @(git status --porcelain=v1 --untracked-files=all)
        if ($LASTEXITCODE -or $status.Count) { throw "Expected clean branch, got $status" }
    }
    git status --short --branch
} finally {
    Pop-Location
}
