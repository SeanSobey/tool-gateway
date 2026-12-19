// Screenshot a page in headless Microsoft Edge over the Chrome DevTools Protocol, optionally
// replacing a name in the page text first. No npm dependencies (node 24 fetch and WebSocket).
//
// Usage:
//   node scripts/screenshot.mjs <url> <out.png> [--replace <regex> <text>]
//        [--width 1440] [--height 900] [--wait 6000] [--edge <path to msedge.exe>]
//
// For screenshots of a DEMO core for documents (scripts/demo-core.ps1): a demo tenant is named
// after the OS user, so --replace swaps that name for an invented one. Never use it on a real
// core. The output path is printed; the URL is not (it carries a single-use sign-in code).
import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve, sep } from 'node:path';

function usage(msg) {
  console.error((msg ? msg + '\n' : '') +
    'usage: node scripts/screenshot.mjs <url> <out.png> [--replace <regex> <text>] [--width N] [--height N] [--wait ms] [--edge <path>]');
  process.exit(2);
}

const args = process.argv.slice(2);
const positional = [];
const opt = { width: 1440, height: 900, wait: 6000, edge: '', replace: null };
for (let i = 0; i < args.length; i++) {
  const a = args[i];
  if (a === '--replace') {
    if (i + 2 >= args.length) usage('--replace needs a regex and a text');
    opt.replace = { re: args[++i], text: args[++i] };
  } else if (a === '--width' || a === '--height' || a === '--wait') {
    const n = Number(args[++i]);
    if (!Number.isInteger(n) || n < 0) usage(`${a} needs a whole number`);
    opt[a.slice(2)] = n;
  } else if (a === '--edge') {
    opt.edge = args[++i] ?? usage('--edge needs a path');
  } else if (a.startsWith('--')) {
    usage(`unknown option ${a}`);
  } else {
    positional.push(a);
  }
}
if (positional.length !== 2) usage();
const [url, out] = positional;
if (opt.replace) {
  try { new RegExp(opt.replace.re, 'gi'); } catch { usage('--replace: the regex is not valid'); }
}

function findEdge() {
  if (opt.edge) return opt.edge;
  const bases = [process.env['ProgramFiles(x86)'], process.env.ProgramFiles, process.env.LOCALAPPDATA].filter(Boolean);
  for (const b of bases) {
    const p = join(b, 'Microsoft', 'Edge', 'Application', 'msedge.exe');
    if (existsSync(p)) return p;
  }
  return '';
}
const edge = findEdge();
if (!edge || !existsSync(edge)) usage('Microsoft Edge was not found; pass --edge <path>');

function freePort() {
  return new Promise((res, rej) => {
    const s = createServer();
    s.once('error', rej);
    s.listen(0, '127.0.0.1', () => { const { port } = s.address(); s.close(() => res(port)); });
  });
}

// Removes the profile folder only if it is inside the temp folder (and not the temp folder itself).
function removeGuarded(dir) {
  const tmp = realpathSync(tmpdir());
  const full = resolve(dir);
  if (!full.toLowerCase().startsWith((tmp + sep).toLowerCase()) || full.length <= tmp.length + 1) {
    console.error('refusing to remove a folder outside the temp folder');
    return;
  }
  try { rmSync(full, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }); } catch { /* best effort */ }
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const profile = mkdtempSync(join(realpathSync(tmpdir()), 'tg-shot-'));
const port = await freePort();
let proc = null;
let ws = null;
let code = 0;

function cleanup() {
  try { ws?.close(); } catch { /* ignore */ }
  if (proc && proc.exitCode === null) {
    if (process.platform === 'win32') {
      // Kill the whole tree: Edge starts child processes that would keep the profile locked.
      try { spawn('taskkill', ['/PID', String(proc.pid), '/T', '/F'], { stdio: 'ignore' }); } catch { /* ignore */ }
    }
    try { proc.kill(); } catch { /* ignore */ }
  }
}
process.on('SIGINT', () => { cleanup(); process.exit(130); });
process.on('SIGTERM', () => { cleanup(); process.exit(143); });

try {
  proc = spawn(edge, ['--headless=new', '--disable-gpu', '--no-first-run', `--user-data-dir=${profile}`,
    `--window-size=${opt.width},${opt.height}`, '--hide-scrollbars', `--remote-debugging-port=${port}`, 'about:blank'],
    { stdio: 'ignore' });
  proc.on('error', () => {});

  let targets = null;
  for (let i = 0; i < 100 && !targets; i++) {
    try { targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json(); } catch { await sleep(200); }
  }
  const page = targets?.find((t) => t.type === 'page');
  if (!page) throw new Error('the browser did not start');

  ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((r, j) => { ws.addEventListener('open', r, { once: true }); ws.addEventListener('error', () => j(new Error('devtools connection failed')), { once: true }); });
  let id = 0;
  const pending = new Map();
  ws.addEventListener('message', (e) => {
    const m = JSON.parse(e.data);
    if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
  });
  const send = (method, params = {}) => new Promise((r) => { const n = ++id; pending.set(n, r); ws.send(JSON.stringify({ id: n, method, params })); });

  await send('Emulation.setDeviceMetricsOverride', { width: opt.width, height: opt.height, deviceScaleFactor: 1, mobile: false });
  await send('Page.navigate', { url });
  await sleep(opt.wait);

  if (opt.replace) {
    const re = JSON.stringify(opt.replace.re);
    const text = JSON.stringify(opt.replace.text);
    const expr = `(() => { const re = new RegExp(${re}, 'gi'); let n = 0;
      const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      while (w.nextNode()) { const t = w.currentNode; if (re.test(t.nodeValue)) { re.lastIndex = 0; t.nodeValue = t.nodeValue.replace(re, ${text}); n++; } re.lastIndex = 0; }
      for (const o of document.querySelectorAll('option')) { if (re.test(o.text)) { re.lastIndex = 0; o.text = o.text.replace(re, ${text}); n++; } re.lastIndex = 0; }
      return n + ' replaced; left: ' + new RegExp(${re}, 'i').test(document.body.innerText); })()`;
    const res = await send('Runtime.evaluate', { expression: expr, returnByValue: true });
    console.log(res.result?.result?.value);
    await sleep(500);
  }

  const shot = await send('Page.captureScreenshot', { format: 'png' });
  if (!shot.result?.data) throw new Error('no screenshot was returned');
  writeFileSync(out, Buffer.from(shot.result.data, 'base64'));
  console.log('wrote', out);
} catch (e) {
  console.error('screenshot failed:', e.message);
  code = 1;
} finally {
  cleanup();
  await sleep(1000);
  removeGuarded(profile);
}
process.exit(code);
