import { useCallback, useEffect, useRef, useState } from 'react';
import { request, CORE_METHODS, type AIJob, type AIListResponse, type AITemplatesResponse, type AIRunResponse, type AIPromptTemplate } from '../lib/core-bridge';
import type { AIAction } from '../types';
import { ModelSelector } from '../lib/editor/ModelSelector';

export interface AIActionBarProps {
  /** The note content to act upon. */
  text: string;
  /** Callback when AI returns a result - applied to the note. */
  onResult: (result: string) => void;
  /** Whether the AI bar is disabled (e.g., no provider configured). */
  disabled?: boolean;
}

/**
 * AIActionBar provides quick AI actions (polish, summarize, action items,
 * continue, translate) on note content. It uses the Go core's ai.run IPC
 * handler with streaming deltas shown in real time.
 */
export function AIActionBar({ text, onResult, disabled = false }: AIActionBarProps) {
  const [action, setAction] = useState<AIAction>('polish');
  const [provider, setProvider] = useState<string>('');
  const [model, setModel] = useState<string>('');
  const [language, setLanguage] = useState<string>('');
  const [running, setRunning] = useState(false);
  const [streaming, setStreaming] = useState(false);
  const [streamedText, setStreamedText] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [templates, setTemplates] = useState<AIPromptTemplate[]>([]);
  const [jobs, setJobs] = useState<AIJob[]>([]);
  const abortedRef = useRef(false);

  // Load templates and jobs on mount.
  useEffect(() => {
    void request<AITemplatesResponse>('ai.templates', undefined, { timeoutMs: 10_000 }).then((res) => {
      setTemplates(res.templates);
    }).catch(() => {
      // Templates are optional; fall back to built-ins.
    });
    void request<AIListResponse>('ai.list', undefined, { timeoutMs: 10_000 }).then((res) => {
      setJobs(res.jobs);
    }).catch(() => {});
  }, []);

  // Subscribe to AI events from the core.
  useEffect(() => {
    // Events arrive via the core event bus; we poll ai.list as a fallback.
    const interval = setInterval(() => {
      request<AIListResponse>('ai.list', undefined, { timeoutMs: 10_000 }).then((res) => {
        setJobs(res.jobs);
        // Check for a newly completed job.
        const latest = res.jobs.find((j) => j.status === 'done' || j.status === 'error');
        if (latest && latest.result) {
          onResult(latest.result);
        }
      }).catch(() => {});
    }, 1000);
    return () => clearInterval(interval);
  }, [onResult]);

  const handleActionChange = useCallback((next: AIAction) => {
    setAction(next);
    setError(null);
  }, []);

  const handleProviderChange = useCallback((next: string) => {
    setProvider(next);
    setModel('');
    setError(null);
  }, []);

  const handleModelChange = useCallback((next: string) => {
    setModel(next);
    setError(null);
  }, []);

  const handleLanguageChange = useCallback((next: string) => {
    setLanguage(next);
  }, []);

  const handleRun = useCallback(async () => {
    if (!provider || !model || !text) return;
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
          text,
          ...(language ? { language } : {}),
        },
        { timeoutMs: 30_000 }
      );
      void res;
      // The actual result arrives via events; we poll for completion.
    } catch (err) {
      const ce = err as { code?: string; message?: string };
      setError(ce?.message ?? 'AI run failed');
      setRunning(false);
      setStreaming(false);
    }
  }, [action, provider, model, text, language]);

  const handleCancel = useCallback(() => {
    abortedRef.current = true;
    // Find the most recent running job and cancel it.
    const runningJob = jobs.find((j) => j.status === 'running');
    if (runningJob) {
      request('ai.cancel', { jobId: runningJob.id }, { timeoutMs: 10_000 }).catch(() => {});
    }
    setRunning(false);
    setStreaming(false);
  }, [jobs]);

  const handleApply = useCallback((result: string) => {
    onResult(result);
    setRunning(false);
    setStreaming(false);
    setStreamedText('');
  }, [onResult]);

  const isTranslate = action === 'translate';

  const disabledState = disabled || running || !provider || !model;

  return (
    <div className="ai-action-bar">
      <div className="ai-action-header">
        <span className="ai-action-title">AI Actions</span>
        {error && (
          <span className="ai-action-error">{error}</span>
        )}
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
          disabled={disabledState}
        >
          <option value="">Select provider…</option>
        </select>
      </div>

      <div className="ai-action-field">
        <label className="ai-label">Model</label>
        <ModelSelector
          provider={provider}
          capability="chat"
          value={model}
          onChange={handleModelChange}
          disabled={disabledState || !provider}
        />
      </div>

      <div className="ai-action-actions">
        <button
          type="button"
          className="ai-btn ai-btn--primary"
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

      {streamedText && (
        <div className="ai-action-preview">
          <div className="ai-preview-header">
            <span>Streaming result</span>
            <button
              type="button"
              className="ai-btn ai-btn--small ai-btn--primary"
              onClick={() => handleApply(streamedText)}
              disabled={disabledState}
            >
              Apply
            </button>
          </div>
          <div className="ai-preview-text">{streamedText}</div>
        </div>
      )}
    </div>
  );
}

export default AIActionBar;
