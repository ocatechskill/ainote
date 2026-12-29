import type { KeychainResult } from '../types';
import { CheckIcon, AlertIcon } from './Icons';

interface Props {
  coreOnline: boolean;
  running: boolean;
  result: KeychainResult | null;
  error: string | null;
  onRun: () => void;
}

export function KeychainCard({ coreOnline, running, result, error, onRun }: Props) {
  return (
    <section className="card" aria-labelledby="keychain-card-title">
      <div className="card-head">
        <h2 id="keychain-card-title">OS keychain</h2>
        <span className="chip">Windows Credential Manager</span>
      </div>

      <p className="body-text">
        Round-trips three throwaway secrets through the OS vault (set → read → compare → delete → confirm gone): a random
        key, a multi-byte Unicode string, and a 512-character key. No test secret is ever returned, displayed, or logged.
      </p>

      <div className="row">
        <button type="button" className="btn primary" onClick={onRun} disabled={!coreOnline || running}>
          {running ? 'Running keychain self-test…' : 'Run keychain self-test'}
        </button>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          <AlertIcon /> {error}
        </div>
      ) : null}

      {result ? (
        <div className="result-panel">
          <div className="result-line">
            <span className={`status-icon ${result.ok ? 'ok' : 'bad'}`}>{result.ok ? <CheckIcon /> : <AlertIcon />}</span>
            <strong>{result.ok ? 'Keychain round-trip passed' : 'Keychain round-trip failed'}</strong>
            <span className="muted small">{result.latencyMs} ms total</span>
          </div>
          <div className="check-grid">
            <span className={result.randomOk ? 'check ok' : 'check bad'}>
              {result.randomOk ? <CheckIcon size={12} /> : <AlertIcon size={12} />} Random key (24 bytes)
            </span>
            <span className={result.unicodeOk ? 'check ok' : 'check bad'}>
              {result.unicodeOk ? <CheckIcon size={12} /> : <AlertIcon size={12} />} Unicode · {result.unicodeChars} chars
            </span>
            <span className={result.longOk ? 'check ok' : 'check bad'}>
              {result.longOk ? <CheckIcon size={12} /> : <AlertIcon size={12} />} Long key · {result.longChars} chars
            </span>
          </div>
          <div className="pathline">
            <span>backend</span>
            <code>
              {result.backend} / {result.service}
            </code>
          </div>
          {result.error && !error ? <p className="error-text">{result.error}</p> : null}
        </div>
      ) : null}
    </section>
  );
}
