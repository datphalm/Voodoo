# Use -Pick to choose two windows, or omit it to try the demo views.
[CmdletBinding()]
param(
    [string]$Voodoo = '',
    [ValidateRange(1, 3600)][int]$Seconds = 15,
    [uint32]$Source = 0,
    [uint32]$Target = 0,
    [switch]$Pick,
    [switch]$Verify
)
$ErrorActionPreference = 'Stop'
if ($env:OS -ne 'Windows_NT' -and !$IsWindows) { throw 'Window Portal needs Windows DWM.' }
if (([bool]$Source -ne [bool]$Target) -or ($Verify -and $Target)) { throw 'Supply both window handles, or neither. Verification uses only the demo windows.' }
. (Join-Path $PSScriptRoot 'common.ps1')
if ($Pick) {
    if ($Verify -or $Source -or $Target) { throw 'Use -Pick without -Verify, -Source or -Target.' }
    . (Join-Path $PSScriptRoot 'portal-picker.ps1')
    $pair = Select-VoodooPortalPair $Seconds
    if (!$pair) { return }
    $Source = $pair.From.Handle
    $Target = $pair.To.Handle
}
$Voodoo = Initialize-VoodooDemo -Voodoo $Voodoo
$package = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../mods/window-portal')).Path
$null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('verify', $package)
# Never tear down an existing demo on behalf of a picker session.
if (!$Verify -and !$Pick) { Clear-VoodooLocalDemo -Voodoo $Voodoo }
Add-Type -AssemblyName UIAutomationClient
function Get-PortalWindow([uint32]$Handle) {
    [Windows.Automation.AutomationElement]::FromHandle([IntPtr]::new([long]$Handle)).Current
}

# A separate STA keeps UIA requests and WPF dispatch independent during CLI calls.
$showViews = {
    param($directory, $state)
    $ErrorActionPreference = 'Stop'
    Add-Type -AssemblyName PresentationFramework
    function New-View($File, $Title, $Width, $Height, $X, $Y) {
        $view = [Windows.Window]::new()
        $view.Title = $Title
        $view.Background = [Windows.Media.Brushes]::WhiteSmoke
        $view.WindowStartupLocation = 'Manual'
        if ($state.Verify) { $view.ShowActivated = $false }
        $view.Left = $X
        $view.Top = $Y
        $view.Width = $Width
        $view.Height = $Height
        $view.Content = [Windows.Markup.XamlReader]::Parse([IO.File]::ReadAllText((Join-Path $directory "fixture/$File.xaml")))
        $view.Add_Closed({ $state.Stop = $true })
        $view.Show()
        return $view
    }
    $a = $b = $null
    $desktop = [Windows.SystemParameters]::WorkArea
    $width = [Math]::Max(520, [Math]::Min(784, [int]($desktop.Width * .59)))
    $height = [Math]::Max(370, [Math]::Min(534, [int]($desktop.Height * .80)))
    $left = [Math]::Max(234, [Math]::Min(530, [int]($desktop.Width - $width - 32)))
    $top = [int](($desktop.Height - $height) / 2) + $desktop.Top
    $timer = [Windows.Threading.DispatcherTimer]::new()
    $frame = [Windows.Threading.DispatcherFrame]::new()
    try {
        $a = New-View 'orbit' 'Orbit 04  /  Signal source' ($left - 24) ([Math]::Round(($left - 24)*.70+40)) ($desktop.Left+15) ($top+32)
        $b = New-View 'desk' 'Field notes  /  Window Portal' $width $height ($desktop.Left+$left) $top
        $state.Source = [Windows.Interop.WindowInteropHelper]::new($a).Handle.ToInt64()
        $state.Target = [Windows.Interop.WindowInteropHelper]::new($b).Handle.ToInt64()
        $timer.Interval = [TimeSpan]::FromMilliseconds(50)
        $timer.Add_Tick({
            if ($state.Stop) { $frame.Continue = $false; return }
            if ($state.Move) {
                $state.Move = $false
                $b.Left -= 36
                $b.Top += 18
                $b.Width -= 30
                $b.Height -= 44
                $a.Height += 44
            }
        })
        $timer.Start()
        [Windows.Threading.Dispatcher]::PushFrame($frame)
    } finally {
        $timer.Stop()
        if ($null -ne $b) { $b.Close() }
        if ($null -ne $a) { $a.Close() }
    }
}

