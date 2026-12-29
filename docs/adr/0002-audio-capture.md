# ADR 0002 — Audio capture: pure-Go WASAPI → 16 kHz mono PCM16 WAV

## Status
Accepted (Phase 0 verified)

## Context
Phase 0 needed microphone capture on Windows 11 with a correct WAV file written synchronously, so chunks can later be sent to a speech-to-text provider. Options:
1. Pure-Go WASAPI via `github.com/gen2brain/wasapi v0.1.1` (shared-mode, autoconvert).
2. `github.com/gen2brain/malgo` (cgo; needs MinGW-w64 GCC — not installed).

The cgo fallback was ruled out because no C compiler is available and the pure-Go path works.

## Decision
- Backend: `audio.Backend` + `audio.Capture` interface in `core/internal/audio`. `backend_windows.go` opens a shared-mode WASAPI capture stream via `gen2brain/wasapi v0.1.1`; `backend_unsupported.go` is a stub for non-Windows.
- Captured PCM is converted/resampled in the backend to the app canonical format: 16 kHz, mono, PCM16 (`SampleRate=16000`, `Channels=1`, `BitsPerSample=16`, `BytesPerSec=32000`).
- Recorder writes a WAV header at offset 0 upfront (dataBytes=0), flushes PCM as it arrives, periodically re-writes the header (recoverable if the process dies), and finalizes the header on stop. `ValidateWAV` re-opens the finished file and checks RIFF/WAVE/fmt/data tags, PCM tag 1, sample rate, channels, bit depth, data-size vs file-size, and frame alignment.
- A WAV header fix was required: `writeWAVHeader` uses `WriteAt` at offset 0 (does not move the write offset), so callers must `Seek(44, io.SeekStart)` before writing PCM, otherwise the header is overwritten. Fixed in both the recorder test path and `audio.SplitWAV`/`BuildCanonicalWAV`.
- `audio.record.start` params `{maxDurationMs?, deviceId?}`: omitted → 30000; `0` → manual; allowed `0` or `250..3600000`; errors carry `{summary, reason}`.
- `audio.ValidateWAV` runs on finalize so the UI can report WAV validity even for auto-stopped/errored sessions.

## Consequences
### Positive
- No C compiler needed; `CGO_ENABLED=0` build works.
- 2 capture devices enumerated on the dev machine (default: Iriun Webcam mic; Intel Smart Sound array).
- All recorded spikes produced valid WAV: manual 11.76 s, 5 s auto-stop 4.98 s, tray hotkey 3.56 s / 8.36 s, 30 s auto-stop 29.98 s (936.9 KB) — all `wavValid=true`.
- RMS level events (throttled) flow via `audio.level` core events for a waveform UI.

### Negative / trade-offs
- Shared-mode WASAPI autoconvert depends on the device's supported mix formats; near-silent default device reported RMS ~0 in spikes (device characteristic, not a capture bug).
- WAV files grow at 32 kB/s; no silence trimming or segmentation in Phase 0 (chunking is a separate `audio.SplitWAV` step).
- Non-Windows platforms are stubbed out; Linux/macOS support would need a backend (malgo/cgo or similar) later.

## Verification
- `go test ./internal/audio/` passes: recorder WAV validity, auto-stop finalize, device selection/errors, `ValidateWAV` rejection of bad files, chunk split with 400 ms overlap, tiny-tail merge, bad-option rejection, WER/dedupe.
- In-app: hotkey trigger→recording-start UI latency 18 ms; recording durations match requested max within measurement tolerance.
