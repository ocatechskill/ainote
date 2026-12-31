import { useCallback, useState } from 'react';
import { request, type CoreError } from '../lib/core-bridge';
import type { ProviderConfig, ProviderPreset } from '../types';

export interface ProviderCardProps {
  preset: ProviderPreset;
  config: ProviderConfig | null;
  onConfigure: (config: ProviderConfig) => void;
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
  const [saving, setSaving] = useState(false);
  const [testResult, setTestResult] = useState<'ok' | 'error' | null>(null);
  const [testMessage, setTestMessage] = useState<string | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const [editing, setEditing] = useState(false);
  const [baseUrl, setBaseUrl] = useState(config?.baseUrl ?? preset.baseUrl ?? '');
  const [chatModel, setChatModel] = useState(config?.chatModel ?? '');
  const [sttModel, setSttModel] = useState(config?.sttModel ?? '');
  const [ttsModel, setTtsModel] = useState(config?.ttsModel ?? '');
  const [ttsVoice, setTtsVoice] = useState(config?.ttsVoice ?? '');

  const handleConfigure = useCallback(() => {
    setBaseUrl(config?.baseUrl ?? preset.baseUrl ?? '');
    setChatModel(config?.chatModel ?? '');
    setSttModel(config?.sttModel ?? '');
    setTtsModel(config?.ttsModel ?? '');
    setTtsVoice(config?.ttsVoice ?? '');
    setApiKey('');
    setEditing(true);
    setTestResult(null);
    setTestMessage(null);
    setTestError(null);
  }, [config, preset]);

  const handleCancel = useCallback(() => {
    setEditing(false);
    setApiKey('');
    setTestResult(null);
    setTestMessage(null);
    setTestError(null);
    setBaseUrl(config?.baseUrl ?? preset.baseUrl ?? '');
    setChatModel(config?.chatModel ?? '');
    setSttModel(config?.sttModel ?? '');
    setTtsModel(config?.ttsModel ?? '');
    setTtsVoice(config?.ttsVoice ?? '');
  }, [config, preset]);

  const handleSave = useCallback(async () => {
    if (!preset) return;
    setSaving(true);
    setTestResult(null);
    setTestMessage(null);
    setTestError(null);

    const effectiveBaseUrl = (baseUrl || preset.baseUrl || '').trim();
    try {
      let saved: ProviderConfig;
      if (config) {
        const res = await request<{ config: ProviderConfig }>(
          'providers.update',
          {
            id: config.id,
            apiKey: apiKey || undefined,
            baseUrl: effectiveBaseUrl,
            chatModel: chatModel || undefined,
            sttModel: sttModel || undefined,
            ttsModel: ttsModel || undefined,
            ttsVoice: ttsVoice || undefined,
          },
          { timeoutMs: 10_000 },
        );
        saved = res.config;
        onReconfigure(saved);
      } else {
        const res = await request<{ config: ProviderConfig }>(
          'providers.create',
          {
            providerId: preset.id,
            baseUrl: effectiveBaseUrl,
            apiKey: apiKey || undefined,
            chatModel: chatModel || undefined,
            sttModel: sttModel || undefined,
            ttsModel: ttsModel || undefined,
            ttsVoice: ttsVoice || undefined,
            isEnabled: true,
          },
          { timeoutMs: 10_000 },
        );
        saved = res.config;
        onConfigure(saved);
      }
      setBaseUrl(saved.baseUrl ?? '');
      setChatModel(saved.chatModel ?? '');
      setSttModel(saved.sttModel ?? '');
      setTtsModel(saved.ttsModel ?? '');
      setTtsVoice(saved.ttsVoice ?? '');
      setEditing(false);
      setApiKey('');
    } catch (err) {
      const ce = err as CoreError;
      setTestError(ce?.message ?? 'Save failed');
      setTestResult('error');
    } finally {
      setSaving(false);
    }
  }, [config, preset, onConfigure, onReconfigure, apiKey, baseUrl, chatModel, sttModel, ttsModel, ttsVoice]);

