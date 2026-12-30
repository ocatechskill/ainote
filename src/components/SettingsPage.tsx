import { useCallback, useEffect, useState } from 'react';

import { request, type CoreError } from '../lib/core-bridge';
import type { DeviceInfo } from '../types';

interface SettingsPageProps {
  coreOnline: boolean;
  onClose: () => void;
}

interface DeviceSettingEntry {
  id: string;
  name: string;
  isDefault: boolean;
  state: string;
}

/**
 * SettingsPage is the main settings container. It hosts sub-pages for
 * General, Dictation, Audio, Providers, Privacy, and About.
 *
 * All settings are persisted via the Go core's settings.get/settings.set
 * IPC handlers. Provider management is delegated to the existing
 * ProvidersManagement component.
 */
export function SettingsPage({ coreOnline, onClose }: SettingsPageProps) {
  const [tab, setTab] = useState<'general' | 'dictation' | 'audio' | 'providers' | 'privacy' | 'about'>(
    'general',
  );
  const [settings, setSettings] = useState<Record<string, string>>({});
  const [devices, setDevices] = useState<DeviceSettingEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  // ------------------------------------------------------------------
  // Load settings and audio devices
  // ------------------------------------------------------------------

  const loadSettings = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const keys = await request<{ keys: string[] }>('settings.list', { prefix: '' }, {
        timeoutMs: 10_000,
      });
      const vals: Record<string, string> = {};
      for (const key of keys.keys) {
        try {
          const res = await request<{ value: string }>('settings.get', { key }, {
            timeoutMs: 5_000,
          });
          vals[key] = res.value;
        } catch {
          // Skip individual key read failures.
        }
      }
      setSettings(vals);
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to load settings');
    } finally {
      setLoading(false);
    }
  }, []);

  const loadDevices = useCallback(async () => {
    if (!coreOnline) return;
    try {
      const res = await request<{ devices: DeviceInfo[]; preferredDeviceId?: string }>(
        'audio.devices',
        undefined,
        { timeoutMs: 10_000 },
      );
      setDevices(
        (res.devices ?? []).map((d) => ({
          id: d.id,
          name: d.name || 'Unnamed device',
          isDefault: d.isDefault,
          state: d.state,
        })),
      );
    } catch {
      // Device enumeration failure is non-fatal for settings.
    }
  }, [coreOnline]);

  useEffect(() => {
    void loadSettings();
    void loadDevices();
  }, [loadSettings, loadDevices, coreOnline]);

  // ------------------------------------------------------------------
  // Setting helpers
  // ------------------------------------------------------------------

  const getSetting = useCallback(
    (key: string, def = '') => {
      return settings[key] ?? def;
    },
    [settings],
  );

  const setSetting = useCallback(
    async (key: string, value: string) => {
      setSaving(true);
      try {
        await request('settings.set', { key, value }, { timeoutMs: 5_000 });
        setSettings((prev) => ({ ...prev, [key]: value }));
      } catch (err) {
        const ce = err as CoreError;
        setError(ce?.message ?? 'Failed to save setting');
      } finally {
        setSaving(false);
      }
    },
    [],
  );

  const setBoolSetting = useCallback(
    async (key: string, value: string | boolean) => {
      await setSetting(key, typeof value === 'boolean' ? (value ? '1' : '0') : value);
    },
    [setSetting],
  );

  // ------------------------------------------------------------------
  // Tab handlers
  // ------------------------------------------------------------------

  const selectTab = useCallback((next: 'general' | 'dictation' | 'audio' | 'providers' | 'privacy' | 'about') => {
    setTab(next);
    setError(null);
  }, []);

  // ------------------------------------------------------------------
  // Render
  // ------------------------------------------------------------------

  const deviceId = getSetting('audio.deviceId', '');

  return (
    <section className="settings-page">
      <div className="settings-header">
        <h1>Settings</h1>
        <button
          type="button"
          className="btn primary"
          onClick={onClose}
          title="Close settings"
          aria-label="Close settings"
        >
          Done
        </button>
      </div>

      {error && (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      )}

      <div className="settings-body">
        <nav className="settings-nav">
          <button
            type="button"
            className={`settings-nav-item ${tab === 'general' ? 'is-active' : ''}`}
            onClick={() => selectTab('general')}
          >
            General
          </button>
          <button
            type="button"
            className={`settings-nav-item ${tab === 'dictation' ? 'is-active' : ''}`}
            onClick={() => selectTab('dictation')}
          >
            Dictation
          </button>
          <button
            type="button"
            className={`settings-nav-item ${tab === 'audio' ? 'is-active' : ''}`}
            onClick={() => selectTab('audio')}
          >
            Audio
          </button>
          <button
            type="button"
            className={`settings-nav-item ${tab === 'providers' ? 'is-active' : ''}`}
            onClick={() => selectTab('providers')}
          >
            Providers
          </button>
          <button
            type="button"
            className={`settings-nav-item ${tab === 'privacy' ? 'is-active' : ''}`}
            onClick={() => selectTab('privacy')}
          >
            Privacy
          </button>
          <button
            type="button"
            className={`settings-nav-item ${tab === 'about' ? 'is-active' : ''}`}
            onClick={() => selectTab('about')}
          >
            About
          </button>
        </nav>

        <div className="settings-content">
          {tab === 'general' && <SettingsGeneral onSave={setSetting} settings={settings} saving={saving} />}
          {tab === 'dictation' && (
            <SettingsDictation
              coreOnline={coreOnline}
              settings={settings}
              onSave={setBoolSetting}
              saving={saving}
            />
          )}
          {tab === 'audio' && (
            <SettingsAudio
              coreOnline={coreOnline}
              devices={devices}
              deviceId={deviceId}
              onSave={setSetting}
              saving={saving}
              loading={loading}
            />
          )}
          {tab === 'providers' && <ProvidersSettings />}
          {tab === 'privacy' && <SettingsPrivacy coreOnline={coreOnline} />}
          {tab === 'about' && <SettingsAbout />}
        </div>
      </div>
    </section>
  );
}

