import type { AppInfo } from '../types';

type CoreState = 'connecting' | 'online' | 'offline';

interface Props {
  coreState: CoreState;
  info: AppInfo | null;
  pingMs: number | null;
  pinging: boolean;
  onPing: () => void;
}

const STATE_LABEL: Record<CoreState, string> = {
  connecting: 'Connecting…',
  online: 'Online',
  offline: 'Offline',
};

export function CoreCard({ coreState, info, pingMs, pinging, onPing }: Props) {
  return (
    <section className="card" aria-labelledby="core-card-title">
      <div className="card-head">
        <h2 id="core-card-title">Go core</h2>
        <span className={`status-pill status-${coreState}`}>
          <i className="dot" />
          {STATE_LABEL[coreState]}
        </span>
      </div>

      {info ? (
        <>
          <dl className="facts">
            <div>
              <dt>Core</dt>
              <dd>
                {info.name} {info.coreVersion} · IPC v{info.protocol}
              </dd>
            </div>
            <div>
              <dt>Runtime</dt>
              <dd>
                {info.goVersion} · {info.os}/{info.arch} · pid {info.pid}
              </dd>
            </div>
            <div>
              <dt>Audio</dt>
              <dd>{info.audioBackend}</dd>
            </div>
            <div>
              <dt>Secrets</dt>
              <dd>{info.keychainBackend}</dd>
            </div>
          </dl>

          <div className="pathline" title={info.logFile}>
            <span>core.log</span>
            <code>{info.logFile || '(not configured)'}</code>
          </div>
          <div className="pathline" title={info.recordingDir}>
            <span>recordings</span>
            <code>{info.recordingDir}</code>
          </div>

          <div className="row">
            <button type="button" className="btn ghost" onClick={onPing} disabled={pinging}>
              {pinging ? 'Pinging…' : 'Ping core'}
            </button>
            <span className="muted">{pingMs != null ? `round-trip ${pingMs} ms` : 'no ping yet'}</span>
          </div>
        </>
      ) : (
        <p className="muted">
          {coreState === 'offline'
            ? 'The Go core did not answer. Check %LOCALAPPDATA%\\AINote\\logs\\core.log, then restart the app.'
            : 'Waiting for the Neutralino extension handshake and the Go core WebSocket…'}
        </p>
      )}
    </section>
  );
}
