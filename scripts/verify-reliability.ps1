# Offline, long-running checks for self-built fixtures on Windows x64.
[CmdletBinding()]
param(
    [ValidateSet('all','soak','pressure','fault','fuzz')][string]$Suite = 'all',
    [ValidateRange(20,3600)][int]$FuzzSeconds = 25
)
$ErrorActionPreference='Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$environment = @{}
foreach ($key in 'GOFLAGS','GOPROXY','GOTOOLCHAIN','GORACE','VOODOO_LIVE_TEST','VOODOO_SDK_REQUIRED') {
    $environment[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}

function Invoke-ReliabilityTests {
    param([string[]]$Packages, [string]$Pattern, [string[]]$Required)
    $seen = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    $passed = 0
    $skips = @()
    & go test -p 1 -race -count=1 -tags voodoo_stress -timeout 120m -json -run $Pattern @Packages |
        ForEach-Object {
            $event = ConvertFrom-Json -InputObject $_
            if ($event.Action -eq 'output') {
                Write-Host -NoNewline $event.Output
            } elseif ($event.Test -and $event.Action -eq 'skip') {
                $skips += $event.Test
            } elseif ($event.Test -and $event.Action -eq 'pass') {
                [void]$seen.Add($event.Test)
                $passed++
            }
        }
    if ($LASTEXITCODE) { throw "Reliability tests failed ($LASTEXITCODE)" }
    if ($skips.Count) { throw "Skipped reliability tests $($skips -join ', ')" }
    foreach ($name in $Required) {
        if (!$seen.Contains($name)) { throw "Missing required test $name" }
    }
    Write-Output "Verified $passed passing test and subtest events with no skips."
}

function Invoke-ReliabilityFuzz {
    param([string]$Package, [string]$Name)
    Write-Output "Fuzzing $Package/$Name for $FuzzSeconds seconds"
    $log = @(& go test -run '^$' -fuzz ("^" + $Name + "$") "-fuzztime=${FuzzSeconds}s" -fuzzminimizetime=1s -parallel 2 -timeout 65m $Package)
    $status = $LASTEXITCODE
    $log | Write-Output
    if ($status -or !($log -match 'execs: [1-9]')) {
        throw "Fuzz target $Package/$Name did not complete a live run ($status)"
    }
}

Push-Location -LiteralPath $root
try {
    $env:GOPROXY = 'off'
    $env:GOTOOLCHAIN = 'local'
    $env:GOFLAGS = '-mod=readonly'
    $env:GORACE = 'atexit_sleep_ms=0 halt_on_error=1'
    $env:VOODOO_LIVE_TEST = '0'
    $env:VOODOO_SDK_REQUIRED = '1'
    if ([Environment]::OSVersion.Platform -ne 'Win32NT' -or (go env GOARCH) -ne 'amd64' -or (go env GOOS) -ne 'windows') {
        throw 'This suite requires a Windows/amd64 test host and Go target.'
    }
    & "$PSScriptRoot\audit-drivers.ps1"
    if ($Suite -in 'all','pressure') {
        Invoke-ReliabilityTests -Packages './drivers/net' -Pattern '^TestLoopbackPressure$' -Required 'TestLoopbackPressure'
    }
    if ($Suite -in 'all','soak') {
        $recipes = @('native','gfx-dx11','gfx-dx12','gfx-vulkan','gfx-opengl','net',
            'vm-jvm','vm-python','vm-dotnet','vm-unity','vm-unreal')
        $required = @('TestLocalDriverRecipeSoak')
        foreach ($recipe in $recipes) {
            $required += "TestLocalDriverRecipeSoak/warmup/$recipe"
            $required += @(1..100 | ForEach-Object { 'TestLocalDriverRecipeSoak/{0}/cycle-{1:000}' -f $recipe, $_ })
        }
        Invoke-ReliabilityTests -Packages './drivers' -Pattern '^TestLocalDriverRecipeSoak$' -Required $required
    }
    if ($Suite -in 'all','fault') {
        $tests = @(
            'TestFaultDriverRecovery','TestFaultControlDisconnect','TestFaultControlOversizeShutdown',
            'TestFaultControlIdleShutdown','TestFaultActiveHTTPDrain',
            'TestFaultJournalRecovery','TestFaultJournalSharing','TestFaultJournalChurn','TestJournalReindexFileClaims',
            'TestFaultCLIRecovery',
            'TestStageJunction','TestCacheJunction','TestStateAppJunction','TestDirectoryJunctions',
            'TestDriverSessionBoundary','TestChildAuthorityBoundary','TestSessionObservationBoundary',
            'TestDriverResultBoundary','TestDriverEventProjection',
            'TestH2FrameBoundary','TestStrictMessageBoundary'
        )
        $packages = @(
            './drivers','./drivers/net','./drivers/internal/driverkit','./cmd/voodoo',
            './internal/journal','./internal/sidecar','./internal/session','./internal/audit',
            './internal/mcp','./internal/modpkg'
        )
        $required = $tests + @('TestFaultDriverRecovery/native/committed')
        foreach ($recipe in 'native','gfx-dx11','vm-unity','net') {
            foreach ($phase in 'apply','undo','concurrent') {
                $required += "TestFaultDriverRecovery/$recipe/$phase"
            }
        }
        Invoke-ReliabilityTests -Packages $packages -Pattern ('^(' + ($tests -join '|') + ')$') -Required $required
    }
    if ($Suite -in 'all','fuzz') {
        $targets = [ordered]@{
            './internal/audit' = 'FuzzVDP','FuzzTraceWish','FuzzManifest'
            './internal/trace' = 'FuzzTrace'
            './internal/relay' = 'FuzzRelayFrame'
            './internal/sandbox' = 'FuzzRedact'
            './drivers/net' = 'FuzzHTTP','FuzzWebSocket','FuzzH2Frames'
            './internal/graph' = 'FuzzSelector'
            './internal/modpkg' = 'FuzzModLoad'
            './internal/journal' = 'FuzzWAL'
        }
        foreach ($package in $targets.Keys) {
            foreach ($name in $targets[$package]) {
                Invoke-ReliabilityFuzz -Package $package -Name $name
            }
        }
    }
    & "$PSScriptRoot\audit-drivers.ps1"
} finally {
    foreach ($key in $environment.Keys) {
        [Environment]::SetEnvironmentVariable($key, $environment[$key], 'Process')
    }
    Pop-Location
}
