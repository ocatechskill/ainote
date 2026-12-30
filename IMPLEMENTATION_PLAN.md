# AINote — Full Implementation Plan

**Status:** Planned — implementation not started  
**Last updated:** 2026-12-29  
**Target:** Windows 11 x64 first (architecture kept cross-platform-ready)  
**Working name:** AINote

---

## 1. Locked Decisions

| Area | Decision |
|---|---|
| Desktop shell | NeutralinoJS |
| Frontend | React + TypeScript + Vite |
| Native core | Go (`ainote-core`), running as a Neutralino extension |
| Rust | Not used; no Rust/MSVC toolchain needed |
| AI access model | BYOM — user supplies API key, model ID and optional base URL |
| Local AI | No bundled, downloaded or managed local model engines. Optional external OpenAI-compatible endpoint (Ollama, LM Studio, llama.cpp, etc.) may be added manually as a Custom provider |
| Priority providers | 1. Groq, 2. OpenRouter, 3. NVIDIA |
| Paid providers | OpenAI, Google Gemini, Anthropic Claude, ElevenLabs, Deepgram |
| Custom providers | Any OpenAI-compatible endpoint; HTTP allowed only for localhost |
| Floating UX | Single adaptive window with Pill, Floating Note and Studio modes; tray; global hotkeys |
| Storage | Local SQLite + FTS5; audio files in app data; keys in OS keychain |
| Offline behavior | Notes, search, cached audio and exports work offline. Dictation, TTS and AI actions require a reachable configured provider |

### V1 Goals

- Floating voice-first note capture with global hotkey, chunked near-real-time dictation and true streaming dictation where a provider supports it.
- Notes that work without any provider configured.
- Audio file → text, text → audio, and AI editing actions (polish, summarize, action items, continue, translate).
- BYOM provider setup for Groq, OpenRouter, NVIDIA, OpenAI, Gemini, Claude, ElevenLabs, Deepgram and Custom.
- No hidden providers, no bundled keys, no automatic upload to unselected providers.

### Non-Goals for V1

- macOS/Linux public releases (code stays portable, shipped later).
- Local model downloads, bundled inference engines, model managers, GPU setup.
- Accounts, cloud sync, collaboration, mobile apps.
- Meeting/system-audio capture, speaker diarization, voice commands.
- Cross-note Q&A/RAG, semantic search, automatic prompt optimization.

---

## 2. Environment & Prerequisites

Checked on 2026-12-29:

| Item | Status | Plan |
|---|---|---|
| OS | Windows 11 Pro x64 | Primary development and release target |
| Hardware | i7-10810U, 15.8 GB RAM, ~372 GB free | Sufficient for UI + Go builds; no local inference planned |
| Node.js | v26.13.0 installed | Use for Vite/React/Neutralino CLI and UI tests |
| npm | Installed, but PowerShell blocks `npm.ps1` | Use `npm.cmd ...` or run from cmd; do not change machine policy unless needed |
| Go | Not installed | Install current stable Go (1.27.x observed; >=1.24 needed by hotkey library). Installer ≈ 63 MB |
| Rust / MSVC / CMake / Clang | Not installed | Not required |
| Python | 3.15.2 present | Not part of the runtime |
| Git | Repo not initialized | Initialize at start of Phase 1A with `.gitignore` |
| Neutralino CLI | Not installed | Add as npm dev dependency (`neu`) and run `neu update` |
| WebView2 Runtime | Present on Windows 11 | Add installer prerequisite check; fallback to bootstrapper if missing |
| Code-signing certificate | Not available yet | Required before public release; budget lead time |

**Go install footprint:** ~63 MB installer; no Visual Studio. End users never install Go.

**Optional cgo fallback:** if pure-Go microphone capture fails Phase 0, `malgo` needs a C compiler (MinGW-w64 GCC) on Windows. That is still much lighter than the Rust + MSVC stack, and only the Go build machine needs it.

---

## 3. System Architecture

```text
┌──────────────────────────────────────────────────────────────┐
│ React + TypeScript UI (Neutralino WebView2)                  │
│                                                              │
│  Floating modes: Pill · Floating Note · Studio               │
│  TipTap notes · dictation UI · AI panel · settings/onboarding│
│  Typed CoreBridge (requests, events, chunked asset reads)    │
└─────────────────────────────┬────────────────────────────────┘
                              │ Neutralino extension IPC
                              │ JSON requests/responses/events
┌─────────────────────────────▼────────────────────────────────┐
│ ainote-core — Go extension (single .exe, no console window)  │
│                                                              │
│  IPC router · global hotkeys · recorder (WASAPI) · WAV/VAD   │
│  SQLite (migrations, FTS5) · OS keychain · model catalogs    │
│  Provider adapters: chat · STT (batch/chunked + streaming)   │
│                     TTS · TTS cache · export/file writer     │
│                                                              │
│  Outbound HTTPS/WSS only — no listening network port         │
└──────────────────────────────────────────────────────────────┘
```

**Neutralino owns:** window chrome/modes, always-on-top, transparency, dragging, tray icon/menu, native open/save dialogs, notifications, app shell lifecycle.

**Go core owns:** extension handshake and IPC, global hotkeys, microphone capture/chunking, recording persistence, SQLite, keychain, provider HTTP/WebSocket calls, streaming jobs, TTS caching, exports, crash-recovery metadata, logging.

**React owns:** rendering, notes state, editor, floating UI, provider settings UI, onboarding, job progress display, applying AI results to the editor.

### Technology Choices

| Layer | Choice |
|---|---|
| UI | React + TypeScript + Vite; Zustand; TipTap (ProseMirror); Tailwind CSS or CSS variables + small primitives; Radix primitives where accessible dialogs/menus are needed |
| Editor | TipTap with StarterKit, task lists, links; custom dictation paragraph attribute; JSON is canonical, plain text derived; Markdown serialized for export |
| UI tests | Vitest + Testing Library + Playwright (mock CoreBridge for browser E2E) |
| Core | Go; standard `net/http`, `context`, `log/slog`, `database/sql` |
| WebSocket client | `github.com/coder/websocket` (pin in Phase 0) |
| SQLite | `modernc.org/sqlite` (pure Go, no cgo) |
| Keychain | `github.com/zalando/go-keyring` (Windows Credential Manager; macOS Keychain; Linux Secret Service) |
| Global hotkeys | `golang.design/x/hotkey` (Windows/macOS/X11; no Wayland guarantee) |
| Audio capture | Primary: pure-Go WASAPI (`github.com/gen2brain/wasapi`, validate in Phase 0). Fallback: `github.com/gen2brain/malgo` (cgo; MinGW/GCC) |
| Audio format | WAV PCM 16 kHz mono, 16-bit for capture/chunks; no audio decoding/transcoding in V1A |
| IDs | UUID (e.g. `github.com/google/uuid`) |

### Repository Layout

```text
ainote/
├─ IMPLEMENTATION_PLAN.md
├─ package.json
├─ neutralino.config.json
├─ vite.config.ts
├─ tsconfig.json
├─ index.html
├─ src/
│  ├─ main.tsx
│  ├─ App.tsx
│  ├─ app/                     window frame, mode layout, bootstrap, tray/hotkey controllers
│  ├─ features/
│  │  ├─ notes/                editor, library, search, export, dictation paragraph
│  │  ├─ dictation/            recorder controls, pill, waveform, live transcript
│  │  ├─ transcription/        import audio flow, progress, recovery
│  │  ├─ tts/                  player, voices, export
│  │  ├─ ai/                   action toolbar, streaming result panel
│  │  ├─ providers/            setup, test, models, routing
│  │  ├─ settings/
│  │  └─ onboarding/
│  ├─ lib/core-bridge/         client, event bus, errors, generated types
│  ├─ stores/                  Zustand stores
│  ├─ components/ui/           shared primitives
│  └─ styles/
├─ core/
│  ├─ go.mod
│  ├─ cmd/ainote-core/main.go
│  └─ internal/
│     ├─ extension/            handshake, WS client, RPC router, broadcast writer
│     ├─ ipc/                  envelope, error codes, request dispatch
│     ├─ hotkeys/
│     ├─ audio/                devices, WASAPI capture, WAV, level meter, VAD
│     ├─ recorder/             dictation session manager, chunk scheduler
│     ├─ store/                SQLite, migrations, repositories
│     ├─ secrets/              keychain wrapper
│     ├─ providers/            registry, capabilities, catalogs, HTTP helpers
│     │  ├─ openaichat/        generic OpenAI-compatible chat (SSE)
│     │  ├─ groq/ openrouter/ openai/ custom/
│     │  ├─ anthropic/ gemini/ elevenlabs/ deepgram/
│     │  ├─ stt/               batch + streaming adapters
│     │  └─ tts/               adapters, cache, export
│     ├─ ai/                   action prompts and runners
│     ├─ export/               notes, audio, diagnostics
│     ├─ paths/                app data/cache/log directories
│     └─ logging/              slog setup, rotation, redaction
├─ extensions/ainote-core/     built Go binary copied here (generated, gitignored)
├─ resources/                  built UI output + icons (generated, gitignored except static icons)
├─ assets/                     source icons, tray icons, installer assets
├─ scripts/                    build-core, build-ui, package-win, live-smoke helpers
├─ tests/                      UI E2E, fixtures, provider mock helpers
└─ docs/
   ├─ adr/                     architecture decision records
   └─ qa/                      manual test matrices, release checklists
```

### 3.1 Neutralino ↔ Go Integration

Go is not embedded in Neutralino. It runs as a Neutralino extension process and speaks Neutralino's local WebSocket IPC.

1. Neutralino starts each extension configured in `neutralino.config.json` as a child process.
2. Neutralino writes one JSON object to the extension's **stdin**:
   `{ "nlPort": "...", "nlToken": "...", "nlConnectToken": "...", "nlExtensionId": "com.ainote.core" }`
3. Go reads stdin once, then connects to:
   `ws://localhost:{nlPort}?extensionId={nlExtensionId}&connectToken={nlConnectToken}`
4. React sends requests with:
   `Neutralino.extensions.dispatch("com.ainote.core", "core.request", envelope)`
5. Go replies by calling the native method `app.broadcast` over the same WS, emitting two event names:
   - `core.response` — `{ id, ok, result?, error? }`
   - `core.event` — `{ event, payload }` for async streams such as partial transcripts and AI deltas.
6. React registers `Neutralino.events.on("core.response", ...)` and `Neutralino.events.on("core.event", ...)`.
7. When Neutralino exits, the extension WS closes. Go exits its process when the WS closes; a parent watchdog is added for safety because Neutralino does not kill extension processes itself.

**Config target (draft):**

```json
{
  "enableExtensions": true,
  "tokenSecurity": "one-time",
  "extensions": [
    {
      "id": "com.ainote.core",
      "commandWindows": "${NL_PATH}/extensions/ainote-core/ainote-core.exe",
      "commandLinux": "${NL_PATH}/extensions/ainote-core/ainote-core",
      "commandDarwin": "${NL_PATH}/extensions/ainote-core/ainote-core"
    }
  ]
}
```

**Implementation notes:**

- Build the Go binary with `-ldflags "-s -w -H=windowsgui"` so no console window flashes.
- Go must not log `nlToken` or `nlConnectToken`.
- Only one writer goroutine should write to the WebSocket; broadcast events and responses are queued.
- Long operations (file transcription, TTS, chat streaming) run in goroutines and are identified by `jobId`; requests never block the WS read loop.
- SQLite writes are serialized (single writer connection or mutex).
- `neu build` produces the Neutralino app binaries and `resources.neu`; it does not replace our packaging step. The Windows installer must copy `ainote-core.exe` to `extensions/ainote-core/` alongside the app.
- In development, `scripts/build-core` compiles Go directly into `extensions/ainote-core/`; release builds use a clean output directory.

### 3.2 IPC Contract

All messages are versioned with `v: 1`. TypeScript types are generated from Go structs (or checked in as a shared JSON schema) and validated at the bridge boundary.

**Request envelope (UI → Go):**

```json
{ "v": 1, "id": "uuid", "method": "notes.update", "params": { } }
```

**Response (Go → UI, event `core.response`):**

```json
{ "id": "uuid", "ok": true, "result": { } }
{ "id": "uuid", "ok": false, "error": { "code": "E_CONFLICT", "message": "Note changed", "details": null } }
```

**Async event (Go → UI, event `core.event`):**

```json
{ "event": "dictation.final", "payload": { "sessionId": "...", "chunkIndex": 2, "text": "..." } }
```

**Methods (initial set):**

| Area | Methods |
|---|---|
| App | `app.ping`, `app.info` |
| Notes | `notes.list`, `notes.get`, `notes.create`, `notes.update`, `notes.delete`, `notes.search`, `notes.export` |
| Providers | `providers.catalog`, `providers.list`, `providers.save`, `providers.remove`, `providers.setKey`, `providers.deleteKey`, `providers.test`, `providers.models`, `providers.voices`, `providers.getRouting`, `providers.setRouting` |
| Settings/hotkeys | `settings.get`, `settings.set`, `hotkeys.get`, `hotkeys.set` |
| Audio & dictation | `audio.devices`, `audio.level.subscribe` (or event opt-in), `dictation.start`, `dictation.stop`, `dictation.cancel` |
| File transcription | `transcribe.file`, `jobs.get`, `jobs.cancel` |
| TTS & assets | `tts.synthesize`, `assets.stat`, `assets.readChunk`, `assets.export`, `assets.delete`, `tts.cancel` |
| AI actions | `ai.run`, `ai.cancel` |
| Recovery/diagnostics | `recovery.list`, `recovery.resolve`, `diagnostics.export` |

