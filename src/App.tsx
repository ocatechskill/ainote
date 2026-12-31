import { useCallback, useEffect, useRef, useState } from 'react';
import { app, computer, os, window as neuWindow } from '@neutralinojs/lib';

import { onCoreEventNotification, request, type CoreEvent } from './core';
import { WindowController } from './lib/window-controller';
import { bridge, type CoreError } from './lib/core-bridge';
import { NoteEditorPage } from './components/NoteEditorPage';
import { NotesList } from './components/NotesList';
import { NotesSidebar } from './components/NotesSidebar';
import { ExportDialog } from './components/ExportDialog';
import { ProvidersManagement } from './components/ProvidersManagement';
import { AudioCard } from './components/AudioCard';
import { CoreCard } from './components/CoreCard';
import { EventLog } from './components/EventLog';
import { FileTranscribeCard } from './components/FileTranscribeCard';
import { HotkeysCard } from './components/HotkeysCard';
import { KeychainCard } from './components/KeychainCard';
import { ProvidersCard } from './components/ProvidersCard';
import { WindowCard } from './components/WindowCard';
import { Onboarding } from './components/Onboarding';
import { SettingsPage } from './components/SettingsPage';
import { ExpandIcon, HideIcon, PinIcon, RecordIcon, StopIcon } from './components/Icons';
import {
  actionLabel,
  asCoreError,
  errorText,
  formatBytes,
  formatTimer,
  rmsToPercent,
  sleep,
} from './lib/format';
import { useDictation } from './lib/dictation/useDictation';
import { useNotesStore } from './stores/notesStore';
import type { WindowMode } from './modes';
import type {
  AppInfo,
  AudioLevel,
  AudioRecordErrorPayload,
  AudioStart,
  AudioSummary,
  CoreReadyPayload,
  DeviceInfo,
  DisplayInfo,
  HotkeyStatus,
  HotkeyTriggeredPayload,
  KeychainResult,
  LogEntry,
  LogKind,
  Note,
  PingResult,
  ProviderSmokeResponse,
  RecordingView,
} from './types';

const TRAY_ICON = '/resources/icons/trayIcon.png';
const MAX_LOG_ROWS = 120;

type CoreState = 'connecting' | 'online' | 'offline';
type TriggerSource = 'ui' | 'hotkey' | 'tray';

