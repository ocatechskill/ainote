import type { HotkeyStatus } from '../types';
import { actionLabel, formatClockTime } from '../lib/format';

interface Props {
  hotkeys: HotkeyStatus[];
  hotkeyCount: number;
  lastHotkey: { action: string; at: string } | null;
  hotkeyToRecordMs: number | null;
}

export function HotkeysCard({ hotkeys, hotkeyCount, lastHotkey, hotkeyToRecordMs }: Props) {
  return (
    <section className="card" aria-labelledby="hotkeys-card-title">
      <div className="card-head">
        <h2 id="hotkeys-card-title">Global hotkeys</h2>
        <span className="chip">Go · RegisterHotKey</span>
      </div>

      {hotkeys.length === 0 ? (
        <p className="muted">No hotkey status reported yet.</p>
      ) : (
        <ul className="hotkey-list">
          {hotkeys.map((h) => (
            <li key={h.action}>
              <div className="hotkey-row">
                <span className="hotkey-action">{actionLabel(h.action)}</span>
                <span className="keys">
                  {h.accelerator.split('+').map((part) => (
                    <kbd key={part}>{part}</kbd>
                  ))}
                </span>
                <span className={`tag ${h.registered ? 'tag-ok' : 'tag-bad'}`}>
                  {h.registered ? 'Registered' : 'Conflict'}
                </span>
              </div>
              {h.error ? <p className="error-text">{h.error}</p> : null}
            </li>
          ))}
        </ul>
      )}

      <div className="metric-row">
        <div className="metric">
          <span>Triggers</span>
          <strong>{hotkeyCount}</strong>
        </div>
        <div className="metric">
          <span>Last action</span>
          <strong>{lastHotkey ? actionLabel(lastHotkey.action) : '—'}</strong>
          {lastHotkey ? <small>{formatClockTime(lastHotkey.at)}</small> : null}
        </div>
        <div className="metric">
          <span>Hotkey → recording</span>
          <strong>{hotkeyToRecordMs != null ? `${hotkeyToRecordMs} ms` : '—'}</strong>
        </div>
      </div>

      <p className="hint">
        Hide AINote to the tray (or focus another app) and press <kbd>Ctrl</kbd>+<kbd>Alt</kbd>+<kbd>Space</kbd> to
        start, then press it again to stop. The window stays hidden while the Go core records. <kbd>Ctrl</kbd>+
        <kbd>Alt</kbd>+<kbd>N</kbd> brings the window back and logs a new-note request.
      </p>
    </section>
  );
}