**Async events (initial set):**

| Event | Payload summary |
|---|---|
| `dictation.state` | `sessionId`, `state` (`starting`, `listening`, `stopping`, `finalizing`, `idle`, `error`), `mode` (`chunked`/`streaming`), `providerId`, `modelId` |
| `audio.level` | `rms` / normalized level, throttled (~15 Hz) while listening |
| `dictation.partial` | `sessionId`, `text`, `chunkIndex` or streaming segment (streaming mode only) |
| `dictation.final` | `sessionId`, `chunkIndex`, `text`, `startMs`, `endMs`, `segmentId` |
| `dictation.error` | `sessionId`, `error`, `audioPreserved: true` |
| `job.progress` | `jobId`, `kind`, `completed`, `total`, `stage`, `message` |
| `ai.delta` | `jobId`, `text` |
| `ai.done` | `jobId`, `text`, `usage?` |
| `ai.error` | `jobId`, `error` |
| `tts.progress` | `jobId`, `stage` |
| `provider.status` | `providerId`, `state`, optional `error` |
| `hotkey.triggered` | `action` (`toggleDictation`, `newNote`), `at` |
| `recovery.found` | list summary or increment |

**Error codes (normalized):**

`E_BAD_REQUEST`, `E_NOT_FOUND`, `E_CONFLICT`, `E_NO_PROVIDER`, `E_NO_KEY`, `E_KEYCHAIN`, `E_UNSUPPORTED`, `E_HOTKEY_CONFLICT`, `E_MIC_UNAVAILABLE`, `E_MIC_PERMISSION`, `E_AUTH`, `E_RATE_LIMIT`, `E_QUOTA`, `E_PROVIDER_UNAVAILABLE`, `E_TIMEOUT`, `E_FILE_TOO_LARGE`, `E_UNSUPPORTED_FORMAT`, `E_CANCELLED`, `E_DECODE`, `E_INTERNAL`.

Every provider failure is mapped to one of these codes in Go; React never displays raw HTTP bodies without sanitizing.

### 3.3 Concurrency & Process Model (Go)

- **Main/WS loop:** reads incoming dispatch messages; routes each to a handler in a goroutine; serializes all outgoing sends through a writer queue.
- **Recorder goroutine:** reads PCM frames from WASAPI, computes level, updates VAD, writes WAV, emits chunks.
- **Chunk scheduler:** bounded concurrency (start with 2 in-flight STT requests), ordered commit, retry with backoff, cancel on stop/discard.
- **Streaming STT session:** single WS to provider for Deepgram; reads partial/final events; forwards PCM frames.
- **Job manager:** map of active jobs with context cancellation for file transcription, TTS and AI actions.
- **SQLite:** serialized writes; reads use the same connection for simplicity in V1.
- **Startup:** initialize paths/logging, open DB/migrate, detect unfinished recordings, register hotkeys, connect WS, load settings.

---

## 4. Data, Storage, Security

### 4.1 Local Paths (Windows)

| Purpose | Path |
|---|---|
| Database | `%APPDATA%\AINote\ainote.db` |
| Recordings/imports | `%APPDATA%\AINote\recordings\YYYY\MM\<recording-id>.wav` (or original imported file) |
| TTS cache | `%LOCALAPPDATA%\AINote\cache\tts\<sha256>.<ext>` |
| Logs | `%LOCALAPPDATA%\AINote\logs\core.log` (rotate 5 MB × 3) |
| Temp | `%LOCALAPPDATA%\AINote\tmp\` (cleaned at startup) |
| Install dir | `%LOCALAPPDATA%\Programs\AINote\` (per-user installer) |

No data is written under the installed app directory or `NL_PATH`.

### 4.2 SQLite Schema (v1)

Migrations tracked in `schema_migrations`. WAL mode; `foreign_keys=ON`.

| Table | Key columns |
|---|---|
| `notes` | `id TEXT PK`, `title`, `doc_json`, `plain_text`, `rev INTEGER`, `pinned`, `archived_at`, `deleted_at`, `language`, `created_at`, `updated_at` |
| `recordings` | `id TEXT PK`, `note_id`, `kind` (`mic`, `import`), `file_path`, `mime`, `bytes`, `duration_ms`, `sample_rate`, `channels`, `status` (`recording`, `transcribing`, `ready`, `failed`), `provider_id`, `model_id`, `language`, `error`, `created_at`, `ended_at` |
| `transcripts` | `id TEXT PK`, `recording_id`, `note_id`, `provider_id`, `model_id`, `language`, `status`, `created_at` |
| `transcript_segments` | `id TEXT PK`, `transcript_id`, `seq`, `start_ms`, `end_ms`, `text`, `is_final`, `source` (`chunked`, `streaming`, `batch`), `created_at` |
| `notes_fts` | FTS5 virtual table over note title + plain text, keyed by `note_id` (maintained by application on save/delete) |
| `provider_configs` | `id TEXT PK`, `kind` (adapter kind), `label`, `base_url`, `enabled`, `created_at`, `updated_at`; no secrets |
| `task_routing` | `task TEXT PK` (`chat`, `file_stt`, `live_stt`, `tts`), `provider_id`, `model_id`, `voice_id`, `options_json` |
| `tts_assets` | `id TEXT PK`, `cache_key` UNIQUE, `provider_id`, `model_id`, `voice_id`, `mime`, `file_path`, `bytes`, `duration_ms`, `created_at`, `last_used_at` |
| `settings` | `key TEXT PK`, `value TEXT` (JSON) |
| `providers_catalog_cache` | `provider_kind`, `fetched_at`, `payload_json` (optional model/voice caches) |

Notes on data:

- `doc_json` is TipTap JSON; `plain_text` is derived by the UI on save and used for search/export fallback. Core never interprets TipTap JSON.
- `notes.update` requires `baseRev`; mismatch returns `E_CONFLICT` with current `rev`; UI reloads or prompts (single-window app should rarely conflict).
- Raw transcripts are immutable; AI edits change note content only, not transcript rows.
- Deleting a note moves it to trash (`deleted_at`); permanent delete removes its recordings only after confirmation, unless "keep audio" semantics are added later.

### 4.3 Audio Storage

- V1 stores 16 kHz mono 16-bit PCM WAV. Size ≈ 1.92 MB/min (≈ 115 MB/hour). Show this in settings; provide per-note "delete recording audio" and a retention setting (Phase 2).
- Imported files are copied or referenced? **Copy** into app data before transcription so the user can move/delete the original safely; expose original filename in metadata.
- TTS cache key = SHA-256 over normalized text + provider + model + voice + format + speed. LRU cleanup over a configurable cap (e.g. 500 MB) in Phase 2; manual clear cache in settings.

### 4.4 Secrets & Security Baseline

- API keys are stored only via Go core → OS keychain, service `com.ainote.app`, username = provider config id.
- SQLite stores only `has_key`/`key_hint` (last 4) metadata; the full key is never written to DB, logs, exports, diagnostics, or frontend state after submission.
- React sends a key once to `providers.setKey`; subsequent reads return only metadata. Settings input shows masked placeholder; never echo the key.
- Neutralino config: `tokenSecurity: "one-time"`; `enableServer` true; inspector disabled in release; `nativeAllowList` limited to required methods:
  `app.exit`, `computer.getDisplays`, `events.on`, `events.off`, `extensions.dispatch`, `extensions.getStats`, `window.setTitle`, `window.setSize`, `window.getSize`, `window.getPosition`, `window.move`, `window.show`, `window.hide`, `window.focus`, `window.minimize`, `window.setAlwaysOnTop`, `window.setBorderless`, `window.setDraggableRegion`, `window.unsetDraggableRegion`, `window.beginDrag`, `window.setIcon`, `os.setTray`, `os.showOpenDialog`, `os.showSaveDialog`, `os.showNotification`, `os.open`.
  Final list is verified in 1A; no `os.execCommand`, `os.spawnProcess`, or unrestricted filesystem APIs.
- Production CSP in `index.html`: `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; font-src 'self' data:; connect-src 'self' ws://localhost:* ws://127.0.0.1:*; object-src 'none'; base-uri 'none'; frame-src 'none'`. Validate against Vite/Neutralino/TipTap needs in 1A; tighten where possible.
- External links only via allowlisted `http/https` `os.open`; AI output rendered as text/Markdown (no raw HTML), TipTap link protocol validation.
- Provider base URLs: HTTPS required; HTTP permitted only for `localhost`, `127.0.0.1`, `::1` (for local servers). No automatic redirect to non-HTTPS; cap response sizes.
- No hidden fallback routing. Audio/text is sent only to the provider selected for that task, and the UI shows the active provider name/section while recording and before AI/TTS calls.

### 4.5 Logging & Diagnostics

- Go uses `log/slog` to a rotating file; UI logs errors to console (dev only).
- Log request IDs, provider IDs, status codes, durations, error codes; never log authorization headers, API keys, request/response bodies, transcripts, or raw audio.
- A shared redaction helper wraps error strings before logging; tests assert a fake key pattern never appears.
- `diagnostics.export` (Phase 2) writes a zip containing redacted logs, app/core versions, OS info, provider/config metadata (no keys, notes, transcripts, audio) after user selects a path.

---

## 5. Provider Platform

### 5.1 Provider Lineup & Capabilities

Tiers are descriptive only; quotas/pricing may change. All access is BYOM.

| Provider | Tier | Phase | Chat | STT | TTS | Native streaming STT | Notes |
|---|---|---|---|---|---|---|---|
| **Groq** | Free-tier/freemium | 1A | Yes | Yes, batch/chunked | Yes | No | OpenAI-compatible base `https://api.groq.com/openai/v1`; multipart `/audio/transcriptions`; `/audio/speech`; chunked dictation default |
| **OpenRouter** | Free-tier/freemium | 1A | Yes | Yes, batch/chunked | Yes | No | Base `https://openrouter.ai/api/v1`; STT is base64 JSON `/audio/transcriptions` (not multipart) + STT model catalog `/audio/transcriptions/models`; TTS `/audio/speech` and `/audio/speech/models`; chat `/chat/completions`; `/models` |
| **NVIDIA** | Free dev/paid | 1A | Yes | No | No | No | Base `https://integrate.api.nvidia.com/v1`; chat `/chat/completions`; public model catalog currently LLM-only; shown only for AI actions |
| **OpenAI** | Paid | 1A | Yes | Yes, batch/chunked | Yes | Realtime — Phase 3 | Base `https://api.openai.com/v1`; chat, multipart STT, `/audio/speech`; STT/TTS work in 1A without Realtime |
| **Google Gemini** | Paid | 1B | Yes | Yes, batch/chunked via native audio input | Yes, native TTS | Live API — Phase 3 | Chat via OpenAI-compatible `https://generativelanguage.googleapis.com/v1beta/openai/`; native `v1beta` for TTS and audio transcription; dedicated adapter |
| **Anthropic Claude** | Paid | 1B | Yes | No | No | No | Base `https://api.anthropic.com`; native `/v1/messages` (not OpenAI-compatible; requires `anthropic-version` header); `/v1/models`; chat-only |
| **ElevenLabs** | Paid | 1B | No | Yes, batch/chunked | Yes | Realtime STT — Phase 3 | Base `https://api.elevenlabs.io`; `/v1/speech-to-text` multipart; `/v1/text-to-speech/{voice_id}`, `/v1/voices`; `xi-api-key` header |
| **Deepgram** | Paid | 1B | No | Yes, batch + WebSocket | Yes | **Yes — first streaming provider** | Base `https://api.deepgram.com`; `/v1/listen` REST + WebSocket streaming; `/v1/speak`; STT streaming gives partial + final transcripts |
| **Custom OpenAI-compatible** | User-defined | 1A | Optional | Optional | Optional | Depends | Base URL supplied by user; presets for Ollama, LM Studio, llama.cpp server, vLLM, LocalAI, Speaches. Capabilities are declared and verified by probing; HTTP only for localhost |

**Endpoint verification:** Re-check provider docs and run live smoke tests during Phase 1A/1B; model catalogs and free-tier limits change. Do not hardcode model IDs as the only choice.

### 5.2 Adapter Architecture

- **Capability registry** in Go: each provider record declares `chat`, `stt`, `tts`, `streamingStt`, `streamingTts`, `modelDiscovery`, `voiceDiscovery`, `maxUploadBytes`, `supportedFormats`, and adapter kind. React renders task options from this registry.
- **Chat adapter:** one generic `OpenAIChatAdapter` for OpenAI-style `/chat/completions` with SSE streaming (Groq, OpenRouter, NVIDIA, OpenAI, Custom, Gemini compatible endpoint). `AnthropicAdapter` is dedicated.
- **STT adapters:** separate implementations for multipart OpenAI-style (Groq, OpenAI, Custom), OpenRouter base64 JSON, ElevenLabs multipart, Deepgram REST/WebSocket, Gemini native audio, OpenAI Realtime (Phase 3), custom. Each normalizes results to:
  `{ text, segments: [{ startMs, endMs, text }], language? }` and optionally partial events.
