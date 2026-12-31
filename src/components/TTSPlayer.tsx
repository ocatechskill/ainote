import { forwardRef, useCallback, useEffect, useImperativeHandle, useRef, useState } from 'react';

import { useTTS } from '../lib/tts/useTTS';
import { request } from '../lib/core-bridge';
import { onProvidersChanged } from '../lib/provider-events';
import type { ProviderConfig, ProviderPresetView } from '../types';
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

  // Provider/model/voice selection when the parent does not pin them.
  const [ttsOptions, setTtsOptions] = useState<Array<{
    id: string;
    name: string;
    models: string[];
    voices: string[];
  }>>([]);
  const [selectedProvider, setSelectedProvider] = useState(providerId ?? '');
  const [selectedModel, setSelectedModel] = useState(modelId ?? '');
  const [selectedVoice, setSelectedVoice] = useState(voiceId ?? '');
  const [providersVersion, setProvidersVersion] = useState(0);
  const providerRef = useRef(providerId ?? '');
  const modelRef = useRef(modelId ?? '');
  const voiceRef = useRef(voiceId ?? '');

  const effectiveProvider = providerId || selectedProvider;
  const effectiveModel = modelId || selectedModel;
  const effectiveVoice = voiceId || selectedVoice;

  useEffect(() => {
    if (providerId !== undefined || disabled) return;
    return onProvidersChanged(() => setProvidersVersion((v) => v + 1));
  }, [providerId, disabled]);

  useEffect(() => {
    if (providerId !== undefined || disabled) return;
    let cancelled = false;
    void (async () => {
      try {
        const [presetsRes, configsRes] = await Promise.all([
          request<{ presets: ProviderPresetView[] }>('providers.presets', undefined, { timeoutMs: 10_000 }),
          request<{ configs: ProviderConfig[] }>('providers.list', undefined, { timeoutMs: 10_000 }),
        ]);
        if (cancelled) return;
        const presets = presetsRes?.presets ?? [];
        const configs = configsRes?.configs ?? [];
        const presetById = new Map(presets.map((p) => [p.id, p]));
        const usable = configs.filter((c) => {
          const preset = presetById.get(c.providerId);
          return c.isEnabled && c.hasKey && !!preset?.capabilities.includes('tts');
        });
        const options = usable.map((c) => {
          const preset = presetById.get(c.providerId);
          return {
            id: c.providerId,
            name: preset?.name ?? c.providerId,
            models: [c.ttsModel, ...(preset?.ttsModels ?? [])].filter(
              (v, i, arr): v is string => !!v && arr.indexOf(v) === i,
            ),
            voices: [c.ttsVoice, ...(preset?.ttsVoices ?? [])].filter(
              (v, i, arr): v is string => !!v && arr.indexOf(v) === i,
            ),
          };
        });
        setTtsOptions(options);
        if (options.length === 0) {
          providerRef.current = '';
          modelRef.current = '';
          voiceRef.current = '';
          setSelectedProvider('');
          setSelectedModel('');
          setSelectedVoice('');
          return;
        }

        let nextProvider = providerRef.current;
        let nextModel = modelRef.current;
        let nextVoice = voiceRef.current;
        if (!nextProvider || !options.some((o) => o.id === nextProvider)) {
          nextProvider = options[0].id;
          let routeModel = '';
          let routeVoice = '';
          try {
            const routesRes = await request<{ routes: Array<{ task: string; providerId: string; modelId?: string; voiceId?: string }> }>(
              'providers.routes',
              undefined,
              { timeoutMs: 10_000 },
            );
            if (cancelled) return;
            const route = routesRes?.routes?.find((r) => r.task === 'tts');
            if (route && options.some((o) => o.id === route.providerId)) {
              nextProvider = route.providerId;
              routeModel = route.modelId ?? '';
              routeVoice = route.voiceId ?? '';
            }
          } catch {
            // Fall back to the first configured TTS provider.
          }
          const chosen = options.find((o) => o.id === nextProvider) ?? options[0];
          nextProvider = chosen.id;
          nextModel = routeModel || chosen.models[0] || '';
          nextVoice = routeVoice || chosen.voices[0] || '';
        } else {
          const chosen = options.find((o) => o.id === nextProvider)!;
          if (!nextModel || !chosen.models.includes(nextModel)) {
            nextModel = chosen.models[0] || '';
          }
          if (!nextVoice || !chosen.voices.includes(nextVoice)) {
            nextVoice = chosen.voices[0] || '';
          }
        }
        if (
          providerRef.current !== nextProvider ||
          modelRef.current !== nextModel ||
          voiceRef.current !== nextVoice
        ) {
          providerRef.current = nextProvider;
          modelRef.current = nextModel;
          voiceRef.current = nextVoice;
          setSelectedProvider(nextProvider);
          setSelectedModel(nextModel);
          setSelectedVoice(nextVoice);
        }
      } catch {
        // Leave the selector empty; the empty state explains what is needed.
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [providerId, disabled, providersVersion]);

  const handleProviderSelect = useCallback((nextId: string) => {
    const chosen = ttsOptions.find((o) => o.id === nextId);
    const nextModel = chosen?.models[0] ?? '';
    const nextVoice = chosen?.voices[0] ?? '';
    providerRef.current = nextId;
    modelRef.current = nextModel;
    voiceRef.current = nextVoice;
    setSelectedProvider(nextId);
    setSelectedModel(nextModel);
    setSelectedVoice(nextVoice);
  }, [ttsOptions]);

  const canSynthesize = !disabled && !!text && !!effectiveProvider && !!effectiveModel && !!effectiveVoice;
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
      provider: effectiveProvider,
      model: effectiveModel,
      voice: effectiveVoice,
      text: text!,
      format: DEFAULT_FORMAT,
      speed: DEFAULT_SPEED,
    });
  }, [canSynthesize, synthesize, effectiveProvider, effectiveModel, effectiveVoice, text]);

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

  const selectedTtsOption = ttsOptions.find((o) => o.id === effectiveProvider);

  return (
    <section className={`card tts-player ${synthesizing ? 'is-loading' : ''}`} aria-label="Text-to-speech player">
      <div className="card-head">
        <h3>Read aloud</h3>
        {disabled && <span className="chip chip-warn">No TTS provider</span>}
      </div>

      {providerId === undefined && ttsOptions.length > 0 && (
        <div className="tts-provider-controls">
          <select
            className="tts-select"
            aria-label="TTS provider"
            value={effectiveProvider}
            onChange={(e) => handleProviderSelect(e.target.value)}
            disabled={synthesizing}
          >
            {ttsOptions.map((o) => (
              <option key={o.id} value={o.id}>
                {o.name}
              </option>
            ))}
          </select>
          <select
            className="tts-select"
            aria-label="TTS model"
            value={effectiveModel}
            onChange={(e) => {
              modelRef.current = e.target.value;
              setSelectedModel(e.target.value);
            }}
            disabled={synthesizing}
          >
            {(selectedTtsOption?.models ?? []).map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
          <select
            className="tts-select"
            aria-label="TTS voice"
            value={effectiveVoice}
            onChange={(e) => {
              voiceRef.current = e.target.value;
              setSelectedVoice(e.target.value);
            }}
            disabled={synthesizing}
          >
            {(selectedTtsOption?.voices ?? []).map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </select>
        </div>
      )}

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
          {ttsOptions.length === 0
            ? 'Configure a TTS provider (OpenAI, OpenRouter, Groq, ElevenLabs, Deepgram, or Custom) in Settings → Providers to enable read-aloud.'
            : 'Add note text to enable read-aloud.'}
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
