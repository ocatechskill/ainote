import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { request, CORE_METHODS, type Model } from '../core-bridge';
import type { CoreError } from '../core-bridge';

export interface ModelSelectorProps {
  provider: string;
  capability: 'chat' | 'stt' | 'tts';
  value: string;
  onChange: (modelId: string) => void;
  disabled?: boolean;
  /** Extra model IDs to show (configured model + provider preset defaults). */
  suggestedModels?: string[];
}

/**
 * ModelSelector is a searchable model picker with live catalog discovery.
 * It fetches models from the Go core (which caches with TTL), filters by
 * capability, and always includes the configured/preset model suggestions so
 * the picker works even when live discovery is unavailable or unauthenticated.
 */
export function ModelSelector({
  provider,
  capability,
  value,
  onChange,
  disabled = false,
  suggestedModels,
}: ModelSelectorProps) {
  const [models, setModels] = useState<Model[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [showCustom, setShowCustom] = useState(false);
  const [customValue, setCustomValue] = useState(value);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    setCustomValue(value);
  }, [value]);

  const loadModels = useCallback(async () => {
    if (!provider) {
      setModels([]);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const res = await request<{ models: Model[]; provider: string }>(
        CORE_METHODS.modelsList,
        { provider, capability },
        { timeoutMs: 15_000 }
      );
      setModels(res?.models ?? []);
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to load models');
      setModels([]);
    } finally {
      setLoading(false);
    }
  }, [provider, capability]);

  useEffect(() => {
    void loadModels();
  }, [loadModels]);

  const mergedModels = useMemo(() => {
    const out: Model[] = [];
    const seen = new Set<string>();
    const add = (id: string | undefined, source: string, name?: string) => {
      const trimmed = (id ?? '').trim();
      if (!trimmed || seen.has(trimmed)) return;
      seen.add(trimmed);
      out.push({
        id: trimmed,
        name,
        capabilities: [capability],
        source,
      });
    };

    // Configured/preset models come first so the user's selected model is
    // visible even when live catalog discovery returns nothing.
    for (const id of suggestedModels ?? []) {
      add(id, 'suggested');
    }
    if (value) {
      add(value, 'current');
    }
    for (const m of models) {
      if (seen.has(m.id)) continue;
      seen.add(m.id);
      out.push(m);
    }
    return out;
  }, [models, suggestedModels, value, capability]);

  const filtered = mergedModels.filter((m) => {
    const q = search.toLowerCase();
    return m.id.toLowerCase().includes(q) || (m.name ?? '').toLowerCase().includes(q);
  });

  const handleSelect = useCallback((modelId: string) => {
    onChange(modelId);
    setShowCustom(false);
    setCustomValue(modelId);
  }, [onChange]);

  const handleAddCustom = useCallback(async () => {
    const modelId = customValue.trim();
    if (!modelId) return;
    try {
      await request(
        CORE_METHODS.modelsManualAdd,
        { provider, model: modelId, capabilities: [capability] },
        { timeoutMs: 10_000 }
      );
      onChange(modelId);
      setCustomValue(modelId);
      setShowCustom(false);
      // Refresh to include the new manual model.
      void loadModels();
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to add custom model');
    }
  }, [provider, capability, customValue, loadModels, onChange]);

  const handleSearchChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    setSearch(e.target.value);
    setError(null);
  }, []);

  const handleCustomChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    setCustomValue(e.target.value);
    setError(null);
  }, []);

  return (
    <div className="model-selector">
      <div className="model-selector-header">
        <label className="model-label">
          {capability.charAt(0).toUpperCase() + capability.slice(1)} model
        </label>
        {error && <span className="model-error">{error}</span>}
      </div>

      <div className="model-search">
        <input
          ref={inputRef}
          type="text"
          className="model-search-input"
          value={search}
          onChange={handleSearchChange}
          placeholder="Search models…"
          disabled={disabled || loading}
          autoComplete="off"
          spellCheck={false}
        />
        {loading && <span className="model-loading">loading…</span>}
      </div>

      <div className="model-list">
        {filtered.length === 0 && !loading && !search && (
          <div className="model-empty">No models found for {provider}.</div>
        )}
        {filtered.length === 0 && loading && (
          <div className="model-empty">Loading models…</div>
        )}
        {filtered.map((m) => (
          <button
            key={m.id}
            type="button"
            className={`model-option ${value === m.id ? 'is-active' : ''} ${m.source === 'manual' ? 'is-manual' : ''}`}
            onClick={() => handleSelect(m.id)}
            disabled={disabled}
            title={m.name ?? m.id}
          >
            <span className="model-option-id">{m.id}</span>
            {m.name && m.name !== m.id && (
              <span className="model-option-name">{m.name}</span>
            )}
            {m.source === 'manual' && (
              <span className="model-option-badge">custom</span>
            )}
            {m.source === 'suggested' && (
              <span className="model-option-badge">suggested</span>
            )}
          </button>
        ))}
      </div>

      <div className="model-custom">
        <button
          type="button"
          className="model-custom-toggle"
          onClick={() => setShowCustom(!showCustom)}
          disabled={disabled}
        >
          {showCustom ? 'Hide custom entry' : 'Enter custom model ID…'}
        </button>
        {showCustom && (
          <div className="model-custom-input">
            <input
              type="text"
              value={customValue}
              onChange={handleCustomChange}
              placeholder="e.g. my-custom-model"
              disabled={disabled}
              autoComplete="off"
              spellCheck={false}
            />
            <div className="model-custom-actions">
              <button
                type="button"
                className="model-btn model-btn--primary"
                onClick={handleAddCustom}
                disabled={disabled || !customValue.trim()}
              >
                Add & use
              </button>
              <button
                type="button"
                className="model-btn model-btn--outline"
                onClick={() => setShowCustom(false)}
              >
                Cancel
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

export default ModelSelector;
