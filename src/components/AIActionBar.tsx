import { useCallback, useEffect, useRef, useState } from 'react';

import {
  bridge,
  request,
  CORE_METHODS,
  type AIJobEvent,
  type AIRunResponse,
  type AITemplatesResponse,
  type AIPromptTemplate,
} from '../lib/core-bridge';
import type { AIAction, ProviderConfig, ProviderPresetView } from '../types';
import { ModelSelector } from '../lib/editor/ModelSelector';
import { onProvidersChanged } from '../lib/provider-events';

export type AIScope = 'selection' | 'note';

export interface AIActionBarProps {
  /** The note content to act upon (whole note text). */
  text: string;
  /** The currently selected text (empty when nothing selected). */
  selectedText?: string;
  /** Callback when AI returns a result - applied to the note. */
  onResult: (result: string, scope: AIScope, mode: AIApplyMode) => void;
  /** Whether the AI bar is disabled (e.g., no provider configured). */
  disabled?: boolean;
}

export type AIApplyMode = 'replace' | 'insert' | 'append' | 'copy' | 'discard';

export interface AIResultPreviewProps {
  result: string;
  scope: AIScope;
  onApply: (mode: AIApplyMode) => void;
  onDiscard: () => void;
}

/**
 * AIResultPreview shows the streaming/final AI result with apply options.
 */
function AIResultPreview({ result, scope, onApply, onDiscard }: AIResultPreviewProps) {
  return (
    <div className="ai-result-panel">
      <div className="ai-result-header">
        <span className="ai-result-label">AI result</span>
        <span className={`ai-scope-badge scope-${scope}`}>{scope === 'selection' ? 'Selection' : 'Whole note'}</span>
      </div>
      <div className="ai-result-text">{result}</div>
      <div className="ai-result-actions">
        <button
          type="button"
          className="ai-btn ai-btn--primary"
          onClick={() => onApply('replace')}
          title="Replace selected text or note content"
        >
          Replace
        </button>
        <button
          type="button"
          className="ai-btn ai-btn--ghost"
          onClick={() => onApply('insert')}
          title="Insert at cursor position"
        >
          Insert at cursor
        </button>
        <button
          type="button"
          className="ai-btn ai-btn--ghost"
          onClick={() => onApply('append')}
          title="Append to end of note"
        >
          Append
        </button>
        <button
          type="button"
          className="ai-btn ai-btn--ghost"
          onClick={() => onApply('copy')}
          title="Copy result to clipboard"
        >
          Copy
        </button>
        <button
          type="button"
          className="ai-btn ai-btn--danger"
          onClick={onDiscard}
          title="Discard result"
        >
          Discard
        </button>
      </div>
    </div>
  );
}

/**
 * AIActionBar provides quick AI actions (polish, summarize, action items,
 * continue, translate) on note content. It uses the Go core's ai.run IPC
 * handler with streaming deltas shown in real time via ai.delta events.
 *
 * Features:
 * - Scope selector: apply to selection or whole note
 * - Real-time streaming via ai.delta / ai.done / ai.error events
 * - Result panel with replace / insert / append / copy / discard actions
 * - Undo-compatible apply via onResult callback
 */
