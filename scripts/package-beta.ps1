# Builds a runnable beta package of AINote for testers.
# Produces: AINote-<version>-win64.zip containing:
#   extensions/ainote-core/ainote-core.exe (Go core extension)
#   resources/ (built Neutralino UI resources)
#   README.md (developer setup notes)
#
# To run the package: neutralino.exe --load-dir-res --path=<outdir>
#   (neutralino.exe must be downloaded separately via `neu update`)
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$coreDir = Join-Path $root 'core'

# --- Locate Go ---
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

# --- Locate Node/npm ---
$npm = Get-Command npm -ErrorAction SilentlyContinue
if (-not $npm) {
    throw 'Node.js/npm not found. Install Node.js 18+ or add npm to PATH.'
}

# --- Read version from neutralino.config.json ---
$config = Get-Content -LiteralPath (Join-Path $root 'neutralino.config.json') -Raw | ConvertFrom-Json
$version = $config.applicationId + '-' + $config.version

# --- Output directory ---
$outDir = Join-Path $root "AINote-$version-win64"
if (Test-Path -LiteralPath $outDir) {
    Remove-Item -LiteralPath $outDir -Recurse -Force
}
New-Item -ItemType Directory -LiteralPath $outDir | Out-Null

Write-Host "Building AINote beta package -> $outDir"

# --- 1. Build the Go core ---
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'

Push-Location $coreDir
try {
    Write-Host 'Building Go core extension...'
    & $go build -trimpath -ldflags '-s -w -H=windowsgui' -o (Join-Path $root 'extensions\ainote-core\ainote-core.exe') ./cmd/ainote-core
    if ($LASTEXITCODE -ne 0) { throw "core extension build failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}

# --- 2. Build the UI ---
Write-Host 'Building UI...'
Push-Location $root
try {
    & npm.cmd run build:ui
    if ($LASTEXITCODE -ne 0) { throw "UI build failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}

# --- 3. Copy built UI resources ---
$resourcesSrc = Join-Path $root 'resources'
$resourcesDst = Join-Path $outDir 'resources'
if (Test-Path -LiteralPath $resourcesSrc) {
    Copy-Item -LiteralPath $resourcesSrc -Destination $resourcesDst -Recurse -Force
}

# --- 4. Copy the core extension ---
$extSrc = Join-Path $root 'extensions\ainote-core\ainote-core.exe'
$extDstDir = Join-Path $outDir 'extensions\ainote-core'
New-Item -ItemType Directory -LiteralPath $extDstDir -Force | Out-Null
Copy-Item -LiteralPath $extSrc -Destination (Join-Path $extDstDir 'ainote-core.exe') -Force

# --- 5. Copy README ---
$readmeSrc = Join-Path $root 'README.md'
$readmeDst = Join-Path $outDir 'README.md'
if (Test-Path -LiteralPath $readmeSrc) {
    Copy-Item -LiteralPath $readmeSrc -Destination $readmeDst -Force
}

# --- 6. Create the zip ---
$zipPath = Join-Path $root "AINote-$version-win64.zip"
if (Test-Path -LiteralPath $zipPath) {
    Remove-Item -LiteralPath $zipPath -Force
}
Compress-Archive -LiteralPath $outDir -DestinationPath $zipPath

Write-Host "Beta package created: $zipPath"
Write-Host "Contents:"
Get-ChildItem -LiteralPath $zipPath | Select-Object Name, Length
