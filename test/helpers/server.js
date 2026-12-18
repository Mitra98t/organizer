// A real server for the HTTP tests: a free port, a fresh data folder, the first account set up, helpers to call it
// with the session (cookie) or with a token (Bearer), and cleanup. The HTTP tests are the contract of the server: the
// same suite runs against another implementation of it (the Go port) by pointing ORGANIZER_SERVER_BIN at its
// executable, which takes the same environment (DATA_DIR, PORT, HOST and the extras of each test file):
//   ORGANIZER_SERVER_BIN=go/bin/organizer node --test      (make test-go)
// Without it the Node server (server/index.js) runs.
import fs from 'node:fs';
import os from 'node:os';
import net from 'node:net';
import path from 'node:path';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

export const root = path.resolve(import.meta.dirname, '..', '..');
export const PASSWORD = 'test-password';
// The other implementation, when given (relative paths are from the repository's root).
export const serverBin = process.env.ORGANIZER_SERVER_BIN ? path.resolve(root, process.env.ORGANIZER_SERVER_BIN) : null;

export const freePort = () => new Promise(resolve => {
  const s = net.createServer().listen(0, '127.0.0.1', () => {
    const { port } = s.address();
    s.close(() => resolve(port));
  });
});

const sleep = ms => new Promise(r => setTimeout(r, ms));

// The session cookie of a login / setup / register answer ("sid=…").
export const cookieOf = r => r.headers.get('set-cookie')?.split(';')[0] ?? null;

// Starts a server. env: extra variables for it (e.g. REMOTE_ALLOW_LAN, FOLDER_WAIT_MS); dataDir: where its data goes
// (default: a temporary folder removed by stop()); setup: create the first account (fede / test-password, admin of
// its first workspace) and keep its session in srv.cookie.
export async function startServer({ env = {}, dataDir, setup = true, username = 'fede', password = PASSWORD } = {}) {
  const own = !dataDir;
  const tmp = own ? fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-srv-')) : null;
  const data = dataDir || path.join(tmp, 'data');
  const port = await freePort();
  const url = `http://127.0.0.1:${port}`;
  const [cmd, args] = serverBin ? [serverBin, []] : [process.execPath, ['--disable-warning=ExperimentalWarning', 'server/index.js']];
  const proc = spawn(cmd, args, {
    cwd: root, stdio: ['ignore', 'ignore', 'pipe'],
    env: { ...process.env, DATA_DIR: data, PORT: String(port), HOST: '127.0.0.1', ...env },
  });
  // What the server writes on stderr, to explain a server that does not start.
  let stderr = '';
  proc.stderr.on('data', c => { stderr = (stderr + c).slice(-4000); });
  let exited = null;
  proc.on('exit', code => { exited = code ?? 'signal'; });
  let up = false;
  for (let i = 0; i < 150 && exited === null; i++) {
    if (await fetch(`${url}/healthz`).then(r => r.ok, () => false)) { up = true; break; }
    await sleep(100);
  }
  if (!up) {
    proc.kill();
    if (own) fs.rmSync(tmp, { recursive: true, force: true });
    throw new Error(`the server (${cmd}) did not start${exited !== null ? ` (exit ${exited})` : ''}:\n${stderr}`);
  }

  const srv = {
    url, port, dataDir: data, proc, cookie: null, user: null,
    stderr: () => stderr,
    // A raw request. opts: cookie (default the first account's; null = none), token (Bearer instead of the cookie),
    // ws (X-Workspace), lang (X-Lang), headers, raw (a body sent as it is, with type as Content-Type), csrf: false to
    // leave out X-Requested-With.
    call(method, p, body, { cookie = srv.cookie, token, ws, lang, headers = {}, raw, type, csrf = true } = {}) {
      const h = { ...headers };
      if (csrf && !token) h['X-Requested-With'] = 'organizer';
      if (token) h.Authorization = `Bearer ${token}`;
      else if (cookie) h.Cookie = cookie;
      if (ws != null) h['X-Workspace'] = String(ws);
      if (lang) h['X-Lang'] = lang;
      let payload;
      if (raw !== undefined) {
        payload = raw;
        h['Content-Type'] = type || 'application/octet-stream';
      } else if (body !== undefined) {
        payload = JSON.stringify(body);
        h['Content-Type'] = 'application/json';
      }
      return fetch(`${url}${p.startsWith('/api/') || p === '/healthz' ? p : `/api${p}`}`, { method, headers: h, body: payload });
    },
    // The answer as { status, body (parsed JSON, or null when empty), headers }.
    async json(method, p, body, opts) {
      const r = await srv.call(method, p, body, opts);
      const text = await r.text();
      let parsed = null;
      if (text) {
        try { parsed = JSON.parse(text); } catch { parsed = text; }
      }
      return { status: r.status, body: parsed, headers: r.headers };
    },
    // Logs in with a password: the session cookie.
    async login(name, pass = PASSWORD) {
      const r = await srv.call('POST', '/login', { username: name, password: pass }, { cookie: null });
      assert.equal(r.status, 200, `login ${name}`);
      return cookieOf(r);
    },
    // A new person in the active workspace of `as` (an admin): invite, then register. Returns { cookie, id, user }.
    async addUser(name, { as = srv.cookie, pass = PASSWORD } = {}) {
      const inv = await srv.json('POST', '/admin/invites', undefined, { cookie: as });
      assert.equal(inv.status, 200, `invite for ${name}`);
      const r = await srv.call('POST', '/register', { code: inv.body.code, username: name, password: pass }, { cookie: null });
      assert.equal(r.status, 200, `register ${name}`);
      const { user } = await r.json();
      return { cookie: cookieOf(r), id: user.id, user };
    },
    // A personal token made from the app (session `as`).
    async token(name = 'test', { as = srv.cookie, workspace } = {}) {
      const r = await srv.json('POST', '/tokens', { name, ...(workspace ? { workspace } : {}) }, { cookie: as });
      assert.equal(r.status, 200, `token ${name}`);
      return r.body.token;
    },
    async stop() {
      if (proc.exitCode === null && proc.signalCode === null) {
        const gone = new Promise(r => proc.once('exit', r));
        proc.kill();
        await Promise.race([gone, sleep(3000)]);
      }
      if (own) fs.rmSync(tmp, { recursive: true, force: true });
    },
  };

  if (setup) {
    const r = await srv.call('POST', '/setup', { username, password }, { cookie: null });
    assert.equal(r.status, 200, `setup: ${r.status}`);
    srv.cookie = cookieOf(r);
    srv.user = (await r.json()).user;
  }
  return srv;
}

