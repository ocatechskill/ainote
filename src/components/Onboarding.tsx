import { useCallback, useEffect, useRef, useState } from 'react';
import { os } from '@neutralinojs/lib';

import {
  bridge,
  request,
  type CoreError,
  type ProviderPresetView,
  type ProviderConfig,
} from '../lib/core-bridge';
import { notifyProvidersChanged } from '../lib/provider-events';
import {
  OnboardingStep,
  OnboardingTaskDefault,
  DEFAULT_ONBOARDING_TASKS,
  PROVIDER_KEY_URLS,
} from '../types';
import {
  AlertIcon,
  ArrowRightIcon,
  CheckCircleIcon,
  ExternalLinkIcon,
  MicIcon,
  SkipIcon,
} from './Icons';
import { formatSeconds } from '../lib/format';

interface Props {
  coreOnline: boolean;
  onComplete: () => void;
}

const STEPS: OnboardingStep[] = [
  'welcome',
  'add-provider',
  'task-defaults',
  'test-drive',
];

const TASK_LABELS: Record<string, string> = {
  live_stt: 'Live dictation',
  file_stt: 'File transcription',
  tts: 'Text-to-speech',
  chat: 'AI writing',
};

const STT_CAPABLE_PROVIDER_CAP = 'stt';
const TTS_CAPABLE_PROVIDER_CAP = 'tts';
const CHAT_CAPABLE_PROVIDER_CAP = 'chat';

function capsLabel(caps: string[]): string {
  return caps
    .map((c) => (c === 'stt' ? 'Dictation' : c === 'tts' ? 'TTS' : c === 'chat' ? 'AI' : c))
    .join(' · ');
}

