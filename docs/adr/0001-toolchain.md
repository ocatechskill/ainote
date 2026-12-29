# ADR 0001 — Toolchain: NeutralinoJS + React + TypeScript + Vite with a pure-Go `ainote-core` extension

## Status
Accepted (Phase 0 verified)

## Context
AINote is a Windows 11-first desktop voice-notes app. Phase 0 had to prove the riskiest native assumptions before committing to the full UI build: Go ↔ Neutralino extension IPC, borderless/floating/tray windows, global hotkeys, pure-Go microphone capture → WAV, OS keychain, and provider reachability/latency.

The stack was fixed up front:
- NeutralinoJS 6.11.0 (desktop host), React 19 + TypeScript + Vite (renderer)
- Go 1.27.5 (`ainote-core`) as a Neutralino extension, `CGO_ENABLED=0`, Windows GUI subsystem
- Windows 11 x64 first; no Rust/Electron; no gcc/cmake/rustc/cargo on the build machine
- Local AI is optional only; never bundle or download a model engine
- BYOM: user supplies API key, model ID, optional base URL; keys never reach the UI or logs

## Decision
- NeutralinoJS extension over `stdin` handshake + WebSocket (`coder/websocket`). The extension reads `core.request` from Neutralino and replies via `app.broadcast` on `core.response`. `exitProcessOnClose: false` so `windowClose` hides to tray instead of killing the process.
- Go extension built as `windowsgui` (no console flash); Neutralino still hands it stdin/stdout pipes.
- Frontend built by Vite into `resources/` (`base: './'`, `outDir: 'resources'`, `emptyOutDir: true`); launched via `neu run --disable-auto-reload`.
- Native API allowlist limited to what the core actually needs: `app.broadcast` and `window.center` were added to `nativeAllowList` (core fix for IPC + mode re-centre).
- `npm.cmd` used throughout because PowerShell's execution policy blocks `npm.ps1`.

## Consequences
### Positive
- Pure-Go build verified: `CGO_ENABLED=0 go build ./cmd/ainote-core` and `./cmd/spike` produce working `.exe`s with no MSVC/MinGW required.
- Extension handshake + request/response work reliably; core exits promptly on app exit; UI `location.reload()` reconnects to the same core PID with tray reinstalled.
- IPC round-trip ping measured 3–4 ms.
- Small dependency surface (~5 direct Go modules).

### Negative / trade-offs
- Neutralino builder writes auth info to `.tmp/auth_info.json` (gitignored, never logged).
- Neutralino `window.setSize` with `resizable: true` re-adds `WS_THICKFRAME` on borderless windows, shrinking the client area (~14 px per dimension at 100% DPI). Mitigation: `resizable: false` + a `setWindowClientSize` helper that measures `innerWidth/innerHeight` after a resize event + 2 rAF (verified exact for Pill 360×72, Floating 460×720, Studio 960×680).
- Cross-compile to Linux fails only in `internal/hotkeys` (Windows-only constants); not blocking for Phase 0.

## Verification
- `go vet ./...` clean; `go test ./...` passes (incl. audio recorder + WAV/chunk tests).
- In-app: core online (ping 3–4 ms), 2 capture devices listed, tray installed, all 3 mode switches exact sizes, hide→tray Show works, tray toggle-dictation/new-note/pin/quit all work, window reload reconnects to same core PID.