// ---------- shapes ----------
// The keys of an object, sorted: to compare with the expected set (assert.deepEqual(keys(x), [...].sort())).
export const keys = o => Object.keys(o ?? {}).sort();

// Asserts that `o` has exactly these keys (order does not matter).
export function hasKeys(o, expected, what = 'object') {
  assert.ok(o && typeof o === 'object', `${what} is an object`);
  assert.deepEqual(keys(o), [...expected].sort(), `keys of ${what}`);
}

// An ISO 8601 UTC instant, as the server writes them (2026-10-27T14:37:49.124Z).
export const ISO = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?Z$/;
export const isIso = v => typeof v === 'string' && ISO.test(v);
export const YMD = /^\d{4}-\d{2}-\d{2}$/;

// The error answer: the status and { error: "message" } (the message checked when given: a string or a RegExp).
export function isError(r, status, message) {
  assert.equal(r.status, status, `status ${r.status} (expected ${status}): ${JSON.stringify(r.body)}`);
  assert.ok(r.body && typeof r.body === 'object', 'an error has a JSON body');
  assert.deepEqual(Object.keys(r.body), ['error'], 'an error is { error }');
  assert.equal(typeof r.body.error, 'string');
  if (message instanceof RegExp) assert.match(r.body.error, message);
  else if (message !== undefined) assert.equal(r.body.error, message);
}

// Waits until fn() is true (polling), failing after a while.
export async function until(fn, what = 'condition', ms = 10000) {
  for (const end = Date.now() + ms; Date.now() < end;) {
    if (await fn()) return;
    await sleep(50);
  }
  assert.fail(`timeout: ${what}`);
}

// Today's date as the server's default (YYYY-MM-DD, local time) and a date `days` after it.
export const ymd = (days = 0) => {
  const d = new Date();
  d.setDate(d.getDate() + days);
  return d.toLocaleDateString('sv');
};
