# .\mods\cross-app-graft\demo.ps1 [-Source <HWND>] [-Seconds 30]
# Use a top-level window you own. Omit -Source to preview isolated Chrome itself.
# Start Studio first to view the captured responses. -CheckOnly skips the GUI.
param(
    [string]$Voodoo = (Join-Path $PSScriptRoot '..\..\voodoo.exe'),
    [uint32]$Source = 0,
    [ValidateRange(0,3600)][int]$Seconds = 30,
    [switch]$CheckOnly
)
$ErrorActionPreference = 'Stop'
function Invoke-Voodoo {
    $reply = & $Voodoo @args --json
    if ($LASTEXITCODE) { throw "voodoo $($args[0]) failed" }
    $reply | ConvertFrom-Json
}
function Invoke-Tool($name, $params) {
    $request = @{jsonrpc='2.0'; id=1; method='tools/call'; params=@{name=$name; arguments=$params}}
    $reply = $request | ConvertTo-Json -Depth 5 -Compress | & $Voodoo mcp | ConvertFrom-Json
    if ($LASTEXITCODE -or $reply.error -or $reply.result.isError) { throw "MCP $name failed" }
    $reply.result.content[0].text | ConvertFrom-Json
}

function Send-Counts($room, $counts) {
    if ($room.url -notmatch '^ws://127\.0\.0\.1:[0-9]+$' -or $room.code -cnotmatch '^[A-Z0-9]{6}$' -or
        $room.roomToken -cnotmatch '^v1\.[A-Za-z0-9_-]{43}$') { throw 'Invalid local room' }
    $timeout = [Threading.CancellationTokenSource]::new(5000)
    $token = $timeout.Token
    $sender = [Net.WebSockets.ClientWebSocket]::new()
    $reader = [Net.WebSockets.ClientWebSocket]::new()
    $buf = [ArraySegment[byte]]::new([byte[]]::new(4096))
    function Receive-Frame($socket) {
        $count = 0
        do {
            if ($count -ge $buf.Count) { throw 'Room frame too large' }
            $chunk = [ArraySegment[byte]]::new($buf.Array,$count,$buf.Count-$count)
            $frame = $socket.ReceiveAsync($chunk,$token).GetAwaiter().GetResult()
            if ($frame.MessageType -ne 'Text') { throw 'Expected a text room frame' }
            $count += $frame.Count
        } until ($frame.EndOfMessage)
        [Text.Encoding]::UTF8.GetString($buf.Array,0,$count) | ConvertFrom-Json
    }
    try {
        foreach ($peer in $sender,$reader) {
            $peer.Options.SetRequestHeader('Authorization',"Bearer $($room.roomToken)")
            $peer.Options.Proxy = $null
            $null = $peer.ConnectAsync("$($room.url)/ws/room/$($room.code)",$token).GetAwaiter().GetResult()
            if ((Receive-Frame $peer).type -ne 'welcome') { throw 'Room join failed' }
        }
        $message = @{type='msg'; event='graft.counts'; data=$counts} | ConvertTo-Json -Compress
        $bytes = [ArraySegment[byte]]::new([Text.Encoding]::UTF8.GetBytes($message))
        $null = $sender.SendAsync($bytes,'Text',$true,$token).GetAwaiter().GetResult()
        $received = Receive-Frame $reader
        if ($received.event -ne 'graft.counts' -or $received.data.wasm -ne $counts.wasm -or $received.data.protobuf -ne $counts.protobuf) {
            throw 'Room counts differ'
        }
        $received.data
    } finally {
        $reader.Dispose()
        $sender.Dispose()
        $timeout.Dispose()
    }
}

