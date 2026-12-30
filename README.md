# AINote

AINote is a Windows 11-first desktop voice-notes app built with **NeutralinoJS 6.11.0 + React 19 + TypeScript + Vite** and a pure-Go extension (`ainote-core`, `CGO_ENABLED=0`).

## Stack

- **Renderer:** NeutralinoJS 6.11.0, React 19, TypeScript, Vite
- **Styling:** Tailwind CSS
- **State:** Zustand
- **Editor:** TipTap (ProseMirror)
- **Core extension:** Go 1.27.5, pure Go (`CGO_ENABLED=0`), Windows GUI subsystem
- **Audio:** pure-Go WASAPI (`gen2brain/wasapi`) → 16 kHz mono PCM16 WAV
- **Keychain:** Windows Credential Manager (`zalando/go-keyring`)
- **Testing:** Vitest + Testing Library (UI), Go `testing` (core), Playwright (e2e smoke)

## Prerequisites

- **Node.js** v20+ and `npm` (use `npm.cmd` on Windows because PowerShell's execution policy blocks `npm.ps1`)
- **Go** 1.24+ (add `go.exe` to PATH, or it will be resolved from `%LOCALAPPDATA%\Programs\Go\bin\go.exe`)
- **Neutralino binaries** are committed to `bin/` (checked in for offline builds)

## Setup

```powershell
# 1. Install Node.js dependencies
npm.cmd install

# 2. Build the Go core extension + spike CLI
npm.cmd run build:core

# 3. Build the UI into resources/
npm.cmd run build:ui

# 4. Run the app (dev, with inspector disabled in builds)
$env:WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS='--remote-debugging-port=9223'
npm.cmd run neu -- run --disable-auto-reload
```

> Remove the `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS` env var after the dev session.

## npm scripts

| Script | Purpose |
|---|---|
| `npm.cmd run dev:ui` | Vite dev server for the UI |
| `npm.cmd run build:ui` | TypeScript check + Vite build into `resources/` |
| `npm.cmd run build:core` | Build Go core extension (`extensions/ainote-core/ainote-core.exe`) + spike CLI (`bin/ainote-spike.exe`) |
| `npm.cmd run build` | Full build: UI + core |
| `npm.cmd run neu` | Run Neutralino CLI |
| `npm.cmd run spike:core` | Run Phase 0 Go spikes (keychain, mic, hotkey, providers) |
| `npm.cmd run test` | Run UI unit tests (Vitest) |
| `npm.cmd run test:e2e` | Run Playwright smoke tests |

## Build scripts

| Script | Purpose |
|---|---|
| `scripts\build-core.ps1` | Build Go core extension + spike CLI |
| `scripts\package-beta.ps1` | Package a beta ZIP (AINote-win64.zip) for testers |

Run `.\scripts\package-beta.ps1` to produce `AINote-<version>-win64.zip` containing `AINote.exe`, `resources.neu`, `extensions/ainote-core/ainote-core.exe`, and `README.md`.

## Project layout

```
src/              React renderer (Vite -> resources/)
core/             Go extension (ainote-core) + spike CLI
scripts/          build-core.ps1, package-beta.ps1, build-ui helpers, make-icons.ps1, cdp.mjs
bin/              Neutralino binaries (committed)
extensions/       Built Go extension output (gitignored)
resources/        Built UI output (gitignored)
artifacts/        Phase 0/1 spike artifacts and logs (gitignored)
docs/adr/         Architecture decision records
.env              Local API keys for live provider spikes (gitignored, never committed)
```

## Provider keys (BYOM)

AINote never bundles or proxies API keys. Set test keys in your own shell before running live provider checks:

```powershell
$env:GROQ_API_KEY="..."
$env:OPENROUTER_API_KEY="..."
.\bin\ainote-spike.exe live -providers groq,openrouter
```

Keys are read from environment variables only, never written to logs, SQLite, or the UI.

## Phase status

See `IMPLEMENTATION_PLAN.md` for the phased plan and exit gates. `docs/adr/` contains architecture decision records.