$state = [hashtable]::Synchronized(@{Stop=$false; Move=$false; Source=0; Target=0; Verify=[bool]$Verify})
$views = $runspace = $sidecar = $job = $status = $null
$applied = $tracing = $owned = $false
try {
    if (!$Target) {
        $runspace = [runspacefactory]::CreateRunspace()
        $runspace.ApartmentState = 'STA'
        $runspace.ThreadOptions = 'ReuseThread'
        $runspace.Open()
        $views = [PowerShell]::Create()
        $views.Runspace = $runspace
        $null = $views.AddScript($showViews.ToString()).AddArgument($package).AddArgument($state)
        $job = $views.BeginInvoke()
        $clock = [Diagnostics.Stopwatch]::StartNew()
        while (!$state.Target -and !$job.IsCompleted -and $clock.Elapsed.TotalSeconds -lt 12) {
            Start-Sleep -Milliseconds 40
        }
        if (!$state.Target) { throw "Unable to open the demo views. $($views.Streams.Error)" }
        $Source = $state.Source
        $Target = $state.Target
    }
    if ($Pick) { Assert-VoodooPortalPair $pair.From $pair.To @(Get-VoodooPortalChoices) }
    $targetInfo = Get-PortalWindow $Target
    if ($Target -eq $Source -or $targetInfo.ProcessId -le 0) { throw 'Two distinct windows are required.' }
    $sidecar = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('sidecar','start')
    $owned = !$sidecar.PSObject.Properties['reused'] -or !$sidecar.reused
    if ($Verify -and !$owned) { throw 'Use an isolated data directory to verify the demo.' }
    $before = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('graft','list')
    if ($before.hwnd -or $before.mirror) { throw 'The local overlay slot is already in use.' }
    if ($Verify) {
        $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('trace','start')
        $tracing = $true
    }
    if ($Pick) {
        Assert-VoodooPortalPair $pair.From $pair.To @(Get-VoodooPortalChoices)
        if ($targetInfo.ProcessId -ne $pair.To.ProcessId) { throw 'Host window changed. Choose again.' }
    }
    $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('apply',$package,'local','--lock','--pid',$targetInfo.ProcessId,'--hwnd',$Target,'--source',$Source)
    $applied = $true
    $live = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('graft','list')
    if (!$live.mirror -or !$live.hwnd -or $live.owner -ne 'window-portal') { throw 'DWM thumbnail did not attach.' }
    if ($Verify) {
        if ($live.registrations -ne (1 + $before.registrations)) { throw 'Expected one new DWM registration.' }
        $ui = @(Invoke-Voodoo -Voodoo $Voodoo -Arguments @('graph','query','--provider','uia'))
        if (!$ui.Count -or $ui[0].attributes.pid -ne $PID) { throw 'Scoped UIA tree missing.' }
        $initial = (Get-PortalWindow $live.hwnd).BoundingRectangle
        $state.Move = $true
        $clock.Restart()
        do {
            Start-Sleep -Milliseconds 45
            $bounds = (Get-PortalWindow $Target).BoundingRectangle
            $overlay = (Get-PortalWindow $live.hwnd).BoundingRectangle
            # UIA and the per-monitor-aware overlay both report physical pixels.
            $tracked = $overlay.Left -ne $initial.Left -and $overlay.Top -ne $initial.Top -and
                [Math]::Abs([Math]::Max($bounds.Left,$bounds.Right-$overlay.Width-20) - $overlay.Left) -le 2 -and
                [Math]::Abs([Math]::Max($bounds.Top,$bounds.Bottom-$overlay.Height-20) - $overlay.Top) -le 2
        } until ($tracked -or $clock.Elapsed.TotalSeconds -ge 5)
        if (!$tracked) { throw "Portal lost its dock. Target $bounds, overlay $overlay." }
        $trace = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('trace','stop')
        $tracing = $false
        if ($trace.events.topic -notcontains 'portal.ready') { throw 'Expected portal.ready on the bus.' }
    }
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    if ($Pick) { Write-Host "Window Portal is active for $Seconds s. Press Ctrl+C here to end early." }
    $demonstrate = $views -and !$Verify
    while (!$state.Stop -and [DateTime]::UtcNow -lt $deadline) {
        Start-Sleep -Milliseconds 200
        if ($demonstrate -and ($deadline - [DateTime]::UtcNow).TotalSeconds -lt ($Seconds - 4)) {
            $state.Move = $true
            $demonstrate = $false
        }
        try {
            $null = Get-PortalWindow $live.hwnd
            $sourceInfo = Get-PortalWindow $Source
            if ($Pick -and ($sourceInfo.ProcessId -ne $pair.From.ProcessId -or
                (Get-PortalWindow $Target).ProcessId -ne $pair.To.ProcessId)) { break }
        } catch { break }
    }
} finally {
    try {
        if ($sidecar) {
            $status = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('sidecar','status')
            if ($status.running -and $status.pid -eq $sidecar.pid) {
                if ($tracing) { $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('trace','stop') }
                if ($applied) {
                    $current = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('graft','list')
                    if ($current.owner -eq 'window-portal') {
                        $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('undo','--mod','window-portal','--app','local')
                    }
                    $after = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('graft','list')
                    if ($after.mirror -or $after.hwnd -or $after.registrations -ne $before.registrations) { throw 'DWM resources did not return to baseline.' }
                }
            }
        }
    } finally {
        try {
            if ($owned -and $status -and $status.running -and $status.pid -eq $sidecar.pid) {
                $null = Invoke-Voodoo -Voodoo $Voodoo -Arguments @('sidecar','stop')
            }
        } finally {
            $state.Stop = $true
            try {
                if ($job -and !$job.AsyncWaitHandle.WaitOne(5000)) { $views.Stop() }
                if ($job) { $null = $views.EndInvoke($job) }
            } finally {
                if ($views) { $views.Dispose() }
                if ($runspace) { $runspace.Dispose() }
            }
        }
    }
}
if ($Verify) {
    [ordered]@{mod='window-portal'; action='undo'; docked=$tracked; nodes=$ui.Count; topic='portal.ready';
        registrations=@($before.registrations,$live.registrations,$after.registrations)} | ConvertTo-Json -Compress
}
