[CmdletBinding()]
param(
    [string]$Voodoo = '',
    [switch]$Canvas2D,
    [switch]$Studio
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
$Voodoo = Initialize-VoodooDemo -Voodoo $Voodoo
$mod = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../mods/canvas-xray-shader')).Path
$scene = [Uri]::new((Join-Path $mod 'fixture/scene.html')).AbsoluteUri
if ($Canvas2D) { $scene += '?renderer=2d' }

$null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('verify', $mod)
$null = Start-VoodooPage -Voodoo $Voodoo -Url $scene -Mod $mod
Write-Host 'Drag to orbit. Press 1 for X-Ray, 2 for CRT, 3 for wireframe, or 0 to restore.'
if ($Studio) {
    try {
        $lab = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('studio', 'start')
        if ($lab.url -notmatch '^http://127\.0\.0\.1:\d+$' -or !$lab.token) { throw 'Expected a local Studio session.' }
    } catch {
        $null = Invoke-Voodoo $Voodoo @('undo','--mod','canvas-xray-shader','--app','chrome','--isolated')
        throw
    }
    Write-Host "Studio $($lab.url). Run voodoo studio start privately for the local token."
    Write-Host 'Choose chrome:isolated, open Shader Lab and select Inspect.'
    if (!$Canvas2D) { Write-Host 'Drag uHue, uGlow or uAperture to change the material.' }
}
Write-Host 'Restore with voodoo undo --mod canvas-xray-shader --app chrome --isolated.'