export function AIActionBar({
  text,
  selectedText = '',
  onResult,
  disabled = false,
}: AIActionBarProps) {
  const [action, setAction] = useState<AIAction>('polish');
  const [provider, setProvider] = useState<string>('');
  const [model, setModel] = useState<string>('');
  const [chatProviders, setChatProviders] = useState<Array<{ id: string; name: string; models: string[] }>>([]);
  const providerRef = useRef(provider);
  const modelRef = useRef(model);
  const [language, setLanguage] = useState<string>('');
  const [scope, setScope] = useState<AIScope>('note');
  const [running, setRunning] = useState(false);
  const [streaming, setStreaming] = useState(false);
  const [streamedText, setStreamedText] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [templates, setTemplates] = useState<AIPromptTemplate[]>([]);
  const abortedRef = useRef(false);
  const currentJobIdRef = useRef<string | null>(null);

  const scopeLabel = scope === 'selection' ? 'Selection' : 'Whole note';
  const inputText = scope === 'selection' && selectedText ? selectedText : text;

  // ------------------------------------------------------------------
  // Load templates on mount.
  // ------------------------------------------------------------------

  useEffect(() => {
    void request<AITemplatesResponse>('ai.templates', undefined, { timeoutMs: 10_000 }).then((res) => {
      setTemplates(res.templates);
    }).catch(() => {
      // Templates are optional; fall back to built-ins.
    });
  }, []);

  // ------------------------------------------------------------------
  // Load configured chat providers and the saved chat task route so the
  // provider/model pickers are ready to use immediately.
  // ------------------------------------------------------------------

  const loadChatProviders = useCallback(async () => {
    try {
      const [presetsRes, configsRes] = await Promise.all([
        request<{ presets: ProviderPresetView[] }>('providers.presets', undefined, { timeoutMs: 10_000 }),
        request<{ configs: ProviderConfig[] }>('providers.list', undefined, { timeoutMs: 10_000 }),
      ]);
      const presets = presetsRes?.presets ?? [];
      const configs = configsRes?.configs ?? [];
      const presetById = new Map(presets.map((p) => [p.id, p]));
      const usable = configs.filter((c) => {
        const preset = presetById.get(c.providerId);
        return c.isEnabled && c.hasKey && !!preset?.capabilities.includes('chat');
      });
      const list = usable.map((c) => {
        const preset = presetById.get(c.providerId);
        const models = [c.chatModel, ...(preset?.chatModels ?? [])].filter(
          (v, i, arr): v is string => !!v && arr.indexOf(v) === i,
        );
        return {
          id: c.providerId,
          name: preset?.name ?? c.providerId,
          models,
        };
      });
      setChatProviders(list);

      if (list.length === 0) {
        providerRef.current = '';
        modelRef.current = '';
        setProvider('');
        setModel('');
        return;
      }

      let nextProvider = providerRef.current;
      let nextModel = modelRef.current;
      if (!nextProvider || !list.some((p) => p.id === nextProvider)) {
        nextProvider = list[0].id;
        let routeModel = '';
        try {
          const routesRes = await request<{ routes: Array<{ task: string; providerId: string; modelId?: string }> }>(
            'providers.routes',
            undefined,
            { timeoutMs: 10_000 },
          );
          const route = routesRes?.routes?.find((r) => r.task === 'chat');
          if (route && list.some((p) => p.id === route.providerId)) {
            nextProvider = route.providerId;
            routeModel = route.modelId ?? '';
          }
        } catch {
          // Task routing is optional here.
        }
        const chosen = list.find((p) => p.id === nextProvider) ?? list[0];
        nextProvider = chosen.id;
        nextModel = routeModel || chosen.models[0] || '';
      } else if (!nextModel) {
        const chosen = list.find((p) => p.id === nextProvider);
        nextModel = chosen?.models[0] ?? '';
      }
      if (providerRef.current !== nextProvider || modelRef.current !== nextModel) {
        providerRef.current = nextProvider;
        modelRef.current = nextModel;
        setProvider(nextProvider);
        setModel(nextModel);
      }
    } catch {
      // Provider discovery is optional; the picker stays empty on failure.
    }
  }, []);

  useEffect(() => {
    void loadChatProviders();
    return onProvidersChanged(() => {
      void loadChatProviders();
    });
  }, [loadChatProviders]);

  // ------------------------------------------------------------------
  // Subscribe to AI streaming events from the core.
  // ------------------------------------------------------------------

  useEffect(() => {
    const offDelta = bridge.on('ai.delta', (evt) => {
      const payload = evt.payload as AIJobEvent;
      if (currentJobIdRef.current && payload.jobId !== currentJobIdRef.current) return;
      setStreamedText((prev) => prev + (payload.delta ?? ''));
      setStreaming(true);
    });

    const offDone = bridge.on('ai.done', (evt) => {
      const payload = evt.payload as AIJobEvent;
      if (currentJobIdRef.current && payload.jobId !== currentJobIdRef.current) return;
      setStreaming(false);
      setRunning(false);
      currentJobIdRef.current = null;
      if (payload.result) {
        setStreamedText(payload.result);
      }
    });

    const offError = bridge.on('ai.error', (evt) => {
      const payload = evt.payload as AIJobEvent;
      if (currentJobIdRef.current && payload.jobId !== currentJobIdRef.current) return;
      setStreaming(false);
      setRunning(false);
      currentJobIdRef.current = null;
      setError(payload.error ?? 'AI run failed');
    });

    return () => {
      offDelta();
      offDone();
      offError();
    };
  }, []);

  // ------------------------------------------------------------------
  // Handlers
  // ------------------------------------------------------------------

  const handleActionChange = useCallback((next: AIAction) => {
    setAction(next);
    setError(null);
  }, []);

  const handleProviderChange = useCallback((next: string) => {
    providerRef.current = next;
    setProvider(next);
    const chosen = chatProviders.find((p) => p.id === next);
    const nextModel = chosen?.models[0] ?? '';
    modelRef.current = nextModel;
    setModel(nextModel);
    setError(null);
  }, [chatProviders]);

  const handleModelChange = useCallback((next: string) => {
    modelRef.current = next;
    setModel(next);
    setError(null);
  }, []);

  const handleLanguageChange = useCallback((next: string) => {
    setLanguage(next);
  }, []);

  const handleScopeChange = useCallback((next: AIScope) => {
    setScope(next);
    setError(null);
  }, []);

  const handleRun = useCallback(async () => {
    if (!provider || !model || !inputText) return;
    setRunning(true);
    setStreaming(true);
    setStreamedText('');
    setError(null);
    abortedRef.current = false;

    try {
      const res = await request<AIRunResponse>(
        CORE_METHODS.aiRun,
        {
          action,
          provider,
          model,
          text: inputText,
          ...(language ? { language } : {}),
        },
        { timeoutMs: 30_000 }
      );
      currentJobIdRef.current = res.jobId;
      // The actual result arrives via ai.delta/ai.done events.
    } catch (err) {
      const ce = err as { code?: string; message?: string };
      setError(ce?.message ?? 'AI run failed');
      setRunning(false);
      setStreaming(false);
      currentJobIdRef.current = null;
    }
  }, [action, provider, model, inputText, language]);

  const handleCancel = useCallback(() => {
    abortedRef.current = true;
    const jobId = currentJobIdRef.current;
    if (jobId) {
      request('ai.cancel', { jobId }, { timeoutMs: 10_000 }).catch(() => {});
      currentJobIdRef.current = null;
    }
    setRunning(false);
    setStreaming(false);
  }, []);

  const handleApply = useCallback((mode: AIApplyMode) => {
    if (!streamedText) return;
    onResult(streamedText, scope, mode);
    setStreaming(false);
    setStreamedText('');
    setRunning(false);
    currentJobIdRef.current = null;
  }, [streamedText, scope, onResult]);

  const handleDiscard = useCallback(() => {
    setStreaming(false);
    setStreamedText('');
    setRunning(false);
    currentJobIdRef.current = null;
  }, []);

  const isTranslate = action === 'translate';
  const disabledState = disabled || running || !provider || !model || !inputText;

  const hasResult = streamedText.length > 0;

  return (
    <div className="ai-action-bar">
      <div className="ai-action-header">
        <span className="ai-action-title">AI Actions</span>
        {error && (
          <span className="ai-action-error">{error}</span>
        )}
      </div>

      {/* Scope selector */}
      <div className="ai-scope-selector">
        <label className="ai-label">Apply to</label>
        <button
          type="button"
          className={`ai-scope-btn ${scope === 'selection' ? 'is-active' : ''}`}
          onClick={() => handleScopeChange('selection')}
          disabled={disabledState || !selectedText}
          title={selectedText ? 'Apply to selected text' : 'No text selected'}
        >
          Selection
        </button>
        <button
          type="button"
          className={`ai-scope-btn ${scope === 'note' ? 'is-active' : ''}`}
          onClick={() => handleScopeChange('note')}
          title="Apply to whole note"
        >
          Whole note
        </button>
        <span className={`ai-scope-indicator scope-${scope}`}>
          {scopeLabel}{scope === 'selection' && !selectedText ? ' (none selected)' : ''}
        </span>
      </div>

      <div className="ai-action-grid">
        {['polish', 'summarize', 'action_items', 'continue', 'translate'].map((a) => {
          const tmpl = templates.find((t) => t.id === a);
          return (
            <button
              key={a}
              type="button"
              className={`ai-btn ${action === a ? 'is-active' : ''} ${disabledState ? 'is-disabled' : ''}`}
              onClick={() => handleActionChange(a as AIAction)}
              disabled={disabledState}
              title={tmpl?.name ?? a}
            >
              {a === 'polish' ? '✨ Polish' : a === 'summarize' ? '📄 Summarize' : a === 'action_items' ? '✅ Actions' : a === 'continue' ? '✍ Continue' : '🌐 Translate'}
            </button>
          );
        })}
      </div>

      {isTranslate && (
        <div className="ai-action-field">
          <label className="ai-label">Target language</label>
          <input
            type="text"
            className="ai-input"
            value={language}
            onChange={(e) => handleLanguageChange(e.target.value)}
            placeholder="e.g. Spanish, French, Japanese"
            disabled={disabledState}
          />
        </div>
      )}

      <div className="ai-action-field">
        <label className="ai-label">Provider</label>
        <select
          className="ai-select"
          value={provider}
          onChange={(e) => handleProviderChange(e.target.value)}
          disabled={running}
        >
          <option value="">
            {chatProviders.length === 0 ? 'No chat provider configured' : 'Select provider…'}
          </option>
          {chatProviders.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </select>
      </div>

      <div className="ai-action-field">
        <label className="ai-label">Model</label>
        <ModelSelector
          provider={provider}
          capability="chat"
          value={model}
          onChange={handleModelChange}
          disabled={running || !provider}
          suggestedModels={chatProviders.find((p) => p.id === provider)?.models ?? []}
        />
      </div>

      <div className="ai-action-actions">
        <button
          type="button"
          className={`ai-btn ai-btn--primary ${hasResult ? 'has-result' : ''}`}
          onClick={handleRun}
          disabled={disabledState}
        >
          {streaming ? 'Streaming…' : running ? 'Running…' : 'Run AI'}
        </button>
        {streaming && (
          <button
            type="button"
            className="ai-btn ai-btn--danger"
            onClick={handleCancel}
            disabled={!streaming}
          >
            Cancel
          </button>
        )}
      </div>

      {hasResult && (
        <AIResultPreview
          result={streamedText}
          scope={scope}
          onApply={handleApply}
          onDiscard={handleDiscard}
        />
      )}
    </div>
  );
}

export default AIActionBar;
