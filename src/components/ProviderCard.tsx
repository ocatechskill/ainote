import { useCallback, useState } from 'react';
import { request, type CoreError } from '../lib/core-bridge';
import type { ProviderConfig, ProviderPreset } from '../types';

export interface ProviderCardProps {
  preset: ProviderPreset;
  config: ProviderConfig | null;
  onConfigure: () => void;
  onReconfigure: (config: ProviderConfig) => void;
  onRemove: (id: string) => void;
}

/**
 * ProviderCard shows a single provider: preset info, current config (if any),
 * API key input (never echoes stored key), test connection, and remove.
 */
export function ProviderCard({
  preset,
  config,
  onConfigure,
  onReconfigure,
  onRemove,
}: ProviderCardProps) {
  const [apiKey, setApiKey] = useState('');
  const [showKey, setShowKey] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<'ok' | 'error' | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const [editing, setEditing] = useState(!!config);

  const handleConfigure = useCallback(() => {
    setEditing(true);
    setTestResult(null);
    setTestError(null);
  }, []);

  const handleSave = useCallback(async () => {
    if (!preset) return;
    setTesting(false);
    setTestResult(null);
    setTestError(null);

    const baseUrl = preset.baseUrl || '';
    try {
      if (config) {
        await request('providers.update', {
          id: config.id,
          apiKey: apiKey || undefined,
          baseUrl: baseUrl || undefined,
        } as any);
        onReconfigure(config);
      } else {
        await request('providers.create', {
          providerId: preset.id,
          baseUrl,
          apiKey: apiKey || undefined,
        } as any);
        onConfigure();
      }
      setEditing(false);
      setApiKey('');
    } catch (err) {
      const ce = err as CoreError;
      setTestError(ce?.message ?? 'Save failed');
      setTestResult('error');
    }
  }, [config, preset, onConfigure, onReconfigure, apiKey]);

  const handleTest = useCallback(async () => {
    if (!config) return;
    setTesting(true);
    setTestResult(null);
    setTestError(null);
    try {
      await request('providers.test', { id: config.id }, { timeoutMs: 15_000 } as any);
      setTestResult('ok');
    } catch (err) {
      const ce = err as CoreError;
      setTestResult('error');
      setTestError(ce?.message ?? 'Test failed');
    } finally {
      setTesting(false);
    }
  }, [config]);

  const handleRemove = useCallback(() => {
    if (config) {
      onRemove(config.id);
    }
  }, [config, onRemove]);

  const configured = !!config;
  const capabilityLabels = preset.capabilities.map((c) => {
    switch (c) {
      case 'chat': return 'Chat';
      case 'stt': return 'Dictation';
      case 'tts': return 'TTS';
      case 'stt_streaming': return 'Streaming STT';
      default: return c;
    }
  }).join(' · ');

  return (
    <div className="provider-card">
      <div className="provider-card-header">
        <div className="provider-card-info">
          <div className="provider-card-name">
            {preset.name}
            {configured ? ' <span className="provider-badge configured">Configured</span>' : (
              <span className="provider-badge unconfigured">Not configured</span>
            )}
          </div>
          <div className="provider-card-tier">{preset.tier}</div>
          <div className="provider-card-caps">{capabilityLabels}</div>
          <div className="provider-card-url">{preset.baseUrl}</div>
        </div>
        <div className="provider-card-actions">
          {configured ? (
            <>
              <button
                type="button"
                className="provider-btn provider-btn--outline"
                onClick={handleConfigure}
                disabled={testing}
                title="Edit provider"
              >
                Edit
              </button>
              <button
                type="button"
                className="provider-btn provider-btn--primary"
                onClick={handleTest}
                disabled={testing}
                title="Test connection"
              >
                {testing ? 'Testing…' : 'Test'}
              </button>
              <button
                type="button"
                className="provider-btn provider-btn--danger"
                onClick={handleRemove}
                disabled={testing}
                title="Remove provider"
              >
                Remove
              </button>
            </>
          ) : (
            <button
              type="button"
              className="provider-btn provider-btn--primary"
              onClick={handleConfigure}
              disabled={testing}
              title="Add provider"
            >
              Add
            </button>
          )}
        </div>
      </div>

      {editing && (
        <div className="provider-card-editor">
          <div className="provider-field">
            <label className="provider-label">API Key</label>
            <div className="provider-key-input">
              <input
                type={showKey ? 'text' : 'password'}
                value={apiKey}
                onChange={(e) => setApiKey(e.target.value)}
                placeholder="sk-…"
                disabled={testing || configured}
                autoComplete="off"
                spellCheck={false}
              />
              <button
                type="button"
                className="provider-btn provider-btn--icon"
                onClick={() => setShowKey(!showKey)}
                title={showKey ? 'Hide' : 'Show'}
              >
                {showKey ? '🙈' : '👁'}
              </button>
              {configured && (
                <span className="provider-key-hint">
                  Stored: …{config.keyHint || '****'}
                </span>
              )}
            </div>
            <p className="provider-field-hint">
              The key is stored in the OS keychain and never appears in logs or
              the UI. Enter it again to replace the stored key.
            </p>
          </div>
          <div className="provider-field">
            <label className="provider-label">Base URL</label>
            <input
              type="text"
              value={preset.baseUrl}
              readOnly
              className="provider-url-input"
            />
            <p className="provider-field-hint">
              Default endpoint for {preset.name}.
            </p>
          </div>
          <div className="provider-field-actions">
            <button
              type="button"
              className="provider-btn provider-btn--outline"
              onClick={() => {
                setEditing(false);
                setApiKey('');
                setTestResult(null);
                setTestError(null);
              }}
              disabled={testing}
            >
              Cancel
            </button>
            <button
              type="button"
              className="provider-btn provider-btn--primary"
              onClick={handleSave}
              disabled={testing || (!apiKey && !configured)}
            >
              {configured ? 'Save changes' : 'Add provider'}
            </button>
          </div>
        </div>
      )}

      {testResult === 'ok' && (
        <div className="provider-status provider-status--ok">
          ✓ Connection OK
        </div>
      )}
      {testError && (
        <div className="provider-status provider-status--error">
          ✗ {testError}
        </div>
      )}
    </div>
  );
}

export default ProviderCard;
