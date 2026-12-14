#requires -Version 5.1
param(
    [string]$Voodoo = ".\voodoo.exe",
    [ValidateSet("chrome", "edge", "brave")][string]$App = "chrome"
)
$ErrorActionPreference = "Stop"
$api = & $Voodoo expose status --app $App --isolated --credentials | ConvertFrom-Json
if ($LASTEXITCODE -or $api.owner -ne "live-api-bridge" -or !$api.token -or
    $api.url -notmatch '^http://127\.0\.0\.1:\d+$') {
    throw "Apply live-api-bridge to an isolated $App tab first."
}

Add-Type -AssemblyName System.Net.Http
$handler = [Net.Http.HttpClientHandler]::new()
$handler.UseProxy = $false
$handler.AllowAutoRedirect = $false
$http = [Net.Http.HttpClient]::new($handler)
$http.Timeout = [TimeSpan]::FromSeconds(8)
$headers = @{ Authorization = "Bearer " + $api.token }
function Invoke-BridgeRequest([string]$Path, $Payload, [int]$Expected = 200, [bool]$Auth = $true) {
    $method = if ($null -ne $Payload) { [Net.Http.HttpMethod]::Post } else { [Net.Http.HttpMethod]::Get }
    $req = [Net.Http.HttpRequestMessage]::new($method, $api.url + $Path)
    if ($Auth) { $req.Headers.TryAddWithoutValidation("Authorization", $headers.Authorization) | Out-Null }
    if ($null -ne $Payload) {
        $json = ConvertTo-Json -InputObject $Payload -Depth 5 -Compress
        $req.Content = [Net.Http.StringContent]::new($json, [Text.Encoding]::UTF8, "application/json")
    }
    $reply = $null
    try {
        $reply = $http.SendAsync($req).GetAwaiter().GetResult()
        $code = [int]$reply.StatusCode
        if ($code -ne $Expected) { throw "$Path returned HTTP $code, expected $Expected" }
        if ($Expected -eq 200) {
            return ($reply.Content.ReadAsStringAsync().GetAwaiter().GetResult() | ConvertFrom-Json)
        }
    } finally {
        if ($reply) { $reply.Dispose() }
        $req.Dispose()
    }
}

try {
    $null = Invoke-BridgeRequest "/graph" $null 401 $false
    $nodes = @(Invoke-BridgeRequest "/graph")
    $web = @($nodes | Where-Object kind -EQ "cdp")
    $native = @($nodes | Where-Object kind -EQ "uia")
    if ($web.Count -ne 1 -or $web[0].attributes.id -ne "voodoo-bridge-status" -or !$native.Count) {
        throw "Expected one status in the selected tab and at least one native window or pane."
    }
    $outside = $native | Where-Object { $_.actions -or !$_.attributes.hwnd -or $_.role -notin "window", "pane" }
    if ($nodes.Count -ne $native.Count + 1 -or $outside -or ($nodes.cells | Where-Object writable) -or
        $web[0].actions.Count -ne 1 -or $web[0].actions[0].name -ne "setText") {
        throw "The projection contains additional providers, native actions or writable cells."
    }

    $id = $web[0].id
    $cell = @{ node = $id; name = "text" }
    Invoke-BridgeRequest "/actions/invoke" @{ node = $id; name = "hide" } 403
    Invoke-BridgeRequest "/state/write" @{ cell = $cell; value = "Denied" } 403
    $before = (Invoke-BridgeRequest "/state/read" $cell).value
    $next = if ($before -eq "Checked") { "Ready" } else { "Checked" }
    $socket = [Net.WebSockets.ClientWebSocket]::new()
    $timeout = [Threading.CancellationTokenSource]::new([TimeSpan]::FromSeconds(15))
    try {
        $socket.Options.Proxy = $null
        $socket.Options.SetRequestHeader("Authorization", $headers.Authorization)
        $uri = [uri]($api.url.Replace("http:", "ws:") + "/events")
        $socket.ConnectAsync($uri, $timeout.Token).GetAwaiter().GetResult() | Out-Null
        try {
            $null = Invoke-BridgeRequest "/actions/invoke" @{ node = $id; name = "setText"; args = @{ text = $next } }
            $buf = [byte[]]::new(4096)
            $count = 0
            do {
                if ($count -eq $buf.Length) { throw "Oversized bridge event." }
                $segment = [ArraySegment[byte]]::new($buf, $count, $buf.Length - $count)
                $frame = $socket.ReceiveAsync($segment, $timeout.Token).GetAwaiter().GetResult()
                if ($frame.MessageType -ne "Text") { throw "Expected a text event." }
                $count += $frame.Count
            } until ($frame.EndOfMessage)
            $event = [Text.Encoding]::UTF8.GetString($buf, 0, $count) | ConvertFrom-Json
            if ($event.topic -ne "workspace.status.changed" -or $event.data.cell -ne "text" -or
                $event.data.provider -ne "cdp" -or (Invoke-BridgeRequest "/state/read" $cell).value -cne $next) {
                throw "Status and bus event disagree."
            }
        } finally {
            $current = (Invoke-BridgeRequest "/state/read" $cell).value
            if ($current -ceq $next) {
                $null = Invoke-BridgeRequest "/actions/invoke" @{ node = $id; name = "setText"; args = @{ text = $before } }
            }
        }
        if ((Invoke-BridgeRequest "/state/read" $cell).value -cne $before) { throw "Status was not restored." }
        [pscustomobject]@{ NativeNodes = $native.Count; Topic = $event.topic; Restored = $true }
    } finally {
        $socket.Dispose()
        $timeout.Dispose()
    }
} finally {
    $http.Dispose()
}