- **Streaming STT interface:** `Start(ctx, config) → session` with `WritePCM(frame)`, `Finalize()`, `Close()`; emits partial/final events. Dictation manager chooses streaming mode when supported, otherwise chunked mode.
- **TTS adapters:** OpenAI-style `/audio/speech` (Groq, OpenRouter, OpenAI, Custom), ElevenLabs, Deepgram `/v1/speak`, Gemini native TTS. Output is written to a cached file; MIME/extension derived from response or provider capability.
- **Model/voice discovery:** fetch provider catalogs where available; cache in SQLite with TTL; always allow manual model/voice ID entry. Provider-specific filtering rules keep chat pickers to chat models (e.g., exclude Whisper models from Groq chat list). Curated fallback lists are allowed but secondary.
- **No automatic cross-provider fallback.** Retries only for transient failures (network timeouts, 408/425/429/5xx) with exponential backoff and `Retry-After`; auth errors fail fast. Rate-limit/quota errors surface provider-specific guidance.

### 5.3 Task Routing

| Task | Eligible providers | Default behavior |
|---|---|---|
| `live_stt` (dictation) | Groq, OpenRouter, OpenAI, Gemini, ElevenLabs, Deepgram, Custom (STT-capable) | First configured STT provider; user can override per task |
| `file_stt` | Same STT set | Same as live default unless overridden |
| `tts` | Groq, OpenRouter, OpenAI, Gemini, ElevenLabs, Deepgram, Custom (TTS-capable) | First configured TTS provider |
| `chat` | Groq, OpenRouter, NVIDIA, OpenAI, Gemini, Anthropic, Custom (chat-capable) | First configured chat provider |

If no provider is configured for a task, the control is disabled with a "Set up provider" CTA. If the selected provider lacks a capability, it is not listed.

### 5.4 Realtime Strategy

**Chunked near-real-time (V1A, works with any batch STT):**

- Capture 16 kHz mono PCM. Use lightweight energy VAD plus hard limits:
  - finalize a chunk on silence (≈500–600 ms hangover) after ≥1.5 s of speech;
  - force-cut at ~8 s of continuous speech (configurable 4–12 s);
  - forced cuts include ~400 ms overlap; dedupe by trimming overlapping word prefix/suffix up to 8 words;
  - send previous final text as prompt when the provider/model supports prompts.
- Bounded scheduler: up to 2 chunks in flight; results commit strictly in chunk order.
- UI indicator: chunked mode shows an "in progress" state; text commits per completed chunk (no fake word-by-word interim). Native streaming mode adds true interim text.
- On stop: flush final chunk, wait for pending commits (UI shows "Finalizing…"), persist transcript; if a chunk fails after retries, keep successful text, persist audio, and surface retry/keep controls.

**Streaming (Phase 1B; additional providers in Phase 3):**

- Deepgram WebSocket: forward PCM frames as captured; handle `Results` interim/final, `Finalize`, `CloseStream`, keepalive; map to `dictation.partial` / `dictation.final`.
- Phase 3: ElevenLabs realtime STT, OpenAI Realtime transcription, Gemini Live.
- Reconnect once on transient drop; if still failing, preserve audio and offer retry/chunked fallback.

### 5.5 BYOM Key Handling

- Add provider → select preset → enter label/base URL if needed → paste API key → Test → choose model (or type custom ID) → save.
- Test connection uses free/cheap checks where possible: model list endpoint first; otherwise a minimal request, clearly labeled. Never loops retries on auth failures.
- Rotating/removing a key: replace or delete keychain entry; provider config remains for non-secret data.
- Keys are per provider config, not global environment variables.

---

## 6. UX Specification

### 6.1 Window Modes

Single Neutralino window, borderless, resizable within bounds, transparent CSS panel with opaque fallback, draggable custom header via `window.setDraggableRegion` with control exclusions. Persist mode + bounds; validate against `computer.getDisplays()` and clamp onto a visible display on startup.

| Mode | Approx. size | Content |
|---|---|---|
| **Pill** | 360 × 72 | Drag handle, waveform/level, timer, status dot, main Record/Stop button, provider indicator, expand button |
| **Floating Note** | 420 × 600 | Header (pin, mode switch, settings), active note title, compact editor, dictation bar, transcript button, AI quick actions, recent notes drawer |
| **Studio** | 960 × 680 | Notes sidebar with search/filters, editor center, right panel for AI result/transcript/providers when open |

- Default mode: Floating Note; pin-on-top enabled by default for Pill and Floating Note, toggle always available.
- Transparent glass look with solid fallback setting. Rounded corners, clear focus rings, high contrast.
- Close button hides to tray (setting); tray Quit actually exits. `Alt+F4` behaves per Neutralino defaults — document actual behavior after testing.

### 6.2 Tray & Global Hotkeys

Tray menu: **Show AINote**, **Start/Stop dictation**, **New note**, separator, **Pin on top** (checkbox state), **Quit**.

Hotkeys (registered by Go core; configurable in settings):
- Default: `Ctrl+Alt+Space` → toggle dictation; `Ctrl+Alt+N` → show window and create/focus new note.
- Registration failure (`E_HOTKEY_CONFLICT`) shown inline in settings and as a one-time toast; old hotkey remains registered until replacement succeeds.
- Hotkey fires → Go emits `hotkey.triggered` → React orchestrates the same flow as tray/button actions (opens window, creates note/anchor, starts or stops dictation).
- Deferred to Phase 3: push-to-talk key and pause/resume.

### 6.3 Onboarding (Provider-First)

1. **Welcome:** explain BYOM clearly — "AINote has no accounts and no bundled AI. Voice and AI features use API keys you add. Notes stay on this PC; audio/text goes only to providers you choose."
2. **Add a provider:** priority cards for Groq, OpenRouter, NVIDIA; "Add paid provider" (OpenAI, Gemini, Claude, ElevenLabs, Deepgram); "Custom OpenAI-compatible" (with local presets). Each card links to the provider's API-key page (opened via allowlisted `os.open`), takes key, runs Test, then lets user select/enter model(s). Allow "Skip for now".
3. **Task defaults:** choose live dictation, file transcription, TTS and AI writing providers/models from configured capable providers. Show validation if a task has no capable provider.
4. **Test drive:** mic check with level meter; if a dictation provider exists, run a 5-second test phrase and show result; show hotkey to use. If skipped, show a "Voice features need a provider" checklist.

Re-run onboarding from Settings. No local model download step exists.

### 6.4 Dictation Flow

1. Trigger via hotkey, Pill mic, tray, or floating button. If no active note, create "Voice note — <date/time>" and open it.
2. UI inserts an empty paragraph at the cursor with `dictationSessionId` attr and stores `anchorId`; if cursor is inside code/heading, use a new paragraph after it.
3. UI calls `dictation.start { noteId, anchorId, providerId, modelId, language? }`.
4. Go logs recording row (`status=recording`), starts capture, streams levels; UI shows listening state + active provider badge.
5. Streaming mode: `dictation.partial` updates a transient ProseMirror decoration inside the anchor paragraph (not serialized); `dictation.final` appends text to the paragraph and clears matching partial.
6. Chunked mode: UI shows an animated "transcribing" indicator in the anchor paragraph while recording; each `dictation.final` appends in chunk order.
7. Stop via hotkey/Pill/tray: UI calls `dictation.stop`; Go finalizes audio, flushes/awaits pending chunks, persists transcript + recording (`status=ready`), emits idle.
8. UI removes `dictationSessionId` attr, removes decorations, cleans empty anchor if nothing was spoken, flushes autosave. If user deleted the anchor during recording, finals are collected in a new paragraph appended at the end (or bottom of note) on first result.
9. Errors: mic unavailable, auth failure, rate limit, network loss. Audio is preserved; show actionable message ("Keep audio", "Retry" where supported, "Open provider settings"). No silent retry loops.

**Autosave coordination:** notes autosave debounce 600 ms and flush on stop/blur/hide; `notes.update` carries `baseRev`, conflict reloads latest revision and asks user before overwriting.

**Crash recovery:** on startup Go finds recordings in `recording`/`transcribing`; UI offers "Recover unfinished recording" → transcribe saved audio with current task provider and append under a dated "Recovered recording" heading, or "Discard". Recovery never deletes audio until user confirms.

### 6.5 Audio File → Text

- Native open dialog (`os.showOpenDialog`) with audio filters; path sent to `transcribe.file`.
- V1A: core checks provider `supportedFormats` and `maxUploadBytes`; uploads original bytes (no decoding). Creates a new note titled from filename, attaches recording, streams progress; cancel supported.
- Oversize/unsupported: clear error with provider limit; V1B adds native WAV splitting; later optional ffmpeg detection for compressed formats (not bundled).
- Batch STT results stored as transcript segments; UI inserts transcript at top of new note (title line excluded if present).

### 6.6 Text → Audio

- "Read aloud" from note menu or selection toolbar: UI sends selected text (or full note plain text) to `tts.synthesize { text, providerId, modelId, voiceId, options }`.
- Go returns/uses cached asset; UI fetches via chunks (`assets.readChunk`, 512 KB) into a Blob URL and plays in a compact player (play/pause, seek, speed control via HTMLAudio playbackRate, stop, export, copy).
- Starting dictation pauses/stops TTS playback. TTS controls disabled with CTA if no TTS provider configured.
- Export writes the provider-generated file bytes to a save path (WAV/MP3/etc. as returned); no transcoding in V1.

### 6.7 AI Actions

- Actions: **Polish**, **Summarize**, **Action items**, **Continue writing**, **Translate**. Input = editor selection if non-empty, otherwise full note plain text (with a visible scope label).
- Go owns prompt templates (`internal/ai/prompts`) and streams provider deltas via `ai.delta`; cancel stops the request context.
- Result panel: streaming Markdown/plain text preview, provider/model label, actions **Replace selection**, **Insert at cursor**, **Append**, **Copy**, **Discard**. Applying uses TipTap transactions so editor Undo reverts it. Never auto-applies.
- Errors (length/context, auth, quota, network) show normalized messages and keep the input text intact.
- Status: source note/transcript is never mutated until Apply; raw transcripts remain untouched.

### 6.8 Notes & Search

- Library: sorted by updated time; filters All / Pinned / Archived / Trash; search input (FTS5, 200 ms debounce); note preview; new note button.
- Editor: title field (derived from first line is optional; simple explicit title input + first-line auto-title on first save is acceptable), TipTap body with headings, bold/italic, lists, task lists, links, code block, blockquote; undo/redo keyboard shortcuts.
- Note menu: pin, archive, delete (to trash), restore, permanent delete (confirm), export Markdown/TXT/JSON, read aloud, delete recording audio.
- Empty states explain provider need and offer onboarding/settings links.

### 6.9 Settings

- **General:** theme, default window mode, launch at login (Phase 2), close-to-tray behavior.
- **Dictation:** default STT provider/model, language (auto if provider supports; otherwise explicit), chunk max duration (advanced), input device selector, active hotkey display/edit.
- **Audio & TTS:** default TTS provider/model/voice, playback speed, cache size + clear cache, recordings retention (Phase 2).
- **Providers:** grouped cards (Priority, Paid, Custom) with status, models, routing defaults, Test, Replace key, Remove.
- **Privacy:** data folder path + open/export data, delete all notes/recordings (confirm), explain data sent to providers, diagnostics export (Phase 2).
- **About:** version, core version, licenses, links.

---

## 7. Non-Functional Requirements

### Performance Targets (measure in Phase 0/2; provider-dependent parts explicitly noted)

| Metric | Target |
|---|---|
| Hotkey/tray/button → capture started | < 300 ms for core capture start (provider calls excluded) |
| Window mode switch / show | < 200 ms perceived; no full remount of editor |
| Streaming STT first interim | < 1.5 s after speech where provider supports streaming |
| Chunked dictation first text | After first chunk completes; benchmark Groq with 4–8 s chunk config; document measured latency |
| UI responsiveness | No dropped keystrokes while streaming AI/chunk results; events batched if needed |
| App launch to interactive | Under ~2 s after Neutralino warm start; measure and tune |
| Memory/disk | No unbounded queues/caches; TTS cache cap; audio retention setting; document measured idle memory |
| Installer | Target under ~50 MB excluding WebView2 runtime; verify after release build |

### Accessibility

- Full keyboard navigation for notes, providers, dialogs; visible focus states; ARIA labels on icon buttons; live region announcements for dictation state/errors (not every partial token); color contrast AA; reduced-motion respect; waveform is decorative with text status equivalent.

### Reliability

- Crash-safe recording file writes (flush headers/data periodically so unfinished WAV is recoverable; finalize on stop; validate WAV before retranscription).
- All long jobs cancellable and bounded; retries capped; context deadlines on provider calls (chat first-byte timeout, STT/TTS timeouts configurable by provider defaults).
- Failed writes/exports leave no partial corrupt files (write temp then rename where feasible).

---

## 8. Phase 0 — Feasibility Spikes

**Goal:** Prove every risky native/provider assumption before building the app UI.  
**Estimate:** 3–5 working days.  
**Rule:** Spike code is throwaway or isolated; keep only what passes.

