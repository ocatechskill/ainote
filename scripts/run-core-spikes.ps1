# Runs the Phase 0 Go feasibility spikes outside of Neutralino and captures
# their JSON output under artifacts/phase0/.
param(
    [double]$MicSeconds = 3,
    [double]$HotkeyWaitSeconds = 0,
    [switch]$SkipMic,
    [switch]$SkipHotkey,
    [switch]$SkipProviders
)
$ErrorActionPreference = 'Continue'
# Decode native stdout as UTF-8 so device names (for example "Intel®") are not
# mangled by the Windows console code page when artifacts are written.
$OutputEncoding = [System.Text.Encoding]::UTF8
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch { }

$root = Split-Path -Parent $PSScriptRoot
$spike = Join-Path $root 'bin\ainote-spike.exe'
$outDir = Join-Path $root 'artifacts\phase0'
New-Item -ItemType Directory -Force -Path $outDir | Out-Null

if (-not (Test-Path -LiteralPath $spike)) {
    throw "Missing $spike. Run 'npm.cmd run build:core' first."
}

$steps = [System.Collections.Generic.List[object]]::new()
function Invoke-Spike {
    param([string]$Name, [string[]]$Arguments)
    Write-Host ''
    Write-Host "=== $Name ==="
    # Keep stderr (human-readable progress lines) out of the JSON artifact.
    $errPath = Join-Path $outDir "$Name.stderr.txt"
    $output = & $spike @Arguments 2> $errPath | ForEach-Object { "$_" }
    $code = $LASTEXITCODE
    $output | ForEach-Object { Write-Host $_ }
    if (Test-Path -LiteralPath $errPath) {
        Get-Content -LiteralPath $errPath -ErrorAction SilentlyContinue | ForEach-Object { Write-Host $_ }
        Remove-Item -LiteralPath $errPath -Force -ErrorAction SilentlyContinue
    }
    $path = Join-Path $outDir "$Name.json"
    $output | Set-Content -LiteralPath $path -Encoding UTF8
    $script:steps.Add([pscustomobject]@{ Step = $Name; ExitCode = $code; Output = "artifacts/phase0/$Name.json" })
}

Invoke-Spike 'keychain' @('keychain')
if (-not $SkipMic) {
    Invoke-Spike 'mic' @('mic', '-seconds', "$MicSeconds")
}
if (-not $SkipHotkey) {
    $hotkeyArgs = @('hotkey')
    if ($HotkeyWaitSeconds -gt 0) {
        $hotkeyArgs += @('-wait', "$HotkeyWaitSeconds")
        Write-Host ''
        Write-Host "Press Ctrl+Alt+Space within $HotkeyWaitSeconds s to record a live hotkey trigger..."
    }
    Invoke-Spike 'hotkey' $hotkeyArgs
}
if (-not $SkipProviders) {
    Invoke-Spike 'providers' @('providers')
}

Write-Host ''
Write-Host '=== Summary ==='
$steps | Format-Table -AutoSize
$failed = @($steps | Where-Object { $_.ExitCode -ne 0 })
if ($failed.Count -gt 0) {
    Write-Host "Spike steps with non-zero exit codes: $($failed.Step -join ', ')"
    exit 1
}
exit 0
