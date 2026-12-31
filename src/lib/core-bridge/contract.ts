// IPC contract types mirroring core/internal/ipc/protocol.go and the Go core
// handler registrations (core/cmd/ainote-core/main.go).
//
// When a method or event name changes in Go, update it here too and the
// contract test (contract.test.ts) will verify the renderer side stays in sync.

export const PROTOCOL_VERSION = 1;

// Outgoing envelope: UI -> Go core
export interface IPCRequest {
  v: number;
  id: string;
  method: string;
  params?: unknown;
}

// Incoming envelope: Go core -> UI (core.response)
export interface IPCResponse<T = unknown> {
  id: string;
  ok: boolean;
  result?: T;
  error?: IPCError;
}

export interface IPCError {
  code: string;
  message: string;
  details?: unknown;
}

// Incoming envelope: Go core -> UI (core.event)
export interface IPCEvent<T = unknown> {
  event: string;
  payload: T;
}

// Normalized core error surfaced to the UI.
export interface CoreError {
  code: string;
  message: string;
  details?: unknown;
}

// ----- Methods -----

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

export interface HotkeyStatus {
  action: string;
  accelerator: string;
  registered: boolean;
  error?: string;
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

export interface DeviceInfo {
  id: string;
  name: string;
  isDefault: boolean;
  state: string;
}

export interface AudioStart {
  sessionId: string;
  /** Equal to sessionId; the id of the recordings metadata row. */
  recordingId: string;
  path: string;
  device: string;
  sampleRate: number;
  channels: number;
  maxDurationMs: number;
}

export interface AudioDevicesResponse {
  devices: DeviceInfo[];
  /** Preferred capture device from the audio.deviceId setting ('' = system default). */
  preferredDeviceId?: string;
}

export interface ActiveRecording {
  recordingId: string;
  path: string;
  device: string;
  startedAt: string;
  maxDurationMs: number;
}

export interface AudioRecordStatusResponse {
  recording: ActiveRecording | null;
}

export type RecordingKind = 'mic' | 'import';
export type RecordingStatus = 'recording' | 'transcribing' | 'ready' | 'failed';

/** Row of the recordings table (captured or imported audio). */
export interface Recording {
  id: string;
  noteId?: string;
  kind: RecordingKind;
  filePath: string;
  mime: string;
  bytes: number;
  durationMs: number;
  sampleRate: number;
  channels: number;
  status: RecordingStatus;
  providerId?: string;
  modelId?: string;
  language?: string;
  error?: string;
  originalName?: string;
  createdAt: string;
  endedAt?: string;
}

export interface RecordingsListInput {
  limit?: number;
}

export interface RecordingsListResponse {
  recordings: Recording[];
}

export interface RecordingsGetInput {
  recordingId: string;
}

export interface RecordingsGetResponse {
  recording: Recording;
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

// ----- Provider config types -----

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

export interface ProviderConfigListResponse {
  configs: ProviderConfig[];
}

export interface ProviderConfigGetResponse {
  config: ProviderConfig;
}

export interface ProviderConfigCreateResponse {
  config: ProviderConfig;
}

export interface ProviderConfigUpdateResponse {
  config: ProviderConfig;
}

export interface ProviderConfigDeleteResponse {
  id: string;
}

export interface ProviderTestResponse {
  id: string;
  ok: boolean;
  message?: string;
}

export interface ProviderPresetsResponse {
  presets: ProviderPresetView[];
}

export interface ProviderRoutesResponse {
  routes: TaskRoute[];
}

export interface ProviderForTaskResponse {
  capability: string;
  providers: ProviderConfig[];
}

export interface ProviderRouteSetResponse {
  task: string;
  providerId: string;
}

// ----- Model catalog types -----

export interface Model {
  id: string;
  name?: string;
  capabilities: string[];
  source: string;
  contextLen?: number;
}

export interface ModelsListResponse {
  models: Model[];
  provider: string;
}

export interface ModelsValidateResponse {
  model: Model;
  valid: boolean;
}

export interface ModelsManualAddInput {
  provider: string;
  model: string;
  capabilities?: string[];
}

export interface ModelsManualAddResponse {
  provider: string;
  model: string;
}

export interface ModelsManualRemoveInput {
  provider: string;
  model: string;
}

export interface ModelsManualRemoveResponse {
  provider: string;
  model: string;
}

// ----- Voice types -----

export interface VoicesListResponse {
  voices: Model[];
  provider: string;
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

export interface DictationSessionInput {
  sessionId?: string;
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

export interface DictationStatusOutput {
  active: boolean;
  sessionId?: string;
  state: string;
  mode?: string;
  providerId?: string;
  modelId?: string;
  startedAt?: string;
}

// ----- Recovery types -----

export type RecoveryAction = 'recover' | 'discard';

export interface RecoveryItem {
  recordingId: string;
  noteId?: string;
  kind: string;
  filePath: string;
  status: string;
  createdAt: string;
  endedAt?: string;
  durationMs: number;
  bytes: number;
  dataBytes?: number;
  valid: boolean;
  canRecover: boolean;
  needsRepair?: boolean;
  error?: string;
}

export interface RecoveryListResponse {
  items: RecoveryItem[];
}

export interface RecoveryResolveInput {
  recordingId: string;
  action: RecoveryAction;
  noteId?: string;
  newNote?: boolean;
  providerId?: string;
  modelId?: string;
  language?: string;
}

export interface RecoveryResolveOutput {
  recordingId: string;
  action: string;
  recovered?: boolean;
  discarded?: boolean;
  noteId?: string;
  createdNote?: boolean;
  transcriptId?: string;
  segmentCount?: number;
  text?: string;
  providerId?: string;
  modelId?: string;
  language?: string;
  wavRepaired?: boolean;
  durationMs?: number;
}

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
}

// ----- STT types -----

export interface STTLimits {
  providerId: string;
  transport: string;
  supportedFormats: string[];
  maxUploadBytes: number;
  defaultTimeoutMs: number;
  note?: string;
}

export interface STTLimitsResponse {
  limits?: STTLimits;
  providers?: STTLimits[];
}

// ----- TTS & asset types -----

export type TTSFormat = 'mp3' | 'wav' | 'opus' | 'flac' | 'aac' | 'pcm';

export interface TTSSynthesizeInput {
  provider: string;
  model: string;
  voice: string;
  text: string;
  format?: TTSFormat;
  speed?: number;
}

export interface TTSSynthesizeResult {
  assetId: string;
  mimeType: string;
  ext: string;
  format: string;
  bytes: number;
  sha256: string;
  cached: boolean;
}

export interface TTSCancelInput {
  assetId: string;
}

export interface TTSCancelOutput {
  assetId: string;
  cancelled: boolean;
}

export interface AssetMeta {
  id: string;
  mimeType: string;
  ext: string;
  format: string;
  bytes: number;
  sha256: string;
  createdAt: string;
}

export interface AssetStatInput {
  assetId: string;
}

export interface AssetStatResponse {
  asset: AssetMeta;
}

export interface AssetReadChunkInput {
  assetId: string;
  offset: number;
  length?: number;
}

export interface AssetChunk {
  assetId: string;
  mimeType: string;
  /** Base64-encoded chunk bytes. */
  data: string;
  offset: number;
  length: number;
  nextOffset: number;
  eof: boolean;
  totalBytes: number;
}

export interface AssetReadChunkResponse {
  chunk: AssetChunk;
}

export interface AssetExportInput {
  assetId: string;
  path: string;
}

export interface AssetExportResponse {
  assetId: string;
  path: string;
  bytes: number;
}

export interface AssetDeleteInput {
  assetId: string;
}

export interface AssetDeleteResponse {
  assetId: string;
  deleted: boolean;
}

// ----- AI types -----

export interface AIJob {
  id: string;
  action: string;
  status: string;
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
  status?: string;
}

export interface AIRunInput {
  action: string;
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

export interface NoteExportResult {
  id: string;
  format: string;
  path: string;
  bytes: number;
}

// ----- Events -----

export interface CoreReadyPayload {
  coreVersion: string;
  protocol: number;
  hotkeys: HotkeyStatus[];
  recordingDir: string;
  logFile: string;
}

export interface HotkeyTriggeredPayload {
  action: string;
  at: string;
}

export type CoreEventName =
  | 'core.ready'
  | 'audio.level'
  | 'audio.record.done'
  | 'audio.record.error'
  | 'dictation.state'
  | 'dictation.final'
  | 'dictation.error'
  | 'dictation.partial'
  | 'recovery.found'
  | 'job.progress'
  | 'job.done'
  | 'job.error'
  | 'ai.delta'
  | 'ai.done'
  | 'ai.error'
  | 'hotkey.triggered'
  | string;

export type CoreEventMap = {
  'core.ready': CoreReadyPayload;
  'audio.level': AudioLevel;
  'audio.record.done': AudioSummary;
  'audio.record.error': AudioRecordErrorPayload;
  'dictation.state': DictationStateEvent;
  'dictation.final': DictationFinalEvent;
  'dictation.error': DictationErrorEvent;
  'dictation.partial': DictationPartialEvent;
  'recovery.found': { count: number; items: RecoveryItem[] };
  'job.progress': FileTranscribeJobEvent;
  'job.done': FileTranscribeJobEvent;
  'job.error': FileTranscribeJobEvent;
  'ai.delta': AIJobEvent;
  'ai.done': AIJobEvent;
  'ai.error': AIJobEvent;
  'hotkey.triggered': HotkeyTriggeredPayload;
};

// ----- Method registry (single source of truth for method names) -----

export const CORE_METHODS = {
  ping: 'app.ping',
  info: 'app.info',
  hotkeysStatus: 'hotkeys.status',
  keychainTest: 'keychain.test',
  audioDevices: 'audio.devices',
  audioRecordStart: 'audio.record.start',
  audioRecordStop: 'audio.record.stop',
  audioRecordStatus: 'audio.record.status',
  recordingsList: 'recordings.list',
  recordingsGet: 'recordings.get',
  providersSmoke: 'providers.smoke',
  providersPresets: 'providers.presets',
  providersList: 'providers.list',
  providersGet: 'providers.get',
  providersCreate: 'providers.create',
  providersUpdate: 'providers.update',
  providersDelete: 'providers.delete',
  providersTest: 'providers.test',
  providersRoutes: 'providers.routes',
  providersRouteSet: 'providers.route.set',
  providersForTask: 'providers.fortask',
  modelsList: 'models.list',
  modelsValidate: 'models.validate',
  modelsManualAdd: 'models.manual.add',
  modelsManualRemove: 'models.manual.remove',
  voicesList: 'voices.list',
  sttLimits: 'stt.limits',
  dictationStart: 'dictation.start',
  dictationStop: 'dictation.stop',
  dictationCancel: 'dictation.cancel',
  recoveryList: 'recovery.list',
  recoveryResolve: 'recovery.resolve',
  transcribeFile: 'transcribe.file',
  jobsGet: 'jobs.get',
  jobsCancel: 'jobs.cancel',
  ttsSynthesize: 'tts.synthesize',
  ttsCancel: 'tts.cancel',
  ttsCacheClear: 'tts.cache.clear',
  assetsStat: 'assets.stat',
  assetsReadChunk: 'assets.readChunk',
  assetsExport: 'assets.export',
  assetsDelete: 'assets.delete',
  aiRun: 'ai.run',
  aiCancel: 'ai.cancel',
  aiGet: 'ai.get',
  aiList: 'ai.list',
  aiTemplates: 'ai.templates',
  notesList: 'notes.list',
  notesGet: 'notes.get',
  notesCreate: 'notes.create',
  notesUpdate: 'notes.update',
  notesDelete: 'notes.delete',
  notesRestore: 'notes.restore',
  notesSearch: 'notes.search',
  notesExport: 'notes.export',
} as const;

export type CoreMethod = (typeof CORE_METHODS)[keyof typeof CORE_METHODS];

// ----- Event registry (single source of truth for event names) -----

export const CORE_EVENTS = {
  coreReady: 'core.ready',
  audioLevel: 'audio.level',
  audioRecordDone: 'audio.record.done',
  audioRecordError: 'audio.record.error',
  dictationState: 'dictation.state',
  dictationFinal: 'dictation.final',
  dictationError: 'dictation.error',
  dictationPartial: 'dictation.partial',
  recoveryFound: 'recovery.found',
  jobProgress: 'job.progress',
  jobDone: 'job.done',
  jobError: 'job.error',
  aiDelta: 'ai.delta',
  aiDone: 'ai.done',
  aiError: 'ai.error',
  hotkeyTriggered: 'hotkey.triggered',
} as const;

export type CoreEvent = (typeof CORE_EVENTS)[keyof typeof CORE_EVENTS];
