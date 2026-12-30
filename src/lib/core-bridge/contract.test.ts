import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';

import { CORE_EVENTS, CORE_METHODS, PROTOCOL_VERSION } from './contract';
import { CoreBridge } from './bridge';

// ---------------------------------------------------------------------------
// Contract: method and event names must match the Go core (ipc/protocol.go +
// core/cmd/ainote-core/main.go). If a Go method/event is renamed, this test
// should fail so the renderer contract is updated too.
// ---------------------------------------------------------------------------

describe('IPC contract', () => {
  it('protocol version matches Go ipc.Version (= 1)', () => {
    expect(PROTOCOL_VERSION).toBe(1);
  });

  it('core request methods are registered', () => {
    expect(CORE_METHODS.ping).toBe('app.ping');
    expect(CORE_METHODS.info).toBe('app.info');
    expect(CORE_METHODS.hotkeysStatus).toBe('hotkeys.status');
    expect(CORE_METHODS.keychainTest).toBe('keychain.test');
    expect(CORE_METHODS.audioDevices).toBe('audio.devices');
    expect(CORE_METHODS.audioRecordStart).toBe('audio.record.start');
    expect(CORE_METHODS.audioRecordStop).toBe('audio.record.stop');
    expect(CORE_METHODS.audioRecordStatus).toBe('audio.record.status');
    expect(CORE_METHODS.dictationStart).toBe('dictation.start');
    expect(CORE_METHODS.dictationStop).toBe('dictation.stop');
    expect(CORE_METHODS.dictationCancel).toBe('dictation.cancel');
    expect(CORE_METHODS.recoveryList).toBe('recovery.list');
    expect(CORE_METHODS.recoveryResolve).toBe('recovery.resolve');
    expect(CORE_METHODS.transcribeFile).toBe('transcribe.file');
    expect(CORE_METHODS.jobsGet).toBe('jobs.get');
    expect(CORE_METHODS.jobsCancel).toBe('jobs.cancel');
    expect(CORE_METHODS.ttsSynthesize).toBe('tts.synthesize');
    expect(CORE_METHODS.ttsCancel).toBe('tts.cancel');
    expect(CORE_METHODS.ttsCacheClear).toBe('tts.cache.clear');
    expect(CORE_METHODS.providersSmoke).toBe('providers.smoke');
  });

  it('core event names are registered', () => {
    expect(CORE_EVENTS.coreReady).toBe('core.ready');
    expect(CORE_EVENTS.audioLevel).toBe('audio.level');
    expect(CORE_EVENTS.audioRecordDone).toBe('audio.record.done');
    expect(CORE_EVENTS.audioRecordError).toBe('audio.record.error');
    expect(CORE_EVENTS.dictationState).toBe('dictation.state');
    expect(CORE_EVENTS.dictationFinal).toBe('dictation.final');
    expect(CORE_EVENTS.dictationError).toBe('dictation.error');
    expect(CORE_EVENTS.recoveryFound).toBe('recovery.found');
    expect(CORE_EVENTS.jobProgress).toBe('job.progress');
    expect(CORE_EVENTS.jobDone).toBe('job.done');
    expect(CORE_EVENTS.jobError).toBe('job.error');
    expect(CORE_EVENTS.aiDelta).toBe('ai.delta');
    expect(CORE_EVENTS.aiDone).toBe('ai.done');
    expect(CORE_EVENTS.aiError).toBe('ai.error');
    expect(CORE_EVENTS.hotkeyTriggered).toBe('hotkey.triggered');
  });
});

describe('CoreBridge API shape', () => {
  let bridge: CoreBridge;

  beforeEach(() => {
    bridge = new CoreBridge({ extensionId: 'com.ainote.test', mock: true });
  });

  afterEach(() => {
    bridge.destroy();
  });

  it('is constructed and starts disconnected', () => {
    expect(bridge.isConnected()).toBe(false);
  });

  it('connects via init() and emits core.ready', async () => {
    const ready = vi.fn();
    const off = bridge.on('core.ready', ready);
    bridge.init();
    expect(bridge.isConnected()).toBe(true);

    // Wait for the mock core.ready emission.
    await new Promise((r) => setTimeout(r, 200));
    expect(ready).toHaveBeenCalledTimes(1);
    const evt = ready.mock.calls[0][0];
    expect(evt.event).toBe('core.ready');
    expect(evt.payload.coreVersion).toBe('0.1.0-mock');

    off();
  });

  it('mock ping resolves with pong', async () => {
    bridge.init();
    const res = await bridge.request<{ pong: boolean; coreVersion: string }>('app.ping', undefined, {
      timeoutMs: 5_000,
    });
    expect(res.pong).toBe(true);
    expect(res.coreVersion).toBe('0.1.0-mock');
  });

  it('mock unknown method returns E_NOT_FOUND', async () => {
    bridge.init();
    await expect(bridge.request('unknown.method')).rejects.toMatchObject({
      code: 'E_NOT_FOUND',
    });
  });

  it('mock request times out', async () => {
    bridge.init();
    // Mock audio.record.start always errors, not times out; test timeout by
    // using a very short timeout on a method that resolves after mock delay.
    // The mock resolves after ~30-90ms, so 5ms should reliably time out.
    await expect(bridge.request('app.ping', undefined, { timeoutMs: 5 })).rejects.toMatchObject({
      code: 'E_TIMEOUT',
    });
  });

  it('event subscription receives typed events', async () => {
    const level = vi.fn();
    const off = bridge.on('audio.level', level);
    bridge.init();

    // Emit a mock audio.level event directly.
    (bridge as any).mockBridge!.emit('audio.level', { sessionId: 's1', rms: 0.5, durationMs: 1000 });
    await new Promise((r) => setTimeout(r, 50));
    expect(level).toHaveBeenCalledTimes(1);
    expect(level.mock.calls[0][0].payload.rms).toBe(0.5);

    off();
  });

  it('destroy rejects pending requests', async () => {
    bridge.init();
    const promise = bridge.request('app.ping', undefined, { timeoutMs: 30_000 });
    bridge.destroy();
    await expect(promise).rejects.toMatchObject({ code: 'E_BRIDGE_CLOSED' });
  });
});
