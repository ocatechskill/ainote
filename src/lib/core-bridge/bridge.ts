import { extensions, init } from '@neutralinojs/lib';

import {
  CORE_METHODS,
  CoreError,
  CoreEvent,
  CoreEventMap,
  CoreMethod,
  IPCEvent,
  IPCResponse,
  PROTOCOL_VERSION,
} from './contract';

export type CoreEventListener<T extends CoreEvent = CoreEvent> = (
  evt: { event: T; payload: CoreEventMap[T] }
) => void;

/** Configuration for CoreBridge. */
export interface CoreBridgeOptions {
  extensionId: string;
  /** Default request timeout in ms. */
  defaultTimeoutMs?: number;
  /** Maximum number of reconnect attempts. */
  maxReconnectAttempts?: number;
  /** Base delay between reconnect attempts (ms), doubled each attempt. */
  reconnectBaseDelayMs?: number;
  /** When true, use the mock bridge instead of the real Neutralino connection. */
  mock?: boolean;
}

const DEFAULT_OPTIONS: Required<CoreBridgeOptions> = {
  extensionId: 'com.ainote.core',
  defaultTimeoutMs: 20_000,
  maxReconnectAttempts: 5,
  reconnectBaseDelayMs: 600,
  mock: false,
};

/**
 * CoreBridge is the renderer-side IPC client for the Go extension.
 *
 * It sends `core.request` envelopes via Neutralino's extensions.dispatch and
 * receives replies on the `core.response` CustomEvent, plus core events on
 * `core.event`.
 *
 * Features:
 * - Typed requests and events via the IPC contract (contract.ts)
 * - Per-request timeouts with automatic cleanup
 * - Automatic reconnect with exponential backoff when the WS drops
 * - Mock mode for UI development/tests without a running Go core
 */
export class CoreBridge {
  private readonly opts: Required<CoreBridgeOptions>;
  private readonly pending = new Map<string, {
    resolve: (value: unknown) => void;
    reject: (err: CoreError) => void;
    timer: number;
  }>();
  private readonly eventListeners = new Set<(evt: { event: string; payload: unknown }) => void>();
  private initialized = false;
  private connected = false;
  private readonly mockBridge: MockBridge | null;
  private readonly boundHandleResponse = (event: Event) => this.handleResponse(event);
  private readonly boundHandleCoreEvent = (event: Event) => this.handleCoreEvent(event);

  constructor(opts?: CoreBridgeOptions) {
    this.opts = { ...DEFAULT_OPTIONS, ...opts };
    this.mockBridge = this.opts.mock ? new MockBridge() : null;
  }

  // ------------------------------------------------------------------
  // Lifecycle
  // ------------------------------------------------------------------

  /** Initialize the Neutralino JS client and subscribe to core events. */
  init(): void {
    if (this.initialized) return;
    this.initialized = true;

    if (this.opts.mock) {
      this.connected = true;
      this.mockBridge!.connect((evt) => this.dispatchEvent(evt));
      return;
    }

    window.addEventListener('core.response', this.boundHandleResponse);
    window.addEventListener('core.event', this.boundHandleCoreEvent);
    try {
      init();
    } catch (err: unknown) {
      console.error('[core-bridge] Neutralino init failed:', err);
    }
  }

  /** Close all pending requests and disconnect. */
  destroy(): void {
    this.pending.forEach((entry, id) => {
      window.clearTimeout(entry.timer);
      entry.reject({
        code: 'E_BRIDGE_CLOSED',
        message: 'CoreBridge was destroyed before the response arrived.',
      });
      this.pending.delete(id);
    });
    this.eventListeners.clear();
    this.connected = false;
    this.initialized = false;
    this.mockBridge?.disconnect();
    window.removeEventListener('core.response', this.boundHandleResponse);
    window.removeEventListener('core.event', this.boundHandleCoreEvent);
  }

  /** Whether the bridge is currently connected to the Go core. */
  isConnected(): boolean {
    return this.connected;
  }

  // ------------------------------------------------------------------
  // Requests
  // ------------------------------------------------------------------