$prefix = '/cross-app-graft/'
$tape = @{exchanges=@(
    @{path=$prefix; contentType='text/html; charset=utf-8'; body=[Convert]::ToBase64String([IO.File]::ReadAllBytes("$PSScriptRoot\fixture.html"))}
    @{path=$prefix+'scale.wasm'; contentType='application/wasm'; body='AGFzbQEAAAABBgFgAX8BfwMCAQAHCQEFc2NhbGUAAAoJAQcAIABBAmwL'}
    @{path=$prefix+'sample.pb'; contentType='application/x-protobuf'; body='CBUSBlNhbXBsZQ=='}
)}
$path = [IO.Path]::GetTempFileName()
$server = $null
$owned = $applied = $replay = $relay = $false
try {
    [IO.File]::WriteAllText($path,($tape | ConvertTo-Json -Depth 5 -Compress))
    $server = Invoke-Voodoo sidecar start
    $owned = !$server.reused
    $fixture = Invoke-Voodoo replay serve $path
    $replay = $true
    if ($fixture.url -notmatch '^http://127\.0\.0\.1:\d+$') { throw 'Expected a loopback replay server' }
    $url = $fixture.url + $prefix
    if ($CheckOnly) {
        Add-Type -AssemblyName System.Net.Http
        $handler = [Net.Http.HttpClientHandler]::new()
        $handler.AllowAutoRedirect = $false
        $handler.UseProxy = $false
        $http = [Net.Http.HttpClient]::new($handler)
        $http.Timeout = [TimeSpan]::FromSeconds(8)
        try {
            $module = $http.GetByteArrayAsync($url+'scale.wasm').GetAwaiter().GetResult()
            $sample = $http.GetByteArrayAsync($url+'sample.pb').GetAwaiter().GetResult()
        } finally { $http.Dispose() }
        $wasm = Invoke-Tool inspect_wasm @{base64=[Convert]::ToBase64String($module)}
        $wire = Invoke-Tool inspect_wire @{format='protobuf'; base64=[Convert]::ToBase64String($sample)}
        if ($wasm.exports[0].name -ne 'scale' -or $wire.root.children[0].value -ne 21) { throw 'Unexpected fixture' }
        $room = Invoke-Voodoo relay serve
        $relay = $true
        $counts = @{wasm=@($wasm).Count; protobuf=@($wire).Count}
    } else {
        $null = Invoke-Voodoo apply $PSScriptRoot chrome --isolated --url $url --source $Source
        $applied = $true
        $preview = Invoke-Voodoo graft list --app chrome --isolated
        if (!$preview.mirror -or $preview.owner -ne 'cross-app-graft') { throw 'Missing DWM preview' }
        $room = Invoke-Voodoo relay status --credentials --app chrome --isolated
        $deadline = [DateTime]::UtcNow.AddSeconds(8)
        do {
            $hits = Invoke-Tool manage_intercepts @{app='chrome'; isolated=$true; action='list'} |
                Where-Object { $_.mod -eq 'cross-app-graft' -and $_.hits -gt 0 }
            if (@($hits).Count -eq 2) { break }
            Start-Sleep -Milliseconds 150
        } while ([DateTime]::UtcNow -lt $deadline)
        if (@($hits).Count -ne 2) { throw 'Missing live inspection results' }
        $counts = @{wasm=($hits | Where-Object name -eq 'scale').hits; protobuf=($hits | Where-Object name -eq 'sample').hits}
        if (!$counts.wasm -or !$counts.protobuf) { throw 'Wrong inspection rules' }
    }
    Send-Counts $room $counts
    if ($applied) { Start-Sleep -Seconds $Seconds }
} finally {
    Remove-Item -LiteralPath $path -ErrorAction SilentlyContinue
    $failures = @()
    if ($server -and (Invoke-Voodoo sidecar status).pid -ne $server.pid) {
        throw 'Sidecar changed during the demo. Leaving the new session untouched.'
    }
    if ($applied) { try { $null = Invoke-Voodoo undo --mod cross-app-graft --app chrome --isolated } catch { $failures += $_ } }
    if ($relay) { try { $null = Invoke-Voodoo relay leave } catch { $failures += $_ } }
    if ($replay) { try { $null = Invoke-Voodoo replay stop } catch { $failures += $_ } }
    if ($owned) { try { $null = Invoke-Voodoo sidecar stop } catch { $failures += $_ } }
    if ($failures) { throw ($failures -join ', ') }
}
