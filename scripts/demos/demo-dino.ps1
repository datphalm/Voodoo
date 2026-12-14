[CmdletBinding()]
param(
    [string]$Voodoo = '',
    [switch]$NoNotepad,
    [switch]$ChromeDino
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
$Voodoo = Initialize-VoodooDemo -Voodoo $Voodoo
$mod = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../mods/dino-multiverse')).Path
$url = if ($ChromeDino) {
    'chrome://dino/'
} else {
    $fixture = Join-Path $mod 'fixture/dino.html'
    [uri]::new((Resolve-Path -LiteralPath $fixture).Path).AbsoluteUri
}
$null = Invoke-Voodoo $Voodoo @('verify', $mod)
$page = Start-VoodooPage -Voodoo $Voodoo -Url $url -Mod $mod
$target = @('--app', 'chrome', '--isolated', '--tab', $page.Tab)
try {
    if (!$NoNotepad) {
        $pad = Start-VoodooDocument -Text ''
        $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments (@('uia', 'query', '--pid', $pad.Pid, '--hwnd', $pad.Hwnd, '--values', '--commands', $pad.Node) + $target)
        Write-Host 'In the new Notepad document, enter one command per line and press Enter.'
        Write-Host '  speed 3x    gravity 0.4    night    bird    rewind'
    }
    Write-Host 'Press Space to start. After the first crash, press R, then jump before impact.'
    Write-Host 'To remove the mod, run voodoo undo --mod dino-multiverse --app chrome --isolated.'
} catch {
    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo', '--mod', 'dino-multiverse', '--app', 'chrome', '--isolated')
    throw
}
