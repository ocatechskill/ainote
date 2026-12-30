export interface HotkeyStatus {
  action: string;
  accelerator: string;
  registered: boolean;
  error?: string;
}

export interface PingResult {
  pong: boolean;
  coreVersion: string;
  protocol: number;
  pid: number;
  at: string;
}

export interface AppInfo {
  name: string;
  coreVersion: string;
  protocol: number;
  phase: string;
  goVersion: string;
  os: string;
  arch: string;
  pid: number;
  dataDir: string;
  cacheDir: string;
  logFile: string;
  recordingDir: string;
  audioBackend: string;
  keychainBackend: string;
  extensionId: string;
}

export interface DeviceInfo {
  id: string;
  name: string;
  isDefault: boolean;
  state: string;
}

export interface AudioStart {
  sessionId: string;
  recordingId?: string;
  path: string;
  device: string;
  sampleRate: number;
  channels: number;
  maxDurationMs: number;
}

export interface AudioSummary {
  sessionId: string;
  path: string;
  device: string;
  sampleRate: number;
  channels: number;
  bitsPerSample: number;
  durationMs: number;
  dataBytes: number;
  rmsAverage: number;
  rmsPeak: number;
  discontinuities: number;
  autoStopped: boolean;
  wavValid: boolean;
  wavError?: string;
  startedAt: string;
  endedAt: string;
}

export interface AudioLevel {
  sessionId: string;
  rms: number;
  durationMs: number;
}

export interface AudioRecordErrorPayload {
  summary?: AudioSummary;
  message?: string;
}

export interface KeychainResult {
  ok: boolean;
  backend: string;
  service: string;
  latencyMs: number;
  randomOk: boolean;
  unicodeOk: boolean;
  unicodeChars: number;
  longOk: boolean;
  longChars: number;
  error?: string;
}

export interface ProviderSmokeResult {
  provider: string;
  label: string;
  tier: string;
  envVars: string;
  keyPresent: boolean;
  authTested: boolean;
  reachable: boolean;
  ok: boolean;
  httpStatus?: number;
  latencyMs: number;
  modelsCount?: number;
  message: string;
}

export interface ProviderSmokeResponse {
  results: ProviderSmokeResult[];
  checkedAt: string;
  recordingDir: string;
  logFile: string;
}

export interface DisplayInfo {
  id: number;
  resolution: { width: number; height: number };
  dpi: number;
  bpp: number;
  refreshRate: number;
}

export interface HotkeyTriggeredPayload {
  action: string;
  at: string;
}

export interface CoreReadyPayload {
  coreVersion: string;
  protocol: number;
  hotkeys: HotkeyStatus[];
  recordingDir: string;
  logFile: string;
}

export interface RecordingView {
  sessionId: string;
  path: string;
  device: string;
  startedAtMs: number;
  maxDurationMs: number;
}

export type LogKind = 'info' | 'ok' | 'warn' | 'error' | 'event';

export interface LogEntry {
  id: number;
  time: string;
  kind: LogKind;
  text: string;
}

// ----- Note types -----

export interface Note {
  id: string;
  title: string;
  contentJson: unknown;
  plainText: string;
  baseRev: number;
  isPinned: boolean;
  isArchived: boolean;
  isTrashed: boolean;
  dictationSessionId?: string;
  createdAt: string;
  updatedAt: string;
}

export interface NoteListItem {
  id: string;
  title: string;
  plainText: string;
  baseRev: number;
  isPinned: boolean;
  isArchived: boolean;
  isTrashed: boolean;
  dictationSessionId?: string;
  createdAt: string;
  updatedAt: string;
}

export interface NoteFilter {
  archived?: boolean;
  trashed?: boolean;
  pinned?: boolean;
  search?: string;
  limit?: number;
  offset?: number;
  sort?: string;
  sortDesc?: boolean;
}

export type NotesView = 'all' | 'pinned' | 'archived' | 'trashed';

// ----- AI types -----

export type AIAction =
  | 'polish'
  | 'summarize'
  | 'action_items'
  | 'continue'
  | 'translate'
  | 'custom';

export type AIJobStatus = 'pending' | 'running' | 'done' | 'error' | 'cancelled';

export interface AIJob {
  id: string;
  action: AIAction;
  status: AIJobStatus;
  prompt: string;
  model?: string;
  result?: string;
  error?: string;
  provider?: string;
  createdAt: string;
  updatedAt: string;
}

export interface AIJobEvent {
  jobId: string;
  event: 'delta' | 'done' | 'error';
  delta?: string;
  result?: string;
  error?: string;
  status?: AIJobStatus;
}

export interface AIRunInput {
  action: AIAction;
  provider: string;
  model: string;
  text: string;
  language?: string;
}

export interface AIRunResponse {
  jobId: string;
}

export interface AICancelInput {
  jobId: string;
}

export interface AIGetInput {
  jobId: string;
}

export interface AIListResponse {
  jobs: AIJob[];
}

export interface AITemplatesResponse {
  templates: AIPromptTemplate[];
}

export interface AIPromptTemplate {
  id: string;
  name: string;
  text: string;
  vars: string[];
}

// ----- Provider types -----

export interface ProviderPreset {
  id: string;
  name: string;
  tier: string;
  baseUrl: string;
  authHeader: string;
  authScheme: string;
  capabilities: string[];
  chatModels?: string[];
  sttModels?: string[];
  ttsModels?: string[];
  ttsVoices?: string[];
  keyEnvVars?: string[];
}

