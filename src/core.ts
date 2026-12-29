import { extensions, init } from '@neutralinojs/lib';

export const EXTENSION_ID = 'com.ainote.core';

export interface CoreError {
  code: string;
  message: string;
  details?: unknown;
}

export interface CoreResponse<T = unknown> {
  id: string;
  ok: boolean;
  result?: T;
  error?: CoreError;
}

export interface CoreEvent<T = unknown> {
  event: string;
  payload: T;
}

type Pending = {
  method: string;
  resolve: (value: unknown) => void;
  reject: (err: CoreError) => void;
  timer: number;
};

const pending = new Map<string, Pending>();
const eventListeners = new Set<(evt: CoreEvent) => void>();
let initialized = false;

function normalizeError(err: unknown, fallbackCode: string, fallbackMessage: string): CoreError {
  if (err && typeof err === 'object') {
    const maybe = err as { code?: unknown; message?: unknown; details?: unknown };
    return {
      code: typeof maybe.code === 'string' && maybe.code ? maybe.code : fallbackCode,
      message: typeof maybe.message === 'string' && maybe.message ? maybe.message : fallbackMessage,
      details: maybe.details,
    };
  }
  if (typeof err === 'string' && err.trim()) {
    return { code: fallbackCode, message: err };
  }
  return { code: fallbackCode, message: fallbackMessage };
}

function newRequestId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `req-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

function onResponse(event: Event): void {
  const detail = (event as CustomEvent<CoreResponse>).detail;
  if (!detail || typeof detail.id !== 'string') return;
  const entry = pending.get(detail.id);
  if (!entry) return;
  pending.delete(detail.id);
  window.clearTimeout(entry.timer);
  if (detail.ok) {
    entry.resolve(detail.result);
  } else {
    entry.reject(
      normalizeError(detail.error, 'E_CORE', `Core request "${entry.method}" failed without an error payload`),
    );
  }
}

function onCoreEvent(event: Event): void {
  const detail = (event as CustomEvent<CoreEvent>).detail;
  if (!detail || typeof detail.event !== 'string') return;
  for (const listener of eventListeners) {
    try {
      listener(detail);
    } catch (err) {
      console.error('core event listener failed', err);
    }
  }
}

/**
 * Registers the window event listeners and starts the Neutralino JS client.
 * Must be called exactly once, before the first request().
 */
export function initCoreBridge(): void {
  if (initialized) return;
  initialized = true;
  window.addEventListener('core.response', onResponse);
  window.addEventListener('core.event', onCoreEvent);
  init();
}

/** Sends a v1 request to the Go core and resolves with its result. */
export async function request<T>(method: string, params?: unknown, timeoutMs = 20_000): Promise<T> {
  const id = newRequestId();
  const envelope = params === undefined ? { v: 1, id, method } : { v: 1, id, method, params };

  return new Promise<T>((resolve, reject) => {
    const timer = window.setTimeout(() => {
      if (!pending.has(id)) return;
      pending.delete(id);
      reject({
        code: 'E_TIMEOUT',
        message: `No response from the Go core for "${method}" after ${Math.round(timeoutMs / 1000)}s.`,
      } satisfies CoreError);
    }, timeoutMs);

    pending.set(id, {
      method,
      resolve: resolve as (value: unknown) => void,
      reject,
      timer,
    });

    extensions.dispatch(EXTENSION_ID, 'core.request', envelope).catch((err: unknown) => {
      const entry = pending.get(id);
      if (!entry) return;
      pending.delete(id);
      window.clearTimeout(entry.timer);
      entry.reject(normalizeError(err, 'E_DISPATCH', `Could not reach the Go core for "${method}".`));
    });
  });
}

/** Subscribes to Go core events (level updates, hotkey triggers, record completion). */
export function onCoreEventNotification(listener: (evt: CoreEvent) => void): () => void {
  eventListeners.add(listener);
  return () => {
    eventListeners.delete(listener);
  };
}
