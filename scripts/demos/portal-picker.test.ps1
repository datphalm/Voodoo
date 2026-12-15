#requires -Version 5.1
# Run in an STA shell. All candidates are synthetic. Never enumerate or
# interact with a user's windows or start a sidecar in this test.
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'portal-picker.ps1')
$one = [pscustomobject]@{Handle=102; ProcessId=81; Label='Sample'}
$two = [pscustomobject]@{Handle=103; ProcessId=81; Label='Another window of the same app'}
$changed = [pscustomobject]@{Handle=103; ProcessId=82; Label='Different app'}
if (Test-VoodooPortalPair $null $two) { throw 'Missing source accepted.' }
if (Test-VoodooPortalPair $one $one) { throw 'Self selection accepted.' }
Assert-VoodooPortalPair $one $two @($one,$two)
foreach ($case in 'closed','reused','duplicate') {
    $list = switch ($case) { closed { $one } reused { $one; $changed } duplicate { $one; $two; $two } }
    $rejected = $false
    try { Assert-VoodooPortalPair $one $two $list } catch { $rejected = $true }
    if (!$rejected) { throw "Accepted $case selection." }
}
$dialog = New-VoodooPortalDialog
try {
    foreach ($name in @('SourceBox','TargetBox','Dock','RefreshList','Hint')) {
        if (!$dialog.FindName($name)) { throw "Missing control $name." }
    }
    if ($dialog.FindName('Dock').IsEnabled) { throw 'Preview enabled without a selection.' }
} finally { $dialog.Close() }

# Exercise the actual launcher with a fake picker, UIA, window list and CLI.
$sourceCode = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'demo-window-portal.ps1') -Raw
$sourceCode = $sourceCode -replace '(?m)^\s*\. \(Join-Path \$PSScriptRoot [^\r\n]+',''
$sourceCode = $sourceCode.Replace('$PSScriptRoot','$demoFolder')
$sourceCode = $sourceCode -replace '(?s)function Get-PortalWindow.*?\r?\n}', ''
$run = [scriptblock]::Create($sourceCode)
$demoFolder = $PSScriptRoot
function Select-VoodooPortalPair {
    if ($case -ne 'cancel') { [pscustomobject]@{From=$one;To=$two} }
}
function Clear-VoodooLocalDemo { throw 'An unrelated demo would be cleared.' }
function Initialize-VoodooDemo {
    if ($case -eq 'cancel') { throw 'Cancel started a build.' }
    'fake.exe'
}
function Get-VoodooPortalChoices { $one; $two }
function Get-PortalWindow($Handle) { [pscustomobject]@{ProcessId=81} }
function Invoke-Voodoo($Voodoo,$Arguments) {
    $operation = $Arguments[0]
    $history.Add($operation)
    switch ($operation) {
        verify { return }
        sidecar {
            if ($Arguments[1] -eq 'stop') { throw 'Stopped an existing sidecar.' }
            return [pscustomobject]@{pid=42;running=$true;reused=$true}
        }
        graft {
            if ($case -eq 'busy') { return [pscustomobject]@{hwnd=99;mirror=$true;owner='other'} }
            if ($history.Contains('apply') -and !$history.Contains('undo')) {
                return [pscustomobject]@{hwnd=104;mirror=$true;owner='window-portal';registrations=1}
            }
            return [pscustomobject]@{hwnd=0;mirror=$false;registrations=0}
        }
        apply {
            if (($Arguments -join ' ') -notmatch '--pid 81 --hwnd 103 --source 102$') { throw 'Direction reversed.' }
        }
        undo {
            if (($Arguments -join ' ') -ne 'undo --mod window-portal --app local') { throw 'Wrong cleanup.' }
        }
        default { throw "Unexpected command $operation" }
    }
}
foreach ($case in 'cancel','busy','selected','mixed') {
    $history = [Collections.Generic.List[string]]::new()
    $caught = ''
    try { & $run -Pick -Seconds 1 -Verify:($case -eq 'mixed') } catch { $caught = $_.Exception.Message }
    switch ($case) {
        cancel { if ($caught -or $history.Count) { throw "Cancel failed. $caught" } }
        busy { if ($caught -notmatch 'already in use' -or $history.Contains('apply') -or $history.Contains('undo')) { throw "Busy failed. $caught" } }
        selected { if ($caught -or ($history -join ' ') -ne 'verify sidecar graft apply graft sidecar graft undo graft') { throw "Picker failed $history. $caught" } }
        mixed { if ($caught -notmatch 'Use -Pick without' -or $history.Count) { throw "Invalid argument combination accepted. $caught" } }
    }
}
Write-Output 'Portal picker tests passed.'