export function Onboarding({ coreOnline, onComplete }: Props) {
  const [step, setStep] = useState<OnboardingStep>('welcome');
  const [presets, setPresets] = useState<ProviderPresetView[]>([]);
  const [configs, setConfigs] = useState<ProviderConfig[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  // Step 2: add provider state
  const [addingProvider, setAddingProvider] = useState<string | null>(null);
  const [apiKey, setApiKey] = useState('');
  const [showKey, setShowKey] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<'ok' | 'error' | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const [baseUrl, setBaseUrl] = useState('');

  // Step 3: task defaults state
  const [taskDefaults, setTaskDefaults] = useState<OnboardingTaskDefault[]>(
    DEFAULT_ONBOARDING_TASKS.map((t) => ({ ...t })),
  );

  // Step 4: test drive state
  const [testDriveState, setTestDriveState] = useState<'idle' | 'listening' | 'done' | 'error'>('idle');
  const [testDriveText, setTestDriveText] = useState('');
  const [testDriveError, setTestDriveError] = useState<string | null>(null);
  const [levelRms, setLevelRms] = useState(0);
  const [recordingStartTime, setRecordingStartTime] = useState<number | null>(null);
  const testDriveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const testDriveSessionRef = useRef<string | null>(null);

  const configuredProviderIds = new Set(configs.map((c) => c.providerId));
  const hasSttProvider = presets.some(
    (p) => configuredProviderIds.has(p.id) && p.capabilities.includes('stt'),
  );

  // ------------------------------------------------------------------
  // Load presets and configs
  // ------------------------------------------------------------------

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [presetsRes, configsRes] = await Promise.all([
        request<{ presets: ProviderPresetView[] }>('providers.presets', undefined, { timeoutMs: 10_000 }),
        request<{ configs: ProviderConfig[] }>('providers.list', undefined, { timeoutMs: 10_000 }),
      ]);
      setPresets(presetsRes.presets ?? []);
      setConfigs(configsRes.configs ?? []);
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to load providers');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // ------------------------------------------------------------------
  // Complete onboarding
  // ------------------------------------------------------------------

  const completeOnboarding = useCallback(async () => {
    setSaving(true);
    try {
      // Save task defaults as provider routes.
      for (const td of taskDefaults) {
        if (td.providerId) {
          await request('providers.route.set', {
            task: td.task,
            providerId: td.providerId,
            modelId: td.modelId ?? undefined,
            voiceId: td.voiceId ?? undefined,
          } as any, { timeoutMs: 10_000 });
        }
      }
      await request('settings.set', {
        key: 'onboarding.completed',
        value: 'true',
      } as any, { timeoutMs: 10_000 });
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to save onboarding state');
      setSaving(false);
      return;
    }
    setSaving(false);
    onComplete();
  }, [taskDefaults, onComplete]);

  // ------------------------------------------------------------------
  // Step navigation
  // ------------------------------------------------------------------

  const currentStepIndex = STEPS.indexOf(step);
  const isLastStep = currentStepIndex === STEPS.length - 1;

  const goNext = useCallback(() => {
    if (isLastStep) {
      void completeOnboarding();
      return;
    }
    setStep(STEPS[currentStepIndex + 1]);
  }, [isLastStep, currentStepIndex, STEPS, completeOnboarding]);

  const goBack = useCallback(() => {
    if (currentStepIndex > 0) {
      setStep(STEPS[currentStepIndex - 1]);
    }
  }, [currentStepIndex, STEPS]);

  const skipOnboarding = useCallback(() => {
    void completeOnboarding();
  }, [completeOnboarding]);

  // ------------------------------------------------------------------
  // Step 2: Add provider
  // ------------------------------------------------------------------

  const handleAddProvider = useCallback((presetId: string) => {
    setAddingProvider(presetId);
    const preset = presets.find((p) => p.id === presetId);
    setBaseUrl(preset?.baseUrl ?? '');
    setApiKey('');
    setShowKey(false);
    setTestResult(null);
    setTestError(null);
  }, [presets]);

  const handleCancelProvider = useCallback(() => {
    setAddingProvider(null);
    setApiKey('');
    setTestResult(null);
    setTestError(null);
  }, []);

  const handleOpenKeyPage = useCallback((providerId: string) => {
    const url = PROVIDER_KEY_URLS[providerId];
    if (url) {
      void os.open(url);
    }
  }, []);

  const handleSaveProvider = useCallback(async () => {
    if (!addingProvider) return;
    setTesting(false);
    setTestResult(null);
    setTestError(null);

    const preset = presets.find((p) => p.id === addingProvider);
    try {
      await request('providers.create', {
        providerId: addingProvider,
        baseUrl: baseUrl || preset?.baseUrl || '',
        apiKey: apiKey || undefined,
      } as any, { timeoutMs: 10_000 });

      // Refresh configs.
      const configsRes = await request<{ configs: ProviderConfig[] }>('providers.list', undefined, {
        timeoutMs: 10_000,
      });
      setConfigs(configsRes.configs ?? []);
      notifyProvidersChanged();

      setAddingProvider(null);
      setApiKey('');
      setBaseUrl('');
    } catch (err) {
      const ce = err as CoreError;
      setTestError(ce?.message ?? 'Save failed');
      setTestResult('error');
    }
  }, [addingProvider, apiKey, baseUrl, presets]);

  const configuredPresets = presets.filter((p) => configuredProviderIds.has(p.id));
  const unconfiguredPresets = presets.filter((p) => !configuredProviderIds.has(p.id));

  // ------------------------------------------------------------------
  // Step 3: task defaults
  // ------------------------------------------------------------------

  const handleTaskProviderChange = useCallback((task: string, providerId: string) => {
    setTaskDefaults((prev) =>
      prev.map((td) =>
        td.task === task ? { ...td, providerId, modelId: undefined, voiceId: undefined } : td,
      ),
    );
  }, []);

  const handleTaskModelChange = useCallback((task: string, modelId: string) => {
    setTaskDefaults((prev) =>
      prev.map((td) => (td.task === task ? { ...td, modelId } : td)),
    );
  }, []);

  const handleTaskVoiceChange = useCallback((task: string, voiceId: string) => {
    setTaskDefaults((prev) =>
      prev.map((td) => (td.task === task ? { ...td, voiceId } : td)),
    );
  }, []);

  const getPresetForProvider = (providerId: string): ProviderPresetView | undefined =>
    presets.find((p) => p.id === providerId);

  const getConfigForProvider = (providerId: string): ProviderConfig | undefined =>
    configs.find((c) => c.providerId === providerId);

  const getTaskCapability = (task: string): 'chat' | 'stt' | 'tts' => {
    if (task === 'chat') return 'chat';
    if (task === 'tts') return 'tts';
    return 'stt';
  };

  const getTaskModels = (task: string, providerId: string): string[] => {
    const cap = getTaskCapability(task);
    const preset = getPresetForProvider(providerId);
    const cfg = getConfigForProvider(providerId);
    const configured =
      cap === 'chat' ? cfg?.chatModel : cap === 'tts' ? cfg?.ttsModel : cfg?.sttModel;
    const presetModels =
      cap === 'chat' ? preset?.chatModels : cap === 'tts' ? preset?.ttsModels : preset?.sttModels;
    return Array.from(
      new Set([configured, ...(presetModels ?? [])].filter((v): v is string => !!v)),
    );
  };

  const getTaskVoices = (providerId: string): string[] => {
    const preset = getPresetForProvider(providerId);
    const cfg = getConfigForProvider(providerId);
    return Array.from(
      new Set([cfg?.ttsVoice, ...(preset?.ttsVoices ?? [])].filter((v): v is string => !!v)),
    );
  };

  const getCapableProviders = (capability: string) =>
    presets.filter(
      (p) => configuredProviderIds.has(p.id) && p.capabilities.includes(capability),
    );

  // ------------------------------------------------------------------
  // Step 4: test drive
  // ------------------------------------------------------------------

  const handleStartTestDrive = useCallback(async () => {
    if (!hasSttProvider) return;
    setTestDriveState('listening');
    setTestDriveText('');
    setTestDriveError(null);
    setLevelRms(0);
    setRecordingStartTime(Date.now());

    try {
      const res = await request<{ sessionId: string; recordingId: string; state: string }>(
        'dictation.start',
        { providerId: undefined, modelId: undefined, language: undefined },
        { timeoutMs: 15_000 },
      );
      testDriveSessionRef.current = res.sessionId;

      // Auto-stop after 5 seconds.
      testDriveTimerRef.current = setTimeout(() => {
        void handleStopTestDrive();
      }, 5000);
    } catch (err) {
      const ce = err as CoreError;
      setTestDriveState('error');
      setTestDriveError(ce?.message ?? 'Dictation test failed');
    }
  }, [hasSttProvider]);

  const handleStopTestDrive = useCallback(async () => {
    if (testDriveTimerRef.current) {
      clearTimeout(testDriveTimerRef.current);
      testDriveTimerRef.current = null;
    }
    if (!testDriveSessionRef.current) {
      setTestDriveState('idle');
      return;
    }
    try {
      await request('dictation.stop', { sessionId: testDriveSessionRef.current }, {
        timeoutMs: 15_000,
      });
      setTestDriveState('done');
    } catch (err) {
      const ce = err as CoreError;
      setTestDriveState('error');
      setTestDriveError(ce?.message ?? 'Dictation stop failed');
    } finally {
      testDriveSessionRef.current = null;
    }
  }, []);

  // Subscribe to audio.level events for the test drive meter.
  useEffect(() => {
    const off = bridge.on('audio.level', (evt) => {
      const payload = evt.payload as { sessionId: string; rms: number; durationMs: number };
      if (testDriveSessionRef.current && payload.sessionId === testDriveSessionRef.current) {
        setLevelRms(payload.rms);
      }
    });
    return off;
  }, []);

  useEffect(() => {
    return () => {
      if (testDriveTimerRef.current) {
        clearTimeout(testDriveTimerRef.current);
      }
    };
  }, []);

  const elapsedMs = recordingStartTime ? Date.now() - recordingStartTime : 0;

  const sttProviders = getCapableProviders(STT_CAPABLE_PROVIDER_CAP);
  const ttsProviders = getCapableProviders(TTS_CAPABLE_PROVIDER_CAP);
  const chatProviders = getCapableProviders(CHAT_CAPABLE_PROVIDER_CAP);

  // ------------------------------------------------------------------
  // Render
  // ------------------------------------------------------------------

  if (step === 'welcome') {
    return (
      <section className="onboarding onboarding-welcome">
        <div className="onboarding-header">
          <h1>Welcome to AINote</h1>
          <span className="onboarding-step">
            {currentStepIndex + 1} of {STEPS.length}
          </span>
        </div>

        <div className="onboarding-body">
          <div className="welcome-card">
            <div className="welcome-icon">A</div>
            <h2>Local-first notes, powered by your AI providers</h2>
            <p>
              AINote has no accounts and no bundled AI. Voice and AI features use API keys{' '}
              <strong>you add</strong>. Notes stay on this PC; audio and text go only to providers you choose.
            </p>
            <ul className="welcome-features">
              <li>🔐 API keys stored in your OS keychain — never in logs or the UI</li>
              <li>🎙️ Chunked dictation with VAD (Groq, OpenRouter, OpenAI, Custom)</li>
              <li>📄 File transcription within provider size limits</li>
              <li>🔊 Text-to-speech playback and export</li>
              <li>✨ AI writing actions (polish, summarize, action items, translate)</li>
            </ul>
          </div>
        </div>

        <div className="onboarding-footer">
          <button
            type="button"
            className="btn skip"
            onClick={skipOnboarding}
          >
            <SkipIcon size={14} /> Skip for now
          </button>
          <button
            type="button"
            className="btn primary"
            onClick={goNext}
            disabled={!coreOnline}
          >
            Get started <ArrowRightIcon size={14} />
          </button>
          {!coreOnline && (
            <span className="muted small">Go core is offline — some steps require it.</span>
          )}
        </div>
      </section>
    );
  }

  if (step === 'add-provider') {
    return (
      <section className="onboarding onboarding-add-provider">
        <div className="onboarding-header">
          <h1>Add a provider</h1>
          <span className="onboarding-step">
            {currentStepIndex + 1} of {STEPS.length}
          </span>
        </div>

        <div className="onboarding-body">
          <p className="body-text">
            Choose at least one provider with <strong>Dictation (STT)</strong> capability to use voice
            features. You can add more providers anytime from Settings.
          </p>

          {error && <div className="alert alert-error" role="alert">{error}</div>}

          {loading ? (
            <div className="providers-loading">Loading providers…</div>
          ) : (
            <>
              {configuredPresets.length > 0 && (
                <>
                  <h3 className="section-title">Already configured</h3>
                  <div className="provider-list">
                    {configuredPresets.map((p) => (
                      <div
                        key={p.id}
                        className="provider-row provider-row-configured"
                      >
                        <div className="provider-row-info">
                          <strong>{p.name}</strong>
                          <span className="provider-badge configured">Configured</span>
                          <span className="provider-caps">{capsLabel(p.capabilities)}</span>
                        </div>
                      </div>
                    ))}
                  </div>
                </>
              )}

              <h3 className="section-title">Add a new provider</h3>
              <div className="provider-tier-grid">
                {unconfiguredPresets.map((p) => (
                  <div
                    key={p.id}
                    className={`provider-card ${addingProvider === p.id ? 'is-editing' : ''}`}
                  >
                    <div className="provider-card-info">
                      <div className="provider-card-name">
                        {p.name}
                        <span className={`provider-badge tier-${p.tier}`}>{p.tier}</span>
                      </div>
                      <div className="provider-card-caps">{capsLabel(p.capabilities)}</div>
                      <div className="provider-card-url">{p.baseUrl}</div>
                    </div>
                    <div className="provider-card-actions">
                      {addingProvider === p.id ? (
                        <div className="provider-card-editor">
                          <div className="provider-field">
                            <label className="provider-label">API Key</label>
                            <div className="provider-key-input">
                              <input
                                type={showKey ? 'text' : 'password'}
                                value={apiKey}
                                onChange={(e) => setApiKey(e.target.value)}
                                placeholder="sk-…"
                                disabled={testing}
                                autoComplete="off"
                                spellCheck="false"
                              />
                              <button
                                type="button"
                                className="provider-btn provider-btn--icon"
                                onClick={() => setShowKey(!showKey)}
                                title={showKey ? 'Hide' : 'Show'}
                              >
                                {showKey ? '🙈' : '👁'}
                              </button>
                            </div>
                            <p className="provider-field-hint">
                              Key is stored in the OS keychain only — never in SQLite, logs, or the UI.
                            </p>
                          </div>
                          <div className="provider-field">
                            <label className="provider-label">Base URL</label>
                            <input
                              type="text"
                              value={baseUrl}
                              onChange={(e) => setBaseUrl(e.target.value)}
                              placeholder={p.baseUrl}
                              disabled={testing}
                            />
                            <p className="provider-field-hint">
                              Leave blank to use the default endpoint.
                            </p>
                          </div>
                          <div className="provider-field-actions">
                            <button
                              type="button"
                              className="provider-btn provider-btn--outline"
                              onClick={handleCancelProvider}
                              disabled={testing}
                            >
                              Cancel
                            </button>
                            <button
                              type="button"
                              className="provider-btn provider-btn--primary"
                              onClick={handleSaveProvider}
                              disabled={testing || !apiKey}
                            >
                              Add provider
                            </button>
                          </div>
                          {testResult === 'ok' && (
                            <div className="provider-status provider-status--ok">
                              <CheckCircleIcon size={14} /> Connection OK
                            </div>
                          )}
                          {testError && (
                            <div className="provider-status provider-status--error">
                              <AlertIcon /> {testError}
                            </div>
                          )}
                        </div>
                      ) : (
                        <div className="provider-row-actions">
                          <button
                            type="button"
                            className="link-btn"
                            onClick={() => handleOpenKeyPage(p.id)}
                            title={`Get an API key for ${p.name}`}
                          >
                            <ExternalLinkIcon size={14} /> Get API key
                          </button>
                          <button
                            type="button"
                            className="btn primary"
                            onClick={() => handleAddProvider(p.id)}
                            disabled={!coreOnline}
                          >
                            Add key
                          </button>
                        </div>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </>
          )}
        </div>

        <div className="onboarding-footer">
          <button
            type="button"
            className="btn skip"
            onClick={skipOnboarding}
          >
            <SkipIcon size={14} /> Skip for now
          </button>
          <button
            type="button"
            className="btn primary"
            onClick={goNext}
            disabled={!coreOnline || configuredPresets.length === 0}
          >
            Continue <ArrowRightIcon size={14} />
          </button>
          {configuredPresets.length === 0 && (
            <span className="muted small">Add at least one provider to continue.</span>
          )}
        </div>
      </section>
    );
  }

  if (step === 'task-defaults') {
    const taskDefaultByTask = Object.fromEntries(
      taskDefaults.map((td) => [td.task, td]),
    );

    return (
      <section className="onboarding onboarding-task-defaults">
        <div className="onboarding-header">
          <h1>Choose task defaults</h1>
          <span className="onboarding-step">
            {currentStepIndex + 1} of {STEPS.length}
          </span>
        </div>

        <div className="onboarding-body">
          <p className="body-text">
            Pick which provider handles each task. You can change these anytime from Settings → Providers.
          </p>

          {error && <div className="alert alert-error" role="alert">{error}</div>}

          {[
            { task: 'live_stt', providers: sttProviders, cap: STT_CAPABLE_PROVIDER_CAP },
            { task: 'file_stt', providers: sttProviders, cap: STT_CAPABLE_PROVIDER_CAP },
            { task: 'tts', providers: ttsProviders, cap: TTS_CAPABLE_PROVIDER_CAP },
            { task: 'chat', providers: chatProviders, cap: CHAT_CAPABLE_PROVIDER_CAP },
          ].map(({ task, providers: capProviders, cap }) => {
            const current = taskDefaultByTask[task] || { task, providerId: '' };
            const providers = capProviders.length > 0 ? capProviders : presets.filter((p) => configuredProviderIds.has(p.id));
            return (
              <div key={task} className="task-default-row">
                <div className="task-default-label">
                  <span className="task-default-name">{TASK_LABELS[task]}</span>
                  <span className={`task-default-cap cap-${cap}`}>{cap}</span>
                </div>
                <div className="task-default-selector">
                  <select
                    value={current.providerId}
                    onChange={(e) => handleTaskProviderChange(task, e.target.value)}
                    disabled={!coreOnline || providers.length === 0}
                  >
                    <option value="">Select provider…</option>
                    {providers.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                  {current.providerId && (
                    <>
                      <select
                        value={current.modelId ?? ''}
                        onChange={(e) => handleTaskModelChange(task, e.target.value)}
                        disabled={!coreOnline}
                      >
                        <option value="">Default model</option>
                        {getTaskModels(task, current.providerId).map((m: string) => (
                          <option key={m} value={m}>
                            {m}
                          </option>
                        ))}
                      </select>
                      {cap === TTS_CAPABLE_PROVIDER_CAP && (
                        <select
                          value={current.voiceId ?? ''}
                          onChange={(e) => handleTaskVoiceChange(task, e.target.value)}
                          disabled={!coreOnline}
                        >
                          <option value="">Default voice</option>
                          {getTaskVoices(current.providerId).map((v: string) => (
                            <option key={v} value={v}>
                              {v}
                            </option>
                          ))}
                        </select>
                      )}
                    </>
                  )}
                </div>
              </div>
            );
          })}

          {sttProviders.length === 0 && (
            <div className="alert alert-error" role="alert">
              <AlertIcon />
              No Dictation-capable provider configured. Voice features will be unavailable until you add one.
            </div>
          )}
        </div>

        <div className="onboarding-footer">
          <button
            type="button"
            className="btn"
            onClick={goBack}
          >
            Back
          </button>
          <button
            type="button"
            className="btn skip"
            onClick={skipOnboarding}
          >
            <SkipIcon size={14} /> Skip task defaults
          </button>
          <button
            type="button"
            className="btn primary"
            onClick={goNext}
            disabled={!coreOnline || saving}
          >
            Continue <ArrowRightIcon size={14} />
          </button>
        </div>
      </section>
    );
  }

  if (step === 'test-drive') {
    const levelPct = Math.max(0, Math.min(100, Math.round(((20 * Math.log10(levelRms || 0.000001) + 60) / 60) * 100)));

    return (
      <section className="onboarding onboarding-test-drive">
        <div className="onboarding-header">
          <h1>Test drive</h1>
          <span className="onboarding-step">
            {currentStepIndex + 1} of {STEPS.length}
          </span>
        </div>

        <div className="onboarding-body">
          <p className="body-text">
            Try a 5-second dictation. Speak clearly into your microphone. The transcribed text will appear below.
          </p>

          {error && <div className="alert alert-error" role="alert">{error}</div>}

          {!hasSttProvider && (
            <div className="alert alert-error" role="alert">
              <AlertIcon />
              No Dictation-capable provider is configured. Go back and add one, or skip to continue without voice features.
            </div>
          )}

          <div className="test-drive-card">
            <div className="test-drive-status">
              <span className={`status-badge status-${testDriveState}`}>
                {testDriveState === 'idle' ? 'Ready' : testDriveState === 'listening' ? 'Listening…' : testDriveState === 'done' ? 'Done' : 'Error'}
              </span>
              {elapsedMs > 0 && testDriveState === 'listening' && (
                <span className="test-drive-timer">{formatSeconds(elapsedMs)}</span>
              )}
            </div>

            <div className="level-meter">
              <div className="meter-track">
                <div
                  className="meter-fill"
                  style={{ width: `${levelPct}%` }}
                />
              </div>
              <span className="meter-label">{levelRms.toFixed(4)} RMS</span>
            </div>

            <div className="test-drive-actions">
              {testDriveState === 'idle' && (
                <button
                  type="button"
                  className="btn primary"
                  onClick={handleStartTestDrive}
                  disabled={!coreOnline || !hasSttProvider || saving}
                >
                  <MicIcon size={16} /> Start 5-second test
                </button>
              )}
              {testDriveState === 'listening' && (
                <button
                  type="button"
                  className="btn danger"
                  onClick={handleStopTestDrive}
                  disabled={!coreOnline}
                >
                  Stop test
                </button>
              )}
              {testDriveState === 'error' && (
                <button
                  type="button"
                  className="btn primary"
                  onClick={() => setTestDriveState('idle')}
                >
                  Try again
                </button>
              )}
            </div>

            {testDriveText && (
              <div className="test-drive-result">
                <h3>Transcribed text</h3>
                <p>{testDriveText}</p>
              </div>
            )}

            {testDriveError && (
              <div className="alert alert-error" role="alert">
                <AlertIcon /> {testDriveError}
              </div>
            )}
          </div>

          <div className="test-drive-hotkey">
            <h3>Hotkey</h3>
            <p>
              Press <kbd>Ctrl</kbd> + <kbd>Alt</kbd> + <kbd>Space</kbd> to toggle dictation from any app.
            </p>
          </div>
        </div>

        <div className="onboarding-footer">
          <button
            type="button"
            className="btn"
            onClick={goBack}
          >
            Back
          </button>
          <button
            type="button"
            className="btn skip"
            onClick={skipOnboarding}
          >
            <SkipIcon size={14} /> Skip test drive
          </button>
          <button
            type="button"
            className="btn primary"
            onClick={goNext}
            disabled={!coreOnline || saving}
          >
            Complete onboarding <ArrowRightIcon size={14} />
          </button>
        </div>
      </section>
    );
  }

  return null;
}

export default Onboarding;
