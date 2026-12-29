import type { CoreError } from '../core';

/** Formats a duration as mm:ss.t for the live recording timer. */
export function formatTimer(ms: number): string {
  const safe = Math.max(0, Math.floor(ms));
  const tenths = Math.floor((safe % 1000) / 100);
  const totalSeconds = Math.floor(safe / 1000);
  const seconds = totalSeconds % 60;
  const minutes = Math.floor(totalSeconds / 60);
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}.${tenths}`;
}

/** Formats a duration in seconds with two decimals. */
export function formatSeconds(ms: number): string {
  return `${(Math.max(0, ms) / 1000).toFixed(2)} s`;
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

/** Converts linear RMS amplitude (0..1) to a 0..100 meter value on a -60 dBFS..0 dBFS scale. */
export function rmsToPercent(rms: number): number {
  if (!Number.isFinite(rms) || rms <= 0.000001) return 0;
  const db = 20 * Math.log10(rms);
  return Math.max(0, Math.min(100, Math.round(((db + 60) / 60) * 100)));
}

export function formatClockTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

export function actionLabel(action: string): string {
  switch (action) {
    case 'toggleDictation':
      return 'Toggle dictation';
    case 'newNote':
      return 'New note';
    default:
      return action;
  }
}

export function tierLabel(tier: string): string {
  switch (tier) {
    case 'priority':
      return 'Priority';
    case 'paid':
      return 'Paid';
    default:
      return tier;
  }
}

export function errorText(err: unknown): string {
  if (err && typeof err === 'object') {
    const maybe = err as Partial<CoreError> & { message?: unknown };
    const message = typeof maybe.message === 'string' && maybe.message ? maybe.message : 'Unexpected error';
    return typeof maybe.code === 'string' && maybe.code ? `${message} (${maybe.code})` : message;
  }
  return typeof err === 'string' && err ? err : 'Unexpected error';
}

export function asCoreError(err: unknown): CoreError {
  if (err && typeof err === 'object') {
    const maybe = err as { code?: unknown; message?: unknown; details?: unknown };
    return {
      code: typeof maybe.code === 'string' ? maybe.code : 'E_UNKNOWN',
      message: typeof maybe.message === 'string' ? maybe.message : 'Unexpected error',
      details: maybe.details,
    };
  }
  return { code: 'E_UNKNOWN', message: String(err) };
}

export function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => window.setTimeout(resolve, ms));
}
