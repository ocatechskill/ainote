import type { AudioSummary, DeviceInfo, RecordingView } from '../types';
import { formatBytes, formatSeconds, formatTimer, rmsToPercent } from '../lib/format';
import { RecordIcon, RefreshIcon, StopIcon } from './Icons';

interface Props {
  coreOnline: boolean;
  devices: DeviceInfo[];
  devicesError: string | null;
  devicesLoading: boolean;
  recording: RecordingView | null;
  busy: boolean;
  elapsedMs: number;
  levelRms: number;
  levelDurationMs: number | null;
  summary: AudioSummary | null;
  audioError: string | null;
  preferredDeviceId: string | null;
  onStart: (maxDurationMs: number, deviceId?: string) => void;
  onStop: () => void;
  onRefreshDevices: () => void;
  onDeviceChange: (deviceId: string) => void;
}

const AUTO_STOP_OPTIONS = [5, 15, 30];

export function AudioCard({
  coreOnline,
  devices,
  devicesError,
  devicesLoading,
  recording,
  busy,
  elapsedMs,
  levelRms,
  levelDurationMs,
  summary,
  audioError,
  preferredDeviceId,
  onStart,
  onStop,
  onRefreshDevices,
  onDeviceChange,
}: Props) {
  const levelPct = rmsToPercent(levelRms);
  const unavailable = !coreOnline || busy;
  const remainingMs =
    recording && recording.maxDurationMs > 0 ? Math.max(0, recording.maxDurationMs - elapsedMs) : null;

  return (
    <section className={`card audio-card ${recording ? 'is-recording' : ''}`} aria-labelledby="audio-card-title">
      <div className="card-head">
        <h2 id="audio-card-title">Microphone</h2>
        <span className="chip">16 kHz · mono · PCM16 WAV</span>
      </div>

      <div className="device-block">
        <div className="block-label">
          <span>Capture devices</span>
          <button type="button" className="link-btn" onClick={onRefreshDevices} disabled={!coreOnline || devicesLoading}>
            <RefreshIcon size={12} /> {devicesLoading ? 'Scanning…' : 'Refresh'}
          </button>
        </div>
        <div className="device-select">
          <label htmlFor="mic-select">Input device:</label>
          <select
            id="mic-select"
            value={preferredDeviceId ?? ''}
            onChange={(e) => onDeviceChange(e.target.value)}
            disabled={!coreOnline || devicesLoading || devices.length === 0}
          >
            <option value="">System default</option>
            {devices.map((d) => (
              <option key={d.id} value={d.id}>
                {d.name || 'Unnamed device'} {d.isDefault ? ' (default)' : ''}
              </option>
            ))}
          </select>
        </div>
        {devices.length > 0 ? (
          <ul className="device-list">
            {devices.map((d) => (
              <li key={d.id}>
                <span className={`dot ${d.isDefault ? 'dot-on' : ''}`} />
                <span className="device-name" title={d.id}>
                  {d.name || 'Unnamed capture device'}
                </span>
                {d.isDefault ? <span className="tag tag-ok">Default</span> : null}
                {preferredDeviceId === d.id ? <span className="tag tag-active">Selected</span> : null}
              </li>
            ))}
          </ul>
        ) : (
          <p className="muted small">
            {devicesError
              ? `Could not list microphones: ${devicesError}`
              : devicesLoading
                ? 'Querying WASAPI capture endpoints…'
                : 'No active capture devices reported yet.'}
          </p>
        )}
      </div>

      {recording ? (
        <div className="rec-live" aria-live="polite">
          <div className="rec-live-head">
            <span className="rec-badge">
              <i className="live-dot" /> REC
            </span>
            <strong className="rec-timer">{formatTimer(elapsedMs)}</strong>
            <span className="muted small">
              {remainingMs != null ? `auto-stop in ${(remainingMs / 1000).toFixed(1)} s` : 'manual stop'}
            </span>
          </div>
          <div
            className="meter"
            role="meter"
            aria-label="Microphone input level"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={levelPct}
          >
            <div className="meter-fill" style={{ width: `${levelPct}%` }} />
          </div>
          <div className="meter-meta">
            <span>
              RMS {levelRms.toFixed(4)} · {levelPct}%
            </span>
            <span>
              {levelDurationMs != null ? `${(levelDurationMs / 1000).toFixed(1)} s captured` : 'waiting for samples…'}
            </span>
          </div>
          <div className="pathline" title={recording.path}>
            <span>writing</span>
            <code>{recording.path}</code>
          </div>
        </div>
      ) : (
        <div className="row wrap">
          <button
            type="button"
            className="btn primary"
            onClick={() => onStart(0, preferredDeviceId || undefined)}
            disabled={unavailable}
          >
            <RecordIcon /> Start recording
          </button>
          {AUTO_STOP_OPTIONS.map((seconds) => (
            <button
              key={seconds}
              type="button"
              className="btn ghost"
              onClick={() => onStart(seconds * 1000, preferredDeviceId || undefined)}
              disabled={unavailable}
            >
              {seconds}s auto-stop
            </button>
          ))}
        </div>
      )}

      {recording ? (
        <div className="row">
          <button type="button" className="btn danger" onClick={onStop}>
            <StopIcon /> Stop &amp; save WAV
          </button>
          <span className="muted small">Audio is written continuously; stopping finalizes the WAV header.</span>
        </div>
      ) : null}

      {audioError ? (
        <div className="alert alert-error" role="alert">
          {audioError}
        </div>
      ) : null}

      {summary ? (
        <div className={`summary ${summary.wavValid ? '' : 'summary-bad'}`} aria-label="Last recording summary">
          <div className="summary-head">
            <span>Last recording</span>
            <span className={`tag ${summary.wavValid ? 'tag-ok' : 'tag-bad'}`}>
              {summary.wavValid ? 'WAV valid' : 'WAV invalid'}
            </span>
          </div>
          <dl className="facts compact">
            <div>
              <dt>Duration</dt>
              <dd>
                {formatSeconds(summary.durationMs)} · {summary.autoStopped ? 'auto-stopped' : 'stopped manually'}
              </dd>
            </div>
            <div>
              <dt>Payload</dt>
              <dd>
                {formatBytes(summary.dataBytes)} · {summary.sampleRate} Hz · {summary.channels} ch · PCM
                {summary.bitsPerSample}
              </dd>
            </div>
            <div>
              <dt>Level</dt>
              <dd>
                RMS avg {summary.rmsAverage.toFixed(4)} · peak {summary.rmsPeak.toFixed(4)}
              </dd>
            </div>
            <div>
              <dt>Device</dt>
              <dd>{summary.device}</dd>
            </div>
          </dl>
          {summary.wavError ? <p className="error-text">{summary.wavError}</p> : null}
          <div className="pathline" title={summary.path}>
            <span>file</span>
            <code>{summary.path}</code>
          </div>
        </div>
      ) : null}
    </section>
  );
}