export interface ProviderPresetView extends ProviderPreset {
  configured: boolean;
}

export interface ProviderConfig {
  id: string;
  providerId: string;
  baseUrl: string;
  chatModel?: string;
  sttModel?: string;
  ttsModel?: string;
  ttsVoice?: string;
  isEnabled: boolean;
  hasKey: boolean;
  keyHint?: string;
  createdAt: string;
  updatedAt: string;
}

export interface ProviderCreateInput {
  providerId: string;
  baseUrl: string;
  apiKey?: string;
  chatModel?: string;
  sttModel?: string;
  ttsModel?: string;
  ttsVoice?: string;
  isEnabled?: boolean;
}

export interface ProviderUpdateInput {
  apiKey?: string;
  baseUrl?: string;
  chatModel?: string;
  sttModel?: string;
  ttsModel?: string;
  ttsVoice?: string;
  isEnabled?: boolean;
}

export interface TaskRoute {
  task: string;
  providerId: string;
  modelId?: string;
  voiceId?: string;
  updatedAt?: string;
}

// ----- Onboarding types -----

export type OnboardingStep = 'welcome' | 'add-provider' | 'task-defaults' | 'test-drive' | 'complete';

export interface OnboardingTaskDefault {
  task: string;
  providerId: string;
  modelId?: string;
  voiceId?: string;
}

export interface OnboardingState {
  completed: boolean;
  currentStep: OnboardingStep;
}

// Provider API key page URLs for the "Add a provider" step.
export const PROVIDER_KEY_URLS: Record<string, string> = {
  groq: 'https://console.groq.com/keys',
  openrouter: 'https://openrouter.ai/keys',
  nvidia: 'https://build.nvidia.com/',
  openai: 'https://platform.openai.com/api-keys',
  gemini: 'https://aistudio.google.com/app/apikey',
  anthropic: 'https://console.anthropic.com/',
  elevenlabs: 'https://elevenlabs.io/',
  deepgram: 'https://deepgram.com/',
  custom: 'https://platform.openai.com/api-keys',
};

// Default task routing for 1A providers.
export const DEFAULT_ONBOARDING_TASKS: OnboardingTaskDefault[] = [
  { task: 'live_stt', providerId: '', modelId: undefined },
  { task: 'file_stt', providerId: '', modelId: undefined },
  { task: 'tts', providerId: '', modelId: undefined, voiceId: undefined },
  { task: 'chat', providerId: '', modelId: undefined },
];

// ----- File transcription types -----

export type FileTranscribeJobStatus =
  | 'pending'
  | 'running'
  | 'done'
  | 'error'
  | 'cancelled';

export interface FileTranscribeJob {
  id: string;
  recordingId: string;
  noteId?: string;
  status: FileTranscribeJobStatus;
  providerId?: string;
  modelId?: string;
  sourcePath?: string;
  sourceSize?: number;
  progress: number;
  stage?: string;       // e.g. "splitting", "transcribing"
  part?: number;        // current part when splitting
  totalParts?: number;  // total parts when splitting
  text?: string;
  error?: string;
  createdAt: string;
  updatedAt: string;
}

export interface FileTranscribeRunInput {
  sourcePath: string;
  providerId?: string;
  modelId?: string;
  language?: string;
  noteId?: string;
}

export interface FileTranscribeRunOutput {
  jobId: string;
}

export interface FileTranscribeJobEvent {
  jobId: string;
  event: 'progress' | 'done' | 'error';
  progress?: number;
  text?: string;
  error?: string;
  status?: FileTranscribeJobStatus;
  stage?: string;       // e.g. "splitting", "transcribing"
  part?: number;        // current part when splitting
  totalParts?: number;  // total parts when splitting
}

// ----- Dictation types -----

export type DictationState =
  | 'idle'
  | 'starting'
  | 'listening'
  | 'stopping'
  | 'finalizing'
  | 'error';

export interface DictationStartInput {
  noteId?: string;
  anchorId?: string;
  providerId?: string;
  modelId?: string;
  language?: string;
  deviceId?: string;
}

export interface DictationStartOutput {
  sessionId: string;
  recordingId: string;
  noteId?: string;
  anchorId?: string;
  providerId: string;
  modelId: string;
  language?: string;
  mode: string;
  transcriptId: string;
  state: string;
  startedAt: string;
}

export interface DictationStopOutput {
  sessionId: string;
  recordingId: string;
  transcriptId?: string;
  state: string;
  text: string;
  segments: number;
  failedChunks: number;
  error?: string;
  code?: string;
  audioPreserved: boolean;
  cancelled?: boolean;
  durationMs: number;
  wavPath?: string;
}

export interface DictationStateEvent {
  sessionId: string;
  state: string;
  mode: string;
  providerId?: string;
  modelId?: string;
}

export interface DictationFinalEvent {
  sessionId: string;
  noteId?: string;
  anchorId?: string;
  chunkIndex: number;
  text: string;
  startMs: number;
  endMs: number;
  segmentId: string;
}

export interface DictationErrorEvent {
  sessionId: string;
  recordingId: string;
  error: string;
  code?: string;
  audioPreserved: boolean;
  failedChunks?: number;
  providerId?: string;
  modelId?: string;
}

export interface DictationPartialEvent {
  sessionId: string;
  text: string;
}
