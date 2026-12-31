export const PROVIDERS_CHANGED_EVENT = 'ainote:providers-changed';

/** Notify mounted provider pickers (AI actions, read-aloud, etc.) that configs changed. */
export function notifyProvidersChanged(): void {
  if (typeof window === 'undefined') return;
  window.dispatchEvent(new Event(PROVIDERS_CHANGED_EVENT));
}

/** Subscribe to provider config changes; returns an unsubscribe function. */
export function onProvidersChanged(handler: () => void): () => void {
  if (typeof window === 'undefined') return () => {};
  window.addEventListener(PROVIDERS_CHANGED_EVENT, handler);
  return () => window.removeEventListener(PROVIDERS_CHANGED_EVENT, handler);
}
