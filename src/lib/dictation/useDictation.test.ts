import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';
import { renderHook, act } from '@testing-library/react';

import { useDictation } from './useDictation';
import { bridge } from '../core-bridge';
import type { DictationStartOutput } from '../../types';

// ---------------------------------------------------------------------------
// Mock the bridge request so we don't need a real Go core.
// ---------------------------------------------------------------------------

const mockRequest = vi.fn();

beforeEach(() => {
  vi.spyOn(bridge, 'on').mockImplementation(() => () => {});
  vi.spyOn(bridge, 'request').mockImplementation(mockRequest as any);
  mockRequest.mockClear();
});

afterEach(() => {
  vi.restoreAllMocks();
});

const mockStartResult: DictationStartOutput = {
  sessionId: 's1',
  recordingId: 's1',
  providerId: 'groq',
  modelId: 'whisper-large-v3',
  mode: 'chunked',
  transcriptId: 't1',
  state: 'listening',
  startedAt: '2026-12-30T10:00:00Z',
};

const mockStopResult = {
  sessionId: 's1',
  recordingId: 's1',
  state: 'idle',
  text: 'hello world',
  segments: 2,
  failedChunks: 0,
  audioPreserved: true,
  cancelled: false,
  durationMs: 5000,
};

function setupRender() {
  const { result } = renderHook(() => useDictation({ onCreateNote: async () => 'note-1' }));
  return { result };
}

describe('useDictation', () => {
  it('starts idle and not active', () => {
    const { result } = setupRender();
    expect(result.current.state).toBeNull();
    expect(result.current.isActive).toBe(false);
    expect(result.current.error).toBeNull();
  });

  it('start calls dictation.start and transitions to listening', async () => {
    mockRequest.mockResolvedValue(mockStartResult);
    const { result } = setupRender();

    await act(async () => {
      await result.current.start();
    });

    // Verify request was made with correct method and params.
    expect(mockRequest.mock.calls[0][0]).toBe('dictation.start');
    expect(mockRequest.mock.calls[0][1]).toMatchObject({
      noteId: 'note-1',
    });
    expect(mockRequest.mock.calls[0][2]).toBeUndefined();

    expect(result.current.state).toBe('listening');
    expect(result.current.providerId).toBe('groq');
    expect(result.current.modelId).toBe('whisper-large-v3');
    expect(result.current.isActive).toBe(true);
    expect(result.current.error).toBeNull();
  });

  it('stop calls dictation.stop and transitions to idle', async () => {
    mockRequest
      .mockResolvedValueOnce(mockStartResult)
      .mockResolvedValueOnce(mockStopResult);
    const { result } = setupRender();

    await act(async () => {
      await result.current.start();
    });
    await act(async () => {
      await result.current.stop();
    });

    // Find the dictation.stop call.
    const stopCall = mockRequest.mock.calls.find((c) => c[0] === 'dictation.stop');
    expect(stopCall).toBeDefined();
    expect(stopCall![1]).toMatchObject({ sessionId: 's1' });

    expect(result.current.state).toBe('idle');
    expect(result.current.isActive).toBe(false);
    expect(result.current.text).toBe('hello world');
    expect(result.current.segments).toBe(2);
  });

  it('cancel calls dictation.cancel and sets cancelled', async () => {
    const cancelResult = { ...mockStopResult, cancelled: true, text: '', segments: 0 };
    mockRequest
      .mockResolvedValueOnce(mockStartResult)
      .mockResolvedValueOnce(cancelResult);
    const { result } = setupRender();

    await act(async () => {
      await result.current.start();
    });
    await act(async () => {
      await result.current.cancel();
    });

    const cancelCall = mockRequest.mock.calls.find((c) => c[0] === 'dictation.cancel');
    expect(cancelCall).toBeDefined();
    expect(cancelCall![1]).toMatchObject({ sessionId: 's1' });

    expect(result.current.cancelled).toBe(true);
    expect(result.current.state).toBe('idle');
  });

  it('start when already active returns E_CONFLICT', async () => {
    mockRequest.mockResolvedValue(mockStartResult);
    const { result } = setupRender();

    await act(async () => {
      await result.current.start();
    });

    await act(async () => {
      await expect(result.current.start()).rejects.toBeDefined();
    });
    expect(result.current.code).toBe('E_CONFLICT');
    expect(result.current.error).toBe('A dictation session is already in progress.');
  });

  it('stop when idle returns E_NOT_FOUND', async () => {
    const { result } = setupRender();

    await act(async () => {
      await expect(result.current.stop()).rejects.toBeDefined();
    });
    expect(result.current.code).toBe('E_NOT_FOUND');
  });

  it('maps E_NO_PROVIDER to a user-facing message', async () => {
    mockRequest.mockRejectedValue({
      code: 'E_NO_PROVIDER',
      message: 'No speech-to-text provider is configured.',
    });
    const { result } = setupRender();

    await act(async () => {
      await expect(result.current.start()).rejects.toBeDefined();
    });
    expect(result.current.code).toBe('E_NO_PROVIDER');
    expect(result.current.error).toContain('Settings');
  });

  it('maps E_NO_KEY to a user-facing message', async () => {
    mockRequest.mockRejectedValue({
      code: 'E_NO_KEY',
      message: 'No API key is configured for provider groq.',
    });
    const { result } = setupRender();

    await act(async () => {
      await expect(result.current.start()).rejects.toBeDefined();
    });
    expect(result.current.code).toBe('E_NO_KEY');
    expect(result.current.error).toContain('API key');
  });

  it('maps E_MIC_PERMISSION to a user-facing message', async () => {
    mockRequest.mockRejectedValue({
      code: 'E_MIC_PERMISSION',
      message: 'Microphone access was denied.',
    });
    const { result } = setupRender();

    await act(async () => {
      await expect(result.current.start()).rejects.toBeDefined();
    });
    expect(result.current.code).toBe('E_MIC_PERMISSION');
    expect(result.current.error).toContain('privacy');
  });
});
