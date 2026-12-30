import { useCallback, useEffect, useRef, useState } from 'react';

import { bridge, request, type CoreError } from '../core-bridge';
import type {
  DictationStartInput,
  DictationStartOutput,
  DictationStopOutput,
  DictationStateEvent,
  DictationFinalEvent,
  DictationErrorEvent,
  DictationPartialEvent,
  DictationState,
} from '../../types';

interface UseDictationOptions {
  /** Create a new note for dictation; returns the new note id. */
  onCreateNote?: (title: string) => Promise<string>;
  /** Insert committed dictation text into the editor for the given session. */
  onInsertText?: (sessionId: string, text: string) => void;
  /** Clear the dictation anchor/attribute when nothing was spoken. */
  onClearAnchor?: (sessionId: string) => void;
  /** Called when dictation finalizes with accumulated text (for autosave flush). */
  onFinalized?: (sessionId: string, text: string) => void;
}

interface UseDictationReturn {
  state: DictationState | null;
  mode: string | null;
  providerId: string | null;
  modelId: string | null;
  text: string;
  partialText: string;
  segments: number;
  failedChunks: number;
  error: string | null;
  code: string | null;
  audioPreserved: boolean;
  cancelled: boolean;
  durationMs: number;
  isActive: boolean;
  isStreaming: boolean;
  start: (input?: DictationStartInput) => Promise<void>;
  stop: () => Promise<void>;
  cancel: () => Promise<void>;
}

/**
 * useDictation orchestrates the live dictation session lifecycle:
 *
 *   - Start guard: rejects if a session is already active, or the core
 *     returns E_NO_PROVIDER / E_NO_KEY / E_MIC_UNAVAILABLE so the UI can
 *     offer a CTA to Settings.
 *   - Auto-create note: when no noteId is given and onCreateNote is set,
 *     creates a "Voice note — <date>" note before starting capture.
 *   - Anchor insertion: callers insert an anchor paragraph (with
 *     dictationSessionId) before calling start; onFinalText appends
 *     committed chunks to that anchor.
 *   - Stop/finalize: flushes pending chunks, persists transcript,
 *     records ready/failed status, emits idle/error state.
 *   - Cancel: discards uncommitted chunks, preserves audio, marks
 *     transcript cancelled.
 *
 * All core calls go through the typed CoreBridge; event subscriptions
 * are cleaned up on unmount.
 */
