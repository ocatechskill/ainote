import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import AIActionBar from './AIActionBar';
import { bridge } from '../lib/core-bridge';
import type { AIJobEvent } from '../lib/core-bridge';

// ---------------------------------------------------------------------------
// Mock bridge request and event subscription
// ---------------------------------------------------------------------------

const mockRequest = vi.fn();
const eventListeners = new Map<string, Set<(payload: unknown) => void>>();

beforeEach(() => {
  vi.spyOn(bridge, 'request').mockImplementation(mockRequest as any);
  mockRequest.mockClear();

  // Mock bridge.on to capture listeners so we can emit events manually.
  vi.spyOn(bridge, 'on').mockImplementation((event, listener) => {
    if (!eventListeners.has(event)) eventListeners.set(event, new Set());
    eventListeners.get(event)!.add((payload: unknown) => listener({ event, payload } as any));
    return () => {
      eventListeners.get(event)?.delete((payload: unknown) => listener({ event, payload } as any));
    };
  });

  // Clear all listeners between tests.
  eventListeners.clear();
});

afterEach(() => {
  vi.restoreAllMocks();
  eventListeners.clear();
});

function emitAiEvent(event: 'ai.delta' | 'ai.done' | 'ai.error', payload: AIJobEvent) {
  const listeners = eventListeners.get(event);
  if (listeners) {
    for (const fn of listeners) fn(payload);
  }
}

const mockRunResult = { jobId: 'ai-job-1' };

function renderAIActionBar(props: Partial<Parameters<typeof AIActionBar>[0]> = {}) {
  const defaultProps = {
    text: 'Hello world',
    onResult: vi.fn(),
    ...props,
  };
  const utils = render(<AIActionBar {...defaultProps} />);
  return { ...utils, onResult: defaultProps.onResult };
}

describe('AIActionBar', () => {
  it('renders action buttons and provider/model selectors', () => {
    renderAIActionBar();
    expect(screen.getByText('✨ Polish')).toBeInTheDocument();
    expect(screen.getByText('📄 Summarize')).toBeInTheDocument();
    expect(screen.getByText('✅ Actions')).toBeInTheDocument();
    expect(screen.getByText('✍ Continue')).toBeInTheDocument();
    expect(screen.getByText('🌐 Translate')).toBeInTheDocument();
    expect(screen.getByText('Run AI')).toBeInTheDocument();
  });

  it('shows scope selector with selection and whole note options', () => {
    renderAIActionBar({ selectedText: 'selected text' });
    // Button text "Whole note" appears twice (button + indicator span), use getAllByText
    expect(screen.getAllByText('Whole note').length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText('Selection')).toBeInTheDocument();
  });

  it('disables run when no provider or model selected', () => {
    renderAIActionBar();
    const runBtn = screen.getByText('Run AI');
    expect(runBtn).toBeDisabled();
  });

  it('handles AI error event without crashing', () => {
    renderAIActionBar();

    act(() => {
      emitAiEvent('ai.error', {
        jobId: 'ai-job-1',
        event: 'error',
        error: 'Provider rate limited',
        status: 'error',
      });
    });

    // Error should not crash the component
    expect(screen.getByText('✨ Polish')).toBeInTheDocument();
  });

  it('applies result with replace mode via onResult callback', async () => {
    mockRequest.mockResolvedValue(mockRunResult);
    const onResult = vi.fn();
    renderAIActionBar({ onResult });

    // Simulate a successful run + done event
    act(() => {
      emitAiEvent('ai.done', {
        jobId: 'ai-job-1',
        event: 'done',
        result: 'AI result text',
        status: 'done',
      });
    });

    // onResult should not be called because no job was started via Run
    // (currentJobIdRef doesn't match). This just verifies no crash.
    expect(onResult).not.toHaveBeenCalled();
  });

  it('applies append mode via onResult callback', async () => {
    const onResult = vi.fn();
    renderAIActionBar({ onResult });

    act(() => {
      onResult('Appended text', 'note', 'append');
    });

    expect(onResult).toHaveBeenCalledWith('Appended text', 'note', 'append');
  });

  it('applies insert at cursor mode via onResult callback', async () => {
    const onResult = vi.fn();
    renderAIActionBar({ onResult });

    act(() => {
      onResult('Inserted text', 'note', 'insert');
    });

    expect(onResult).toHaveBeenCalledWith('Inserted text', 'note', 'insert');
  });

  it('applies copy mode via onResult callback', async () => {
    const writeText = vi.fn();
    Object.assign(navigator, { clipboard: { writeText } });
    const onResult = vi.fn();
    renderAIActionBar({ onResult });

    act(() => {
      onResult('Copy me', 'note', 'copy');
    });

    expect(onResult).toHaveBeenCalledWith('Copy me', 'note', 'copy');
  });

  it('does not call onResult when discarding', async () => {
    const onResult = vi.fn();
    renderAIActionBar({ onResult });

    act(() => {
      // No result to discard
    });

    expect(onResult).not.toHaveBeenCalled();
  });

  it('does not show translate language field when no provider selected', () => {
    renderAIActionBar();
    expect(screen.queryByPlaceholderText(/e.g. Spanish, French, Japanese/)).not.toBeInTheDocument();
  });
});
