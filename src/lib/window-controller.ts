import { window as neuWindow, computer } from '@neutralinojs/lib';
import { bridge, type CoreBridge } from './core-bridge';
import { MODE_LABELS, MODE_SIZES, type WindowMode } from '../modes';

const SETTING_WINDOW_MODE = 'window.mode';
const SETTING_WINDOW_PINNED = 'window.pinned';
const RESIZE_TIMEOUT_MS = 200;

/**
 * WindowController manages the Neutralino window: mode switching, sizing,
 * pinning (always-on-top), position clamping, and persistence via settings.
 *
 * All window dimensions are client/viewport sizes. Modes are sized
 * programmatically; the window is non-resizable to avoid WS_THICKFRAME
 * shrinking the client area on borderless windows.
 */
export class WindowController {
  private readonly core: CoreBridge;
  private mode: WindowMode = 'note';
  private pinned = false;

  constructor(core?: CoreBridge) {
    this.core = core ?? bridge;
  }

  // ------------------------------------------------------------------
  // Mode
  // ------------------------------------------------------------------

  async loadMode(): Promise<WindowMode> {
    try {
      const res = await this.core.request<{ value: string }>(
        'settings.get',
        { key: SETTING_WINDOW_MODE },
        { timeoutMs: 5_000 }
      );
      const m = res.value as WindowMode;
      if (m in MODE_SIZES) {
        this.mode = m;
      }
    } catch {
      // Settings may not exist yet; default to 'note'.
      this.mode = 'note';
    }
    return this.mode;
  }

  getMode(): WindowMode {
    return this.mode;
  }

  async setMode(
    next: WindowMode,
    opts: { force?: boolean; persist?: boolean } = {},
  ): Promise<void> {
    if (next === this.mode && !opts.force) return;
    const size = MODE_SIZES[next];
    this.mode = next;

    try {
      await setWindowClientSize(size.width, size.height);

      if (this.mode === 'pill') {
        // Pill is small; center after resizing.
        await neuWindow.center();
      } else {
        await this.clampToDisplay();
      }

      // Persist mode.
      if (opts.persist !== false) {
        await this.core.request('settings.set', {
          key: SETTING_WINDOW_MODE,
          value: next,
        });
      }
    } catch (err) {
      console.error('[WindowController] setMode failed:', err);
      throw err;
    }
  }

  // ------------------------------------------------------------------
  // Pin / always-on-top
  // ------------------------------------------------------------------

  async loadPinned(): Promise<boolean> {
    try {
      const res = await this.core.request<{ value: string }>(
        'settings.get',
        { key: SETTING_WINDOW_PINNED },
        { timeoutMs: 5_000 }
      );
      this.pinned = res.value === 'true';
    } catch {
      this.pinned = false;
    }
    return this.pinned;
  }

  getPinned(): boolean {
    return this.pinned;
  }

  async togglePin(): Promise<boolean> {
    const next = !this.pinned;
    this.pinned = next;
    try {
      await neuWindow.setAlwaysOnTop(next);
      await this.core.request('settings.set', {
        key: SETTING_WINDOW_PINNED,
        value: String(next),
      });
    } catch (err) {
      this.pinned = !next; // rollback
      console.error('[WindowController] togglePin failed:', err);
      throw err;
    }
    return this.pinned;
  }

  // ------------------------------------------------------------------
  // Position clamping
  // ------------------------------------------------------------------

  async clampToDisplay(): Promise<void> {
    try {
      const [pos, displays] = await Promise.all([
        neuWindow.getPosition(),
        computer
          .getDisplays()
          .catch(() => [] as Array<{ resolution: { width: number; height: number } }>),
      ]);
      const size = MODE_SIZES[this.mode];
      const x = pos.x ?? 0;
      const y = pos.y ?? 0;
      const maxW = displays.reduce((acc, d) => Math.max(acc, d.resolution.width), size.width);
      const maxH = displays.reduce((acc, d) => Math.max(acc, d.resolution.height), size.height);
      const nx = Math.max(0, Math.min(x, maxW - size.width));
      const ny = Math.max(0, Math.min(y, maxH - size.height));
      if (nx !== x || ny !== y) {
        await neuWindow.move(nx, ny);
      }
    } catch {
      // Clamping is best-effort.
    }
  }

  // ------------------------------------------------------------------
  // Helpers
  // ------------------------------------------------------------------

  getModeSize(mode: WindowMode) {
    return MODE_SIZES[mode];
  }

  getModeLabel(mode: WindowMode) {
    return MODE_LABELS[mode];
  }
}

/**
 * Resizes the Neutralino window so the webview viewport matches the
 * requested client size, with a compensating pass if a non-client frame
 * is present (other DPI, OS).
 */
async function setWindowClientSize(width: number, height: number): Promise<void> {
  const MIN_WIDTH = 320;
  const MIN_HEIGHT = 64;
  let outerWidth = width;
  let outerHeight = height;
  for (let attempt = 0; attempt < 3; attempt += 1) {
    const resized = waitForResize(RESIZE_TIMEOUT_MS);
    await neuWindow.setSize({
      width: outerWidth,
      height: outerHeight,
      minWidth: MIN_WIDTH,
      minHeight: MIN_HEIGHT,
      resizable: false,
    });
    await resized;
    await nextFrames();
    const dx = width - window.innerWidth;
    const dy = height - window.innerHeight;
    if (dx === 0 && dy === 0) return;
    outerWidth += dx;
    outerHeight += dy;
  }
}

function waitForResize(timeoutMs: number): Promise<void> {
  return new Promise((resolve) => {
    let settled = false;
    const finish = () => {
      if (settled) return;
      settled = true;
      window.clearTimeout(timer);
      window.removeEventListener('resize', finish);
      resolve();
    };
    const timer = window.setTimeout(finish, timeoutMs);
    window.addEventListener('resize', finish);
  });
}

function nextFrames(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  });
}
