import type { LogEntry } from '../types';

interface Props {
  entries: LogEntry[];
  onClear: () => void;
}

export function EventLog({ entries, onClear }: Props) {
  const newestFirst = [...entries].reverse();
  return (
    <section className="card log-card" aria-labelledby="log-card-title">
      <div className="card-head">
        <h2 id="log-card-title">Event log</h2>
        <button type="button" className="link-btn" onClick={onClear} disabled={entries.length === 0}>
          Clear
        </button>
      </div>
      {newestFirst.length === 0 ? (
        <p className="muted small">IPC responses, hotkey triggers, level summaries and errors will appear here.</p>
      ) : (
        <ol className="log-list" aria-label="Phase 0 event log">
          {newestFirst.map((entry) => (
            <li key={entry.id} className={`log-row kind-${entry.kind}`}>
              <span className="log-time">{entry.time}</span>
              <span className="log-kind">{entry.kind}</span>
              <span className="log-text">{entry.text}</span>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}
