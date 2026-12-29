import type { DisplayInfo } from '../types';
import { MODE_LABELS, MODE_ORDER, MODE_SIZES, type WindowMode } from '../modes';
import { HideIcon, RefreshIcon } from './Icons';

interface Props {
  mode: WindowMode;
  solid: boolean;
  trayState: 'idle' | 'ok' | 'error';
  displays: DisplayInfo[];
  onMode: (mode: WindowMode) => void;
  onToggleSolid: () => void;
  onRefreshDisplays: () => void;
  onHide: () => void;
}

export function WindowCard({ mode, solid, trayState, displays, onMode, onToggleSolid, onRefreshDisplays, onHide }: Props) {
  return (
    <section className="card" aria-labelledby="window-card-title">
      <div className="card-head">
        <h2 id="window-card-title">Window &amp; tray</h2>
        <span className={`chip ${trayState === 'ok' ? 'chip-ok' : trayState === 'error' ? 'chip-bad' : ''}`}>
          <i className="dot" />
          Tray {trayState === 'ok' ? 'active' : trayState === 'error' ? 'failed' : 'pending'}
        </span>
      </div>

      <div className="mode-switch" role="group" aria-label="Window mode">
        {MODE_ORDER.map((m) => {
          const size = MODE_SIZES[m];
          return (
            <button
              key={m}
              type="button"
              className={`mode-btn ${mode === m ? 'is-active' : ''}`}
              aria-pressed={mode === m}
              onClick={() => onMode(m)}
            >
              <span>{MODE_LABELS[m]}</span>
              <small>
                {size.width}×{size.height}
              </small>
            </button>
          );
        })}
      </div>

      <div className="row wrap">
        <button type="button" className="btn ghost" onClick={onToggleSolid}>
          {solid ? 'Use glass panel' : 'Use solid panel'}
        </button>
        <button type="button" className="btn ghost" onClick={onRefreshDisplays}>
          <RefreshIcon /> Displays
        </button>
        <button type="button" className="btn ghost" onClick={onHide}>
          <HideIcon /> Hide to tray
        </button>
      </div>

      <div className="display-list" aria-label="Detected displays">
        {displays.length === 0 ? (
          <span className="muted">No display information reported.</span>
        ) : (
          displays.map((d) => (
            <span className="display-chip" key={d.id}>
              Display {d.id + 1} · {d.resolution.width}×{d.resolution.height} · {d.dpi} dpi (
              {Math.round((d.dpi / 96) * 100)}%) · {d.refreshRate} Hz
            </span>
          ))
        )}
      </div>

      <p className="hint">
        Borderless, transparent top-level window. Closing with Alt+F4 is intercepted and hides AINote to the tray; only
        the tray&apos;s <strong>Quit</strong> item exits the app and stops the Go core.
      </p>
    </section>
  );
}
