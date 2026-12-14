# Run from any directory after tests have returned. Never kill by name.
param([ValidateRange(0,4)][int]$Checkpoints = 0, [switch]$RequireBuild, [switch]$RequireClean)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
Push-Location -LiteralPath $root
try {
    if ((git branch --show-current) -ne 'feat/universal-drivers') { throw 'Unexpected branch' }
    if ((git rev-parse main) -ne '42499e4d3ff1cb9382f185408fdb6a6e21a5339d') { throw 'main moved' }
    git diff --exit-code main -- go.mod go.sum cmd internal sdk docs
    if ($LASTEXITCODE) { throw 'Frozen files changed' }
    $changed = @(git diff --name-only main)
    if ($LASTEXITCODE) { throw 'Unable to list tracked changes' }
    $changed += @(git ls-files --others --exclude-standard)
    if ($LASTEXITCODE) { throw 'Unable to list untracked changes' }
    $outside = @($changed | Where-Object { $_ -notmatch '^(\.swarm/waves|drivers/(native|gfx|vm|net))/' })
    if ($outside.Count) { throw "Unexpected changes $outside" }
    $binaries = @($changed | Where-Object { $_ -match '\.(exe|dll|spv|class|wal|obj|o|pdb|pyc|a|key|pem|pfx)$' })
    if ($binaries.Count) { throw "Unexpected generated artifacts $binaries" }
    git diff --check main
    if ($LASTEXITCODE) { throw 'Patch whitespace check failed' }
    $tags = @('wave-1-native','wave-2-gfx','wave-3-vm','wave-4-net')
    $previous = 'main'
    for ($i=0; $i -lt $Checkpoints; $i++) {
        $tag = 'checkpoint/' + $tags[$i]
        if ((git rev-parse "refs/tags/$tag^") -ne (git rev-parse $previous)) { throw "Unexpected checkpoint history $tag" }
        git merge-base --is-ancestor "refs/tags/$tag" HEAD
        if ($LASTEXITCODE) { throw "Missing or unrelated tag $tag" }
        Write-Output "$tag $(git rev-parse --short "refs/tags/$tag")"
        $previous = "refs/tags/$tag"
    }
    $drivers = Join-Path $root 'drivers'
    $prefix = [regex]::Escape($drivers) + '\\(native|gfx|vm|net)\\'
    $left = @(Get-CimInstance -ClassName Win32_Process -Property ProcessId,Name,ExecutablePath,CommandLine | Where-Object {
        $_.ExecutablePath -match $prefix -or $_.ExecutablePath -like "$PSScriptRoot\integration\e2e-*\*" -or
        ($_.Name -in @('java.exe','python.exe','dotnet.exe','glslc.exe') -and $_.CommandLine -match $prefix)
    })
    if ($left.Count) { throw "Live processes in driver tree $($left.ProcessId)" }
    Write-Output 'No driver or fixture processes remain in this checkout.'
    $wal = @(Get-ChildItem -LiteralPath $drivers -Recurse -File -Filter '*.wal')
    if ($wal.Count) { throw "Leftover journals $($wal.FullName)" }
    $pending = @(Get-ChildItem -LiteralPath $drivers,$PSScriptRoot -Recurse -Directory -Filter 'e2e-*')
    if ($pending.Count) { throw "Leftover isolated test directories $($pending.FullName)" }
    $objdump = 'C:\msys64\ucrt64\bin\objdump.exe'
    $libraries = @(Get-ChildItem -LiteralPath $drivers -Recurse -File -Filter '*.dll')
    if ($RequireBuild) {
        foreach ($name in @('native','gfx','vm','net')) {
            if (!(Test-Path -LiteralPath "drivers/$name/voodoo-driver-$name.exe" -PathType Leaf)) { throw "Missing driver $name" }
        }
        foreach ($name in @('VK_LAYER_VOODOO_live.dll','jvm-agent.dll','python-adapter.dll','dotnet-fixture.dll')) {
            if ($name -notin $libraries.Name) { throw "Missing expected DLL $name" }
        }
    }
    foreach ($dll in $libraries) {
        $info = & $objdump -p $dll.FullName
        if ($LASTEXITCODE) { throw "objdump failed for $($dll.FullName)" }
        $names = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
        if (!$names.Count -or ($names -match 'libgcc_s_|libstdc\+\+|libwinpthread')) { throw "Unexpected dependencies in $($dll.FullName) $names" }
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
