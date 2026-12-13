# Run against one attached loopback tab. Keep the two branches with -Keep,
# then release them with voodoo undo --mod multiverse-sandbox --app chrome --isolated.
param(
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$Tab,
    [string]$Voodoo = (Join-Path $PSScriptRoot '..\..\voodoo.exe'),
    [switch]$Keep
)
$ErrorActionPreference = 'Stop'

function Invoke-Voodoo {
    $result = & $Voodoo @args --json
    if ($LASTEXITCODE) { throw "voodoo $($args[0]) failed" }
    $result | ConvertFrom-Json
}

function Invoke-ParcelPage([string]$Expression) {
    $request = @{
        jsonrpc = '2.0'; id = 1; method = 'tools/call'
        params = @{ name = 'eval_in_app'; arguments = @{
            app = 'chrome'; isolated = $true; tab = $Tab; expression = $Expression
        }}
    }
    $rpc = $request | ConvertTo-Json -Depth 5 -Compress | & $Voodoo mcp | ConvertFrom-Json
    if ($LASTEXITCODE -or !$rpc.result) { throw "Page request failed. $($rpc.error.message)" }
    if ($rpc.result.isError) { throw $rpc.result.content[0].text }
    $page = $rpc.result.content[0].text | ConvertFrom-Json
    if (!$page.isolated -or !$page.page.id) { throw 'Expected a single isolated tab.' }
    $script:Tab = $page.page.id
    $page.value
}

$state = Invoke-Voodoo doctor
if (!$state.sessions.'chrome:isolated') { throw 'Attach a local test page in isolated Chrome first.' }
if ($state.mods.PSObject.Properties | Where-Object { $_.Name -like 'chrome:isolated*' -and $_.Value -eq 'multiverse-sandbox' }) {
    throw 'The sandbox is already active in isolated Chrome.'
}
$empty = '!Object.hasOwn(window,"__voodooParcel") && localStorage.getItem("voodoo.multiverse.service") === null'
$card = 'document.querySelector("[data-voodoo-mod=multiverse-sandbox]")'
$eligible = Invoke-ParcelPage "['127.0.0.1','localhost','[::1]'].includes(location.hostname) && ($empty) && !$card && (!window.__voodoo || !!window.__voodoo.mods)"
if ($eligible -ne $true) { throw 'Choose a local test tab with no existing parcel state or raw script.' }

$target = @('--app','chrome','--isolated','--tab',$Tab)
$scope = '{"globals":["__voodooParcel"],"localStorage":["voodoo.multiverse.service"]}'
if ($PSNativeCommandArgumentPassing -notin 'Standard','Windows') { $scope = $scope.Replace('"','\"') }
$prefix = 'parcel-' + [Guid]::NewGuid().ToString('N')
$snapshots = @()
$expected = @{}
$applied = Invoke-Voodoo apply $PSScriptRoot chrome --isolated --tab $Tab
$complete = $false
try {
    $url = $applied.targets[0].endpoints.replay
    if ($url -notmatch '^http://127\.0\.0\.1:\d+$') { throw 'Missing local replay endpoint.' }
    foreach ($name in 'ground','express') {
        $null = Invoke-Voodoo branch checkout main @target
        if (!(Invoke-ParcelPage $empty)) { throw 'The main branch has unexpected parcel state.' }
        $null = Invoke-Voodoo branch fork $name @target
        $quote = Invoke-RestMethod "$url/quotes/$name" -TimeoutSec 5 -MaximumRedirection 0
        if ($quote.service -cne $name) { throw 'Replay returned the wrong service.' }
        $cents = [int]$quote.cents
        $days = [int]$quote.days
        $expected[$name] = "window.__voodooParcel?.cents === $cents && window.__voodooParcel.days === $days && localStorage.getItem('voodoo.multiverse.service') === '$name'"
        $event = "new CustomEvent('voodoo:quote',{detail:{service:'$name',cents:$cents,days:$days}})"
        if (!(Invoke-ParcelPage "$card.dispatchEvent($event) && ($($expected[$name]))")) {
            throw "Could not apply the $name quote."
        }
        $null = Invoke-Voodoo branch checkpoint @target
        $null = Invoke-Voodoo diff capture "$prefix-$name" --scope $scope @target
        $snapshots += "$prefix-$name"
    }

    $branches = Invoke-Voodoo branch diff ground express @target
    $changes = Invoke-Voodoo diff compare $snapshots[0] $snapshots[1] @target
    foreach ($layer in 'globals','localStorage') {
        $a = @($branches | Where-Object layer -eq $layer)
        $b = @($changes | Where-Object layer -eq $layer)
        if ($a.Count -ne 1 -or $b.Count -ne 1 -or ($a[0] | ConvertTo-Json -Compress -Depth 6) -cne ($b[0] | ConvertTo-Json -Compress -Depth 6)) {
            throw "Branch and snapshot differences disagree for $layer."
        }
        $a[0]
    }
    $null = Invoke-ParcelPage "$card.querySelector('button').click()"
    if (!(Invoke-ParcelPage $empty)) { throw 'The dirty edit was not applied.' }
    $null = Invoke-Voodoo branch rewind @target
    if (!(Invoke-ParcelPage $expected.express)) { throw 'Rewind failed to restore express delivery.' }
    $null = Invoke-Voodoo branch checkout ground @target
    if (!(Invoke-ParcelPage $expected.ground)) { throw 'Checkout failed to restore ground delivery.' }
    $complete = $true
} finally {
    try {
        foreach ($name in $snapshots) { $null = Invoke-Voodoo diff drop $name @target }
    } finally {
        if (!$Keep -or !$complete) {
            $null = Invoke-Voodoo undo --mod multiverse-sandbox --app chrome --isolated
            if (!(Invoke-ParcelPage "($empty) && !$card")) { throw 'Sandbox cleanup failed.' }
        }
    }
}