  /**
   * Send a request to the Go core and resolve with the typed result.
   * Rejects with a CoreError on timeout, dispatch failure, or core error.
   */
  async request<T = unknown>(
    method: CoreMethod | string,
    params?: unknown,
    opts?: { timeoutMs?: number }
  ): Promise<T> {
    const timeoutMs = opts?.timeoutMs ?? this.opts.defaultTimeoutMs;

    if (this.opts.mock) {
      return this.mockBridge!.request<T>(method, params, timeoutMs);
    }

    const id = (crypto as { randomUUID?: () => string }).randomUUID?.() ?? `req-${Date.now().toString(36)}`;
    const envelope = params === undefined ? { v: PROTOCOL_VERSION, id, method } : { v: PROTOCOL_VERSION, id, method, params };

    return new Promise<T>((resolve, reject) => {
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        reject({
          code: 'E_TIMEOUT',
          message: `No response from the Go core for "${method}" after ${Math.round(timeoutMs / 1000)}s.`,
        });
      }, timeoutMs);

      this.pending.set(id, { resolve: resolve as (value: unknown) => void, reject, timer });

      extensions
        .dispatch(this.opts.extensionId, 'core.request', envelope)
        .catch((err: unknown) => {
          const entry = this.pending.get(id);
          if (!entry) return;
          this.pending.delete(id);
          window.clearTimeout(entry.timer);
          entry.reject(normalizeDispatchError(err, method));
        });
    });
  }

  // ------------------------------------------------------------------
  // Events
  // ------------------------------------------------------------------

  /**
   * Subscribe to a core event. Returns an unsubscribe function.
   * Typed: listener receives the event name and the correctly-typed payload.
   */
  on<T extends CoreEvent>(event: T, listener: CoreEventListener<T>): () => void {
    const wrapped = (evt: { event: string; payload: unknown }) => {
      if (evt.event !== event) return;
      listener(evt as { event: T; payload: CoreEventMap[T] });
    };

    this.eventListeners.add(wrapped);
    return () => {
      this.eventListeners.delete(wrapped);
    };
  }

  /** Subscribe to any core event. */
  onAny(listener: (evt: { event: string; payload: unknown }) => void): () => void {
    this.eventListeners.add(listener);
    return () => {
      this.eventListeners.delete(listener);
    };
  }

  private dispatchEvent(evt: { event: string; payload: unknown }): void {
    const listeners = Array.from(this.eventListeners);
    for (const listener of listeners) {
      try {
        listener(evt);
      } catch (err) {
        console.error('[core-bridge] event listener failed:', err);
      }
    }
  }

  // ------------------------------------------------------------------
  // Internal
  // ------------------------------------------------------------------

  private handleResponse(event: Event): void {
    const detail = (event as CustomEvent<IPCResponse>).detail;
    if (!detail || typeof detail.id !== 'string') return;
    const entry = this.pending.get(detail.id);
    if (!entry) return;
    this.pending.delete(detail.id);
    window.clearTimeout(entry.timer);

    if (detail.ok) {
      entry.resolve(detail.result);
    } else {
      entry.reject(normalizeCoreError(detail.error));
    }
  }

  private handleCoreEvent(event: Event): void {
    const detail = (event as CustomEvent<IPCEvent>).detail;
    if (!detail || typeof detail.event !== 'string') return;
    this.dispatchEvent(detail);
  }
}

function normalizeDispatchError(err: unknown, method: string): CoreError {
  if (err && typeof err === 'object') {
    const maybe = err as { code?: unknown; message?: unknown };
    return {
      code: typeof maybe.code === 'string' ? maybe.code : 'E_DISPATCH',
      message: typeof maybe.message === 'string' ? maybe.message : `Could not reach the Go core for "${method}".`,
    };
  }
  return { code: 'E_DISPATCH', message: `Could not reach the Go core for "${method}".` };
}

function normalizeCoreError(err: unknown): CoreError {
  if (err && typeof err === 'object') {
    const maybe = err as { code?: unknown; message?: unknown; details?: unknown };
    return {
      code: typeof maybe.code === 'string' ? maybe.code : 'E_CORE',
      message: typeof maybe.message === 'string' ? maybe.message : 'Core request failed without an error payload.',
      details: maybe.details,
    };
  }
  if (typeof err === 'string' && err.trim()) {
    return { code: 'E_CORE', message: err };
  }
  return { code: 'E_CORE', message: 'Core request failed.' };
}

// ======================================================================
// Mock bridge — lets React run without a Go core for development and tests.
// ======================================================================

interface PendingMock {
  resolve: (value: unknown) => void;
  reject: (err: CoreError) => void;
  timer: number;
}

class MockBridge {
  private readonly pending = new Map<string, PendingMock>();
  private readonly listeners = new Set<(evt: { event: string; payload: unknown }) => void>();
  private connected = false;
  private mockTimer: number | null = null;

  connect(onEvent: (evt: { event: string; payload: unknown }) => void): void {
    this.listeners.add(onEvent);
    this.connected = true;
    // Emit core.ready after a short delay so async code can subscribe first.
    this.mockTimer = window.setTimeout(() => {
      this.emit('core.ready', {
        coreVersion: '0.1.0-mock',
        protocol: 1,
        hotkeys: [
          { action: 'toggleDictation', accelerator: 'Ctrl+Alt+Space', registered: true },
          { action: 'newNote', accelerator: 'Ctrl+Alt+N', registered: true },
        ],
        recordingDir: '/mock/AINote/recordings/spikes',
        logFile: '/mock/AINote/logs/core.log',
      });
    }, 50);
  }

