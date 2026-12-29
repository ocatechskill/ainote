import type { ProviderSmokeResponse } from '../types';
import { formatClockTime, tierLabel } from '../lib/format';
import { AlertIcon } from './Icons';

interface Props {
  coreOnline: boolean;
  running: boolean;
  response: ProviderSmokeResponse | null;
  error: string | null;
  onRun: () => void;
}

export function ProvidersCard({ coreOnline, running, response, error, onRun }: Props) {
  return (
    <section className="card" aria-labelledby="providers-card-title">
      <div className="card-head">
        <h2 id="providers-card-title">Provider smoke tests</h2>
        <span className="chip">Live HTTPS · Go net/http</span>
      </div>

      <p className="body-text">
        Checks all eight provider endpoints from the Go core in parallel. Set environment variables such as{' '}
        <code>GROQ_API_KEY</code>, <code>OPENROUTER_API_KEY</code>, <code>NVIDIA_API_KEY</code> or{' '}
        <code>OPENAI_API_KEY</code> before launching to turn reachability checks into authenticated checks. Keys stay
        inside the Go process: they are never sent to the UI, rendered, or logged.
      </p>

      <div className="row">
        <button type="button" className="btn primary" onClick={onRun} disabled={!coreOnline || running}>
          {running ? 'Running smoke tests…' : 'Run provider smoke tests'}
        </button>
        {response ? <span className="muted small">checked at {formatClockTime(response.checkedAt)}</span> : null}
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          <AlertIcon /> {error}
        </div>
      ) : null}

      {response ? (
        <div className="provider-list">
          {response.results.map((r) => (
            <article
              key={r.provider}
              className={`provider-row ${r.ok ? 'is-ok' : r.reachable ? 'is-warn' : 'is-bad'}`}
            >
              <div className="provider-top">
                <span className={`dot ${r.ok ? 'dot-ok' : r.reachable ? 'dot-warn' : 'dot-bad'}`} />
                <strong>{r.label}</strong>
                <span className={`tier tier-${r.tier}`}>{tierLabel(r.tier)}</span>
                <span className={`key-chip ${r.keyPresent ? 'key-on' : ''}`}>
                  {r.keyPresent ? (r.authTested ? 'key · auth tested' : 'key set') : 'no key'}
                </span>
                <span className="provider-num">{r.httpStatus ? `HTTP ${r.httpStatus}` : 'no response'}</span>
                <span className="provider-latency">{r.latencyMs} ms</span>
              </div>
              <div className="provider-msg">
                {r.message}
                {r.modelsCount ? ` · ${r.modelsCount} models` : ''}
              </div>
              <div className="provider-env">env: {r.envVars}</div>
            </article>
          ))}
        </div>
      ) : (
        <p className="hint">
          Run the smoke test to check public reachability now. Live Groq/OpenRouter/NVIDIA/OpenAI dictation requests
          require test keys; the standalone <code>ainote-spike.exe providers</code> and <code>live</code> commands use
          the same environment variables.
        </p>
      )}
    </section>
  );
}
