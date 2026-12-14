#requires -Version 5.1
param(
    [string] $Voodoo,
    [ValidateRange(2, 3600)][int] $Seconds = 15,
    [string] $Room,
    [switch] $Json,
    [switch] $AutoUndo
)

$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
$Voodoo = Initialize-VoodooDemo -Voodoo $Voodoo
Clear-VoodooLocalDemo -Voodoo $Voodoo

function Send-NoteFrame([string] $Event, [hashtable] $Data) {
    $packet = @{ type = 'msg'; event = $Event; data = $Data } | ConvertTo-Json -Depth 4 -Compress
    $bytes = [Text.Encoding]::UTF8.GetBytes($packet)
    $null = $peer.SendAsync([ArraySegment[byte]]::new($bytes),
        [Net.WebSockets.WebSocketMessageType]::Text, $true, $deadline.Token).GetAwaiter().GetResult()
}

function Read-NoteFrame([string] $Event) {
    $buffer = [byte[]]::new(65536)
    do {
        $n = 0
        do {
            if ($n -eq $buffer.Length) { throw 'Room frame too large.' }
            $chunk = [ArraySegment[byte]]::new($buffer, $n, $buffer.Length - $n)
            try {
                $read = $peer.ReceiveAsync($chunk, $deadline.Token).GetAwaiter().GetResult()
            } catch {
                $sync = (Invoke-Voodoo $Voodoo @('relay', 'status')).sync
                throw "Waiting for $Event failed. Connected $($sync.connected). $($sync.failure)"
            }
            if ($read.MessageType -ne 'Text') { throw 'The room closed.' }
            $n += $read.Count
        } until ($read.EndOfMessage)
        $frame = [Text.Encoding]::UTF8.GetString($buffer, 0, $n) | ConvertFrom-Json
        if ($frame.type -eq 'leave') { throw "The editor left before $Event." }
        if ($frame.event -eq 'note.conflict') { throw 'Another editor changed the note. Their edit was preserved.' }
    } until ($frame.type -eq 'msg' -and $frame.event -eq $Event)
    return $frame.data
}

function Get-NoteSha256Hex([byte[]] $Bytes) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        return ([BitConverter]::ToString($sha.ComputeHash($Bytes))).Replace('-', '').ToLowerInvariant()
    } finally { $sha.Dispose() }
}

$mod = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../mods/notepad-multiplayer')).Path
if ($Room) { $Room = (Resolve-Path -LiteralPath $Room).Path }
$null = Invoke-Voodoo $Voodoo @('verify', $mod)
$note = @(
    'FIELD NOTES     /     FRIDAY'
    ''
    '01   Record the opening shot'
    '02   Check the room mix'
    '03   Pick a closing line'
    ''
    "Mira  /  joining the edit$([char]0x2026)"
) -join [Environment]::NewLine
$pad = Start-VoodooDocument -Text $note
$apply = @('apply', $mod, 'local', '--lock', '--pid', $pad.Pid, '--hwnd', $pad.Hwnd)
if ($Room) { $apply += @('--room', $Room) }
$active = $false
$success = $false
$peer = $null
$deadline = $null
try {
    $null = Invoke-Voodoo $Voodoo $apply
    $active = $true
    if ($Room) {
        Write-Host 'Joined your room. Only this temporary document is shared.'
        Start-Sleep -Seconds $Seconds
    } else {
        $roomInfo = Invoke-Voodoo $Voodoo @('relay', 'status', '--credentials')
        if ($roomInfo.url -notmatch '^ws://127\.0\.0\.1:[0-9]+$' -or
            $roomInfo.code -cnotmatch '^[A-Z0-9]{6}$' -or $roomInfo.roomToken -cnotmatch '^v1\.[A-Za-z0-9_-]{43}$') {
            throw 'The local room did not return a scoped invitation.'
        }
        $deadline = [Threading.CancellationTokenSource]::new([TimeSpan]::FromSeconds($Seconds + 10))
        $peer = [Net.WebSockets.ClientWebSocket]::new()
        $peer.Options.Proxy = $null
        $peer.Options.SetRequestHeader('Authorization', 'Bearer ' + $roomInfo.roomToken)
        $endpoint = [uri]($roomInfo.url + '/ws/room/' + $roomInfo.code)
        $null = $peer.ConnectAsync($endpoint, $deadline.Token).GetAwaiter().GetResult()
        $state = Read-NoteFrame 'note.state'
        if (($state.text -replace "`r`n", "`n" -replace "`r", "`n").TrimEnd() -cne ($note -replace "`r`n", "`n" -replace "`r", "`n").TrimEnd()) { throw 'The private note changed before the demo.' }
        $next = $state.text.Replace("joining the edit$([char]0x2026)", "Try $([char]0x201C)The runtime is yours.$([char]0x201D)")
        $clock = [Diagnostics.Stopwatch]::StartNew()
        $ack = $null
        while ($clock.Elapsed.TotalSeconds -lt $Seconds) {
            $t = $clock.Elapsed.TotalSeconds
            $phase = [Math]::Min(1.0, $t / [Math]::Min(3.5, $Seconds * 0.4))
            $x = 0.31 - 0.16 * $phase + 0.048 * [Math]::Sin(1.5 * $t)
            $y = 0.29 + 0.13 * $phase + 0.022 * [Math]::Cos(1.7 * $t)
            Send-NoteFrame 'note.cursor' @{ name = 'Mira'; x = $x; y = $y; visible = $true }
            if (!$ack -and $phase -ge 1) {
                Send-NoteFrame 'note.edit' @{ base = $state.hash; text = $next }
                $ack = Read-NoteFrame 'note.ack'
                $want = Get-NoteSha256Hex ([Text.Encoding]::UTF8.GetBytes($next))
                if ($ack.hash -ne $want) { throw 'The peer did not acknowledge the expected edit.' }
            }
            Start-Sleep -Milliseconds 40
        }
        if (!$ack) { throw 'No edit was acknowledged.' }
    }
    $status = Invoke-Voodoo $Voodoo @('relay', 'status')
    if (!$status.sync.connected -or (!$Room -and ($status.sync.peers -lt 1 -or $status.sync.edits -lt 1))) {
        throw 'Collaboration did not stay connected.'
    }
    $report = [pscustomobject]@{ Pid = $pad.Pid; Hwnd = $pad.Hwnd; Path = $pad.Path
        Overlay = $status.sync.hwnd; RemotePeers = $status.sync.peers; Edits = $status.sync.edits }
    if ($Json) { $report | ConvertTo-Json -Compress } else { $report }
    $success = $true
} finally {
    if ($peer) { $peer.Dispose() }
    if ($deadline) { $deadline.Dispose() }
    if ($active -and ($AutoUndo -or !$success)) {
        $null = Invoke-Voodoo $Voodoo @('undo', '--mod', 'notepad-multiplayer', '--app', 'local')
    } elseif ($active) {
        Write-Host 'Undo with voodoo undo --mod notepad-multiplayer --app local'
    }
}