export default function App() {
  const [coreState, setCoreState] = useState<CoreState>('connecting');
  const [info, setInfo] = useState<AppInfo | null>(null);
  const [pingMs, setPingMs] = useState<number | null>(null);
  const [pinging, setPinging] = useState(false);
  const [hotkeys, setHotkeys] = useState<HotkeyStatus[]>([]);
  const [hotkeyCount, setHotkeyCount] = useState(0);
  const [lastHotkey, setLastHotkey] = useState<{ action: string; at: string } | null>(null);
  const [hotkeyToRecordMs, setHotkeyToRecordMs] = useState<number | null>(null);

  const [devices, setDevices] = useState<DeviceInfo[]>([]);
  const [devicesError, setDevicesError] = useState<string | null>(null);
  const [devicesLoading, setDevicesLoading] = useState(false);
  const [recording, setRecording] = useState<RecordingView | null>(null);
  const recordingRef = useRef<RecordingView | null>(null);
  const startPromiseRef = useRef<Promise<void> | null>(null);
  const [recordingBusy, setRecordingBusy] = useState(false);
  const [levelRms, setLevelRms] = useState(0);
  const [levelDurationMs, setLevelDurationMs] = useState<number | null>(null);
  const [lastSummary, setLastSummary] = useState<AudioSummary | null>(null);
  const [audioError, setAudioError] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const [preferredDeviceId, setPreferredDeviceId] = useState<string | null>(null);

  // ------------------------------------------------------------------
  // Dictation (1A-19)
  // ------------------------------------------------------------------

  const {
    isActive: dictationIsActive,
    mode: dictationMode,
    partialText: dictationPartialText,
    start: startDictation,
    stop: stopDictation,
  } = useDictation({
    onCreateNote: async (title) => {
      const id = await createNoteDictation(title);
      return id;
    },
  });

  const createNoteDictation = useCallback(async (title: string): Promise<string> => {
    const res = await request<{ note: Note }>('notes.create', {
      title,
      contentJson: JSON.stringify({ type: 'doc', content: [] }),
      plainText: '',
    });
    return res.note.id;
  }, []);

  /** Create a new empty note and open it in the editor. */
  const createNewNote = useCallback(() => {
    void useNotesStore.getState().createNote('Untitled').catch(() => {
      // Store records the error in notesError/activeNoteError.
    });
  }, []);

  const [keychainRunning, setKeychainRunning] = useState(false);
  const [keychainResult, setKeychainResult] = useState<KeychainResult | null>(null);
  const [keychainError, setKeychainError] = useState<string | null>(null);

  // Onboarding state.
  const [onboardingCompleted, setOnboardingCompleted] = useState<boolean | null>(null);
  const [showOnboarding, setShowOnboarding] = useState(false);
  const [showSettings, setShowSettings] = useState(false);

  const [providersRunning, setProvidersRunning] = useState(false);
  const [providersResponse, setProvidersResponse] = useState<ProviderSmokeResponse | null>(null);
  const [providersError, setProvidersError] = useState<string | null>(null);

  const [logs, setLogs] = useState<LogEntry[]>([]);
  const logSeqRef = useRef(0);
  const headerRef = useRef<HTMLElement | null>(null);
  const hotkeyAnchorRef = useRef<number | null>(null);
  const coreEventRef = useRef<(evt: CoreEvent) => void>(() => {});

  // Window controller handles mode, pinning, sizing, and settings persistence.
  const windowCtrlRef = useRef<WindowController | null>(null);
  const [mode, setMode] = useState<WindowMode>('note');
  const [pinned, setPinned] = useState(false);
  const [trayState, setTrayState] = useState<'idle' | 'ok' | 'error'>('idle');
  const [displays, setDisplays] = useState<DisplayInfo[]>([]);
  const [solid, setSolid] = useState(false);


  // Note export dialog state.
  const [exportOpen, setExportOpen] = useState(false);

  // Developer panel toggle (hidden by default).
  const [showDeveloper, setShowDeveloper] = useState(false);

  // ------------------------------------------------------------------
  // Logging and window controls
  // ------------------------------------------------------------------

  const pushLog = useCallback((kind: LogKind, text: string) => {
    const entry: LogEntry = {
      id: ++logSeqRef.current,
      time: new Date().toLocaleTimeString('en-GB', { hour12: false }),
      kind,
      text,
    };
    setLogs((prev) => [...prev.slice(-(MAX_LOG_ROWS - 1)), entry]);
  }, []);

  const showWindow = useCallback(async () => {
    try {
      await neuWindow.show();
      await neuWindow.focus();
    } catch (err) {
      pushLog('warn', `Could not show window: ${errorText(err)}`);
    }
  }, [pushLog]);

  const hideWindow = useCallback(async () => {
    try {
      await neuWindow.hide();
      pushLog('info', 'Window hidden to tray. Global hotkeys and the Go core keep running.');
    } catch (err) {
      pushLog('error', `Could not hide window: ${errorText(err)}`);
    }
  }, [pushLog]);

  const applyTray = useCallback(
    async (pinValue: boolean, announce: boolean) => {
      try {
        await os.setTray({
          icon: TRAY_ICON,
          menuItems: [
            { id: 'show', text: 'Show AINote' },
            { id: 'toggle-dictation', text: 'Start/Stop dictation' },
            { id: 'new-note', text: 'New note' },
            { id: 'pin', text: 'Pin on top', isChecked: pinValue },
            { id: 'quit', text: 'Quit' },
          ],
        });
        setTrayState('ok');
        if (announce) {
          pushLog('ok', 'Tray icon installed: Show / Start-Stop dictation / New note / Pin on top / Quit.');
        }
      } catch (err) {
        setTrayState('error');
        pushLog('error', `Tray setup failed: ${errorText(err)}`);
      }
    },
    [pushLog],
  );

  const togglePin = useCallback(async () => {
    if (!windowCtrlRef.current) return;
    try {
      const next = await windowCtrlRef.current.togglePin();
      setPinned(next);
      pushLog('info', `Always-on-top ${next ? 'enabled' : 'disabled'}.`);
    } catch (err) {
      pushLog('error', `Could not change always-on-top: ${errorText(err)}`);
    }
  }, [pushLog]);

  const quitApp = useCallback(async () => {
    pushLog('info', 'Quit requested from the tray. Exiting AINote and stopping the Go core.');
    try {
      await app.exit(0);
    } catch {
      // The process is already exiting.
    }
  }, [pushLog]);

  const applyMode = useCallback(
    async (next: WindowMode) => {
      if (!windowCtrlRef.current) return;
      try {
        await windowCtrlRef.current.setMode(next, { force: true });
        setMode(next);
      } catch (err) {
        pushLog('error', `Window resize failed: ${errorText(err)}`);
      }
    },
    [pushLog],
  );

  const refreshDisplays = useCallback(async () => {
    try {
      const list = await computer.getDisplays();
      setDisplays(list);
      const summary = list.map((d) => `${d.resolution.width}×${d.resolution.height} @ ${d.dpi} dpi`).join('; ');
      pushLog('info', `computer.getDisplays(): ${list.length} display(s) — ${summary || 'none reported'}.`);
    } catch (err) {
      pushLog('warn', `Display query failed: ${errorText(err)}`);
    }
  }, [pushLog]);

  // ------------------------------------------------------------------
  // Core requests
  // ------------------------------------------------------------------

  const refreshDevices = useCallback(async () => {
    setDevicesLoading(true);
    try {
      const res = await request<{ devices: DeviceInfo[] }>('audio.devices', undefined, 10_000);
      const list = res.devices ?? [];
      setDevices(list);
      setDevicesError(null);
      pushLog('info', `audio.devices: ${list.length} active capture endpoint(s).`);
    } catch (err) {
      setDevices([]);
      setDevicesError(errorText(err));
      pushLog('warn', `audio.devices failed: ${errorText(err)}`);
    } finally {
      setDevicesLoading(false);
    }
  }, [pushLog]);

  const pingCore = useCallback(async () => {
    setPinging(true);
    const t0 = performance.now();
    try {
      const res = await request<PingResult>('app.ping', undefined, 10_000);
      const rtt = Math.round(performance.now() - t0);
      setPingMs(rtt);
      setCoreState('online');
      pushLog('ok', `app.ping → pong from pid ${res.pid} in ${rtt} ms.`);
    } catch (err) {
      pushLog('error', `app.ping failed: ${errorText(err)}`);
    } finally {
      setPinging(false);
    }
  }, [pushLog]);

  const startRecording = useCallback(
    async (maxDurationMs: number, source: TriggerSource = 'ui', deviceId?: string): Promise<void> => {
      if (recordingRef.current || startPromiseRef.current) return;
      setRecordingBusy(true);
      setAudioError(null);
      setLevelRms(0);
      setLevelDurationMs(null);
      pushLog(
        'info',
        `audio.record.start requested (${maxDurationMs > 0 ? `${maxDurationMs / 1000}s auto-stop` : 'manual stop'}, ${source}, device=${deviceId ?? 'default'}).`,
      );

      const task = (async () => {
        try {
          const start = await request<AudioStart>('audio.record.start', { maxDurationMs, deviceId }, 15_000);
          const view: RecordingView = {
            sessionId: start.sessionId,
            path: start.path,
            device: start.device,
            startedAtMs: Date.now(),
            maxDurationMs: start.maxDurationMs,
          };
          recordingRef.current = view;
          setRecording(view);
          setNow(Date.now());
          if (source === 'hotkey' && hotkeyAnchorRef.current != null) {
            setHotkeyToRecordMs(Math.max(0, Math.round(performance.now() - hotkeyAnchorRef.current)));
            hotkeyAnchorRef.current = null;
          }
          pushLog('ok', `Recording started on "${start.device}" → ${start.path}`);
        } catch (err) {
          const msg = errorText(err);
          setAudioError(msg);
          pushLog('error', `audio.record.start failed: ${msg}`);
        }
      })();

      startPromiseRef.current = task;
      try {
        await task;
      } finally {
        startPromiseRef.current = null;
        setRecordingBusy(false);
      }
    },
    [pushLog],
  );

  const onDeviceChange = useCallback(
    async (deviceId: string) => {
      setPreferredDeviceId(deviceId);
      try {
        await request('settings.set', { key: 'audio.deviceId', value: deviceId }, 10_000);
        pushLog('info', `Preferred microphone set to device ${deviceId}.`);
      } catch (err) {
        const ce = err as CoreError;
        pushLog('error', `Failed to save preferred device: ${ce?.message ?? err}`);
      }
    },
    [pushLog],
  );

  const stopRecording = useCallback(
    async (source: TriggerSource = 'ui'): Promise<void> => {
      if (!recordingRef.current) return;
      setRecordingBusy(true);
      pushLog('info', `audio.record.stop requested (${source}).`);
      try {
        const summary = await request<AudioSummary>('audio.record.stop', undefined, 15_000);
        setLastSummary(summary);
        if (summary.wavValid) {
          pushLog(
            'ok',
            `Recording saved & verified: ${(summary.durationMs / 1000).toFixed(2)}s, ${formatBytes(summary.dataBytes)} → ${summary.path}`,
          );
        } else {
          pushLog('error', `Recording finished but WAV validation failed: ${summary.wavError ?? 'unknown error'}`);
        }
      } catch (err) {
        const ce = asCoreError(err);
        const details = ce.details as { summary?: AudioSummary; reason?: string } | undefined;
        if (ce.code === 'E_NOT_FOUND') {
          pushLog('info', 'Stop ignored: the recording had already finished (auto-stop).');
        } else if (details?.summary) {
          setLastSummary(details.summary);
          setAudioError(details.reason ? `${ce.message} ${details.reason}` : ce.message);
          pushLog(
            'error',
            `Recording stopped with an error: ${details.reason ?? ce.message} (partial audio preserved at ${details.summary.path})`,
          );
        } else {
          setAudioError(ce.message);
          pushLog('error', `audio.record.stop failed: ${ce.message}`);
        }
      } finally {
        recordingRef.current = null;
        setRecording(null);
        setLevelRms(0);
        setLevelDurationMs(null);
        setRecordingBusy(false);
      }
    },
    [pushLog],
  );

  const toggleDictation = useCallback(
    async (_source: TriggerSource, deviceId?: string) => {
      if (dictationIsActive) {
        await stopDictation();
      } else {
        await startDictation({ deviceId });
      }
    },
    [dictationIsActive, startDictation, stopDictation],
  );

  const handleHotkeyTriggered = useCallback(
    (payload: HotkeyTriggeredPayload) => {
      const receivedAt = performance.now();
      setLastHotkey({ action: payload.action, at: payload.at });
      setHotkeyCount((count) => count + 1);
      pushLog('event', `hotkey.triggered · ${actionLabel(payload.action)} · ${payload.at}`);
      if (payload.action === 'toggleDictation') {
        hotkeyAnchorRef.current = receivedAt;
        void toggleDictation('hotkey', preferredDeviceId || undefined);
      } else if (payload.action === 'newNote') {
        void showWindow();
        createNewNote();
      }
    },
    [pushLog, showWindow, toggleDictation, createNewNote],
  );

  const runKeychainTest = useCallback(async () => {
    setKeychainRunning(true);
    setKeychainError(null);
    setKeychainResult(null);
    pushLog('info', 'keychain.test requested…');
    try {
      const res = await request<KeychainResult>('keychain.test', undefined, 20_000);
      setKeychainResult(res);
      pushLog(
        'ok',
        `keychain.test passed in ${res.latencyMs} ms (${res.backend}): random, ${res.unicodeChars}-char Unicode and ${res.longChars}-char secrets round-tripped.`,
      );
    } catch (err) {
      const ce = asCoreError(err);
      const details = ce.details as Partial<KeychainResult> | undefined;
      if (details && typeof details === 'object' && typeof details.backend === 'string') {
        setKeychainResult(details as KeychainResult);
      }
      setKeychainError(errorText(err));
      pushLog('error', `keychain.test failed: ${errorText(err)}`);
    } finally {
      setKeychainRunning(false);
    }
  }, [pushLog]);

  const runProviderSmoke = useCallback(async () => {
    setProvidersRunning(true);
    setProvidersError(null);
    pushLog('info', 'providers.smoke requested (8 endpoints, 12 s timeout each)…');
    try {
      const res = await request<ProviderSmokeResponse>('providers.smoke', undefined, 30_000);
      setProvidersResponse(res);
      const okCount = res.results.filter((r) => r.ok).length;
      const keyed = res.results.filter((r) => r.keyPresent).length;
      pushLog(
        keyed > 0 && okCount < res.results.length ? 'warn' : 'info',
        `providers.smoke complete: ${okCount}/${res.results.length} OK, ${keyed} key(s) configured, ${res.results.length - okCount} not OK.`,
      );
    } catch (err) {
      setProvidersError(errorText(err));
      pushLog('error', `providers.smoke failed: ${errorText(err)}`);
    } finally {
      setProvidersRunning(false);
    }
  }, [pushLog]);

  // ------------------------------------------------------------------
  // Effects
  // ------------------------------------------------------------------

  // Latest core-event handler without re-subscribing on every render.
  coreEventRef.current = (evt: CoreEvent) => {
    switch (evt.event) {
      case 'core.ready': {
        const p = evt.payload as CoreReadyPayload;
        if (Array.isArray(p?.hotkeys)) setHotkeys(p.hotkeys);
        pushLog('event', `core.ready · Go core ${p?.coreVersion ?? '?'} connected (protocol v${p?.protocol ?? '?'}).`);
        break;
      }
      case 'audio.level': {
        const lvl = evt.payload as AudioLevel;
        const active = recordingRef.current;
        if ((active && active.sessionId === lvl.sessionId) || (!active && startPromiseRef.current)) {
          setLevelRms(lvl.rms);
          setLevelDurationMs(lvl.durationMs);
        }
        break;
      }
      case 'audio.record.done': {
        const s = evt.payload as AudioSummary;
        setLastSummary(s);
        setLevelRms(0);
        setLevelDurationMs(null);
        if (recordingRef.current && recordingRef.current.sessionId === s.sessionId) {
          recordingRef.current = null;
          setRecording(null);
        }
        pushLog(
          s.wavValid ? 'ok' : 'error',
          `audio.record.done · ${(s.durationMs / 1000).toFixed(2)}s${s.autoStopped ? ' (auto-stop)' : ''} · WAV ${s.wavValid ? 'valid' : 'invalid'} → ${s.path}`,
        );
        break;
      }
      case 'audio.record.error': {
        const p = evt.payload as AudioRecordErrorPayload;
        if (p.summary) {
          setLastSummary(p.summary);
          if (recordingRef.current && recordingRef.current.sessionId === p.summary.sessionId) {
            recordingRef.current = null;
            setRecording(null);
          }
        }
        setLevelRms(0);
        setLevelDurationMs(null);
        setAudioError(p.message ?? 'Recording error');
        pushLog('error', `audio.record.error · ${p.message ?? 'unknown error'}`);
        break;
      }
      case 'hotkey.triggered':
        handleHotkeyTriggered(evt.payload as HotkeyTriggeredPayload);
        break;
      default:
        pushLog('event', `${evt.event} · ${JSON.stringify(evt.payload)}`);
    }
  };

  useEffect(() => {
    const off = onCoreEventNotification((evt) => coreEventRef.current(evt));
    return off;
  }, []);

  // Bootstrap: window controller, tray icon, displays, and Go core handshake.
  useEffect(() => {
    let cancelled = false;

    void (async () => {
      // Initialize window controller and restore persisted mode/pin.
      const ctrl = new WindowController(bridge);
      windowCtrlRef.current = ctrl;
      const [savedMode, savedPinned] = await Promise.all([ctrl.loadMode(), ctrl.loadPinned()]);
      if (!cancelled) {
        setMode(savedMode);
        setPinned(savedPinned);
      }
      // Apply the saved mode's window size; the app launches at the default
      // window size from neutralino.config.json, so switching state alone
      // would leave Studio/Floating/Pill layouts at the wrong dimensions.
      await ctrl.setMode(savedMode, { force: true, persist: false });

      await applyTray(savedPinned, true);

      try {
        const list = await computer.getDisplays();
        if (!cancelled) setDisplays(list);
      } catch (err) {
        pushLog('warn', `computer.getDisplays failed: ${errorText(err)}`);
      }

      let connected = false;
      for (let attempt = 0; attempt < 3 && !cancelled; attempt += 1) {
        try {
          const t0 = performance.now();
          const ping = await request<PingResult>('app.ping', undefined, 20_000);
          const rtt = Math.round(performance.now() - t0);
          const [appInfo, hk] = await Promise.all([
            request<AppInfo>('app.info'),
            request<{ hotkeys: HotkeyStatus[] }>('hotkeys.status'),
          ]);
          if (cancelled) return;
          connected = true;
          setInfo(appInfo);
          setHotkeys(hk.hotkeys ?? []);
          setPingMs(rtt);
          setCoreState('online');
          pushLog('ok', `Connected to Go core ${ping.coreVersion} (pid ${ping.pid}) · ping ${rtt} ms.`);
          break;
        } catch (err) {
          pushLog('warn', `Core handshake attempt ${attempt + 1} failed: ${errorText(err)}`);
          await sleep(600 * (attempt + 1));
        }
      }
      if (!cancelled && !connected) {
        setCoreState('offline');
        pushLog('error', 'Go core is offline. The UI stays usable, but capture and provider checks are disabled.');
      }

      // Check onboarding completion.
      try {
        const res = await request<{ value: string }>('settings.get', {
          key: 'onboarding.completed',
        }, 10_000);
        if (!cancelled) {
          setOnboardingCompleted(res.value === 'true');
          setShowOnboarding(res.value !== 'true');
        }
      } catch {
        // settings.get may fail if the key doesn't exist — show onboarding.
        if (!cancelled) {
          setOnboardingCompleted(false);
          setShowOnboarding(true);
        }
      }

      // Load preferred microphone device from settings.
      try {
        const res = await request<{ value: string }>('settings.get', {
          key: 'audio.deviceId',
        }, 10_000);
        if (!cancelled && res.value) {
          setPreferredDeviceId(res.value);
        }
      } catch {
        // No preferred device set — use system default.
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [applyTray, pushLog]);

  // Load capture devices once the core is reachable.
  useEffect(() => {
    if (coreState === 'online') {
      void refreshDevices();
    }
  }, [coreState, refreshDevices]);

  // Live timer while a recording is in progress.
  useEffect(() => {
    if (!recording) return undefined;
    const id = window.setInterval(() => setNow(Date.now()), 100);
    return () => window.clearInterval(id);
  }, [recording]);

  // Custom draggable header with interactive controls excluded.
  useEffect(() => {
    const header = headerRef.current;
    if (!header) return undefined;
    let active = true;
    const excluded = Array.from(header.querySelectorAll<HTMLElement>('[data-no-drag]'));
    neuWindow
      .setDraggableRegion(header, excluded.length ? { exclude: excluded } : undefined)
      .then(() => {
        if (!active) {
          void neuWindow.unsetDraggableRegion(header).catch(() => {});
        }
      })
      .catch((err: unknown) => {
        if (active) pushLog('warn', `Drag region unavailable: ${errorText(err)}`);
      });
    return () => {
      active = false;
      void neuWindow.unsetDraggableRegion(header).catch(() => {});
    };
  }, [mode, pushLog]);

  // Tray clicks and the close interception (hide to tray).
  useEffect(() => {
    const onTrayClick = (event: Event) => {
      const id = (event as CustomEvent<{ id?: string }>).detail?.id;
      switch (id) {
        case 'show':
          pushLog('info', 'Tray: Show AINote.');
          void showWindow();
          break;
        case 'toggle-dictation':
          pushLog('event', 'Tray: Start/Stop dictation.');
          void toggleDictation('tray', preferredDeviceId || undefined);
          break;
        case 'new-note':
          pushLog('info', 'Tray: New note.');
          void showWindow();
          createNewNote();
          break;
        case 'pin':
          void togglePin();
          break;
        case 'quit':
          void quitApp();
          break;
        default:
          break;
      }
    };

    const onWindowClose = () => {
      void neuWindow.hide().catch(() => {});
      pushLog('info', 'Close intercepted (windowClose): window hidden to tray. Quit from the tray menu to exit.');
    };

    window.addEventListener('trayMenuItemClicked', onTrayClick);
    window.addEventListener('windowClose', onWindowClose);
    return () => {
      window.removeEventListener('trayMenuItemClicked', onTrayClick);
      window.removeEventListener('windowClose', onWindowClose);
    };
  }, [pushLog, quitApp, showWindow, toggleDictation, togglePin, createNewNote]);

  // Keyboard shortcuts.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      // Ctrl/Cmd + N: new note
      if ((e.ctrlKey || e.metaKey) && e.key === 'n' && !e.shiftKey && !e.altKey) {
        e.preventDefault();
        void showWindow();
        createNewNote();
        return;
      }
      // Ctrl/Cmd + Shift + D: toggle the hidden developer panel
      if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'd') {
        e.preventDefault();
        setShowDeveloper((v) => !v);
        return;
      }
      // Ctrl/Cmd + S: save (flush autosave)
      if ((e.ctrlKey || e.metaKey) && e.key === 's') {
        e.preventDefault();
        // NoteEditorPage handles autosave; this is a manual flush trigger.
        pushLog('info', 'Manual save requested (Ctrl+S).');
        return;
      }
      // Ctrl/Cmd + P: cycle mode
      if ((e.ctrlKey || e.metaKey) && e.key === 'p' && !e.shiftKey && !e.altKey) {
        e.preventDefault();
        const order: WindowMode[] = ['pill', 'note', 'studio'];
        const idx = order.indexOf(mode);
        const next = order[(idx + 1) % order.length];
        void applyMode(next);
        return;
      }
      // Escape: close export dialog
      if (e.key === 'Escape' && exportOpen) {
        setExportOpen(false);
        return;
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [mode, applyMode, exportOpen, pushLog, showWindow, createNewNote]);

  // ------------------------------------------------------------------
  // Render
  // ------------------------------------------------------------------

  const coreOnline = coreState === 'online';
  const isPill = mode === 'pill';
  const recActive = recording != null;
  const elapsedMs = recording ? Math.max(0, now - recording.startedAtMs) : 0;
  const levelPct = rmsToPercent(levelRms);

  return (
    <div className={`app app-${mode} ${solid ? 'app-solid' : 'app-glass'}`}>
      <header ref={headerRef} className="titlebar">
        <div className="titlebar-brand">
          <span className="brand-mark" aria-hidden="true">
            A
          </span>
          {!isPill ? (
            <div className="brand-text">
              <span className="brand-name">AINote</span>
              <span className="brand-tag">Notes &amp; Dictation</span>
            </div>
          ) : null}
        </div>

        {isPill ? (
          <div className="titlebar-controls is-pill">
            <button
              type="button"
              data-no-drag
              className={`pill-rec ${recActive || dictationIsActive ? 'is-on' : ''}`}
              onClick={() => void toggleDictation('ui', preferredDeviceId || undefined)}
              disabled={!coreOnline || recordingBusy}
              aria-label={dictationIsActive ? 'Stop dictation' : 'Start dictation'}
              title={dictationIsActive ? 'Stop dictation' : 'Start dictation'}
            >
              {dictationIsActive ? <StopIcon size={14} /> : <RecordIcon size={16} />}
            </button>
            <div
              className="pill-meter"
              role="meter"
              aria-label="Microphone input level"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={(recActive || dictationIsActive) ? levelPct : 0}
            >
              <div
                className="pill-meter-fill"
                style={{ width: `${(recActive || dictationIsActive) ? Math.max(3, levelPct) : 0}%` }}
              />
            </div>
            <span className={`pill-status ${(recActive || dictationIsActive) ? 'is-rec' : ''}`}>
              {dictationIsActive
                ? dictationMode === 'streaming'
                  ? dictationPartialText || 'Transcribing…'
                  : 'Listening…'
                : recActive
                  ? formatTimer(elapsedMs)
                  : coreOnline
                    ? 'Ready'
                    : coreState === 'offline'
                      ? 'Offline'
                      : '…'}
            </span>
            <button
              type="button"
              data-no-drag
              className="icon-btn"
              onClick={() => void applyMode('note')}
              title="Expand to Floating note"
              aria-label="Expand to Floating note"
            >
              <ExpandIcon />
            </button>
          </div>
        ) : (
          <div className="titlebar-controls">
            <button
              type="button"
              data-no-drag
              className={`icon-btn icon-text ${pinned ? 'is-active' : ''}`}
              onClick={() => void togglePin()}
              aria-pressed={pinned}
              title={pinned ? 'Unpin from top' : 'Pin on top (always-on-top)'}
            >
              <PinIcon filled={pinned} />
              <span>{pinned ? 'Pinned' : 'Pin'}</span>
            </button>
            <button
              type="button"
              data-no-drag
              className="icon-btn"
              onClick={() => void hideWindow()}
              title="Hide to tray"
              aria-label="Hide window to tray"
            >
              <HideIcon />
            </button>
            <button
              type="button"
              data-no-drag
              className="icon-btn"
              onClick={() => setShowSettings(true)}
              title="Open settings and providers"
              aria-label="Open settings"
            >
              <span className="icon-text">Settings</span>
            </button>
          </div>
        )}
      </header>

      {isPill ? null : mode === 'studio' ? (
        <main className="content content-app">
          <div className="app-layout">
            <NotesSidebar
              mode={mode}
              onModeChange={(next) => void applyMode(next)}
              onNewNote={createNewNote}
              onExport={() => {
                // Export dialog needs a note id; prompt user to select a note first.
                setExportOpen(false);
                pushLog('info', 'Select a note from the list, then click Export.');
              }}
            />
            <div className="app-sidebar studio-notes">
              <div className="app-sidebar-header">
                <button
                  type="button"
                  className="btn primary btn-sm"
                  onClick={createNewNote}
                  disabled={!coreOnline}
                >
                  + New note
                </button>
              </div>
              <NotesList />
            </div>
            <div className="app-main">
              <NoteEditorPage />
            </div>
          </div>
          <div className="app-statusbar">
            <span className={`status-dot ${coreOnline ? 'status-dot-on' : 'status-dot-off'}`} />
            <span className="status-text">
              {coreOnline ? 'Ready' : coreState === 'offline' ? 'Core offline' : 'Connecting…'}
            </span>
            {dictationIsActive && (
              <span className="status-dictation">
                {dictationMode === 'streaming' ? 'Transcribing…' : 'Listening…'}
              </span>
            )}
            <span className="status-spacer" />
            <span className="status-hint">Ctrl+Alt+Space to dictate</span>
          </div>
          {showDeveloper && (
            <div className="app-developer">
              <div className="developer-grid">
                <CoreCard coreState={coreState} info={info} pingMs={pingMs} pinging={pinging} onPing={() => void pingCore()} />
                <AudioCard
                  coreOnline={coreOnline}
                  devices={devices}
                  devicesError={devicesError}
                  devicesLoading={devicesLoading}
                  recording={recording}
                  busy={recordingBusy}
                  elapsedMs={elapsedMs}
                  levelRms={levelRms}
                  levelDurationMs={levelDurationMs}
                  summary={lastSummary}
                  audioError={audioError}
                  preferredDeviceId={preferredDeviceId}
                  onStart={(ms) => void startRecording(ms, 'ui', preferredDeviceId || undefined)}
                  onStop={() => void stopRecording('ui')}
                  onRefreshDevices={() => void refreshDevices()}
                  onDeviceChange={onDeviceChange}
                />
                <HotkeysCard
                  hotkeys={hotkeys}
                  hotkeyCount={hotkeyCount}
                  lastHotkey={lastHotkey}
                  hotkeyToRecordMs={hotkeyToRecordMs}
                />
                <WindowCard
                  mode={mode}
                  solid={solid}
                  trayState={trayState}
                  displays={displays}
                  onMode={(next) => void applyMode(next)}
                  onToggleSolid={() => setSolid((value) => !value)}
                  onRefreshDisplays={() => void refreshDisplays()}
                  onHide={() => void hideWindow()}
                />
                <ProvidersManagement coreOnline={coreOnline} />
                <ProvidersCard
                  coreOnline={coreOnline}
                  running={providersRunning}
                  response={providersResponse}
                  error={providersError}
                  onRun={() => void runProviderSmoke()}
                />
                <KeychainCard
                  coreOnline={coreOnline}
                  running={keychainRunning}
                  result={keychainResult}
                  error={keychainError}
                  onRun={() => void runKeychainTest()}
                />
                <FileTranscribeCard coreOnline={coreOnline} />
                <EventLog entries={logs} onClear={() => setLogs([])} />
              </div>
            </div>
          )}
        </main>
      ) : (
        <main className="content content-app">
          <div className="app-layout">
            <div className="app-sidebar">
              <div className="app-sidebar-header">
                <button
                  type="button"
                  className="btn primary btn-sm"
                  onClick={createNewNote}
                  disabled={!coreOnline}
                >
                  + New note
                </button>
              </div>
              <NotesList />
            </div>
            <div className="app-main">
              <NoteEditorPage />
            </div>
          </div>
          <div className="app-statusbar">
            <span className={`status-dot ${coreOnline ? 'status-dot-on' : 'status-dot-off'}`} />
            <span className="status-text">
              {coreOnline ? 'Ready' : coreState === 'offline' ? 'Core offline' : 'Connecting…'}
            </span>
            {dictationIsActive && (
              <span className="status-dictation">
                {dictationMode === 'streaming' ? 'Transcribing…' : 'Listening…'}
              </span>
            )}
            <span className="status-spacer" />
            <span className="status-hint">Ctrl+Alt+Space to dictate</span>
          </div>
          {showDeveloper && (
            <div className="app-developer">
              <div className="developer-grid">
                <CoreCard
                  coreState={coreState}
                  info={info}
                  pingMs={pingMs}
                  pinging={pinging}
                  onPing={() => void pingCore()}
                />
                <AudioCard
                  coreOnline={coreOnline}
                  devices={devices}
                  devicesError={devicesError}
                  devicesLoading={devicesLoading}
                  recording={recording}
                  busy={recordingBusy}
                  elapsedMs={elapsedMs}
                  levelRms={levelRms}
                  levelDurationMs={levelDurationMs}
                  summary={lastSummary}
                  audioError={audioError}
                  preferredDeviceId={preferredDeviceId}
                  onStart={(ms) => void startRecording(ms, 'ui', preferredDeviceId || undefined)}
                  onStop={() => void stopRecording('ui')}
                  onRefreshDevices={() => void refreshDevices()}
                  onDeviceChange={onDeviceChange}
                />
                <HotkeysCard
                  hotkeys={hotkeys}
                  hotkeyCount={hotkeyCount}
                  lastHotkey={lastHotkey}
                  hotkeyToRecordMs={hotkeyToRecordMs}
                />
                <WindowCard
                  mode={mode}
                  solid={solid}
                  trayState={trayState}
                  displays={displays}
                  onMode={(next) => void applyMode(next)}
                  onToggleSolid={() => setSolid((value) => !value)}
                  onRefreshDisplays={() => void refreshDisplays()}
                  onHide={() => void hideWindow()}
                />
                <ProvidersManagement coreOnline={coreOnline} />
                <ProvidersCard
                  coreOnline={coreOnline}
                  running={providersRunning}
                  response={providersResponse}
                  error={providersError}
                  onRun={() => void runProviderSmoke()}
                />
                <KeychainCard
                  coreOnline={coreOnline}
                  running={keychainRunning}
                  result={keychainResult}
                  error={keychainError}
                  onRun={() => void runKeychainTest()}
                />
                <FileTranscribeCard coreOnline={coreOnline} />
                <EventLog entries={logs} onClear={() => setLogs([])} />
              </div>
            </div>
          )}
        </main>
      )}
      <ExportDialog
        noteId={null}
        noteTitle=""
        open={exportOpen}
        onClose={() => setExportOpen(false)}
        onExported={() => pushLog('ok', 'Note exported successfully.')}
      />

      {showOnboarding && onboardingCompleted === false && (
        <div className="app-overlay">
          <Onboarding
            coreOnline={coreOnline}
            onComplete={() => {
              setShowOnboarding(false);
              setOnboardingCompleted(true);
              pushLog('ok', 'Onboarding complete. Voice and AI features are ready.');
            }}
          />
        </div>
      )}

      {showSettings && (
        <div className="app-overlay">
          <SettingsPage
            coreOnline={coreOnline}
            onClose={() => setShowSettings(false)}
          />
        </div>
      )}
    </div>
  );
}