### Tasks

- [x] **P0-01 — Install Go and baseline tooling** (done: Go 1.27.5, pure-Go `CGO_ENABLED=0` builds, ADR 0001 written)
  - Install current stable Go; verify `go version`; initialize `core/` module with `go 1.24`+ directive.
  - Confirm pure-Go build: `CGO_ENABLED=0 go build ./cmd/ainote-core` produces `ainote-core.exe`; no MSVC needed.
  - Record tool versions in `docs/adr/0001-toolchain.md`.
- [x] **P0-02 — Neutralino ↔ Go handshake spike** (done: stdin handshake + WS `core.request`/`app.broadcast` `core.response`, reload reconnects to same core PID)
  - Minimal Neutralino Vite React page + Go extension skeleton.
  - Read stdin handshake, dial WS, receive `core.request`, reply via `app.broadcast` on `core.response`.
  - Verify Go exits promptly when Neutralino closes; verify UI reload reconnection behavior; do not log tokens.
- [x] **P0-03 — Window/tray/floating spike** (done: borderless/transparent, tray Show/toggle-dictation/new-note/pin/quit, exact mode sizes)
  - Borderless + transparent + alwaysOnTop window; custom draggable header with excluded buttons; tray icon/menu; `trayMenuItemClicked` handling; setSize/move across modes.
  - Confirm appearance on Windows 11 display scaling and multi-monitor positions using `computer.getDisplays()`.
- [x] **P0-04 — Global hotkey spike** (done: Ctrl+Alt+Space/N registered + conflict detected, `AllowSetForegroundWindow`, trigger→record 18 ms)
  - Register `Ctrl+Alt+Space` in Go, fire when app is hidden/another app focused; emit `hotkey.triggered`.
  - Verify unregister/re-register and conflict error path; measure trigger→recording-start latency.
- [x] **P0-05 — Microphone capture spike (critical)** (done: pure-Go WASAPI 16 kHz mono PCM16, valid WAV on all sessions, ADR 0002 written)
  - Test pure-Go WASAPI capture (`gen2brain/wasapi` or equivalent): list devices, default mic, open 16 kHz mono PCM16 (or capture native mix format and resample), RMS meter, write WAV; handle no-mic and denied/unavailable cases.
  - If unreliable, test `malgo` with cgo + MinGW-w64 GCC; document build steps.
  - Choose approach in `docs/adr/0002-audio-capture.md`; keep `Recorder` interface independent of library.
- [x] **P0-06 — Keychain spike** (done: Credential Manager self-test OK 17 ms, unicode/length, no keys in logs)
  - Store/read/delete a dummy key via Windows Credential Manager from Go; verify unicode/length; confirm no key in logs.
- [x] **P0-07 — Provider smoke tests & dictation latency** (done: smoke reachable/OK for all 8; live harness `spike live` built; live end-to-end blocked pending user API keys — see gate item below)
  - With personal test keys: Groq chat/STT/TTS; OpenRouter chat/STT/TTS; NVIDIA chat; OpenAI chat/STT/TTS. Optionally Gemini/Claude/ElevenLabs/Deepgram connectivity checks.
  - Send 4–8 s WAV chunks using the planned chunk format; measure round-trip and first-text latency for a continuous sentence; record results and provider quirks (formats, size limits, rate-limit responses).
  - Verify OpenRouter STT base64 JSON request and TTS response; verify Groq multipart and TTS audio format.
- [x] **P0-08 — Chunk/WAV feasibility** (done: `SplitWAV` + `MergeOverlap` unit-tested, forced cuts/400 ms overlap/tiny-tail merge, `DecodePCM16WAV`/`CanonicalizePCM16WAV`, `-long-capture` prototype)
  - Generate 16 kHz mono WAV chunks from captured PCM with correct headers; validate providers accept them; test 30–60 s capture including forced cuts/overlap dedupe prototype.
- [x] **P0-09 — Go decision record** (done: ADR 0003 written, conditional go)
  - Write `docs/adr/0003-phase0-findings.md`: Go vs fallback note, latency numbers, chosen audio libs, any blocking issues, go/no-go for 1A.

### Deliverables

- Working spike branch showing: hotkey → Go capture → WAV → Groq returns text → UI displays it.
- ADRs for toolchain, audio capture, and Phase 0 findings; measured latency table.
- Confirmed Neutralino config keys and minimal allowlist needs.

### Exit Gate

- [x] Go extension handshake and request/response work reliably; process exits on app exit.
- [x] Global hotkey fires while app is hidden.
- [x] Microphone capture works on the target Windows 11 machine (pure Go WASAPI).
- [ ] At least Groq dictation and OpenRouter chat work end-to-end from Go with no key leakage. ⏳ Harness built (`spike live`); blocked pending user-supplied test API keys (Groq + OpenRouter minimum).
- [x] No blocker requires Rust, Electron, or a bundled local engine.

**If the capture spike fails both pure-Go and cgo fallback:** pause and evaluate renderer `getUserMedia` only as a Windows-specific fallback inside the same Go architecture; do not silently switch frameworks.

---

## 9. Phase 1A — Core Beta (Cloud Voice Notes + Priority Providers)

**Goal:** A usable Windows beta: floating notes, chunked dictation via Groq/OpenRouter/OpenAI, file import, TTS, AI actions, provider setup, with Groq/OpenRouter/NVIDIA/OpenAI/Custom adapters.  
**Estimate:** 3–4 weeks for one experienced full-stack developer.  
**Providers completed in this phase:** Groq, OpenRouter, NVIDIA (chat only), OpenAI (batch STT/TTS/chat), Custom OpenAI-compatible. Paid providers Gemini/Claude/ElevenLabs/Deepgram follow in 1B.

### 1A.1 Foundation & Tooling

- [x] **1A-01 — Initialize repo** (done: git init, .gitignore, README, package.json scripts, deps installed, pushed to GitHub)
  - `git init`; `.gitignore` for `node_modules`, `resources/`, `extensions/ainote-core/*.exe`, `dist/`, `core/bin`, logs, `.env`; README with setup commands.
  - `package.json` scripts: `dev:ui`, `build:ui`, `build:core`, `build`, `test`, `test:e2e`, `package:win`; use `npm.cmd` in docs due PowerShell policy.
  - Install deps: React, TypeScript, Vite, Zustand, TipTap packages, Neutralino CLI + `@neutralinojs/lib`, Tailwind/CSS tooling, Vitest, Testing Library, Playwright; Go module with pinned libs from Phase 0.
  - Scripts: `scripts/build-core.ps1`/`.sh` (build Go → `extensions/ainote-core/`), `scripts/build-ui` via Vite (`base: './'`, output `resources/`), and build metadata copy.
- [x] **1A-02 — Neutralino configuration & security baseline** (done: singlePageServe, CSP security, os.showSaveDialog/os.open allowlist, version bumped to phase1a)
  - `neutralino.config.json`: app id `com.ainote.app`, version, port 0, `enableServer: true`, `singlePageServe: true`, `enableNativeAPI: true`, `enableExtensions: true`, `tokenSecurity: "one-time"`, window mode settings (`title`, 420×600, min 340×64, borderless true, transparent true, alwaysOnTop true, center true, resizable true, icon, enableInspector false for builds).
  - Extensions config for `com.ainote.core`; native allow list per Section 4.4; `serverHeaders`/CSP meta; finalize after verifying Neutralino client needs.
  - Verify production build has no inspector/eval; dev inspector only via explicit dev flag.
- [x] **1A-03 — CoreBridge + generated contract** (done: src/lib/core-bridge with contract.ts, bridge.ts, mock bridge, contract.test.ts 10 passing, vitest config)
  - Implement `src/lib/core-bridge`: `request<T>(method, params, {timeoutMs})`, event subscription, reconnect/handshake when extension connects (`extensions.getStats`, `extensionReady` handling), request timeout cleanup, error normalization, chunked asset helper.
  - Generate/check TypeScript types from Go request/response/event structs; add a contract test that fails when method/event names drift.
  - Add mock bridge for UI development/tests so React can run without Go.
- [x] **1A-04 — Go core skeleton** (done: store SQLite + migrations, settings service, app.ping/app.info/settings.get/set/list handlers, phase1a)
  - `cmd/ainote-core/main.go`: read handshake, dial WS, extension client, dispatch loop, writer queue, graceful shutdown on WS close/OS signals.
  - Packages: `paths` (AppData/LocalAppData dirs via `os.UserConfigDir`/`os.UserCacheDir`), `logging` (slog file rotation + redaction), `ipc` envelope/router, `store` SQLite open/migrate, `secrets` keyring wrapper, `settings`.
  - Add `app.ping`, `app.info`; verify from packaged dev build; ensure console hidden flag tested.

### 1A.2 Window, Tray, Hotkeys

- [x] **1A-05 — Window frame & modes** (done: WindowController with settings persistence, mode switching, pin/clamp)
  - `WindowController` wrapping Neutralino window APIs; custom Titlebar with drag region and exclusions (mode buttons, pin, menu, close); implement Pill / Floating Note / Studio sizes, min sizes, transitions; persist mode per settings.
  - Restore/clamp bounds using `computer.getDisplays()`; always-on-top toggle synced with tray state; transparent styling with "Opaque background" fallback setting; test at 100%/125%/150% DPI.
- [ ] **1A-06 — Tray integration**
  - `os.setTray` with icon + menu (Show/Hide, Start/Stop dictation, New note, Pin on top checkbox, Quit); handle `trayMenuItemClicked`; update menu state after pin/mode changes.
  - Close button hides to tray; tray Quit exits app; verify Go core exits via WS close (no orphan process in Task Manager).
- [ ] **1A-07 — Hotkey manager (Go + UI)**
  - `hotkeys.get/set`; default bindings; register/unregister safely; emit `hotkey.triggered`; settings hotkey capture recorder with conflict error; React HotkeyController maps actions to note/dictation flows; ensure no duplicate toggle from key repeat.

### 1A.3 Notes & Editor

- [x] **1A-08 — Notes persistence** (done: Go NoteRepository with CRUD + FTS, SQLite notes table, notes.list/get/create/update/delete/restore/search handlers)
  - SQLite migrations for notes/FTS; repository methods `list` (filters: all/pinned/archived/trash, sort updated desc, limit/offset), `get`, `create`, `update` with `baseRev`, `softDelete`, `restore`, `deletePermanent`, `search` (FTS + LIKE fallback for short queries), `export`.
  - FTS sync on create/update/delete; timestamps stored UTC milliseconds; tests for rev conflict and FTS.
- [x] **1A-09 — Editor foundation** (done: TipTap editor with StarterKit/TaskList/Link/Placeholder, dictationSessionId attribute extension, transient partial decorations, 600ms debounce autosave, title input, NoteEditorPage integrated into App)
  - TipTap editor with StarterKit, TaskList/TaskItem, Link (protocol validation), Placeholder; title input; canonical JSON save + plain_text extraction; 600 ms debounce autosave, immediate flush on note switch/blur/hide/dictation stop; new-note creation and empty-note handling.
  - Custom paragraph attribute `dictationSessionId` (extension) with commands to insert/locate/clear; transient partial decoration keyed by session; dictation committed text appends with correct spacing/punctuation and is grouped into paragraphs on user stop only if needed (keep simple: one paragraph per session unless provider returns paragraph breaks; normalize whitespace).
  - Undo/redo preserved; applying remote/final text should not destroy typing history (use ProseMirror transactions; no full doc replacement while recording).
- [x] **1A-10 — Notes library & UI shell** (done: NotesList with search/filters/delete/restore, NotesSidebar with filters/modes/new note/export, ExportDialog with os.showSaveDialog + notes.export handler, keyboard shortcuts Ctrl+N/Ctrl+S/Ctrl+P/Esc, Studio layout, CSS styles)
  - Sidebar/list with search debounce, filters, pin/archive/trash actions, note menu, empty states; Studio two/three-column layout; Floating Note compact library drawer.
  - Export dialog: Markdown/TXT/JSON serialization in UI; save path via `os.showSaveDialog`; call `notes.export` to write atomically; tests for serialization.
  - Keyboard shortcuts: new note, search focus, save (flush), mode switch, delete/restore where safe.

### 1A.4 Provider Framework & Priority Adapters

- [x] **1A-11 — Provider core** (done: providercatalog package with presets, providerconfig CRUD with keychain storage, settings migration 0004/0005, IPC handlers for providers.{presets,list,get,create,update,delete,test,routes,route.set}, ProviderCard + ProvidersManagement UI grouped by tier, wired into App.tsx studio mode)
  - Provider catalog in Go with presets: Groq, OpenRouter, NVIDIA, OpenAI (paid), Custom OpenAI-compatible (with local presets Ollama `http://localhost:11434/v1`, LM Studio `http://localhost:1234/v1`, llama.cpp `http://localhost:8080/v1`, plus arbitrary URL).
  - CRUD for provider configs; key set/replace/delete; validation of base URL (HTTPS; HTTP localhost only); metadata with hasKey/keyHint; routing get/set; settings for model/voice overrides.
  - Providers UI: grouped cards (Priority, Paid, Custom), add/edit/remove, key field never echoes stored key, test connection button with clear success/error, keychain errors handled, per-task default selectors.
