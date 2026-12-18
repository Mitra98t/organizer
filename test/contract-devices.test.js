// Contract: approved devices (docs/design/DEVICES.md), a feature of the Go server only: skipped with the Node server.
// The HTTP flow end to end, as a browser lives it: the device cookie set by the server, the gate in front of an
// unknown device (only the pairing page and its endpoints), hello → pending with a code → paired from a device
// already approved → the app; an invite that approves the device registering with it; revocation.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, serverBin, hasKeys, isIso, PASSWORD } from './helpers/server.js';

const skip = serverBin ? false : 'approved devices exist only in the Go server';

// GET /api/devices/state and POST /api/devices/hello.
const STATE = ['code', 'expires', 'name', 'platform', 'required', 'status'];
// A device in GET /api/devices (and /api/sync's devices).
const DEVICE = ['approved_at', 'approved_by', 'approved_by_name', 'created_at', 'current', 'id', 'last_country', 'last_seen', 'name',
  'platform', 'status', 'tokens', 'user_id', 'user_name', 'username'];
const CODE = /^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$/;

let srv;

// A browser: its own cookies (sid and dev), kept from the answers as a browser keeps them.
function browser() {
  const jar = {};
  async function call(method, path, body, { lang } = {}) {
    const headers = { 'X-Requested-With': 'organizer' };
    const cookie = Object.entries(jar).map(([k, v]) => `${k}=${v}`).join('; ');
    if (cookie) headers.Cookie = cookie;
    if (lang) headers['X-Lang'] = lang;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const r = await fetch(srv.url + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    for (const sc of r.headers.getSetCookie()) {
      const [pair] = sc.split(';');
      const i = pair.indexOf('=');
      const [k, v] = [pair.slice(0, i), pair.slice(i + 1)];
      if (v) jar[k] = v;
      else delete jar[k];
    }
    const text = await r.text();
    let parsed = text;
    try { parsed = JSON.parse(text); } catch { /* a page or a file */ }
    return { status: r.status, body: parsed, headers: r.headers };
  }
  return { jar, call };
}

// The gate's answer.
function refused(r, device = 'pending', error = 'Device not approved') {
  assert.equal(r.status, 403, JSON.stringify(r.body));
  assert.deepEqual(r.body, { error, device });
}

let fede; // the first account's browser

before(async () => {
  if (skip) return;
  srv = await startServer({ setup: false, env: { DEVICES: '' } }); // a new instance: devices on
  fede = browser();
  const r = await fede.call('POST', '/api/setup', { username: 'fede', password: PASSWORD });
  assert.equal(r.status, 200);
});

after(() => srv?.stop());

test('setup: the device that creates the first account is approved, its cookie HttpOnly and SameSite=Strict', { skip }, async () => {
  assert.ok(fede.jar.sid && fede.jar.dev, 'session and device cookies');
  const mine = await fede.call('GET', '/api/devices');
  assert.equal(mine.status, 200);
  assert.equal(mine.body.length, 1);
  hasKeys(mine.body[0], DEVICE, 'device');
  assert.equal(mine.body[0].status, 'approved');
  assert.equal(mine.body[0].current, true);
  assert.deepEqual(mine.body[0].tokens, []);
  const sync = await fede.call('GET', '/api/sync');
  assert.equal(sync.status, 200);
  assert.equal(sync.body.deviceRequired, true);
  assert.equal(sync.body.devices.length, 1);

  const hello = await browser().call('POST', '/api/devices/hello', {});
  const set = hello.headers.getSetCookie().find(c => c.startsWith('dev='));
  assert.match(set, /^dev=[A-Za-z0-9_-]{43}; Path=\/; HttpOnly; SameSite=Strict; Max-Age=\d+/);
});

test('an unknown device reaches only the pairing page and its endpoints', { skip }, async () => {
  const eve = browser();
  refused(await eve.call('GET', '/api/me'));
  refused(await eve.call('POST', '/api/login', { username: 'fede', password: PASSWORD }));
  refused(await eve.call('POST', '/api/setup', { username: 'eve', password: PASSWORD }));
  refused(await eve.call('GET', '/api/invites/ABCD2345'));
  refused(await eve.call('GET', '/api/sync'));
  refused(await eve.call('GET', '/js/app.js'));
  refused(await eve.call('GET', '/api/me', undefined, { lang: 'it' }), 'pending', 'Dispositivo non approvato');
  // fede's session cookie alone (stolen) is not enough.
  const thief = browser();
  thief.jar.sid = fede.jar.sid;
  refused(await thief.call('GET', '/api/sync'));

  assert.deepEqual((await eve.call('GET', '/healthz')).body, { ok: true });
  assert.equal((await eve.call('GET', '/api/info')).body.app, 'organizer');
  for (const p of ['/device.html', '/js/device.js', '/css/device.css']) assert.equal((await eve.call('GET', p)).status, 200, p);
  // The app's address answers the pairing page.
  const page = await eve.call('GET', '/');
  assert.equal(page.status, 200);
  assert.match(page.body, /js\/device\.js/);
  const state = await eve.call('GET', '/api/devices/state');
  hasKeys(state.body, STATE, 'state');
  assert.deepEqual(state.body, { status: 'none', required: true, code: null, expires: null, name: null, platform: null });
});

test('hello → pending with a code → paired from an approved device → the app', { skip }, async () => {
  const phone = browser();
  const hello = await phone.call('POST', '/api/devices/hello', { name: 'phone', platform: 'android' });
  assert.equal(hello.status, 200);
  hasKeys(hello.body, STATE, 'hello');
  assert.equal(hello.body.status, 'pending');
  assert.match(hello.body.code, CODE);
  assert.ok(isIso(hello.body.expires));
  assert.ok(Date.parse(hello.body.expires) - Date.now() > 14 * 60e3);
  assert.equal(hello.body.name, 'phone');
  // The state shows the same code again (to this device only).
  assert.equal((await phone.call('GET', '/api/devices/state')).body.code, hello.body.code);
  refused(await phone.call('GET', '/api/sync'));

  // Wrong code: 400; the right one, typed in lower case without the dash.
  assert.equal((await fede.call('POST', '/api/devices/approve', { code: 'AAAA-AAAA' })).status, 400);
  const ok = await fede.call('POST', '/api/devices/approve', { code: hello.body.code.replace('-', '').toLowerCase() });
  assert.equal(ok.status, 200, JSON.stringify(ok.body));
  hasKeys(ok.body, ['device']);
  hasKeys(ok.body.device, DEVICE, 'approved device');
  assert.deepEqual([ok.body.device.status, ok.body.device.name, ok.body.device.username], ['approved', 'phone', 'fede']);

  const now = await phone.call('GET', '/api/devices/state');
  assert.deepEqual([now.body.status, now.body.code], ['approved', null]);
  // The app now, and the login on it.
  const app = await phone.call('GET', '/');
  assert.match(app.body, /js\/app\.js/);
  assert.equal((await phone.call('GET', '/api/me')).body.user, null);
  assert.equal((await phone.call('POST', '/api/login', { username: 'fede', password: PASSWORD })).status, 200);
  const sync = await phone.call('GET', '/api/sync');
  assert.equal(sync.status, 200);
  assert.equal(sync.body.devices.find(d => d.current).name, 'phone');

  // A token made on the phone is listed under it and works without any cookie.
  const tok = await phone.call('POST', '/api/tokens', { name: 'script' });
  assert.equal(tok.status, 200);
  const viaToken = await srv.json('GET', '/sync', undefined, { token: tok.body.token, cookie: null });
  assert.equal(viaToken.status, 200);
  const list = (await fede.call('GET', '/api/devices')).body;
  const phoneRow = list.find(d => d.name === 'phone');
  hasKeys(phoneRow.tokens[0], ['created_at', 'hint', 'id', 'last_used_at', 'name', 'workspace_id'], 'token under a device');

  // Revoked: the phone's session and its token stop at once.
  assert.equal((await fede.call('DELETE', `/api/devices/${phoneRow.id}`)).status, 204);
  refused(await phone.call('GET', '/api/sync'), 'revoked');
  assert.equal((await srv.json('GET', '/sync', undefined, { token: tok.body.token, cookie: null })).status, 401);
  assert.equal((await phone.call('GET', '/api/devices/state')).body.status, 'revoked');
  assert.equal((await fede.call('GET', '/api/sync')).status, 200);
});

test('an invite approves the device that registers with it', { skip }, async () => {
  const inv = await fede.call('POST', '/api/admin/invites');
  assert.equal(inv.status, 200);
  const anna = browser();
  // Without hello first, not even the registration.
  refused(await anna.call('POST', '/api/register', { code: inv.body.code, username: 'anna', password: PASSWORD }));
  const hello = await anna.call('POST', '/api/devices/hello', {});
  assert.equal(hello.body.status, 'pending');
  // The invite link opens the pairing page (the code is in the hash, the page shows the sign-up form).
  assert.match((await anna.call('GET', '/')).body, /js\/device\.js/);
  const reg = await anna.call('POST', '/api/register', { code: inv.body.code, username: 'anna', password: PASSWORD });
  assert.equal(reg.status, 200, JSON.stringify(reg.body));
  assert.equal((await anna.call('GET', '/api/devices/state')).body.status, 'approved');
  assert.equal((await anna.call('GET', '/api/sync')).status, 200);
  // anna's device is hers: fede cannot sign in on it.
  const r = await anna.call('POST', '/api/login', { username: 'fede', password: PASSWORD });
  assert.equal(r.status, 403);
  assert.deepEqual(r.body, { error: 'This device is not approved for this account' });
});

// The 10-minute rule for approving (else the password) needs an old session: the Go tests cover it
// (internal/devices). Here the owner's settings and an approval for nobody.
test("the owner's settings; approving a code for someone who does not exist", { skip }, async () => {
  const tablet = browser();
  const hello = await tablet.call('POST', '/api/devices/hello', {});
  assert.equal((await fede.call('POST', '/api/devices/approve', { code: hello.body.code, user: 'nobody-here' })).status, 404);
  assert.equal((await tablet.call('GET', '/api/devices/state')).body.status, 'pending');
  const settings = await fede.call('GET', '/api/admin/devices/settings');
  assert.equal(settings.status, 200);
  hasKeys(settings.body, ['adminOk', 'enabled', 'forcedOff', 'required', 'withoutDevice'], 'settings');
  assert.deepEqual([settings.body.enabled, settings.body.required, settings.body.forcedOff], [true, true, false]);
});
