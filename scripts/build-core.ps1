# Builds the Go core as a Neutralino extension and the standalone spike CLI.
# The extension uses the Windows GUI subsystem so it never flashes a console
# window; Neutralino still hands it the stdin/stdout pipes it needs.
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$coreDir = Join-Path $root 'core'

$go = $null
$goCmd = Get-Command go -ErrorAction SilentlyContinue
if ($goCmd) {
    $go = $goCmd.Source
} else {
    $fallback = Join-Path $env:LOCALAPPDATA 'Programs\Go\bin\go.exe'
    if (Test-Path -LiteralPath $fallback) { $go = $fallback }
}
if (-not $go) {
    throw 'Go toolchain not found. Install Go 1.24+ or add go.exe to PATH.'
}

$goVersion = & $go version
Write-Host "Using $goVersion"

$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'

Push-Location $coreDir
try {
    & $go build -trimpath -ldflags '-s -w' -o (Join-Path $root 'bin\ainote-spike.exe') ./cmd/spike
    if ($LASTEXITCODE -ne 0) { throw "spike build failed ($LASTEXITCODE)" }

    & $go build -trimpath -ldflags '-s -w -H=windowsgui' -o (Join-Path $root 'extensions\ainote-core\ainote-core.exe') ./cmd/ainote-core
    if ($LASTEXITCODE -ne 0) { throw "core extension build failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}

Get-Item -LiteralPath (Join-Path $root 'bin\ainote-spike.exe'), (Join-Path $root 'extensions\ainote-core\ainote-core.exe') |
    Select-Object Name, @{ Name = 'KB'; Expression = { [Math]::Round($_.Length / 1KB) } }, LastWriteTime |
    Format-Table -AutoSize
