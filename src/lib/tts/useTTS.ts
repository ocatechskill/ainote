import { useCallback, useEffect, useRef, useState } from 'react';

import {
  request,
  type CoreError,
  type AssetChunk,
  type AssetReadChunkInput,
  type TTSCancelInput,
  type TTSCancelOutput,
  type TTSSynthesizeInput,
  type TTSSynthesizeResult,
} from '../core-bridge';

interface UseTTSOptions {
  /** Called when playback starts. */
  onPlayStart?: () => void;
  /** Called when playback ends naturally. */
  onPlayEnd?: () => void;
  /** Called when playback errors. */
  onPlayError?: (msg: string) => void;
}

interface UseTTSReturn {
  /** Whether a synthesis is in progress. */
  synthesizing: boolean;
  /** Whether audio is currently playing. */
  playing: boolean;
  /** Current playback position in seconds. */
  currentTime: number;
  /** Total duration in seconds. */
  duration: number;
  /** Any error from synthesis or playback. */
  error: string | null;
  /** The current asset ID (if any). */
  assetId: string | null;
  /** Blob URL for the synthesized audio (if any). */
  blobUrl: string | null;
  /** Synthesize text and prepare for playback. */
  synthesize: (input: TTSSynthesizeInput) => Promise<void>;
  /** Play the current asset. */
  play: () => Promise<void>;
  /** Pause playback. */
  pause: () => void;
  /** Stop playback and revoke the blob URL. */
  stop: () => void;
  /** Seek to a time in seconds. */
  seek: (seconds: number) => void;
  /** Cancel synthesis/playback and clean up. */
  cancel: () => Promise<void>;
  /** Set the sink ID (audio output device). */
  setSinkId: (deviceId: string) => Promise<void>;
}

/**
 * useTTS handles text-to-speech synthesis and playback.
 *
 * Flow:
 *   1. synthesize() calls tts.synthesize → gets assetId + metadata
 *   2. Fetches all chunks via assets.readChunk sequentially
 *   3. Builds a Blob URL and creates an HTMLAudioElement
 *   4. play() / pause() / stop() control playback
 *   5. cancel() revokes the blob URL and stops playback
 *
 * The audio element is created lazily on first synthesis and cleaned up on
 * unmount or cancel.
 */
