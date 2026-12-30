import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Onboarding from './Onboarding';
import { bridge } from '../lib/core-bridge';

// ---------------------------------------------------------------------------
// Mock bridge request - always resolves successfully
// ---------------------------------------------------------------------------

const mockRequest = vi.fn();

beforeEach(() => {
  vi.spyOn(bridge, 'request').mockImplementation(mockRequest as any);
  mockRequest.mockClear();
  mockRequest.mockResolvedValue({});
});

afterEach(() => {
  vi.restoreAllMocks();
});

function renderOnboarding(props: Partial<Parameters<typeof Onboarding>[0]> = {}) {
  const defaultProps = {
    coreOnline: true,
    onComplete: vi.fn(),
    ...props,
  };
  const utils = render(<Onboarding {...defaultProps} />);
  return { ...utils, onComplete: defaultProps.onComplete };
}

describe('Onboarding', () => {
  it('renders welcome step', () => {
    renderOnboarding();
    expect(screen.getByText('Welcome to AINote')).toBeInTheDocument();
    expect(screen.getByText('Get started')).toBeInTheDocument();
    expect(screen.getByText('1 of 4')).toBeInTheDocument();
  });

  it('skips onboarding when skip clicked', async () => {
    const onComplete = vi.fn();
    renderOnboarding({ onComplete });

    await act(async () => {
      fireEvent.click(screen.getByText('Skip for now'));
    });

    expect(onComplete).toHaveBeenCalled();
  });

  it('moves from welcome to add-provider step', async () => {
    mockRequest.mockResolvedValue({
      presets: [],
      configs: [],
    });
    renderOnboarding();

    await act(async () => {
      fireEvent.click(screen.getByText('Get started'));
    });

    expect(screen.getByText('Add a provider')).toBeInTheDocument();
  });

  it('shows provider cards when presets load', async () => {
    mockRequest.mockResolvedValue({
      presets: [
        {
          id: 'groq',
          providerId: 'groq',
          name: 'Groq',
          tier: 'priority',
          baseUrl: 'https://api.groq.com/openai/v1',
          authHeader: 'Authorization',
          authScheme: 'Bearer',
          capabilities: ['chat', 'stt'],
          chatModels: [],
          sttModels: ['whisper-large-v3'],
          ttsModels: [],
          ttsVoices: [],
          keyEnvVars: ['GROQ_API_KEY'],
          configured: false,
        },
      ],
      configs: [],
    });
    renderOnboarding();

    fireEvent.click(screen.getByText('Get started'));

    await act(async () => {
      // Wait for async provider load
    });

    expect(screen.getByText('Groq')).toBeInTheDocument();
    expect(screen.getByText('Add key')).toBeInTheDocument();
  });

  it('disables continue when no provider configured', async () => {
    mockRequest.mockResolvedValue({
      presets: [
        {
          id: 'groq',
          providerId: 'groq',
          name: 'Groq',
          tier: 'priority',
          baseUrl: 'https://api.groq.com/openai/v1',
          authHeader: 'Authorization',
          authScheme: 'Bearer',
          capabilities: ['chat', 'stt'],
          chatModels: [],
          sttModels: ['whisper-large-v3'],
          ttsModels: [],
          ttsVoices: [],
          keyEnvVars: ['GROQ_API_KEY'],
          configured: false,
        },
      ],
      configs: [],
    });
    renderOnboarding();

    fireEvent.click(screen.getByText('Get started'));
    await act(async () => {});

    const continueBtn = screen.getByText('Continue');
    expect(continueBtn).toBeDisabled();
  });

  it('calls onComplete when skipping from welcome', async () => {
    const onComplete = vi.fn();
    renderOnboarding({ onComplete });

    await act(async () => {
      fireEvent.click(screen.getByText('Skip for now'));
    });

    expect(onComplete).toHaveBeenCalled();
  });
});
