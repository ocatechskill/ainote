import { forwardRef, useCallback, useEffect, useImperativeHandle, useState } from 'react';

import { useTTS } from '../lib/tts/useTTS';
import { PlayIcon, PauseIcon, StopIcon, DownloadIcon, CopyIcon } from './Icons';

interface Props {
  /** Text to synthesize. If empty, the player is disabled. */
  text?: string;
  /** Provider id to use for synthesis. */
  providerId?: string;
  /** TTS model id. */
  modelId?: string;
  /** TTS voice id. */
  voiceId?: string;
  /** Whether the player is disabled (e.g., no TTS provider configured). */
  disabled?: boolean;
  /** Auto-play when synthesis completes. */
  autoPlay?: boolean;
  /** Called when playback starts/ends. */
  onPlayStart?: () => void;
  onPlayEnd?: () => void;
}

export interface TTSPlayerHandle {
  pause: () => void;
  stop: () => void;
}

const DEFAULT_FORMAT: 'mp3' = 'mp3';
const DEFAULT_SPEED = 1;

export const TTSPlayer = forwardRef<TTSPlayerHandle, Props>(({
  text,
  providerId,
  modelId,
  voiceId,
  disabled = false,
  autoPlay = false,
  onPlayStart,
  onPlayEnd,
}, ref) => {
  const {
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
  } = useTTS({ onPlayStart, onPlayEnd });

  const [volume, setVolume] = useState(1);
  const [copyTimeout, setCopyTimeout] = useState<ReturnType<typeof setTimeout> | null>(null);

  const canSynthesize = !disabled && !!text && !!providerId && !!modelId && !!voiceId;
  const canPlay = !!assetId && !disabled;

  // Auto-play when synthesis completes.
  useEffect(() => {
    if (autoPlay && assetId && !playing && !synthesizing && !error) {
      void play();
    }
  }, [assetId, autoPlay, playing, synthesizing, error, play]);

  // Expose imperative handle.
  useImperativeHandle(ref, () => ({ pause, stop }), [pause, stop]);

  const handleSynthesize = useCallback(async () => {
    if (!canSynthesize) return;
    await synthesize({
      provider: providerId!,
      model: modelId!,
      voice: voiceId!,
      text: text!,
      format: DEFAULT_FORMAT,
      speed: DEFAULT_SPEED,
    });
  }, [canSynthesize, synthesize, providerId, modelId, voiceId, text]);

  const handlePlayPause = useCallback(async () => {
    if (playing) {
      pause();
    } else {
      await play();
    }
  }, [playing, play, pause]);

  const handleStop = useCallback(() => {
    stop();
  }, [stop]);

  const handleCancel = useCallback(async () => {
    await cancel();
  }, [cancel]);

  const handleSeek = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    const value = parseFloat(e.target.value);
    seek(value);
  }, [seek]);

  const handleVolumeChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    setVolume(parseFloat(e.target.value));
  }, []);

  const handleExport = useCallback(() => {
    if (!blobUrl) return;
    const link = document.createElement('a');
    link.href = blobUrl;
    link.download = `tts-${assetId?.slice(0, 8) ?? 'audio'}.mp3`;
    document.body.appendChild(link);
    link.click();
    document.body.removeChild(link);
  }, [blobUrl, assetId]);

  const handleCopy = useCallback(() => {
    if (!text) return;
    navigator.clipboard.writeText(text!);
    setCopyTimeout(setTimeout(() => setCopyTimeout(null as any), 2000));
  }, [text]);

  const formatTime = (sec: number) => {
    if (!isFinite(sec) || sec < 0) return '--:--';
    const m = Math.floor(sec / 60);
    const s = Math.floor(sec % 60);
    return `${m}:${s.toString().padStart(2, '0')}`;
  };

  return (
    <section className={`card tts-player ${synthesizing ? 'is-loading' : ''}`} aria-label="Text-to-speech player">
      <div className="card-head">
        <h3>Read aloud</h3>
        {disabled && <span className="chip chip-warn">No TTS provider</span>}
      </div>

      {error && (
        <div className="alert alert-error" role="alert">
          {error}
          <button
            type="button"
            className="icon-btn"
            onClick={handleCancel}
            title="Dismiss"
            aria-label="Dismiss error"
          >
            &times;
          </button>
        </div>
      )}

      {!canSynthesize && !disabled && !assetId ? (
        <div className="empty-state">
          Configure a TTS provider (OpenAI, OpenRouter, Groq, or Custom) in Settings → Providers
          to enable read-aloud.
        </div>
      ) : null}

      {canSynthesize && (
        <div className="tts-controls">
          <button
            type="button"
            className={`btn ${synthesizing ? 'is-loading' : ''}`}
            onClick={handleSynthesize}
            disabled={!canSynthesize || synthesizing}
          >
            {synthesizing ? 'Synthesizing…' : 'Speak'}
          </button>
          <button
            type="button"
            className="btn danger"
            onClick={handleCancel}
            disabled={!canPlay && !synthesizing}
          >
            <StopIcon size={14} /> Cancel
          </button>
        </div>
      )}

      {assetId && (
        <div className="tts-playback">
          <div className="playback-row">
            <button
              type="button"
              className="icon-btn"
              onClick={handlePlayPause}
              disabled={!canPlay || synthesizing}
              aria-label={playing ? 'Pause' : 'Play'}
            >
              {playing ? <PauseIcon size={16} /> : <PlayIcon size={16} />}
            </button>
            <button
              type="button"
              className="icon-btn"
              onClick={handleStop}
              disabled={!canPlay}
              title="Stop"
              aria-label="Stop"
            >
              <StopIcon size={14} />
            </button>
            <div className="progress">
              <input
                type="range"
                min="0"
                max={duration > 0 ? duration : 1}
                value={currentTime}
                onChange={handleSeek}
                disabled={!canPlay}
              />
              <span className="time">
                {formatTime(currentTime)} / {formatTime(duration)}
              </span>
            </div>
            <div className="volume">
              <span className="muted small">Vol</span>
              <input
                type="range"
                min="0"
                max="1"
                step="0.1"
                value={volume}
                onChange={handleVolumeChange}
              />
            </div>
            <div className="playback-actions">
              <button
                type="button"
                className="icon-btn ghost"
                onClick={handleExport}
                disabled={!assetId}
                title="Export to file"
                aria-label="Export"
              >
                <DownloadIcon size={14} />
              </button>
              <button
                type="button"
                className="icon-btn ghost"
                onClick={handleCopy}
                disabled={!text}
                title={copyTimeout ? 'Copied!' : 'Copy text'}
                aria-label={copyTimeout ? 'Copied!' : 'Copy text'}
              >
                <CopyIcon size={14} />
              </button>
            </div>
          </div>
          {assetId && (
            <div className="asset-info">
              <span className="muted small">Asset:</span>{' '}
              <code className="asset-id">{assetId.slice(0, 12)}…</code>
            </div>
          )}
        </div>
      )}
    </section>
  );
});

export default TTSPlayer;
