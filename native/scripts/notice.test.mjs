// The app's notice for servers without native support (native/src-tauri/src/notice.js), run here in a small stand-in
// of the page (no browser): which servers get it and which do not. In the real webview: native/AUDIT.md.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const SCRIPT = readFileSync(new URL('../src-tauri/src/notice.js', import.meta.url), 'utf8');

// Runs the script on a page at url whose /api/info answers info; marker: native.js loaded. → the banner's text or null.
async function run({ url = 'https://organizer.example.com/', info, marker = false, lang = 'en-US', top = true }) {
  const body = [];
  const el = () => ({ style: {}, setAttribute() {}, append(...k) { this.kids = k; }, remove() { body.splice(body.indexOf(this), 1); } });
  const timers = [];
  const window = {};
  Object.assign(window, {
    location: new URL(url),
    navigator: { language: lang },
    document: { readyState: 'complete', body: { append: e => body.push(e) }, createElement: el, getElementById: () => null },
    sessionStorage: { getItem: () => null, setItem() {} },
    setTimeout: f => timers.push(f),
    addEventListener() {},
    fetch: async u => {
      assert.equal(String(u), new URL('api/info', url).href);
      return { ok: true, json: async () => info };
    },
    URL,
    __organizerNative: marker || undefined,
  });
  window.top = top ? window : {};
  window.window = window;
  vm.runInNewContext(SCRIPT, window);
  for (const f of timers) await f();
  await new Promise(r => setImmediate(r));
  return body.length ? body[0].kids[0].textContent : null;
}

test('an older server, its UI without native.js: the notice, with its version', async () => {
  const text = await run({ info: { app: 'organizer', version: '0.34.0', api: 1 } });
  assert.match(text, /This server \(Organizer 0\.34\.0\) does not support the app's native features yet/);
  const it = await run({ info: { app: 'organizer', version: '0.34.0' }, lang: 'it-IT' });
  assert.match(it, /Questo server \(Organizer 0\.34\.0\) non supporta ancora/);
});

test('servers with native support, and pages that are not the server UI: nothing', async () => {
  assert.equal(await run({ info: { app: 'organizer', version: '0.35.0', minApp: '0.35.0-rc.5' } }), null); // Go server
  assert.equal(await run({ info: { app: 'organizer', version: '0.35.0' }, marker: true }), null); // native.js loaded
  assert.equal(await run({ info: { app: 'something-else' } }), null);
  assert.equal(await run({ url: 'tauri://localhost/index.html', info: { app: 'organizer' } }), null); // the picker
  assert.equal(await run({ info: { app: 'organizer', version: '0.34.0' }, top: false }), null); // a frame
});
