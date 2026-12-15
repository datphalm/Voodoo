# Build the companion files for the Windows/amd64 local recipes.
# Point VOODOO_DRIVER_DIR at the new directory. Nothing is installed globally.
[CmdletBinding()]
param([Parameter(Mandatory)][string]$OutDir)
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne 'Win32NT' -or [Environment]::Is64BitOperatingSystem -eq $false) {
    throw 'The local fixture bundle requires 64-bit Windows.'
}
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$destination = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutDir).TrimEnd('\')
$parent = [IO.Path]::GetDirectoryName($destination)
if (!$parent -or !(Test-Path -LiteralPath $parent -PathType Container) -or (Test-Path -LiteralPath $destination)) {
    throw 'Choose a new directory under an existing parent.'
}
$files = [ordered]@{
    native = @('native-fixture.exe', 'voodoo-native-rt.dll')
    gfx = @('dx11-fixture.exe', 'voodoo-gfx-dx11-rt.dll', 'dx12-fixture.exe', 'opengl-fixture.exe',
            'vulkan-fixture.exe', 'VK_LAYER_VOODOO_live.dll', 'VK_LAYER_VOODOO_live.json', 'vk.vert.spv', 'vk.frag.spv')
    vm = @('Fixture.class', 'Fixture$Player.class', 'jvm-agent.dll', 'python_fixture.py', 'python-adapter.dll',
           'dotnet-fixture.dll', 'dotnet-fixture.runtimeconfig.json', 'unreal-fixture.exe', 'unity-fixture.exe')
    net = @('openssl-fixture.exe', 'schannel-fixture.exe', 'server-fixture.exe', 'voodoo-net-rt.dll')
}
# Only remove a temporary child created by this invocation, never an
# existing installation, a redirected fixture directory or the output.
function Remove-VoodooStage([string]$Directory, [string]$Owner, [string]$Name) {
    $actual = (Resolve-Path -LiteralPath $Directory).ProviderPath
    $expected = [IO.Path]::Combine((Resolve-Path -LiteralPath $Owner).ProviderPath, $Name)
    if ($actual -ne $expected -or ((Get-Item -LiteralPath $actual -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Temporary driver directory changed during compilation.'
    }
    Remove-Item -LiteralPath $actual -Recurse -Force
}
$stageName = '.voodoo-stage-' + [guid]::NewGuid().ToString('N')
$stage = [IO.Path]::Combine($parent, $stageName)
$goOS = $env:GOOS
$goArch = $env:GOARCH
$published = $false
New-Item -ItemType Directory -Path $stage | Out-Null
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    foreach ($id in $files.Keys) {
        $driver = Join-Path $root "drivers\$id"
        $fixtures = Join-Path $driver 'testdata\fixture'
        $run = 'e2e-' + (Get-Random -Minimum 100000000 -Maximum 2147483647)
        $build = Join-Path $fixtures $run
        New-Item -ItemType Directory -Path $build | Out-Null
        try {
            & (Join-Path $driver 'build.ps1') -TestRun $run
            $component = Join-Path $stage $id
            $tree = Join-Path $component 'testdata\fixture'
            [IO.Directory]::CreateDirectory($tree) | Out-Null
            $adapter = "voodoo-driver-$id.exe"
            [IO.File]::Copy((Join-Path $build $adapter), (Join-Path $component $adapter))
            foreach ($file in $files[$id]) {
                $source = Join-Path $build "testdata\fixture\$file"
                [IO.File]::Copy($source, (Join-Path $tree $file))
            }
        } finally {
            Remove-VoodooStage $build $fixtures $run
        }
    }
    [IO.Directory]::Move($stage, $destination)
    $published = $true
    Write-Output "Set VOODOO_DRIVER_DIR to $destination"
} finally {
    $env:GOOS = $goOS
    $env:GOARCH = $goArch
    if (!$published) { Remove-VoodooStage $stage $parent $stageName }
}
