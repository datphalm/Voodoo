#requires -Version 5.1
# The picker never attaches to a window. Keep titles in this dialog only.
function Get-VoodooPortalChoices {
    Add-VoodooWin32Helper
    $session = [Diagnostics.Process]::GetCurrentProcess().SessionId
    $ids = @(Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.SessionId -eq $session -and $_.Id -ne $PID } |
        ForEach-Object { $_.Id })
    if (!$ids.Count) { return }
    foreach ($window in [VoodooDemoWin32]::ListVisible([int[]]$ids)) {
        if ($window.Hwnd -le 0 -or $window.Hwnd -gt [uint32]::MaxValue -or
            [string]::IsNullOrWhiteSpace($window.Title) -or
            $window.ClassName -in @('Progman','WorkerW','Shell_TrayWnd','Shell_SecondaryTrayWnd')) { continue }
        [pscustomobject]@{
            Handle = [uint32]$window.Hwnd
            ProcessId = $window.Pid
            Label = ('{0}  [{1}]' -f ($window.Title -replace '\p{C}', ' '), $window.Hwnd)
        }
    }
}

function Test-VoodooPortalPair($From, $To) {
    return ($null -ne $From -and $null -ne $To -and $From.Handle -gt 0 -and
        $To.Handle -gt 0 -and $From.Handle -ne $To.Handle -and
        $From.ProcessId -gt 0 -and $To.ProcessId -gt 0)
}

function Assert-VoodooPortalPair($From, $To, $Available) {
    if (!(Test-VoodooPortalPair $From $To)) { throw 'Pick two different windows.' }
    foreach ($choice in @($From, $To)) {
        $found = @($Available | Where-Object {
            $_.Handle -eq $choice.Handle -and $_.ProcessId -eq $choice.ProcessId
        })
        if ($found.Count -ne 1) { throw 'A selected window changed or closed. Please choose again.' }
    }
}

function New-VoodooPortalDialog {
    Add-Type -AssemblyName PresentationFramework
    return [Windows.Markup.XamlReader]::Parse(@'
<Window xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation"
        Title="Voodoo / Window Portal" Width="570" MinWidth="400" SizeToContent="Height"
        WindowStartupLocation="CenterScreen" Background="#15181B" Foreground="#FAF8F4"
        FontFamily="Segoe UI" FontSize="14" ResizeMode="CanResize">
  <StackPanel Margin="28">
    <TextBlock Foreground="#FF976E" FontWeight="SemiBold">VOODOO   /   WINDOW PORTAL</TextBlock>
    <TextBlock FontSize="24" FontWeight="SemiBold" Margin="0,6,0,14">Dock a live preview</TextBlock>
    <TextBlock TextWrapping="Wrap" Foreground="#D7DBDE">Choose two windows you control. The preview follows its host. Anyone who can see your desktop can see the preview.</TextBlock>
    <TextBlock Margin="0,20,0,6">1. Window to preview</TextBlock>
    <ComboBox Name="SourceBox" DisplayMemberPath="Label" Height="35" MaxDropDownHeight="235"
              AutomationProperties.Name="Window to preview" IsTextSearchEnabled="True"/>
    <TextBlock Margin="0,16,0,6">2. Host window</TextBlock>
    <ComboBox Name="TargetBox" DisplayMemberPath="Label" Height="35" MaxDropDownHeight="235"
              AutomationProperties.Name="Host window" IsTextSearchEnabled="True"/>
    <TextBlock Name="Hint" Margin="0,14,0,0" Foreground="#BEC6CB" TextWrapping="Wrap"/>
    <DockPanel Margin="0,22,0,0">
      <Button Name="RefreshList" DockPanel.Dock="Left" Padding="16,7">Refresh</Button>
      <Button Name="Dock" DockPanel.Dock="Right" Background="#FF946B" Padding="18,7" FontWeight="SemiBold" IsEnabled="False">Start preview</Button>
      <Button IsCancel="True" Margin="0,0,10,0" HorizontalAlignment="Right" Padding="16,7">Cancel</Button>
    </DockPanel>
  </StackPanel>
</Window>
'@)
}

function Select-VoodooPortalPair([int]$Seconds) {
    if ([Threading.Thread]::CurrentThread.GetApartmentState() -ne 'STA') {
        throw 'The window picker needs STA. Run powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick'
    }
    $dialog = New-VoodooPortalDialog
    $from = $dialog.FindName('SourceBox')
    $to = $dialog.FindName('TargetBox')
    $hint = $dialog.FindName('Hint')
    $dock = $dialog.FindName('Dock')
    $check = {
        $dock.IsEnabled = Test-VoodooPortalPair $from.SelectedItem $to.SelectedItem
        $hint.Text = if ($from.Items.Count -lt 2) { 'Open at least two windows and choose Refresh.' }
            elseif (!$dock.IsEnabled) { 'Choose two different windows. Esc cancels.' }
            else { "Closes after $Seconds s. Press Ctrl+C in the launcher to end early." }
    }
    $reload = {
        $choices = @(Get-VoodooPortalChoices | Sort-Object Label)
        $from.ItemsSource = $choices
        $to.ItemsSource = $choices
        & $check
    }
    $from.Add_SelectionChanged($check)
    $to.Add_SelectionChanged($check)
    $dialog.FindName('RefreshList').Add_Click($reload)
    $dock.Add_Click({ $dialog.DialogResult = $true })
    & $reload
    if ($dialog.ShowDialog() -ne $true) { return }
    return [pscustomobject]@{From=$from.SelectedItem; To=$to.SelectedItem}
}