/* ------------------------------------------------------------------ */
/* General settings                                                   */
/* ------------------------------------------------------------------ */

interface SettingsGeneralProps {
  onSave: (key: string, value: string) => Promise<void>;
  settings: Record<string, string>;
  saving: boolean;
}

function SettingsGeneral({ onSave, settings, saving }: SettingsGeneralProps) {
  const windowMode = settings['window.mode'] || 'note';
  const isPinned = settings['window.pinned'] === '1';

  const handleWindowMode = useCallback(
    async (e: React.ChangeEvent<HTMLSelectElement>) => {
      await onSave('window.mode', e.target.value);
    },
    [onSave],
  );

  const handlePinToggle = useCallback(async () => {
    await onSave('window.pinned', isPinned ? '0' : '1');
  }, [onSave, isPinned]);

  return (
    <div className="settings-section">
      <h2>General</h2>
      <div className="settings-field">
        <label className="settings-label">Window mode</label>
        <select
          className="settings-select"
          value={windowMode}
          onChange={handleWindowMode}
          disabled={saving}
        >
          <option value="note">Floating note</option>
          <option value="pill">Pill (compact)</option>
          <option value="studio">Studio (split view)</option>
        </select>
        <p className="settings-hint">
          Choose how the main window appears. Pill mode shows a compact
          recording button; Studio shows notes and tools side by side.
        </p>
      </div>
      <div className="settings-field">
        <label className="settings-label">Always on top</label>
        <button
          type="button"
          className={`settings-toggle ${isPinned ? 'is-active' : ''}`}
          onClick={handlePinToggle}
          disabled={saving}
          aria-pressed={isPinned}
          title={isPinned ? 'Unpin from top' : 'Pin on top'}
        >
          {isPinned ? 'On' : 'Off'}
        </button>
        <p className="settings-hint">
          Keep the AINote window above other windows when enabled.
        </p>
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Dictation settings                                                 */
/* ------------------------------------------------------------------ */

interface SettingsDictationProps {
  coreOnline: boolean;
  settings: Record<string, string>;
  onSave: (key: string, value: string | boolean) => Promise<void>;
  saving: boolean;
}

function SettingsDictation({ coreOnline, settings, onSave, saving }: SettingsDictationProps) {
  const hotkey = settings['dictation.hotkey'] || 'ctrl+alt+space';

  const handleHotkeyChange = useCallback(
    async (e: React.ChangeEvent<HTMLInputElement>) => {
      await onSave('dictation.hotkey', e.target.value);
    },
    [onSave],
  );

  return (
    <div className="settings-section">
      <h2>Dictation</h2>
      <div className="settings-field">
        <label className="settings-label">Global hotkey</label>
        <input
          className="settings-input"
          type="text"
          value={hotkey}
          onChange={handleHotkeyChange}
          disabled={!coreOnline || saving}
          placeholder="e.g. ctrl+alt+space"
          spellCheck="false"
        />
        <p className="settings-hint">
          Press this key combination from any app to start or stop dictation.
          Requires the Go core to be running.
        </p>
      </div>
      {!coreOnline && (
        <div className="alert alert-error" role="alert">
          Go core is offline. Hotkey settings cannot be changed.
        </div>
      )}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Audio settings                                                     */
/* ------------------------------------------------------------------ */

interface SettingsAudioProps {
  coreOnline: boolean;
  devices: DeviceSettingEntry[];
  deviceId: string;
  onSave: (key: string, value: string) => Promise<void>;
  saving: boolean;
  loading: boolean;
}

function SettingsAudio({ coreOnline, devices, deviceId, onSave, saving, loading }: SettingsAudioProps) {
  const handleDeviceChange = useCallback(
    async (e: React.ChangeEvent<HTMLSelectElement>) => {
      await onSave('audio.deviceId', e.target.value);
    },
    [onSave],
  );

  return (
    <div className="settings-section">
      <h2>Audio capture</h2>
      <div className="settings-field">
        <label className="settings-label">Capture device</label>
        <select
          className="settings-select"
          value={deviceId}
          onChange={handleDeviceChange}
          disabled={!coreOnline || loading || saving}
        >
          <option value="">System default</option>
          {devices.map((d) => (
            <option key={d.id} value={d.id}>
              {d.name}{d.isDefault ? ' (default)' : ''}
            </option>
          ))}
        </select>
        <p className="settings-hint">
          Select the microphone AINote should use for dictation and file
          transcription. Leave as default to use the system default device.
        </p>
      </div>
      {!coreOnline && (
        <div className="alert alert-error" role="alert">
          Go core is offline. Audio device cannot be changed.
        </div>
      )}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Providers settings (placeholder - delegates to ProvidersManagement) */
/* ------------------------------------------------------------------ */

function ProvidersSettings() {
  return (
    <div className="settings-section">
      <h2>Providers</h2>
      <p className="settings-hint">
        Manage API keys and provider configurations. API keys are stored in
        the OS keychain and never appear in logs, SQLite, or the UI.
      </p>
      <p className="settings-muted">
        Use the Providers card on the main screen to add, test, and remove
        providers.
      </p>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Privacy settings                                                   */
/* ------------------------------------------------------------------ */

function SettingsPrivacy({ coreOnline }: { coreOnline: boolean }) {
  const [cacheClearing, setCacheClearing] = useState(false);
  const [cacheCleared, setCacheCleared] = useState(false);

  const clearTTSCache = useCallback(async () => {
    setCacheClearing(true);
    setCacheCleared(false);
    try {
      await request<{ cleared: boolean }>('tts.cache.clear', undefined, {
        timeoutMs: 10_000,
      });
      setCacheCleared(true);
    } catch (err) {
      const ce = err as CoreError;
      // eslint-disable-next-line no-console
      console.warn('tts.cache.clear failed:', ce?.message ?? err);
    } finally {
      setCacheClearing(false);
    }
  }, []);

  return (
    <div className="settings-section">
      <h2>Privacy</h2>
      <div className="settings-field">
        <h3>API keys</h3>
        <p className="settings-body">
          AINote uses a Bring-Your-Own-Key (BYOM) model. API keys you enter
          are stored only in your operating system's keychain (Windows
          Credential Manager). They are never written to SQLite, never
          logged, never sent to AINote servers, and never bundled with the
          app.
        </p>
      </div>
      <div className="settings-field">
        <h3>Data location</h3>
        <p className="settings-body">
          Notes and recordings are stored locally on this PC under
          %APPDATA%\AINote\. No data is sent to any AINote server. Audio and
          text are sent only to the AI providers you choose, over HTTPS.
        </p>
      </div>
      <div className="settings-field">
        <h3>Error reporting</h3>
        <p className="settings-body">
          Error messages are sanitized before being written to logs. Common
          credential patterns (API keys, bearer tokens, authorization
          headers) are redacted automatically.
        </p>
      </div>
      <div className="settings-field">
        <h3>TTS cache</h3>
        <p className="settings-body">
          Synthesized speech audio is cached locally under
          %LOCALAPPDATA%\AINote\tts\ to avoid re-synthesizing the same text.
          The cache is capped at 200 MB with LRU eviction.
        </p>
        <button
          type="button"
          className="btn danger"
          onClick={clearTTSCache}
          disabled={cacheClearing || !coreOnline}
        >
          {cacheClearing ? 'Clearing…' : 'Clear TTS cache'}
        </button>
        {cacheCleared && (
          <span className="muted small" style={{ marginLeft: '8px' }}>
            Cache cleared.
          </span>
        )}
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* About settings                                                     */
/* ------------------------------------------------------------------ */

function SettingsAbout() {
  return (
    <div className="settings-section">
      <h2>About</h2>
      <div className="settings-field">
        <label className="settings-label">Application</label>
        <p className="settings-body">AINote — Phase 1A Core Beta</p>
      </div>
      <div className="settings-field">
        <label className="settings-label">Version</label>
        <p className="settings-body">0.1.0-phase1a</p>
      </div>
      <div className="settings-field">
        <label className="settings-label">Technology</label>
        <p className="settings-body">
          NeutralinoJS 6.11 · React 19 · TypeScript · Vite · Go 1.27.5
          (pure Go, CGO_ENABLED=0)
        </p>
      </div>
      <div className="settings-field">
        <label className="settings-label">Providers (1A)</label>
        <p className="settings-body">
          STT: Groq, OpenRouter, OpenAI, Custom · TTS: Groq, OpenRouter,
          OpenAI, Custom · Chat: Groq, OpenRouter, NVIDIA, OpenAI, Gemini,
          Claude, Custom
        </p>
      </div>
      <div className="settings-field">
        <label className="settings-label">Architecture</label>
        <p className="settings-body">
          NeutralinoJS extension (Go) communicates with the React renderer
          over a WebSocket using JSON-RPC v1. All secrets remain in the OS
          keychain; the renderer never sees API keys.
        </p>
      </div>
    </div>
  );
}