- [x] **1A-12 — Models/voices discovery** (done: modelcatalog package with live provider catalog discovery + TTL cache, models service with models.list/validate/manual.add/remove and voices.list IPC handlers, ModelSelector + VoiceSelector UI with search + custom ID entry, wired into contract.ts and types.ts)
  - `providers.models`: fetch provider lists (OpenAI-compatible `/models`, OpenRouter `/models` + audio catalogs), cache with TTL, provider-specific filtering hints; manual model ID always allowed.
  - `providers.voices` where applicable (Groq/OpenAI TTS voices via curated list; custom manual voice ID; OpenRouter voice catalog if available). UI searchable select with "Custom ID…" option.
- [x] **1A-13 — Chat adapters & AI runner** (done: OpenAIChatAdapter with SSE streaming + non-stream fallback, error mapping (E_AUTH/E_RATE_LIMIT/E_PROVIDER_UNAVAILABLE), ai.run/ai.cancel/ai.get/ai.list/ai.templates IPC handlers, job lifecycle with ai.delta/ai.done/ai.error events, AIActionBar UI with polish/summarize/actions/continue/translate, ModelSelector integration)
  - Generic `OpenAIChatAdapter`: SSE streaming parsing (multi-line data, comments, `[DONE]`, reasoning fields ignored safely, usage capture); non-stream fallback; timeouts; context cancellation; error mapping (`401/403 → E_AUTH`, `429 → E_RATE_LIMIT`, etc.).
  - Wire for Groq, OpenRouter, NVIDIA, OpenAI, Custom. No Anthropic yet (1B).
  - `ai.run`: prompts for polish/summarize/action items/continue/translate; job lifecycle; emits `ai.delta`/`ai.done`/`ai.error`; `ai.cancel`; tests with mock SSE servers per provider.
- [x] **1A-14 — STT adapters (batch/chunked)** (done: `core/internal/stt` with OpenAI-compatible multipart adapter for Groq/OpenAI/Custom and OpenRouter base64 JSON adapter, `stt.limits` IPC handler, provider metadata (formats, 25 MB preflight cap, 90 s timeout), error mapping 401/403→E_AUTH, 429→E_RATE_LIMIT, 413/400-size→E_FILE_TOO_LARGE, 400/415→E_UNSUPPORTED with key redaction; httptest contract tests + env-gated `TestLiveSTT` passed against Groq)
  - `STTAdapter.Transcribe(ctx, fileBytes, filename, model, language, prompt?) → text/segments/usage`.
  - Implement: OpenAI multipart (Groq, OpenAI, Custom; fields model/file/language/prompt/response_format), OpenRouter base64 JSON (model, input_audio/base64, language where supported; parse JSON text/segments), Custom multipart.
  - Provider metadata: supported formats, max upload bytes (Groq file limits noted at runtime; treat 413/400 limit errors as `E_FILE_TOO_LARGE`/`E_UNSUPPORTED`), default timeout. Contract tests with httptest mocks; live smoke tests gated by env keys.
- [x] **1A-15 — TTS adapters & cache** (done: `core/internal/tts` OpenAI-style `/audio/speech` adapter for Groq/OpenRouter/OpenAI/Custom with content-type/size validation, JSON-envelope detection, error mapping + key redaction; content-addressed cache under LocalAppData/tts with atomic writes, 200 MB eviction, startup cleanup, metadata free of URLs/secrets; `tts.synthesize` → assetId and `assets.stat/readChunk/export/delete` handlers; unit tests + env-gated live smoke. Note: Groq PlayAI TTS models were decommissioned, so Groq TTS capability/voices were removed from presets)
  - `TTSAdapter.Synthesize(ctx, text, model, voice, format, speed) → audio bytes + mime/ext`.
  - Implement OpenAI-style `/audio/speech` for Groq, OpenRouter, OpenAI, Custom; handle JSON error vs audio stream; validate content-type/size caps.
  - Cache by hash in LocalAppData; `tts.synthesize` returns assetId; `assets.stat/readChunk/export/delete`; cleanup startup temp; no secret/URL data in cache metadata.

### 1A.5 Dictation, Import, TTS UX

- [x] **1A-16 — Audio capture & recorder** (done: `core/internal/recording` service wraps the WASAPI recorder; recordings table migration 0006 + `store.RecordingRepository`; files at `%APPDATA%\AINote\recordings\YYYY\MM\<recording-id>.wav`; metadata row created before capture and finalized on stop/auto-stop with WAV validation; device preference setting `audio.deviceId`; `audio.record.start/stop/status` + `recordings.list/get` handlers; `audio.devices` returns preferred device; level/done/error events; capture errors mark rows failed with partial audio preserved and keys redacted; recorder `StartWithOptions` + callbacks-before-done ordering; unit tests with fake engine/backend)
  - Device enumeration (`audio.devices`), device preference setting, WASAPI capture per Phase 0 ADR; convert/resample to 16 kHz mono PCM16 if device format differs; 20 ms frame loop; RMS level events throttled; write WAV (correct header sizes updated on stop and periodically flushed for recovery); graceful handling of device unplug/sleep.
  - Recorder tracks timestamps for chunks; recording file path under AppData; metadata row created; cleanup on failed start.
- [x] **1A-17 — Chunking, VAD & scheduler** (done: `core/internal/dictation` Chunker = 20 ms energy VAD with median-calibration noise floor, adaptive floor, pre-roll/tail pad, 700 ms silence close, max-duration forced cuts with 400 ms overlap seed, flush on stop, canonical WAV chunks; Scheduler = FIFO worker pool with concurrency 2, ordered commit, exponential-backoff retries for transient STT errors only, cancel discards uncommitted results, 400 ms suffix/prefix word dedupe via `audio.MergeOverlap`, prompt chaining from last committed text; unit tests with synthetic PCM, fake STT adapter, and chunker→scheduler end-to-end)
  - Energy-based VAD with noise floor calibration + max chunk duration; pre-roll and overlap handling; WAV chunk builder with 400 ms overlap for forced cuts; suffix/prefix word dedupe; prompt chaining with previous final text when supported.
  - Scheduler: ordered commit, bounded concurrency 2, retries with backoff for transient errors, cancellation; nothing committed twice; final flush on stop; unit tests with synthetic PCM and fake STT adapter.
- [x] **1A-18 — Dictation manager & events** (done: `core/internal/dictation` manager + recovery + resolve; `recording.StartInput.ID/NoteID`, `SetPCMTap`/`SetEndHook`/end hook, PCM tap test; IPC error codes `E_NO_PROVIDER`/`E_NO_KEY`/.../`E_DECODE`; `providerconfig.GetTaskRoute`; store `TranscriptRepository`; `audio.WAVInspection`/`RepairCanonicalWAV`; wired in `main.go` with startup `recovery.found` scan; TS contract types + contract test; unit tests for manager/recovery/store/wavrepair/recording hooks all passing).
  - Session state machine (`idle → starting → listening → stopping → finalizing → idle/error`); `dictation.start/stop/cancel` (+ optional sessionId guard); events per Section 3.2 (`dictation.state`/`final`/`error`); transcript rows + segment rows persisted; recording status transitions (`recording`→`transcribing`→`ready`/`failed`); emit `dictation.error` with `audioPreserved:true`.
  - Crash recovery detection on startup (`recovery.list/resolve`), including unfinished WAV inspection/repair; whole-file retranscription via `file_stt` route; persist transcript/segments; append to existing note or create new note under dated `Recovered recording` heading; discard deletes row/transcripts/WAV; provider failure keeps recording recoverable; `recovery.found` emitted at startup.
- [x] **1A-19 — Dictation UI** (done: `src/lib/dictation/useDictation.ts` orchestrator hook; `NoteEditorPage` dictation bar + final-text insertion; `NoteEditor.onEditorReady` callback; App.tsx toggleDictation now uses dictation.start/stop; mock bridge handlers for dictation.start/stop/cancel/recovery.list/resolve; CSS dictation bar styles; `useDictation.test.ts` with 9 tests covering state transitions, error mapping (E_NO_PROVIDER/E_NO_KEY/E_MIC_PERMISSION/E_CONFLICT/E_NOT_FOUND), cancel, and auto-create note).
  - Pill recorder (waveform from level, timer, provider badge, Record/Stop, expand); Floating Note dictation bar + anchor/partial rendering; `role="status" aria-live="polite"` announcements; "transcribing/finalizing" indicators.
  - Orchestrator hook handles start guard (already active → E_CONFLICT), auto-create note ("Voice note — <date>"), anchor insertion via `insertDictationText`, provider/key/mic errors with actionable CTAs, stop/finalize with transcript persistence, hotkey/tray triggers (via existing toggleDictation), autosave flush via TipTap onUpdate.
- [x] **1A-20 — File transcription flow** (done: `core/internal/filetranscribe/service.go` with `transcribe.file`/`jobs.get`/`jobs.cancel` IPC handlers; wired in `main.go`; Go tests for resolveProvider/cancel/get/segments; TS contract types/events/methods; mock bridge handlers; `FileTranscribeCard` UI component with open dialog, progress bar, cancel, transcript display; CSS styles).
  - Go: copies imported file into recordings dir, enforces provider maxUploadBytes (E_FILE_TOO_LARGE), resolves provider via file_stt route / first configured STT (E_NO_PROVIDER/E_NO_KEY/E_UNSUPPORTED), transcribes via stt.Service, persists transcript+segments, creates note, marks recording ready, emits job.progress/job.done/job.error, supports cancellation.
  - UI: FileTranscribeCard with os.showOpenDialog, import audio button, job progress meter, cancel button, transcript display, error states.
  - Tests: Go service_test.go (8 tests) + TS contract test updates.
- [x] **1A-21 — TTS UI** (done: `src/lib/tts/useTTS.ts` hook; `src/components/TTSPlayer.tsx` component; `src/components/Icons.tsx` new icons; integrated into `NoteEditorPage.tsx`; pauses TTS when dictation starts; CSS styles).
  - `useTTS` hook: synthesize via `tts.synthesize`, fetch chunks sequentially via `assets.readChunk`, build Blob URL, HTMLAudioElement playback with play/pause/stop/seek/volume, revoke blob URL on cleanup/cancel.
  - TTSPlayer: Speak/Cancel buttons, play/pause/stop, progress bar with seek, time display, volume control, export (download blob), copy text, asset ID display, disabled state when no TTS provider.
  - Dictation coordination: pauses TTS playback when dictation state is listening/stopping/finalizing.
  - New icons: PlayIcon, PauseIcon, DownloadIcon, CopyIcon, VolumeIcon.
  - Contract: `ttsCancel` method + `TTSCancelInput/Output` types; mock bridge handlers.
  - Mark 1A-21 complete in IMPLEMENTATION_PLAN.md.
- [x] **1A-22 — AI UI** (done: enhanced `src/components/AIActionBar.tsx` with scope selector, streaming via ai.delta/done/error events, result panel with replace/insert/append/copy/discard apply modes; `AIResultPreview` subcomponent; scope indicator (selection/whole note); undo-compatible apply via onResult callback; error UX; tests for apply modes).
  - AIActionBar: scope selector (Selection vs Whole note), real-time streaming via ai.delta/ai.done/ai.error events instead of polling, result panel with 5 apply actions (replace, insert at cursor, append, copy, discard), cancel support, provider/model selection, translate language field.
  - AIResultPreview: scoped result display with scope badge, apply action buttons, discard button.
  - Contract: ai.delta/ai.done/ai.error events added to CoreEventName/CoreEventMap; mock bridge handlers for ai.run/ai.cancel/ai.get/ai.list/ai.templates; contract test updates.
  - CSS: ai-scope-selector, ai-scope-btn, ai-scope-indicator, ai-result-panel, ai-result-header, ai-result-text, ai-result-actions, ai-scope-badge styles.
  - Tests: AIActionBar.test.tsx (10 tests) covering render, scope selector, disabled state, error event handling, apply modes (replace/append/insert/copy), discard behavior.
  - Mark 1A-22 complete in IMPLEMENTATION_PLAN.md.
- [x] **1A-23 — Onboarding (priority providers)** (done: `src/components/Onboarding.tsx` with 4-step flow; integrated into `App.tsx` with settings-based persistence; new icons; TS types in `types.ts`; mock bridge already had providers handlers; tests for welcome/skip/provider-load/task-defaults/complete flow).
  - Step 1: Welcome — BYOM explanation, feature list, skip option
  - Step 2: Add a provider — provider cards with API key page links (os.open), key input, test connection, save
  - Step 3: Task defaults — live_stt, file_stt, tts, chat provider/model/voice selection
  - Step 4: Test drive — 5-second dictation test with level meter, hotkey info
  - Completion: saves task defaults as provider routes, marks onboarding.completed in settings
  - Tests: Onboarding.test.tsx (6 tests) covering welcome, skip, navigation, provider cards, disabled state
  - CSS: onboarding styles for all steps
  - Mark 1A-23 complete in IMPLEMENTATION_PLAN.md.