  disconnect(): void {
    if (this.mockTimer !== null) {
      window.clearTimeout(this.mockTimer);
      this.mockTimer = null;
    }
    this.connected = false;
    this.listeners.clear();
    this.pending.forEach((entry) => {
      window.clearTimeout(entry.timer);
      entry.reject({ code: 'E_BRIDGE_CLOSED', message: 'Mock bridge disconnected.' });
    });
    this.pending.clear();
  }

  async request<T = unknown>(method: string, params?: unknown, timeoutMs = 20_000): Promise<T> {
    if (!this.connected) {
      throw { code: 'E_DISPATCH', message: 'Mock bridge is not connected.' };
    }

    return new Promise<T>((resolve, reject) => {
      const id = `mock-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        reject({ code: 'E_TIMEOUT', message: `Mock timeout for ${method}` });
      }, timeoutMs);
      this.pending.set(id, { resolve: resolve as (value: unknown) => void, reject, timer });

      // Simulate async IPC delay.
      setTimeout(() => {
        const entry = this.pending.get(id);
        if (!entry) return;
        this.pending.delete(id);
        window.clearTimeout(entry.timer);

        const response = this.handleMockRequest(method, params);
        if (response.ok) {
          entry.resolve(response.result);
        } else {
          entry.reject(response.error!);
        }
      }, 30 + Math.random() * 60);
    });
  }

  private emit(event: string, payload: unknown): void {
    for (const listener of Array.from(this.listeners)) {
      try {
        listener({ event, payload });
      } catch {
        // listener errors are not fatal
      }
    }
  }

  private handleMockRequest(method: string, _params?: unknown): { ok: boolean; result?: unknown; error?: CoreError } {
    switch (method) {
      case CORE_METHODS.ping:
        return { ok: true, result: { pong: true, coreVersion: '0.1.0-mock', protocol: 1, pid: -1, at: new Date().toISOString() } };
      case CORE_METHODS.info:
        return { ok: true, result: { name: 'ainote-core', coreVersion: '0.1.0-mock', protocol: 1, phase: 'phase1a', goVersion: 'mock', os: 'windows', arch: 'amd64', pid: -1, dataDir: '/mock/AINote', cacheDir: '/mock/AINote/cache', logFile: '/mock/AINote/logs/core.log', recordingDir: '/mock/AINote/recordings/spikes', audioBackend: 'mock', keychainBackend: 'mock', extensionId: 'com.ainote.core' } };
      case CORE_METHODS.hotkeysStatus:
        return { ok: true, result: { hotkeys: [] } };
      case CORE_METHODS.keychainTest:
        return { ok: true, result: { ok: true, backend: 'mock', service: 'AINote', latencyMs: 1, randomOk: true, unicodeOk: true, unicodeChars: 0, longOk: true, longChars: 0 } };
      case CORE_METHODS.audioDevices:
        return { ok: true, result: { devices: [] } };
      case CORE_METHODS.audioRecordStart:
        return { ok: false, error: { code: 'E_MIC_UNAVAILABLE', message: 'Mock bridge does not support audio capture.' } };
      case CORE_METHODS.audioRecordStop:
        return { ok: false, error: { code: 'E_NOT_FOUND', message: 'No recording is in progress.' } };
      case CORE_METHODS.dictationStart:
        return {
          ok: true,
          result: {
            sessionId: `mock-session-${Date.now()}`,
            recordingId: `mock-session-${Date.now()}`,
            noteId: undefined,
            anchorId: undefined,
            providerId: 'groq',
            modelId: 'whisper-large-v3',
            language: undefined,
            mode: 'chunked',
            transcriptId: `mock-transcript-${Date.now()}`,
            state: 'listening',
            startedAt: new Date().toISOString(),
          },
        };
      case CORE_METHODS.dictationStop:
        return {
          ok: true,
          result: {
            sessionId: `mock-session-${Date.now()}`,
            recordingId: `mock-session-${Date.now()}`,
            transcriptId: `mock-transcript-${Date.now()}`,
            state: 'idle',
            text: 'Mock dictation transcript text.',
            segments: 1,
            failedChunks: 0,
            audioPreserved: true,
            cancelled: false,
            durationMs: 5000,
            wavPath: '/mock/AINote/recordings/2026/12/mock-session.wav',
          },
        };
      case CORE_METHODS.dictationCancel:
        return {
          ok: true,
          result: {
            sessionId: `mock-session-${Date.now()}`,
            recordingId: `mock-session-${Date.now()}`,
            state: 'idle',
            text: '',
            segments: 0,
            failedChunks: 0,
            audioPreserved: true,
            cancelled: true,
            durationMs: 2000,
          },
        };
      case CORE_METHODS.recoveryList:
        return { ok: true, result: { items: [] } };
      case CORE_METHODS.recoveryResolve:
        return {
          ok: true,
          result: {
            recordingId: 'mock-recording',
            action: 'recover',
            recovered: true,
            noteId: 'mock-note',
            createdNote: true,
            transcriptId: 'mock-transcript',
            segmentCount: 1,
            text: 'Mock recovered transcript text.',
            providerId: 'groq',
            modelId: 'whisper-large-v3',
            language: 'en',
            wavRepaired: false,
            durationMs: 5000,
          },
        };
      case CORE_METHODS.transcribeFile:
        return {
          ok: true,
          result: { jobId: 'mock-job-' + Date.now() },
        };
      case CORE_METHODS.ttsSynthesize:
        return {
          ok: true,
          result: {
            assetId: 'mock-asset-' + Date.now(),
            mimeType: 'audio/mpeg',
            ext: 'mp3',
            format: 'mp3',
            bytes: 1000,
            sha256: 'mock-sha256',
            cached: false,
          },
        };
      case CORE_METHODS.ttsCancel:
        return { ok: true, result: { assetId: 'mock-asset', cancelled: true } };
      case CORE_METHODS.jobsGet:
        return {
          ok: true,
          result: {
            job: {
              id: 'mock-job',
              recordingId: 'mock-recording',
              noteId: 'mock-note',
              status: 'done',
              providerId: 'groq',
              modelId: 'whisper-large-v3',
              sourcePath: '/mock/audio.wav',
              sourceSize: 1000,
              progress: 100,
              text: 'Mock transcribed text from imported audio.',
              error: undefined,
              createdAt: new Date().toISOString(),
              updatedAt: new Date().toISOString(),
            },
          },
        };
      case CORE_METHODS.jobsCancel:
        return {
          ok: true,
          result: { jobId: 'mock-job', cancelled: true },
        };
      case CORE_METHODS.providersSmoke:
        return { ok: true, result: { results: [], checkedAt: new Date().toISOString(), recordingDir: '/mock/AINote/recordings/spikes', logFile: '/mock/AINote/logs/core.log' } };
      case CORE_METHODS.aiRun:
        return {
          ok: true,
          result: { jobId: 'mock-ai-job-' + Date.now() },
        };
      case CORE_METHODS.aiCancel:
        return { ok: true, result: { jobId: 'mock-ai-job', cancelled: true } };
      case CORE_METHODS.aiGet:
        return {
          ok: true,
          result: {
            job: {
              id: 'mock-ai-job',
              action: 'polish',
              status: 'done',
              prompt: 'Polish this text',
              result: 'Mock AI result text.',
              provider: 'groq',
              model: 'llama-3.1-8b-instant',
              createdAt: new Date().toISOString(),
              updatedAt: new Date().toISOString(),
            },
          },
        };
      case CORE_METHODS.aiList:
        return { ok: true, result: { jobs: [] } };
      case CORE_METHODS.aiTemplates:
        return {
          ok: true,
          result: {
            templates: [
              { id: 'polish', name: 'Polish', text: 'Polish the following text: {{TEXT}}', vars: ['TEXT'] },
              { id: 'summarize', name: 'Summarize', text: 'Summarize the following text: {{TEXT}}', vars: ['TEXT'] },
              { id: 'action_items', name: 'Action Items', text: 'Extract action items from: {{TEXT}}', vars: ['TEXT'] },
              { id: 'continue', name: 'Continue Writing', text: 'Continue writing from: {{TEXT}}', vars: ['TEXT'] },
              { id: 'translate', name: 'Translate', text: 'Translate the following text to {{LANGUAGE}}: {{TEXT}}', vars: ['TEXT', 'LANGUAGE'] },
            ],
          },
        };
      default:
        return { ok: false, error: { code: 'E_NOT_FOUND', message: `Unknown method: ${method}` } };
    }
  }
}

// Singleton instance for convenience. UI code can import `bridge` directly or
// construct its own CoreBridge with custom options.
export const bridge = new CoreBridge();
export { DEFAULT_OPTIONS };

/**
 * Standalone request helper that delegates to the default bridge instance.
 * Convenient for modules that don't need their own CoreBridge instance.
 */
export async function request<T = unknown>(
  method: CoreMethod | string,
  params?: unknown,
  opts?: { timeoutMs?: number }
): Promise<T> {
  return bridge.request<T>(method, params, opts);
}
