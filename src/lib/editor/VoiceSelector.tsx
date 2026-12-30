import { useCallback, useEffect, useRef, useState } from 'react';
import { request, CORE_METHODS, type Model } from '../core-bridge';
import type { CoreError } from '../core-bridge';

export interface VoiceSelectorProps {
  provider: string;
  value: string;
  onChange: (voiceId: string) => void;
  disabled?: boolean;
}

/**
 * VoiceSelector is a searchable TTS voice picker with live catalog discovery.
 */
export function VoiceSelector({
  provider,
  value,
  onChange,
  disabled = false,
}: VoiceSelectorProps) {
  const [voices, setVoices] = useState<Model[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const inputRef = useRef<HTMLInputElement>(null);

  const loadVoices = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await request<{ voices: Model[]; provider: string }>(
        CORE_METHODS.voicesList,
        { provider },
        { timeoutMs: 15_000 }
      );
      setVoices(res.voices ?? []);
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to load voices');
      setVoices([]);
    } finally {
      setLoading(false);
    }
  }, [provider]);

  useEffect(() => {
    void loadVoices();
  }, [loadVoices]);

  const filtered = voices.filter((v) => {
    const q = search.toLowerCase();
    return v.id.toLowerCase().includes(q) || (v.name ?? '').toLowerCase().includes(q);
  });

  const handleSelect = useCallback((voiceId: string) => {
    onChange(voiceId);
  }, [onChange]);

  const handleSearchChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    setSearch(e.target.value);
    setError(null);
  }, []);

  return (
    <div className="voice-selector">
      <div className="voice-selector-header">
        <label className="voice-label">Voice</label>
        {error && <span className="model-error">{error}</span>}
      </div>

      <div className="model-search">
        <input
          ref={inputRef}
          type="text"
          className="model-search-input"
          value={search}
          onChange={handleSearchChange}
          placeholder="Search voices…"
          disabled={disabled || loading}
          autoComplete="off"
          spellCheck={false}
        />
        {loading && <span className="model-loading">loading…</span>}
      </div>

      <div className="model-list">
        {filtered.length === 0 && !loading && (
          <div className="model-empty">No voices found for {provider}.</div>
        )}
        {filtered.length === 0 && loading && (
          <div className="model-empty">Loading voices…</div>
        )}
        {filtered.map((v) => (
          <button
            key={v.id}
            type="button"
            className={`model-option ${value === v.id ? 'is-active' : ''} ${v.source === 'manual' ? 'is-manual' : ''}`}
            onClick={() => handleSelect(v.id)}
            disabled={disabled}
            title={v.name ?? v.id}
          >
            <span className="model-option-id">{v.id}</span>
            {v.name && v.name !== v.id && (
              <span className="model-option-name">{v.name}</span>
            )}
          </button>
        ))}
      </div>
    </div>
  );
}

export default VoiceSelector;