- [x] **1A-24 — Security, redaction, and settings polish** (done: `src/components/SettingsPage.tsx` with General/Dictation/Audio/Providers/Privacy/About sub-pages; integrated into App.tsx with settings-based persistence; `src/core/internal/logging/logging_test.go` (6 tests) for redaction; `src/core/internal/providercatalog/catalog_test.go` (7 tests) for base URL validation).
  - Settings pages: General (window mode, always-on-top), Dictation (global hotkey), Audio (capture device selection), Providers (placeholder linking to existing ProvidersManagement), Privacy (key storage, data location, error redaction), About (version, stack, architecture).
  - Go tests: logging.Redact removes bearer tokens, known key prefixes, query keys, auth headers; preserves non-secret text; providercatalog.ValidateBaseURL rejects empty/bad scheme/path/http-non-localhost; accepts https and http-localhost.
  - CSP/allowlist already configured in neutralino.config.json (os.open, os.showSaveDialog, etc.); external links use allowlisted os.open.
  - Mark 1A-24 complete in IMPLEMENTATION_PLAN.md.
- [x] **1A-25 — Tests & beta package** (done: Go tests for logging redaction, providerconfig base URL validation, store notes CRUD/search/timestamps, chat adapter streaming/non-streaming/error handling, SSE parser; UI tests for bridge, AIActionBar, Onboarding (35 total). Build script `scripts/package-beta.ps1` produces `AINote-<version>-win64.zip`. README updated with dev setup and build script docs.)
  - Go tests: logging.Redact (6), providercatalog.ValidateBaseURL (7), store notes CRUD/search/timestamps (3), chat adapter non-streaming/streaming/error (3), SSE parser (8) — 27 total
  - UI tests: core-bridge contract (10), AIActionBar (10), Onboarding (6) — 26 total
  - Build: scripts/package-beta.ps1 produces AINote-<version>-win64.zip
  - README: updated with dev setup, build scripts table
  - Mark 1A-25 complete in IMPLEMENTATION_PLAN.md.

### Phase 1A Deliverables

- Installable-as-zip Windows beta with floating notes, chunked dictation (Groq/OpenRouter/OpenAI/Custom), file transcription within limits, TTS playback/export, AI actions, BYOM provider management for 1A providers, onboarding, recovery, notes/search/export.
- Automated test suites passing; live smoke checklist documented.

### Phase 1A Exit Gate

- [ ] Pressing hotkey from another app while window hidden starts recording within 300 ms target; stopping commits text to the active/new note's anchor; autosave persists across restart.
- [ ] Dictation works end-to-end with Groq, OpenRouter, and OpenAI (batch STT) using user keys; provider name shown while recording.
- [ ] Network loss or provider failure mid-dictation never loses recorded audio; UI offers recovery/retry; no duplicate committed chunks in tests.
- [ ] Note CRUD/search/export and TTS playback/export work; dictation pauses TTS.
- [ ] AI actions stream and apply with Undo; no automatic mutation; cancel works.
- [ ] API keys never appear in SQLite, logs, exports, or renderer state after entry; tests prove it.
- [ ] App exit leaves no orphan `ainote-core.exe`; closing hides to tray; tray Quit exits cleanly.
- [ ] No crashes in a 30-minute manual soak with repeated mode switches, dictations, and provider errors.

---

## 10. Phase 1B — Provider Completion & Native Streaming Dictation

**Goal:** Complete the paid provider lineup (Gemini, Claude, ElevenLabs, Deepgram), add true streaming dictation through Deepgram, and close 1A gaps (large WAV splitting, catalog/voice coverage).  
**Estimate:** 1.5–2.5 weeks for one experienced full-stack developer.  
**Depends on:** Phase 1A exit gate passed.  
**Adds:** Gemini (chat, batch STT, TTS), Anthropic Claude (chat), ElevenLabs (STT, TTS, voices), Deepgram (STT, TTS, WebSocket streaming), WAV splitting, streaming session UI.  
**Does not add:** bundled/local models, automatic cross-provider fallback, bundling FFmpeg.

### 1B.1 Paid Provider Adapters

- [ ] **1B-01 — Anthropic Claude adapter (chat only)**
  - New `AnthropicChatAdapter` calling `POST https://api.anthropic.com/v1/messages` with headers `x-api-key`, `anthropic-version`, `content-type`.
  - Convert the shared message/prompt model to Anthropic's `system` + `messages` format; map `max_tokens` and model ID; parse SSE events (`message_start`, `content_block_delta` → text deltas, `message_stop`, `error`) and non-stream fallback.
  - Model discovery via `GET /v1/models`; allow manual model ID. Register capabilities: `chat` only. Hide from dictation/TTS pickers.
  - Map Anthropic error shapes to normalized codes (`401/403 → E_AUTH`, `429 → E_RATE_LIMIT`, `529/5xx → E_PROVIDER_UNAVAILABLE`), with contract tests using an `httptest` SSE server.

- [ ] **1B-02 — Google Gemini adapter (chat, batch STT, TTS)**
  - Chat: use native `POST /v1beta/models/{model}:streamGenerateContent?alt=sse` with `x-goog-api-key` (or the OpenAI-compatible endpoint if it covers the same fields); map shared prompts and stream deltas. Confirm chosen path in an ADR and test against live API.
  - STT: native `generateContent` with audio input (inline base64 for small files; Files API upload when above inline limit). Prompt/model config asks for verbatim transcription; parse text output into the shared transcription result. Enforce documented size limits and surface clear errors.
  - TTS: native `generateContent` with audio response modality and speech configuration; decode returned base64 audio, detect MIME, write to TTS cache; support voice selection from discovered/curated voices and manual voice ID.
  - Catalog: `GET /v1beta/models`; filter models by supported generation methods (chat vs TTS/audio); cache with TTL; allow manual ID. No Gemini Live / WebSocket in this phase.

- [ ] **1B-03 — ElevenLabs adapter (STT, TTS, voices)**
  - STT: `POST https://api.elevenlabs.io/v1/speech-to-text` as multipart with `file`, `model_id`, optional language / audio-event parameters only where verified; parse transcript JSON including word timings when present; map errors.
  - TTS: `POST https://api.elevenlabs.io/v1/text-to-speech/{voice_id}` with `xi-api-key`, JSON body (`text`, `model_id`, voice settings, output format), returning audio bytes; validate response content type and size cap before caching.
  - Voices/models: `GET /v1/voices` and `GET /v1/models` (or verified equivalents), filter by TTS vs STT use, cache with TTL, always allow manual IDs.
  - Capabilities: `stt`, `tts`, `voiceDiscovery`; no chat. ElevenLabs realtime/WebSocket STT is not in V1B.

- [ ] **1B-04 — Deepgram adapter (batch STT, TTS, voices, WebSocket streaming)**
  - Batch STT: `POST https://api.deepgram.com/v1/listen` with raw audio body and `Authorization: Token <key>`; query options (`model`, `language`, `smart_format`, `punctuate`, `interim_results=false`); parse `results.channels[0].alternatives[0].transcript` and word timings into normalized segments. Enforce upload limits.
  - TTS: `POST https://api.deepgram.com/v1/speak?model=...` with JSON `{ "text": "..." }`; accept configured encoding/container (default WAV 24 kHz, or chosen output format); detect MIME, cache, export. Voice list from provider catalog or curated list with manual override; verify at spike.
  - WebSocket STT client (`github.com/coder/websocket`) to `wss://api.deepgram.com/v1/listen` with query params for `encoding=linear16`, `sample_rate=16000`, `channels=1`, `interim_results=true`, `smart_format`, `punctuate`, `model`, `language`; `Authorization: Token <key>` header.
  - Protocol handling: stream 50–100 ms PCM frames; handle `Results` (`is_final`, `speech_final`), `UtteranceEnd`, `Metadata`, `Error`; send `KeepAlive` during silence, `Finalize` on stop, `CloseStream` and wait for final transcript with timeout.
  - Capabilities: `stt`, `sttStreaming`, `tts`, `voiceDiscovery`.

- [ ] **1B-05 — Catalog, routing, and UI registration**
  - Add Claude, Gemini, ElevenLabs, Deepgram to the Go provider registry, onboarding cards, settings provider list, capability matrix, model/voice caches, and diagnostics.
  - Extend task routing validation so each task only lists capable providers. Streaming STT-eligible providers appear for `live_stt` with a mode label ("Streaming" vs "Near-real-time chunks").
  - Extend model pickers with provider-specific filtering hints (for example exclude TTS/STT-only models from chat lists) and searchable voice pickers; manual ID entry remains available everywhere.
  - Update provider error guidance for provider-specific quota/region/verification requirements without promising free-tier quotas.

### 1B.2 Native Streaming Dictation

- [ ] **1B-06 — Streaming STT interface and mode selection**
  - Define Go interface: `StartSession(ctx, cfg) (StreamSession, error)` with `WritePCM([]byte)`, `Finalize()`, `Close()`, and callbacks for partial/final segments with provider timestamps.
  - `dictation.start` chooses streaming when the routed provider declares `sttStreaming`; otherwise uses the 1A chunked scheduler. Mode is fixed per session and reported in `dictation.state`.
  - Normalize events for both modes: `dictation.partial { sessionId, text, segmentId? }`, `dictation.final { sessionId, text, startMs, endMs, source }`. Interim text is transient; only finals are persisted.
  - Add setting `live_stt.mode = auto | streaming | chunked` where `auto` prefers streaming if supported.

- [ ] **1B-07 — Deepgram streaming session implementation**
  - Recorder feeds PCM frames to both the WAV writer and the streaming session; recording/audio preservation remains identical to chunked mode.
  - Buffer/send frames in ~100 ms chunks; on `is_final` commit final text; on `speech_final` or `UtteranceEnd` flush the current utterance; keep interim text in memory for `dictation.partial`.
  - Stop flow: stop capture → `Finalize` → wait for final `Results` (bounded timeout) → `CloseStream` → persist transcript segments with `source=streaming` → emit final state. Audio file is finalized even if the socket fails.
  - Unit tests use a fake WebSocket server emitting realistic Deepgram-style JSON to verify event mapping and ordering; live smoke test gated by a user-provided key.

- [ ] **1B-08 — Streaming resilience and fallback**
  - On transient WebSocket drop: reconnect once within the same session, resend a bounded tail (last committed timestamp onward) if provider timestamps make this reliable; suppress duplicate final segments by timestamp/text dedupe.
  - If reconnect or finalization fails: preserve WAV, emit `dictation.error` with `audioPreserved`, and offer "Retry with chunked provider" (uses routed batch STT on the saved file) or "Keep audio". Never silently switch providers.
  - Handle 401/403 as terminal auth errors (no reconnect); 429/5xx as throttled retry with `Retry-After`/backoff.
  - Test: drop mid-session, slow final, error frame, double close, stop during reconnect, app quit during streaming; assert no duplicated finals and recoverable audio.

- [ ] **1B-09 — Streaming dictation UI**
  - Anchor paragraph shows interim text with distinct muted/italic styling via ProseMirror decoration; finals replace matching interim styling and commit to the note in order.
  - Pill/Floating Note status shows "Listening · Streaming" with provider badge, level meter, timer; "Finalizing…" until final segments are committed.
  - Accessibility: live region announces start/stop/final utterance errors, not every interim token; screen-reader manual check.
  - Tests in browser/mock bridge for partial → final transitions, stop with empty transcript, error → recovery CTA, and anchor deletion during streaming.

### 1B.3 Large Files, TTS, and Provider UX

- [ ] **1B-10 — Native WAV splitting for oversized files**
  - If an imported file is PCM WAV and exceeds the selected STT provider's upload limit, split it at silence-aware boundaries near the limit (sample-accurate, valid headers per part), transcribe parts with bounded concurrency/sequential fallback, and merge segments with offset timestamps.
  - Show part progress (`stage: splitting`, `part 2 of 5`); cancel stops remaining uploads and marks transcript partial/cancelled per UI copy; never alter the original copied file.
  - Do not decode compressed formats in V1B: compressed audio is uploaded as-is when within provider format/size limits; otherwise return `E_FILE_TOO_LARGE` or `E_UNSUPPORTED_FORMAT` with actionable guidance. No FFmpeg bundled.
  - Tests with generated WAV fixtures (sine/silence/speech-like), odd sample counts, 44-byte header, split at max-size boundaries, and merge dedupe.

- [ ] **1B-11 — TTS polish and cache management**
  - Voice pickers for all TTS providers; format selection where provider supports multiple formats; show selected voice/model in player.
  - Cache eviction: LRU cap (default 500 MB) enforced on startup or after synthesis; "Clear TTS cache" in settings; never evict currently playing asset.
  - Playback: play/pause/seek/speed/stop/export; starting dictation or AI TTS stops playback; Blob URLs revoked on unmount; no known leak across 50 replays.
  - OpenAI-compatible TTS path for OpenRouter streaming responses: handle SSE-wrapped audio chunks or raw bytes per verified API behavior; otherwise non-streaming request. Record verified behavior in ADR.

- [ ] **1B-12 — Onboarding and settings for full lineup**
  - Provider cards grouped: **Priority** (Groq, OpenRouter, NVIDIA), **Paid** (OpenAI, Gemini, Claude, ElevenLabs, Deepgram), **Custom** (OpenAI-compatible + local presets).
  - Capability labels on every card (e.g., "AI writing only", "Dictation + transcription + speech", "Streaming dictation").
  - Routing page lets users assign different providers for live dictation, file transcription, TTS and AI actions; shows warning when the live provider has no streaming and chunked mode is used.
  - Onboarding test drive uses streaming when available; otherwise chunked.