  const handleTest = useCallback(async () => {
    if (!config) return;
    setTesting(true);
    setTestResult(null);
    setTestMessage(null);
    setTestError(null);
    try {
      const res = await request<{ id: string; ok: boolean; message?: string }>(
        'providers.test',
        { id: config.id },
        { timeoutMs: 15_000 },
      );
      setTestResult('ok');
      setTestMessage(res?.message ?? 'Connection OK');
    } catch (err) {
      const ce = err as CoreError;
      setTestResult('error');
      setTestError(ce?.message ?? 'Test failed');
    } finally {
      setTesting(false);
    }
  }, [config]);

  const handleToggleEnabled = useCallback(async () => {
    if (!config) return;
    setSaving(true);
    setTestError(null);
    try {
      const res = await request<{ config: ProviderConfig }>(
        'providers.update',
        { id: config.id, isEnabled: !config.isEnabled },
        { timeoutMs: 10_000 },
      );
      onReconfigure(res.config);
    } catch (err) {
      const ce = err as CoreError;
      setTestResult('error');
      setTestError(ce?.message ?? 'Failed to update provider');
    } finally {
      setSaving(false);
    }
  }, [config, onReconfigure]);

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
    <div className={`provider-card ${editing ? 'is-editing' : ''}`}>
      <div className="provider-card-header">
        <div className="provider-card-info">
          <div className="provider-card-name">
            {preset.name}
            {configured ? (
              <>
                {' '}
                <span className="provider-badge configured">Configured</span>
                {!config?.isEnabled && (
                  <>
                    {' '}
                    <span className="provider-badge unconfigured">Disabled</span>
                  </>
                )}
              </>
            ) : (
              <span className="provider-badge unconfigured">Not configured</span>
            )}
          </div>
          <div className="provider-card-tier">{preset.tier}</div>
          <div className="provider-card-caps">{capabilityLabels}</div>
          <div className="provider-card-url">{config?.baseUrl || preset.baseUrl}</div>
          {configured && (config?.sttModel || config?.chatModel || config?.ttsModel) && (
            <div className="provider-card-models">
              {config?.chatModel && <span className="provider-model-tag">Chat: {config.chatModel}</span>}
              {config?.sttModel && <span className="provider-model-tag">STT: {config.sttModel}</span>}
              {config?.ttsModel && <span className="provider-model-tag">TTS: {config.ttsModel}</span>}
              {config?.ttsVoice && <span className="provider-model-tag">Voice: {config.ttsVoice}</span>}
            </div>
          )}
        </div>
        <div className="provider-card-actions">
          {configured ? (
            <>
              <button
                type="button"
                className="provider-btn provider-btn--outline"
                onClick={handleConfigure}
                disabled={testing || saving}
                title="Edit provider"
              >
                Edit
              </button>
              <button
                type="button"
                className="provider-btn provider-btn--primary"
                onClick={handleTest}
                disabled={testing || saving}
                title="Test connection"
              >
                {testing ? 'Testing…' : 'Test'}
              </button>
              <button
                type="button"
                className="provider-btn provider-btn--outline"
                onClick={handleToggleEnabled}
                disabled={testing || saving}
                title={config?.isEnabled ? 'Disable provider' : 'Enable provider'}
              >
                {config?.isEnabled ? 'Disable' : 'Enable'}
              </button>
              <button
                type="button"
                className="provider-btn provider-btn--danger"
                onClick={handleRemove}
                disabled={testing || saving}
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
              disabled={testing || saving}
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
                placeholder={configured ? 'Enter a new key to replace the stored one' : 'sk-…'}
                disabled={testing || saving}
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
              value={baseUrl}
              onChange={(e) => setBaseUrl(e.target.value)}
              placeholder={preset.baseUrl}
              className="provider-url-input"
              autoComplete="off"
              spellCheck={false}
              disabled={testing || saving}
            />
            <p className="provider-field-hint">
              Default endpoint for {preset.name}. Include any API path prefix (for
              example <code>/openai/v1</code> or <code>/api/v1</code>); request paths
              are appended automatically. Leave blank to use the default.
            </p>
          </div>

          {preset.capabilities.includes('chat') && (
            <div className="provider-field">
              <label className="provider-label">Chat model</label>
              <input
                type="text"
                value={chatModel}
                onChange={(e) => setChatModel(e.target.value)}
                placeholder={preset.chatModels?.[0] ?? 'gpt-4o-mini'}
                className="provider-url-input"
                autoComplete="off"
                spellCheck={false}
              />
              {preset.chatModels && preset.chatModels.length > 0 && (
                <select
                  className="provider-model-select"
                  value={chatModel}
                  onChange={(e) => setChatModel(e.target.value)}
                >
                  <option value="">— select or type above —</option>
                  {preset.chatModels.map((m) => (
                    <option key={m} value={m}>{m}</option>
                  ))}
                </select>
              )}
            </div>
          )}

          {preset.capabilities.includes('stt') && (
            <div className="provider-field">
              <label className="provider-label">STT model (dictation)</label>
              <input
                type="text"
                value={sttModel}
                onChange={(e) => setSttModel(e.target.value)}
                placeholder={preset.sttModels?.[0] ?? 'whisper-large-v3-turbo'}
                className="provider-url-input"
                autoComplete="off"
                spellCheck={false}
              />
              {preset.sttModels && preset.sttModels.length > 0 && (
                <select
                  className="provider-model-select"
                  value={sttModel}
                  onChange={(e) => setSttModel(e.target.value)}
                >
                  <option value="">— select or type above —</option>
                  {preset.sttModels.map((m) => (
                    <option key={m} value={m}>{m}</option>
                  ))}
                </select>
              )}
            </div>
          )}

          {preset.capabilities.includes('tts') && (
            <>
              <div className="provider-field">
                <label className="provider-label">TTS model</label>
                <input
                  type="text"
                  value={ttsModel}
                  onChange={(e) => setTtsModel(e.target.value)}
                  placeholder={preset.ttsModels?.[0] ?? 'tts-1'}
                  className="provider-url-input"
                  autoComplete="off"
                  spellCheck={false}
                />
                {preset.ttsModels && preset.ttsModels.length > 0 && (
                  <select
                    className="provider-model-select"
                    value={ttsModel}
                    onChange={(e) => setTtsModel(e.target.value)}
                  >
                    <option value="">— select or type above —</option>
                    {preset.ttsModels.map((m) => (
                      <option key={m} value={m}>{m}</option>
                    ))}
                  </select>
                )}
              </div>
              <div className="provider-field">
                <label className="provider-label">TTS voice</label>
                <input
                  type="text"
                  value={ttsVoice}
                  onChange={(e) => setTtsVoice(e.target.value)}
                  placeholder={preset.ttsVoices?.[0] ?? 'alloy'}
                  className="provider-url-input"
                  autoComplete="off"
                  spellCheck={false}
                />
                {preset.ttsVoices && preset.ttsVoices.length > 0 && (
                  <select
                    className="provider-model-select"
                    value={ttsVoice}
                    onChange={(e) => setTtsVoice(e.target.value)}
                  >
                    <option value="">— select or type above —</option>
                    {preset.ttsVoices.map((v) => (
                      <option key={v} value={v}>{v}</option>
                    ))}
                  </select>
                )}
              </div>
            </>
          )}

          <div className="provider-field-actions">
            <button
              type="button"
              className="provider-btn provider-btn--outline"
              onClick={handleCancel}
              disabled={testing || saving}
            >
              Cancel
            </button>
            <button
              type="button"
              className="provider-btn provider-btn--primary"
              onClick={handleSave}
              disabled={testing || saving || (!apiKey && !configured)}
            >
              {saving ? 'Saving…' : configured ? 'Save changes' : 'Add provider'}
            </button>
          </div>
        </div>
      )}

      {testResult === 'ok' && (
        <div className="provider-status provider-status--ok">
          ✓ {testMessage || 'Connection OK'}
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