export function useTTS(opts: UseTTSOptions = {}): UseTTSReturn {
  const { onPlayStart, onPlayEnd, onPlayError } = opts;

  const [synthesizing, setSynthesizing] = useState(false);
  const [playing, setPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [assetId, setAssetId] = useState<string | null>(null);
  const [blobUrl, setBlobUrl] = useState<string | null>(null);

  const audioRef = useRef<HTMLAudioElement | null>(null);
  const blobUrlRef = useRef<string | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  // ------------------------------------------------------------------
  // Cleanup on unmount
  // ------------------------------------------------------------------

  useEffect(() => {
    return () => {
      stopPlayback();
      revokeBlobUrl();
    };
  }, []);

  // ------------------------------------------------------------------
  // Helpers
  // ------------------------------------------------------------------

  function revokeBlobUrl() {
    if (blobUrlRef.current) {
      try {
        URL.revokeObjectURL(blobUrlRef.current);
      } catch {
        // ignore
      }
      blobUrlRef.current = null;
    }
    setBlobUrl(null);
  }

  function stopPlayback() {
    if (audioRef.current) {
      audioRef.current.pause();
      audioRef.current.src = '';
      audioRef.current.removeEventListener('timeupdate', handleTimeUpdate);
      audioRef.current.removeEventListener('ended', handleEnded);
      audioRef.current.removeEventListener('error', handleAudioError);
      audioRef.current = null;
    }
    setPlaying(false);
    setCurrentTime(0);
  }

  function handleTimeUpdate() {
    if (audioRef.current) {
      setCurrentTime(audioRef.current.currentTime);
    }
  }

  function handleEnded() {
    setPlaying(false);
    onPlayEnd?.();
  }

  function handleAudioError() {
    const msg = audioRef.current?.error?.message ?? 'Playback error';
    setError(msg);
    setPlaying(false);
    onPlayError?.(msg);
  }

  function createAudioElement(blobUrl: string): HTMLAudioElement {
    const el = new Audio(blobUrl);
    el.addEventListener('timeupdate', handleTimeUpdate);
    el.addEventListener('ended', handleEnded);
    el.addEventListener('error', handleAudioError);
    return el;
  }

  // ------------------------------------------------------------------
  // Synthesize
  // ------------------------------------------------------------------

  const synthesize = useCallback(
    async (input: TTSSynthesizeInput) => {
      setError(null);
      setSynthesizing(true);

      // Cancel any in-flight synthesis.
      if (abortRef.current) {
        abortRef.current.abort();
      }
      const abort = new AbortController();
      abortRef.current = abort;

      // Stop any current playback and revoke old blob URL.
      stopPlayback();
      revokeBlobUrl();
      setAssetId(null);

      try {
        const res = await request<TTSSynthesizeResult>('tts.synthesize', input, {
          timeoutMs: 60_000,
        });

        if (abort.signal.aborted) return;

        setAssetId(res.assetId);
        setDuration(0);

        // Fetch all chunks sequentially and build a Blob.
        const chunks: ArrayBuffer[] = [];
        let offset = 0;
        const chunkLength = 256 * 1024; // 256 KB chunks

        while (!abort.signal.aborted) {
          const chunkRes = await request<{ chunk: AssetChunk }>('assets.readChunk', {
            assetId: res.assetId,
            offset,
            length: chunkLength,
          } as AssetReadChunkInput, { timeoutMs: 30_000 });

          const chunk = chunkRes.chunk;
          if (!chunk) break;

          const bytes = base64ToBytes(chunk.data);
          chunks.push(toArrayBuffer(bytes));

          offset = chunk.nextOffset;
          if (chunk.eof || !chunk.nextOffset) break;
        }

        if (abort.signal.aborted) return;

        const blob = new Blob(chunks, { type: res.mimeType });
        const url = URL.createObjectURL(blob);
        blobUrlRef.current = url;
        setBlobUrl(url);

        // Create audio element.
        const el = createAudioElement(url);
        audioRef.current = el;
        setDuration(el.duration || 0);

        setSynthesizing(false);
      } catch (err) {
        if (abort.signal.aborted) return;
        const ce = err as CoreError;
        setError(ce?.message ?? 'Synthesis failed.');
        setSynthesizing(false);
        stopPlayback();
        revokeBlobUrl();
        setAssetId(null);
      }
    },
    [],
  );

  // ------------------------------------------------------------------
  // Play / Pause / Stop / Seek / Cancel
  // ------------------------------------------------------------------

  const play = useCallback(async () => {
    if (!audioRef.current) {
      setError('No audio available. Synthesize first.');
      return;
    }
    setError(null);
    try {
      await audioRef.current.play();
      setPlaying(true);
      onPlayStart?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Playback failed.';
      setError(msg);
      setPlaying(false);
      onPlayError?.(msg);
    }
  }, [onPlayStart, onPlayError]);

  const pause = useCallback(() => {
    if (audioRef.current) {
      audioRef.current.pause();
    }
    setPlaying(false);
  }, []);

  const stop = useCallback(() => {
    stopPlayback();
    revokeBlobUrl();
    setAssetId(null);
  }, []);

  const seek = useCallback((seconds: number) => {
    if (audioRef.current) {
      audioRef.current.currentTime = Math.max(0, seconds);
    }
    setCurrentTime(Math.max(0, seconds));
  }, []);

  const cancel = useCallback(async () => {
    if (abortRef.current) {
      abortRef.current.abort();
      abortRef.current = null;
    }
    // Optionally notify the core that we're done with this asset.
    const id = assetId;
    if (id) {
      try {
        await request<TTSCancelOutput>('tts.cancel', { assetId: id } as TTSCancelInput, {
          timeoutMs: 5_000,
        });
      } catch {
        // Cancel is best-effort; ignore errors.
      }
    }
    stopPlayback();
    revokeBlobUrl();
    setAssetId(null);
    setError(null);
    setSynthesizing(false);
    setDuration(0);
  }, [assetId]);

  const setSinkId = useCallback(async (deviceId: string) => {
    if (!audioRef.current) return;
    try {
      await (audioRef.current as any).setSinkId?.(deviceId);
    } catch {
      // setSinkId not supported or device unavailable.
    }
  }, []);

  return {
    synthesizing,
    playing,
    currentTime,
    duration,
    error,
    assetId,
    blobUrl,
    synthesize,
    play,
    pause,
    stop,
    seek,
    cancel,
    setSinkId,
  };
}

// ------------------------------------------------------------------
// Utilities
// ------------------------------------------------------------------

function base64ToBytes(base64: string): Uint8Array {
  const bin = atob(base64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return bytes;
}

function toArrayBuffer(bytes: Uint8Array): ArrayBuffer {
  return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer;
}