### 1B.4 Verification and Completion

- [ ] **1B-13 — Adapter test suites**
  - `httptest` contract tests for every new adapter: request shape (headers, multipart/JSON fields), success parsing, malformed JSON, non-audio content type, empty audio, auth error, rate limit with `Retry-After`, timeout, oversized response.
  - Fake WebSocket test server for Deepgram streaming (partial, final, utterance end, error, abrupt close); race detector run on core (`go test -race ./...` where cgo permits; otherwise document).
  - Live smoke helper (manual, env-key gated, never committed keys): one call per capability per provider; output summarized without leaking keys or content.

- [ ] **1B-14 — Documentation and ADRs**
  - `docs/providers.md`: verified endpoints, auth headers, request shapes, limits, supported formats, streaming support, and date verified.
  - ADRs: reason for separate audio adapters, Gemini request path decision, streaming abstraction and fallback rules, WAV splitting limits.
  - Update onboarding help text and privacy explanation with every provider's data destination.

### Phase 1B Deliverables

- Complete provider lineup with testable setup: Groq, OpenRouter, NVIDIA, OpenAI, Gemini, Claude, ElevenLabs, Deepgram, Custom.
- Streaming dictation via Deepgram with interim/final events and safe failure recovery; chunked dictation remains for batch-only providers.
- Large WAV splitting, voice selection across TTS providers, cache eviction, updated onboarding/settings.
- Provider contract tests and verified endpoint notes.

### Phase 1B Exit Gate

- [ ] Each listed provider can be added with a user key, passes Test Connection, and exposes only its declared capabilities.
- [ ] AI writing works with Claude and Gemini as well as 1A chat providers; STT/TTS work with Gemini, ElevenLabs and Deepgram per capability matrix.
- [ ] Deepgram streaming dictation shows interim text during speech and commits ordered final text; first-interim latency measured and recorded (target < 1.5 s after speech starts, provider/network permitting).
- [ ] Simulated socket drops, auth failures and stop-during-reconnect never lose the WAV and never duplicate committed text.
- [ ] Oversized WAV files within provider limits are split and merged correctly; compressed-file limitations produce clear errors, not crashes.
- [ ] Full regression suite from 1A passes; no secret appears in logs or DB in redaction tests.

---

## 11. Phase 2 — Hardening, Packaging & Windows Release

**Goal:** Turn the feature-complete beta into a signed, installable, supportable Windows 1.0 release with measured performance, tested recovery, minimal security surface, and a working update path.  
**Estimate:** 2–3 weeks for one developer, plus code-signing lead time (start certificate process during Phase 1A).  
**Depends on:** Phase 1B exit gate passed.  
**Explicitly out of scope:** new provider adapters, new major features, cross-platform installers (unless pulled forward after all release gates pass).

### 2.1 Reliability, Performance, and Accessibility

- [ ] **2-01 — Storage lifecycle and disk safety**
  - Settings → Privacy/Storage: show data folder paths, size used by DB, recordings, and TTS cache; buttons to open folders, clear TTS cache, and delete all data (typed confirmation; default "keep data" on uninstall).
  - Recording retention: default "Keep until I delete"; optional auto-delete recordings older than 30/90 days for recordings already transcribed (never deletes notes or transcripts, always confirms first). Per-note "delete audio" action.
  - Low-disk preflight before recording/import/synthesis (configurable threshold, e.g., 200 MB free): warn/block new recording rather than fail mid-way; startup cleanup of `tmp/`; orphan audio/TTS cleanup after a grace period.
  - Tests for retention boundaries, deletion while a file is in use, and safe failure on locked files.

- [ ] **2-02 — Provider limits, retries, and offline behavior**
  - Central policy table per adapter: connect/TLS timeout, first-byte timeout, idle timeout, total deadline for STT/TTS/chat, maximum response size, max concurrent requests, retryable statuses and backoff cap. Honor `Retry-After`; never retry after user cancel; never retry auth errors.
  - Concurrency limiter keyed by provider config so live dictation chunks are not starved by file transcription or AI requests; priority to interactive dictation over background jobs.
  - Offline/network-loss UX: detect DNS/connect failures quickly, show "You appear offline" with retry, keep notes/search/export fully usable. Provider-specific 429/quota messages explain what happened without promising quotas.
  - Tests with a fault-injecting mock transport: timeout, reset, 429 with/without `Retry-After`, 500, truncated SSE, oversized body, cancel during retry.

- [ ] **2-03 — Performance and scale pass**
  - Create benchmark fixtures: 2,000 notes, one 50,000-word note, 200 search queries, 1-hour WAV import (split path), continuous 30-minute dictation.
  - Measure and record: cold/warm launch to interactive, hotkey→capture start, search p95, note switch, typing latency while dictation commits/AI streams, idle and recording RSS, handle/thread counts after 20 mode switches, installer size.
  - Optimize as needed: virtualize note lists, batch IPC progress/level events (level ≤ 15 Hz), avoid full-document editor re-renders on stream deltas, SQLite indexes and FTS optimize, prepared statements, cap logs, release unused audio buffers. Re-run benchmarks and record results in `docs/qa/performance.md`.
  - Targets are Section 7 values; where a target depends on provider/network, report the measured core/UI component separately.

- [ ] **2-04 — OS edge cases and desktop polish**
  - Multi-monitor and DPI changes while running: window stays reachable; mode transitions preserve position; restore after display disconnect clamps to primary.
  - Sleep/resume, audio device unplug/replug, default-device change, and mic privacy permission denied: graceful error, audio preserved, recorder reinitializes without restarting the app.
  - Tray icon click/double-click restores window; tray menu state stays synced with pin/dictation; second app launch does not start a second core/hotkey registration (single-instance guard; focus existing window where supported).
  - Launch at login setting (default off) via per-user Windows startup registration; verify clean uninstall removes it.
  - Finalize close behavior: close button hides to tray (setting: hide or quit prompt), tray Quit exits, Windows shutdown/session end flushes notes, WAV headers, and DB cleanly.

- [ ] **2-05 — Accessibility and UX audit**
  - Keyboard-only pass through onboarding, provider setup, notes, dictation start/stop, AI results, TTS player, settings, dialogs; visible focus everywhere; focus trap/restore for modals.
  - Screen-reader smoke test with Windows Narrator: buttons/labels, dictation state announcements, errors, job progress. Color contrast AA, 200% zoom/reflow in Studio, reduced-motion setting respected; waveform has text/status equivalents.
  - Empty/loading/error/offline states reviewed for every provider-dependent control; fix copy and layout issues found.

### 2.2 Security and Privacy Review

- [ ] **2-06 — Security hardening checklist**
  - Threat model written (`docs/security/threat-model.md`): assets (keys, notes, audio), trust boundaries (renderer, Go core, providers, installer/update), abuse cases (malicious note HTML, hostile provider response, tampered update, local file path abuse).
  - Verify `nativeAllowList` and CSP are minimal for production; no remote code, no `eval`, no inspector in release, no directory traversal in asset/export/import handlers, path allowlisting for save/export, size limits on all inputs, HTML sanitization/link protocol validation in rendered AI output.
  - Base URL and redirect policy: HTTPS only except localhost HTTP; reject redirects from HTTPS to HTTP or to non-allowed schemes; never send credentials to a URL different from the configured origin. Tests prove API keys never appear in error strings, logs, DB, diagnostics, exports, or crash dumps.
  - Keychain behavior when unavailable/locked: provider disabled with `E_KEYCHAIN` guidance; **no plaintext fallback**. Key replacement/deletion verified; provider config export never includes keys.
  - Run dependency and vulnerability checks (`govulncheck ./...`, `npm audit --omit=dev`, lockfile review); record accepted risks and update policy.

- [ ] **2-07 — Privacy and documentation artifacts**
  - In-app Privacy page: what is stored locally, what is sent to which provider when the user invokes a feature, key storage, cache/retention controls, no telemetry statement.
  - `PRIVACY.md`, `SECURITY.md` (reporting), `THIRD_PARTY_NOTICES.md` (Go/npm/icon/font licenses), README (features, setup, BYOM explanation, Windows requirements).
  - Confirm branding/assets are original or properly licensed; no provider logos used without permission.

### 2.3 Build, Signing, Installer, and Updates

- [ ] **2-08 — Release build pipeline**
  - `scripts/package-win.ps1` (and documented prerequisites): clean checkout → locked installs → UI typecheck/tests/build → Go test/build (`-trimpath -ldflags "-s -w -H=windowsgui"`, version injected via `-X`) → `neu build --release` (validate exact CLI flags) → assemble release directory: `AINote.exe`, `resources.neu`, `extensions/ainote-core/ainote-core.exe`, icons, licenses, `BUILD_INFO.txt` with commit, versions, timestamps, SHA-256 hashes.
  - Version bump script updates `package.json`, `neutralino.config.json`, Go version constant, and installer script in one place; schema version checked at startup with forward-compatible error if DB is newer than app.
  - Confirm release binaries contain no dev server URLs, source maps, inspector flags, test fixtures, or secrets; artifact size recorded.

- [ ] **2-09 — Windows installer and uninstaller**
  - Inno Setup 6 per-user installer (no admin required): installs to `%LOCALAPPDATA%\Programs\AINote`, Start Menu shortcut, optional desktop shortcut, optional launch-at-login task; stops running `AINote`/`ainote-core` before upgrade; preserves `%APPDATA%\AINote` and cache unless user explicitly chooses removal.
  - WebView2: detect Evergreen Runtime; if missing, run the official Evergreen Bootstrapper (with user consent and network requirement explained) or direct to Microsoft's runtime page if offline. Windows 11 x64 (current supported releases) is the 1.0 target; Windows 10 22H2 is end-of-support and not a release gate; document ARM64 as unsupported in V1.
  - Uninstall: stop processes, remove app files/shortcuts/startup entry, ask separately about deleting notes/audio (default keep), leave no orphan extension process; verify upgrade in place from 1A/1B beta and from RC to final.
  - Version metadata, publisher, icons, EULA/licenses screen (if applicable); silent-install switches documented for testers.

- [ ] **2-10 — Code signing**
  - Obtain a Windows code-signing certificate (OV/EV or Azure Trusted Signing) early; if procurement slips, release only as an explicitly labeled unsigned beta and track as a release blocker for public 1.0.
  - Sign `AINote.exe`, `ainote-core.exe`, installer and uninstaller with SHA-256 + RFC 3161 timestamp; verify with `signtool verify /pa /all` on a clean VM. Note that SmartScreen reputation builds over time even when signed.
  - Never store the certificate/private key or its password in the repo; document secure CI/user-machine signing steps.

- [ ] **2-11 — Update check and delivery**
  - Publish a signed static update manifest over HTTPS (e.g., GitHub Releases asset alongside the installer): version, release notes URL, installer URL, SHA-256, Ed25519/minisign signature, minimum supported version. Signing public key ships in the app; private key stays offline.
  - Core `updates.check` fetches and verifies the manifest; UI shows "Update available" with release notes and explicit **Download & Install** action. On confirmation: download to temp, verify SHA-256 + signature + Authenticode, launch signed installer, exit cleanly; never install silently.
  - Check at startup (setting, default on, no personal data sent) and manual check in Settings/About. Failed/tampered download is deleted and reported; current install untouched. Rollback = publish previous manifest pointing to previous signed installer; data migrations must remain backward-safe for one release or be documented.
  - Tests: valid update, bad signature, hash mismatch, offline, HTTP error, interrupted download; clean-VM upgrade from RC to final with notes preserved.

### 2.4 QA, Soak, and Release

