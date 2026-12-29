# ADR 0003 — Phase 0 findings: go/no-go for Phase 1A

## Status
Accepted — conditional go (blocked only on user-supplied test keys for live provider checks)

## Measured results (latest build, Windows 11 Pro 10.0.26300, i7-10810U, single 1920×1080 @ 96 dpi)

### Core / IPC (verified end-to-end in-app)
- Extension handshake + request/response: OK. Ping round-trip 3–4 ms. Core exits promptly on tray Quit (~0.6 s for both `neutralino-win_x64.exe` and `ainote-core.exe`). UI `location.reload()` reconnects to the same core PID with tray reinstalled.
- `app.broadcast` + `window.center` in `nativeAllowList`: required; IPC rejected-call logging added (`native call rejected id=... code=...`).

### Window / tray / hotkeys (verified)
- Borderless + transparent window, `exitProcessOnClose: false`, `useSavedState: false`; `windowClose` hides to tray.
- Tray menu (WM_COMMAND ids 1000–1004): Show, toggle-dictation, new-note, pin, quit — all work via `PostMessage(hwnd, 0x0111, id, 0)`.
- Native topmost (`WS_EX_TOPMOST` 0x8) pin on/off; UI `aria-pressed` reflects state.
- Mode sizes exact (client rect == innerWidth/innerHeight): Pill 360×72, Floating note 460×720, Studio 960×680 (`resizable: false` + `setWindowClientSize`).
- `AllowSetForegroundWindow(ASFW_ANY)` on each hotkey trigger so `window.show()/focus()` takes foreground for `newNote`; `toggleDictation` does not show the window.
- Ctrl+Alt+N while hidden → visible + foreground (`foregroundIsSelf: true`). Ctrl+Alt+Space while hidden → record, window stays hidden.

### Microphone capture (verified)
- Pure-Go WASAPI (`gen2brain/wasapi v0.1.1`), 16 kHz mono PCM16, 2 devices listed.
- WAV valid on every session: manual 11.76 s, 5 s auto-stop 4.98 s, tray hotkey 3.56 s / 8.36 s, 30 s auto-stop 29.98 s (936.9 KB).
- Hotkey trigger → recording-start UI latency: 18 ms.

### Keychain (verified)
- Windows Credential Manager self-test: OK, 17 ms (384-char Unicode + 512-char values). No keys in logs (`core.log` scan: bearer=0, knownKey=0). `.tmp/auth_info.json` is Neutralino's (gitignored, never logged by core).

### Provider smoke (no keys configured — reachability only)
All 8 endpoints reachable; unauthenticated results as expected:
| Provider | Reachable | OK (no key) | HTTP | Latency ms |
|---|---|---|---|---|
| Groq | yes | no | 401 | 411 |
| OpenRouter | yes | yes | 200 | 348 (491 models) |
| NVIDIA | yes | yes | 200 | 838 (33 models) |
| OpenAI | yes | no | 401 | 685 |
| Gemini | yes | no | 403 | 903 |
| Anthropic | yes | no | 401 | 574 |
| ElevenLabs | yes | no | 404 | 654 |
| Deepgram | yes | yes | 200 | 1531 |

OpenRouter STT catalog: 40 models incl. `openai/whisper-large-v3-turbo`, `openai/whisper-large-v3`, `openai/whisper-1`, NVIDIA Nemotron transcribe, Mistral Voxtral, Cohere Transcribe. TTS catalog: 56 models incl. Gemini 2.5 Flash TTS, ElevenLabs, Deepgram Aura/Flux, Mistral Voxtral TTS.

### Chunk / WAV feasibility (verified, no keys)
- `audio.SplitWAV` + `audio.MergeOverlap` / `MergeOverlaps` unit-tested: forced cuts with 400 ms overlap, tiny-tail merge (<250 ms folded into previous chunk), canonical 16 kHz mono PCM16 headers, every chunk `ValidateWAV` passes, overlap bytes match source tail.
- `audio.DecodePCM16WAV` / `CanonicalizePCM16WAV` / `BuildCanonicalWAV` unit-tested: resample 24 kHz/48 kHz → 16 kHz, downmix stereo → mono, reject 8-bit/3-channel/garbage.
- Long-capture prototype (`spike live -long-capture 30-60`) added for P0-08; needs no keys.

## Live provider end-to-end (P0-07 / P0-08 gating items) — NOT yet run
The live harness (`ainote-spike.exe live`) is implemented: chat (OpenAI/Anthropic style, SSE streaming + first-text latency), STT (Groq/OpenAI multipart, OpenRouter base64 JSON, ElevenLabs multipart, Deepgram raw WAV), TTS (Groq/OpenAI/OpenRouter `wav`, ElevenLabs mp3, Deepgram), chunked STT prototype with forced cuts + 400 ms overlap + dedupe, WER vs reference text, env-gated skips, JSON artifact output, no key logging.

It cannot run until the user exports test API keys. Minimum for the exit gate: **Groq + OpenRouter**. Optionally NVIDIA/OpenAI. Keys must be set by the user in their own shell (`$env:GROQ_API_KEY=...`, `$env:OPENROUTER_API_KEY=...`), never pasted into chat, then `npm.cmd run spike:core` (unchanged) plus `.\bin\ainote-spike.exe live -providers groq,openrouter`.

## Exit gate assessment
| Gate item | Status |
|---|---|
| Go extension handshake + request/response; exits on app exit | ✅ Verified |
| Global hotkey fires while app hidden | ✅ Verified (Ctrl+Alt+Space/N) |
| Microphone capture works (pure Go) | ✅ Verified (WASAPI, valid WAV) |
| ≥ Groq dictation + OpenRouter chat end-to-end, no key leakage | ⏳ Harness built; needs user keys to execute |
| No Rust/Electron/bundled local engine | ✅ Pure Go only |

## Go/no-go for Phase 1A
**Conditional GO.** Every native assumption (IPC, window/tray, hotkeys, WASAPI capture → valid WAV, keychain) is proven. The only unmet gate item is the live provider end-to-end check, which is blocked solely on the user providing test API keys (Groq + OpenRouter minimum). No architectural blocker; no fallback needed. Proceed to Phase 1A once the user runs the live harness with keys and confirms Groq dictation + OpenRouter chat work end-to-end with no key leakage.