export function useDictation(opts: UseDictationOptions = {}): UseDictationReturn {
  const {
    onCreateNote,
    onInsertText,
    onClearAnchor,
    onFinalized,
  } = opts;

  const [state, setState] = useState<DictationState | null>(null);
  const [mode, setMode] = useState<string | null>(null);
  const [providerId, setProviderId] = useState<string | null>(null);
  const [modelId, setModelId] = useState<string | null>(null);
  const [text, setText] = useState('');
  const [partialText, setPartialText] = useState('');
  const [segments, setSegments] = useState(0);
  const [failedChunks, setFailedChunks] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [code, setCode] = useState<string | null>(null);
  const [audioPreserved, setAudioPreserved] = useState(false);
  const [cancelled, setCancelled] = useState(false);
  const [durationMs, setDurationMs] = useState(0);

  const sessionIdRef = useRef<string | null>(null);
  const noteIdRef = useRef<string | null>(null);
  const anchorIdRef = useRef<string | null>(null);

  const isActive = state !== null && state !== 'idle' && state !== 'error';
  const isStreaming = mode === 'streaming';

  // ------------------------------------------------------------------
  // Event subscriptions
  // ------------------------------------------------------------------

  useEffect(() => {
    const offState = bridge.on('dictation.state', (evt) => {
      const payload = evt.payload as DictationStateEvent;
      setState(payload.state as DictationState);
      setProviderId(payload.providerId ?? null);
      setModelId(payload.modelId ?? null);
      sessionIdRef.current = payload.sessionId;
    });

    const offFinal = bridge.on('dictation.final', (evt) => {
      const payload = evt.payload as DictationFinalEvent;
      setSegments((s) => s + 1);
      if (payload.text) {
        setText((t) => (t ? `${t} ${payload.text}` : payload.text));
      }
      if (onInsertText && payload.sessionId) {
        onInsertText(payload.sessionId, payload.text);
      }
      sessionIdRef.current = payload.sessionId;
    });

    const offError = bridge.on('dictation.error', (evt) => {
      const payload = evt.payload as DictationErrorEvent;
      setError(payload.error);
      setCode(payload.code ?? null);
      setAudioPreserved(!!payload.audioPreserved);
      setFailedChunks(payload.failedChunks ?? 0);
      setState('error');
      sessionIdRef.current = payload.sessionId;
    });

    const offPartial = bridge.on('dictation.partial', (evt) => {
      const payload = evt.payload as DictationPartialEvent;
      setPartialText(payload.text);
      sessionIdRef.current = payload.sessionId;
    });

    return () => {
      offState();
      offFinal();
      offError();
      offPartial();
    };
  }, [onInsertText]);

  // ------------------------------------------------------------------
  // Start
  // ------------------------------------------------------------------

  const start = useCallback(
    async (input?: DictationStartInput) => {
      setError(null);
      setCode(null);
      setAudioPreserved(false);
      setCancelled(false);
      setText('');
      setPartialText('');
      setSegments(0);
      setFailedChunks(0);

      // Guard: already active.
      if (isActive) {
        const msg = 'A dictation session is already in progress.';
        setError(msg);
        setCode('E_CONFLICT');
        throw new Error(msg);
      }

      let noteId = input?.noteId ?? null;
      let anchorId = input?.anchorId ?? null;

      // Auto-create a note when none is linked.
      if (!noteId && onCreateNote) {
        const title = `Voice note — ${new Date().toLocaleString()}`;
        try {
          noteId = await onCreateNote(title);
        } catch (err) {
          const ce = err as CoreError;
          setError(ce?.message ?? 'Failed to create note for dictation.');
          setCode(ce?.code ?? 'E_INTERNAL');
          throw err;
        }
      }

      noteIdRef.current = noteId;
      anchorIdRef.current = anchorId;

      try {
        const out = await request<DictationStartOutput>('dictation.start', {
          noteId,
          anchorId,
          providerId: input?.providerId ?? undefined,
          modelId: input?.modelId ?? undefined,
          language: input?.language ?? undefined,
          deviceId: input?.deviceId ?? undefined,
        });

        setState(out.state as DictationState);
        setMode(out.mode ?? null);
        setProviderId(out.providerId);
        setModelId(out.modelId);
        sessionIdRef.current = out.sessionId;
        noteIdRef.current = out.noteId ?? noteId;
        anchorIdRef.current = out.anchorId ?? anchorId;
      } catch (err) {
        const ce = err as CoreError;
        // Normalize provider/key/mic errors into actionable UI hints.
        let userMsg = ce?.message ?? 'Dictation could not start.';
        let userCode = ce?.code ?? 'E_INTERNAL';
        switch (ce?.code) {
          case 'E_NO_PROVIDER':
            userMsg =
              'No speech-to-text provider is configured. Add one in Settings → Providers.';
            break;
          case 'E_NO_KEY':
            userMsg =
              'No API key is configured for the selected provider. Add a key in Settings → Providers.';
            break;
          case 'E_MIC_UNAVAILABLE':
          case 'E_MIC_PERMISSION':
            userMsg =
              'Microphone is unavailable or access was denied. Check Windows privacy settings.';
            break;
        }
        setError(userMsg);
        setCode(userCode);
        throw err;
      }
    },
    [isActive, onCreateNote],
  );

  // ------------------------------------------------------------------
  // Stop
  // ------------------------------------------------------------------

  const stop = useCallback(async () => {
    const id = sessionIdRef.current;
    if (!id) {
      const msg = 'No dictation session is active.';
      setError(msg);
      setCode('E_NOT_FOUND');
      throw new Error(msg);
    }

    setState('stopping');

    try {
      const out = await request<DictationStopOutput>('dictation.stop', {
        sessionId: id,
      });

      setState(out.state as DictationState);
      setMode(null);
      setDurationMs(out.durationMs ?? 0);
      setAudioPreserved(!!out.audioPreserved);
      setCancelled(!!out.cancelled);
      setError(out.error ?? null);
      setCode(out.code ?? null);
      setText(out.text ?? '');
      setSegments(out.segments ?? 0);

      // Persist the final accumulated text and flush autosave.
      if (out.text && onFinalized && id) {
        onFinalized(id, out.text);
      }

      // If nothing was spoken, clear the anchor so the note stays clean.
      if (!out.text && onClearAnchor && id) {
        onClearAnchor(id);
      }

      sessionIdRef.current = null;
      noteIdRef.current = null;
      anchorIdRef.current = null;
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Dictation stop failed.');
      setCode(ce?.code ?? 'E_INTERNAL');
      setState('error');
      throw err;
    }
  }, [onClearAnchor, onFinalized]);

  // ------------------------------------------------------------------
  // Cancel
  // ------------------------------------------------------------------

  const cancel = useCallback(async () => {
    const id = sessionIdRef.current;
    if (!id) {
      const msg = 'No dictation session is active.';
      setError(msg);
      setCode('E_NOT_FOUND');
      throw new Error(msg);
    }

    setState('stopping');

    try {
      const out = await request<DictationStopOutput>('dictation.cancel', {
        sessionId: id,
      });

      setState(out.state as DictationState);
      setMode(null);
      setCancelled(true);
      setAudioPreserved(!!out.audioPreserved);
      setError(out.error ?? null);
      setCode(out.code ?? null);

      if (!out.text && onClearAnchor && id) {
        onClearAnchor(id);
      }

      sessionIdRef.current = null;
      noteIdRef.current = null;
      anchorIdRef.current = null;
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Dictation cancel failed.');
      setCode(ce?.code ?? 'E_INTERNAL');
      setState('error');
      throw err;
    }
  }, [onClearAnchor]);

  return {
    state,
    mode,
    providerId,
    modelId,
    text,
    partialText,
    segments,
    failedChunks,
    error,
    code,
    audioPreserved,
    cancelled,
    durationMs,
    isActive,
    isStreaming,
    start,
    stop,
    cancel,
  };
}