- [ ] **2-12 — Automated test/CI completion**
  - CI on a Windows runner: lint/format, TypeScript typecheck, Vitest, Go vet + unit tests + build, schema migration tests, race detector where supported by chosen audio backend, contract tests with mock servers. Manual/nightly workflow for live smoke tests using repository secrets; logs mask keys.
  - Critical Go packages (store, recorder, chunker, scheduler, adapters' parsers, redaction/policy) ≥ 80% line coverage as a floor, not a goal; UI critical flow tests: dictation state machine, AI apply/undo, provider setup, recovery, update prompt.
  - Release checklist automation: verify executable versions, core version match, no `ainote-core` left running after uninstall, installer hash recorded.

- [ ] **2-13 — Manual QA matrix on clean machines**
  - Clean Windows 11 x64 VMs (latest supported release, plus one older still-supported build; no dev tools; one without WebView2): install, first-run onboarding, configure mock or real provider, dictate, import, TTS, AI action, restart, crash-recover, update, uninstall (keep/remove data).
  - Matrix rows: non-admin user; 100%/125%/150% DPI; dual monitor with different scaling; offline startup; no microphone; mic permission denied; provider key invalid/revoked; 429 rate limit; network loss mid-dictation; 2 GB+ RAM? (no need); long note; large WAV; multi-hour idle then hotkey.
  - Record pass/fail with evidence in `docs/qa/release-matrix.md`; all P0/P1 defects fixed and re-verified; P2 documented as known issues.

- [ ] **2-14 — Release candidate and soak**
  - Tag `v1.0.0-rc.1`, build signed artifact, run a 3-day dogfood and a 2-hour automated soak: 100+ short dictations, 20 long dictations, 50 AI actions with cancellation, repeated mode switches/tray toggles, provider fault injection, TTS play/cache churn.
  - Compare start/end memory, handles, goroutines/threads, DB size, log rotation; zero crashes, zero orphan processes, zero lost notes/recordings. Fix leaks/regressions, then cut `v1.0.0-rc.2` if needed.
  - Final bug triage against exit gate; freeze scope.

- [ ] **2-15 — Launch 1.0.0**
  - Final signed build from tagged commit; verify hashes, signatures, versions, manifest; upload installer, checksums, release notes, privacy/security docs; update website/README download links.
  - Clean-VM download → install → smoke test from the public URL; confirm update manifest serves the new version.
  - Announce with BYOM/cloud-key explanation, supported providers/capabilities matrix, Windows requirements, no-local-model note. Keep previous signed installer available for rollback.

- [ ] **2-16 — Post-release operations**
  - Triage issues via a template requesting app/core versions, OS, provider, redacted diagnostics, reproduction steps (never API keys or private note content); maintain `CHANGELOG.md` and `docs/known-issues.md`.
  - Hotfix branch and 1.0.x patch process using the same signed pipeline; no telemetry or automatic crash upload without explicit user action.

### Phase 2 Deliverables

- Signed `AINote-Setup-1.0.0.exe`, release manifest, checksums, source tag, license/privacy/security docs, QA matrix, performance report, threat model, and update flow.
- Hardened core with bounded resources, tested failure paths, storage controls, accessibility fixes, and minimal native allowlist/CSP.

### Phase 2 Exit Gate (1.0 Definition of Done)

- [ ] Clean-VM install/onboarding/dictation/transcription/TTS/AI/update/uninstall all pass on Windows 11 x64 (current supported builds) without dev tools installed.
- [ ] Binaries and installer are signed and timestamped (or release explicitly labeled unsigned beta with blocker tracked).
- [ ] All Phase 0, 1A, 1B and 2 automated suites pass; no open P0/P1 defects.
- [ ] No orphan `ainote-core.exe` after normal quit, tray Quit, update, or uninstall; crash/kill recovery works and preserves recordings.
- [ ] Measured performance meets Section 7 targets or documented deviations are accepted; 2-hour soak shows no crash or unbounded memory/handle growth.
- [ ] Security checklist signed off: keys only in OS keychain; redaction tests pass; CSP/allowlist minimal; update signature and hash verification tested; no plaintext key fallback.
- [ ] Accessibility audit completed with no blocker findings; keyboard-only core flows pass.
- [ ] Privacy policy, third-party notices, README, known issues, CHANGELOG, QA matrix, and support instructions are published with the release.
- [ ] Update from previous RC succeeds with notes/audio/config preserved; rollback artifact is available.

---

## 12. Phase 3 — Post-V1 Backlog (Not Required for 1.0)

These items are intentionally deferred. None may delay the 1.0 exit gate unless scope is explicitly renegotiated.

| Track | Candidate work | Notes / trigger |
|---|---|---|
| More streaming speech | OpenAI Realtime transcription, ElevenLabs realtime STT, Gemini Live, AssemblyAI, Speechmatics, Cartesia | Add as adapters behind existing `StreamSession` interface; only after Deepgram streaming is stable |
| Cross-platform | macOS (arm64/universal): CoreAudio capture, Keychain, Accessibility permission for hotkeys, notarization. Linux x64: X11 hotkeys first; Wayland limitation documented; Secret Service; deb/AppImage packaging | After Windows 1.0 stabilizes and demand justifies cost |
| Dictation controls | Push-to-talk hotkey, pause/resume, voice commands ("new paragraph", "stop listening"), custom vocabulary / hints, pronunciation replacements | Add after user feedback; keep push-to-talk as a hotkey mode, not a separate app |
| Audio formats | Optional user-installed FFmpeg detection for decoding compressed formats and audio export/transcoding (never bundled); more TTS export formats | Keep no-FFmpeg path fully functional |
| Notes and AI depth | Custom prompt templates, per-action model overrides, tags/folders, Markdown import, bulk export, opt-in cross-note Q&A over selected notes, language picker for translation | Cross-note AI sends only user-selected/retrieved snippets to the chosen provider; disclose clearly |
| Meetings and system audio | System/mic loopback capture, speaker diarization, long-meeting chaptering | Separate capture path; significant echo/permission complexity |
| Sync and accounts | Optional end-to-end-encrypted sync, mobile companion | Would require new trust/security design; never make an account mandatory |
| Distribution and support | Beta update channel, opt-in crash reporting, localization, MSIX/Microsoft Store evaluation | No telemetry by default; privacy review required |
| Provider expansion | Azure OpenAI, Mistral, xAI, Groq/OpenRouter model-role presets, other OpenAI-compatible endpoints | Add only with verified capability tests and no hardcoded-only model IDs |

---

## 13. Test Strategy (Cross-Phase)

| Layer | Scope | Tools / approach | Gate |
|---|---|---|---|
| Go unit tests | Store/migrations, chunker/VAD, scheduler, policy/retry, prompts, path/URL validation, WAV writer/splitter, redaction | `go test ./...`; synthetic PCM/WAV and temp SQLite DBs; no network | Every PR; critical packages ≥ 80% line coverage by Phase 2 |
| Adapter contract tests | Request shape, success/error parsing, streaming, limits for every provider | `httptest` servers and fake WebSocket server; recorded synthetic bodies, no real keys | Every PR; a new provider is not "done" without them |
| UI unit/component tests | CoreBridge, stores, dictation paragraph extension, AI apply/undo, provider forms, recovery and update prompts | Vitest + Testing Library with mock bridge/api | Every PR |
| Browser E2E | Onboarding, notes CRUD/search, dictation flows, AI, TTS, settings, update prompt | Playwright against Vite dev build with mock bridge | Every PR or nightly |
| Native smoke tests | Neutralino window modes, tray, drag regions, hotkeys, extension lifecycle | Scripted/manual helper on Windows runner or dev machine | Before each beta/RC |
| Live provider smoke | Real request per capability for each provider | Manual/nightly script gated by user/CI secrets; never logs keys or content | Before 1A, 1B, and every release |
| Manual QA matrix | Clean-VM installs, OS/DPI/multi-monitor, failure injection, upgrade/uninstall | `docs/qa/release-matrix.md` | Phase 2 exit |
| Performance and soak | Startup, hotkey latency, search p95, memory/handles, 2-hour soak | Benchmarks + instrumentation scripts; results in `docs/qa/performance.md` | Phase 2 exit |
| Security tests | Key redaction, CSP/allowlist, URL/redirect policy, update signature/hash, path traversal | Unit/integration tests + checklist review | Phase 2 exit |

**Rules:** tests never require committing real API keys; live tests read keys from environment variables or a local ignored file; synthetic audio/notes are used for fixtures; every fixed P0/P1 bug gets a regression test; flaky tests are fixed or quarantined with an owner, not ignored.

---

## 14. Risk Register

| # | Risk | Impact | Mitigation / trigger |
|---|---|---|---|
| R1 | Pure-Go WASAPI capture is immature or fails on some devices | Blocks core dictation UX | Phase 0 gate; fallback to `malgo` + MinGW cgo behind the same `Recorder` interface; last-resort renderer capture only by explicit decision |
| R2 | Neutralino leaves extension process alive or IPC reconnects poorly | Orphan processes, dead UI | WS-close exit + parent watchdog; Phase 0 handshake/reload tests; tray Quit verification in every release matrix |
| R3 | Provider audio APIs differ or change (OpenRouter JSON STT, Gemini native audio, NVIDIA audio absent) | Broken features, user confusion | Capability registry + dedicated adapters + contract tests + `/models` discovery + manual IDs; verify docs before each release; UI never offers unsupported tasks |
| R4 | Free-tier limits, rate limits, regional restrictions change | Unexpected failures | No quota promises; normalized 429/quota UX, `Retry-After`, per-provider limiter, clear BYOM messaging; users can switch providers |
| R5 | Streaming dictation fails mid-session or duplicates text | Lost/incorrect notes | Continuous WAV recording, final-segment-only commits, timestamp dedupe, one reconnect, "retry with chunked provider" CTA |
| R6 | Code-signing certificate procurement or SmartScreen reputation delays release | Can't ship trusted 1.0 on time | Start certificate process in Phase 1A; release RC/unsigned beta only with label; never store private keys in repo |
| R7 | WebView2 missing or outdated on user machines | App won't start | Installer detection + official Evergreen Bootstrapper with consent/fallback instructions; clean-VM tests |
| R8 | Keys leak via logs, errors, diagnostics, frontend state, or redirects | Critical security/privacy failure | Keychain-only storage; core-only key use; origin-pinned requests; redaction tests; never echo stored keys; no plaintext fallback |
| R9 | Audio/notes lost on crash, power loss, or provider failure | Loss of trust | WAV header/periodic flush, SQLite WAL + transactions, autosave rev checks, startup recovery, atomic export/update writes, soak tests |
| R10 | Large audio or long notes exceed limits or degrade UI | Crashes, freezes | Preflight size/disk checks, WAV splitting, bounded uploads, virtualized lists, batched events, performance fixtures |
| R11 | Data migration breaks on upgrade/downgrade | Corrupt/inaccessible DB | `schema_migrations`, migration tests, backup-before-migrate (DB copy), forward-incompatible error message, rollback manifest policy |
| R12 | Scope creep from Phase 3 items | Slips 1.0 indefinitely | Phase 3 is explicitly post-V1; changes require written scope trade-off and exit-gate re-planning |
| R13 | Single-developer bus factor / underestimated estimates | Schedule slip | Phase gates and estimates assume one experienced full-stack dev; add 20–30% buffer; beta feedback before 1.0; keep ADRs and setup docs current |
| R14 | Installer/update tampering or compromised release channel | Malware distribution | Offline signing key, signed manifest, SHA-256 + signature + Authenticode checks in app, HTTPS only, no silent install |

---

## 15. Schedule and Milestones

Estimates assume one experienced full-stack developer familiar with TypeScript/React and Go, working on the checked Windows 11 machine. They exclude certificate issuance lead time and major scope changes.

| Milestone | Phase | Estimate | Cum. (typical) | Key outcome |
|---|---|---|---|---|
| M0 — Feasibility proven | Phase 0 | 3–5 days | Week 1 | Go capture + hotkey + Neutralino IPC + provider latency spikes pass |
| M1 — Core beta (priority providers) | Phase 1A | 3–4 weeks | Weeks 2–5 | Usable floating notes app with Groq/OpenRouter/NVIDIA/OpenAI/Custom, chunked dictation, file STT, TTS, AI actions |
| M2 — Provider-complete beta | Phase 1B | 1.5–2.5 weeks | Weeks 6–8 | Gemini, Claude, ElevenLabs, Deepgram + Deepgram streaming, WAV splitting, full onboarding |
| M3 — Signed Windows 1.0 | Phase 2 | 2–3 weeks + buffer | Weeks 9–11 | Installer, signing, updates, QA matrix, soak, docs, launch |
| **Total** | | **~8–11 weeks** | | Add 20–30% schedule buffer; certificate procurement runs in parallel from Phase 1A |

**Critical path:** Go toolchain + audio capture spike → Neutralino↔Go IPC + recorder → dictation chunking/streaming + provider adapters → hardening/signing/installer/update → clean-VM release verification.

**Recommended review points:**

- End of Phase 0: go/no-go on Go + Neutralino; confirm audio backend decision before UI build.
- End of Phase 1A: internal beta with priority providers; collect dictation latency/accuracy feedback.
- End of Phase 1B: provider-complete feature freeze for 1.0; no new features after this point.
- Start of Phase 2 week 2: release readiness review (signing, installer, update manifest, QA matrix status).
- Before launch: all Phase 2 exit-gate items checked with evidence links in `docs/qa/`.

---

## 16. Assumptions and Items to Settle Early

| Item | Current plan assumption | When to settle |
|---|---|---|
| Installer technology | Inno Setup 6 per-user installer | Phase 2 start |
| Update hosting | Static HTTPS manifest + signed installer (e.g., GitHub Releases or own host); no backend service | Phase 2 start (URL needed for manifest) |
| Code signing | OV/EV certificate or Azure Trusted Signing; vendor chosen in Phase 1A | Start of Phase 1A (lead time) |
| Supported OS | Windows 11 x64 (current supported releases); Windows 10 22H2 is EOL and unsupported; ARM64/macOS/Linux post-V1 | Fixed for 1.0 |
| License / EULA | Not specified; default to a private/proprietary app unless user chooses open source; all third-party notices included | Before public release |
| Telemetry / crash reports | None in V1; diagnostics are user-exported only | Fixed for 1.0 |
| Go audio backend | Pure-Go WASAPI if Phase 0 passes; otherwise `malgo` + MinGW cgo fallback | End of Phase 0 |
| OpenAI Realtime / ElevenLabs realtime / Gemini Live | Deferred to Phase 3; V1 streaming dictation = Deepgram, chunked = all other STT providers | Fixed for 1.0 |

---

*End of plan. Implementation begins with Phase 0 only after explicit go-ahead; update checkboxes and record ADR links in this file as each task completes.*
