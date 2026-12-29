// Dev-only helper: evaluates JS inside the running AINote WebView2 page (or
// captures a screenshot) over the Chrome DevTools Protocol. Requires the app
// to be launched with WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=<port>.
//
// Usage:
//   node scripts/cdp.mjs eval "document.title" [--port 9223]
//   node scripts/cdp.mjs shot artifacts/phase0/shot.png [--port 9223]
//   node scripts/cdp.mjs logs [--port 9223]
import { writeFileSync } from 'node:fs';

const args = process.argv.slice(2);
const mode = args[0] ?? 'eval';
let port = '9223';
const rest = [];
for (let i = 1; i < args.length; i += 1) {
  if (args[i] === '--port') {
    port = args[i + 1];
    i += 1;
  } else {
    rest.push(args[i]);
  }
}

const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
const page = targets.find((t) => t.type === 'page');
if (!page) {
  console.error('No page target found', targets);
  process.exit(1);
}

const ws = new WebSocket(page.webSocketDebuggerUrl);
let nextId = 0;
const pending = new Map();
const consoleLines = [];
const exceptions = [];

ws.addEventListener('message', (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    if (msg.error) reject(new Error(JSON.stringify(msg.error)));
    else resolve(msg.result);
    return;
  }
  if (msg.method === 'Runtime.consoleAPICalled') {
    consoleLines.push(`[${msg.params.type}] ${msg.params.args.map((a) => a.value ?? a.description ?? '').join(' ')}`);
  }
  if (msg.method === 'Runtime.exceptionThrown') {
    const d = msg.params.exceptionDetails;
    exceptions.push(`${d.text} ${d.exception?.description ?? ''}`.trim());
  }
});

function send(method, params = {}) {
  return new Promise((resolve, reject) => {
    const id = ++nextId;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
}

await new Promise((resolve, reject) => {
  ws.addEventListener('open', resolve, { once: true });
  ws.addEventListener('error', () => reject(new Error('CDP WebSocket error')), { once: true });
});

await send('Runtime.enable');
await send('Page.enable');

if (mode === 'eval') {
  const expression = rest[0] ?? '1';
  const res = await send('Runtime.evaluate', {
    expression,
    awaitPromise: true,
    returnByValue: true,
    userGesture: true,
  });
  if (res.exceptionDetails) {
    console.error('EXCEPTION:', res.exceptionDetails.exception?.description ?? res.exceptionDetails.text);
    process.exitCode = 1;
  } else {
    const value = res.result?.value;
    console.log(typeof value === 'string' ? value : JSON.stringify(value, null, 2));
  }
} else if (mode === 'shot') {
  const res = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
  const out = rest[0] ?? 'artifacts/phase0/shot.png';
  writeFileSync(out, Buffer.from(res.data, 'base64'));
  console.log(`saved ${out}`);
} else if (mode === 'logs') {
  console.log(JSON.stringify({ console: consoleLines, exceptions }, null, 2));
} else {
  console.error('unknown mode', mode);
  process.exitCode = 2;
}

ws.close();
