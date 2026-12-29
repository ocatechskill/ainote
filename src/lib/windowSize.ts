import { window as neuWindow } from '@neutralinojs/lib';

const MIN_WIDTH = 320;
const MIN_HEIGHT = 64;
const RESIZE_TIMEOUT_MS = 200;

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

/**
 * Resizes the Neutralino window so the webview viewport (window.innerWidth /
 * innerHeight) equals the requested client size.
 *
 * On Windows, a resizable borderless window gets WS_THICKFRAME back from
 * window.setSize, which turns 360×72 into a 360×72 outer rect with only a
 * 346×58 client area. We ask for a non-resizable window (modes are sized
 * programmatically anyway) and still measure the viewport afterwards, adding
 * a compensating pass if a non-client frame is ever present (other DPI, OS).
 */
export async function setWindowClientSize(width: number, height: number): Promise<void> {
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
