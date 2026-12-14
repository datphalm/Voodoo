# Run from any directory after tests have returned. Never kill by name.
param([ValidateRange(0,4)][int]$Checkpoints = 0)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
Push-Location -LiteralPath $root
try {
    if ((git branch --show-current) -ne 'feat/universal-drivers') { throw 'Unexpected branch' }
    if ((git rev-parse main) -ne '42499e4d3ff1cb9382f185408fdb6a6e21a5339d') { throw 'main moved' }
    git diff --exit-code main -- go.mod go.sum cmd internal sdk docs
    if ($LASTEXITCODE) { throw 'Frozen files changed' }
    $outside = @(git diff --name-only main | Where-Object { $_ -notmatch '^(\.swarm/waves|drivers/(native|gfx|vm|net))/' })
    if ($outside.Count) { throw "Unexpected changes $outside" }
    $tags = @('wave-1-native','wave-2-gfx','wave-3-vm','wave-4-net')
    for ($i=0; $i -lt $Checkpoints; $i++) {
        $tag = 'checkpoint/' + $tags[$i]
        git merge-base --is-ancestor "refs/tags/$tag" HEAD
        if ($LASTEXITCODE) { throw "Missing or unrelated tag $tag" }
        Write-Output "$tag $(git rev-parse --short "refs/tags/$tag")"
    }
    $drivers = Join-Path $root 'drivers'
    $prefix = [regex]::Escape($drivers) + '\\(native|gfx|vm|net)\\'
    $left = @(Get-CimInstance -ClassName Win32_Process -Property ProcessId,Name,ExecutablePath,CommandLine | Where-Object {
        $_.ExecutablePath -match $prefix -or
        ($_.Name -in @('java.exe','python.exe','dotnet.exe','glslc.exe') -and $_.CommandLine -match $prefix)
    })
    if ($left.Count) { throw "Live processes in driver tree $($left.ProcessId)" }
    Write-Output 'No driver or fixture processes remain in this checkout.'
    $wal = @(Get-ChildItem -LiteralPath $drivers -Recurse -File -Filter '*.wal')
    if ($wal.Count) { throw "Leftover journals $($wal.FullName)" }
    $objdump = 'C:\msys64\ucrt64\bin\objdump.exe'
    $libraries = @(Get-ChildItem -LiteralPath $drivers -Recurse -File -Filter '*.dll')
    foreach ($dll in $libraries) {
        $info = & $objdump -p $dll.FullName
        if ($LASTEXITCODE) { throw "objdump failed for $($dll.FullName)" }
        $names = @($info | Select-String -Pattern 'DLL Name:' | ForEach-Object { $_.Line.Trim() })
        if (!$names.Count -or ($names -match 'libgcc_s_|libstdc\+\+|libwinpthread')) { throw "Unexpected dependencies in $($dll.FullName) $names" }
        Write-Output "$($dll.Name) $($names -join ', ')"
    }
    Write-Output "Audited $($libraries.Count) built DLLs."
    git status --short --branch
} finally {
    Pop-Location
}
