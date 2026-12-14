param([Parameter(Mandatory=$true)][string]$OutDir)

$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $OutDir).Path
if ($dir -ne $PSScriptRoot -and !$dir.StartsWith($PSScriptRoot + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Server output must be inside testdata\fixture'
}
Push-Location -LiteralPath $PSScriptRoot
try {
    # The installed binutils reads Go compressed DWARF as an import table.
    # Keep debug sections uncompressed so objdump can inspect the PE imports.
    & go build -mod=readonly -ldflags=-compressdwarf=false -o (Join-Path $dir 'server-fixture.exe') ./server.go
    if ($LASTEXITCODE) { throw "Loopback server build failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}
