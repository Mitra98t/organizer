// Connected folders: a folder of a computer (here a temporary one) served by "org files run", browsed and copied
// through a real server, also by another person and by a bot.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import net from 'node:net';
import path from 'node:path';
import { spawn, execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { orgAction } from '../cli/lib/cmd-agent.js';

const root = path.resolve(import.meta.dirname, '..');
const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-folders-test-')));
const nas = path.join(dir, 'nas');
let server;
let runner;
let url;
let token; // fede
let marco;

const freePort = () => new Promise(resolve => {
  const s = net.createServer().listen(0, '127.0.0.1', () => { const { port } = s.address(); s.close(() => resolve(port)); });
});
const cliEnv = (who = 'config', env = {}) => ({ ...process.env, XDG_CONFIG_HOME: path.join(dir, who), NO_COLOR: '1', ORG_LANG: 'en', ...env });
async function org(args, { who, env } = {}) {
  const p = promisify(execFile)(process.execPath, [path.join(root, 'cli/bin/org.js'), ...args], { env: cliEnv(who, env), cwd: dir });
  p.child.stdin.end();
  return (await p).stdout;
}
const refused = (args, re, o) => assert.rejects(org(args, o), e => re.test(e.stderr) || assert.fail(e.stderr));
const raw = (method, p, { body, type = 'application/json', as = token } = {}) => fetch(`${url}/api${p}`, {
  method, headers: { ...(as ? { Authorization: `Bearer ${as}` } : { 'X-Requested-With': 'organizer' }), 'Content-Type': type },
  body: body === undefined ? undefined : type === 'application/json' ? JSON.stringify(body) : body,
});
const json = async (...a) => { const r = await raw(...a); const t = await r.text(); return { status: r.status, body: t ? JSON.parse(t) : null }; };
const until = async (fn, what) => {
  for (let i = 0; i < 120; i++) { if (await fn()) return; await new Promise(r => setTimeout(r, 100)); }
  assert.fail(`timeout: ${what}`);
};
const online = name => async () => (await json('GET', '/folders')).body.find(f => f.name === name)?.online;
// The window to choose a folder: here a script that prints what is in the file "choice" (empty = cancelled; none = open).
const picker = path.join(dir, 'picker.sh');
const choice = path.join(dir, 'choice');
fs.writeFileSync(picker, `#!/bin/sh\nwhile [ ! -f '${choice}' ]; do sleep 0.1; done\ncat '${choice}'\n`, { mode: 0o755 });
const run = () => spawn(process.execPath, [path.join(root, 'cli/bin/org.js'), 'files', 'run'], { env: cliEnv('config', { ORG_FOLDER_PICKER: picker }), stdio: 'ignore' });
let session; // fede in the app
const app = async (method, p, body) => {
  session ??= (await raw('POST', '/login', { as: null, body: { username: 'fede', password: 'test-password' } })).headers.get('set-cookie').split(';')[0];
  const r = await fetch(`${url}/api${p}`, { method, headers: { Cookie: session, 'Content-Type': 'application/json', 'X-Requested-With': 'organizer' }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, body: t ? JSON.parse(t) : null };
};

before(async () => {
  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  server = spawn(process.execPath, ['--disable-warning=ExperimentalWarning', 'server/index.js'], {
    cwd: root, env: { ...process.env, DATA_DIR: path.join(dir, 'data'), PORT: String(port), HOST: '127.0.0.1', FOLDER_WAIT_MS: '5000' }, stdio: 'ignore',
  });
  await until(() => fetch(`${url}/healthz`).then(r => r.ok, () => false), 'server');
  await raw('POST', '/setup', { as: null, body: { username: 'fede', password: 'test-password' } });
  token = (await json('POST', '/auth/token', { as: null, body: { username: 'fede', password: 'test-password', name: 't' } })).body.token;
  await org(['login', url, '--token', token]);

  fs.mkdirSync(path.join(nas, 'Boards', 'Relè; rev B'), { recursive: true });
  fs.writeFileSync(path.join(nas, 'Boards', 'note one.txt'), 'hello');
  fs.writeFileSync(path.join(nas, 'Boards', 'Relè; rev B', 'relay-datasheet.pdf'), '%PDF-1.4 fake');
  fs.writeFileSync(path.join(nas, 'empty.txt'), '');
  fs.writeFileSync(path.join(nas, '.secret'), 'no');
  fs.writeFileSync(path.join(nas, 'big.bin'), crypto.randomBytes(9 * 1048576 + 123)); // more than two pieces
  fs.writeFileSync(path.join(dir, 'outside.txt'), 'outside');
  fs.symlinkSync(path.join(dir, 'outside.txt'), path.join(nas, 'escape.txt'));
  fs.symlinkSync(dir, path.join(nas, 'up'));
  await raw('POST', '/items', { body: { code: 'SCH-042', name: 'Relay board' } });
});

after(() => {
  runner?.kill();
  server?.kill();
  fs.rmSync(dir, { recursive: true, force: true });
});

test('a folder of this computer, connected and browsed', async () => {
  await refused(['files', 'connect', os.homedir()], /Not the whole computer/);
  await refused(['files', 'connect', path.join(dir, 'nothing')], /no such folder/);
  assert.match(await org(['files', 'connect', nas, '--name', 'Archive']), /Archive in/);
  assert.match(await org(['files']), /Archive\s+not connected/);
  await refused(['files', 'ls', 'Archive'], /not connected now/);
  runner = run();
  await until(online('Archive'), 'connected');

  const { body } = await json('GET', '/folders/1/ls');
  assert.deepEqual(body.entries.map(e => [e.name, e.dir]), [['Boards', true], ['big.bin', false], ['empty.txt', false]], 'folders first; no hidden files, no links that lead out');
  assert.match(await org(['files', 'ls', 'archive/Boards']), /Relè; rev B\/\n.*note one\.txt/s);
  assert.match(await org(['files', 'find', 'Archive', 'RELAY', 'data']), /Archive\/Boards\/Relè; rev B\/relay-datasheet\.pdf/);
  await refused(['files', 'ls', 'Archive/Nothing'], /no such file or folder/);
});

test('nothing outside the folder, whatever is asked', async () => {
  for (const p of ['../outside.txt', 'Boards/../../outside.txt', '..\\outside.txt']) {
    assert.equal((await raw('GET', `/folders/1/file?path=${encodeURIComponent(p)}`)).status, 400, p);
  }
  for (const p of ['escape.txt', 'up/outside.txt', '.secret']) {
    assert.equal((await raw('GET', `/folders/1/file?path=${encodeURIComponent(p)}`)).status, 404, p);
  }
  assert.equal((await raw('GET', '/folders/1/ls?path=up')).status, 404);
  assert.equal((await raw('POST', '/folders/1/file?path=up&name=x.txt', { body: 'x', type: 'text/plain' })).status, 404);
  assert.ok(!fs.existsSync(path.join(dir, 'x.txt')));
});

test('files read in pieces, whole', async () => {
  const want = fs.readFileSync(path.join(nas, 'big.bin'));
  const all = await Promise.all([1, 2, 3].map(() => raw('GET', '/folders/1/file?path=big.bin').then(r => r.arrayBuffer())));
  for (const got of all) assert.ok(want.equals(Buffer.from(got)));
  const empty = await raw('GET', '/folders/1/file?path=empty.txt');
  assert.deepEqual([empty.status, (await empty.text()).length], [200, 0]);
  await org(['files', 'get', 'Archive/Boards/note one.txt', '-o', path.join(dir, 'got.txt')]);
  assert.equal(fs.readFileSync(path.join(dir, 'got.txt'), 'utf8'), 'hello');
});

test('writing adds and never overwrites', async () => {
  fs.writeFileSync(path.join(dir, 'note one.txt'), 'another');
  assert.match(await org(['files', 'put', path.join(dir, 'note one.txt'), 'Archive/Boards']), /Archive\/Boards\/note one \(2\)\.txt/);
  assert.deepEqual(['note one.txt', 'note one (2).txt'].map(n => fs.readFileSync(path.join(nas, 'Boards', n), 'utf8')), ['hello', 'another']);
  const big = crypto.randomBytes(6 * 1048576);
  assert.equal((await raw('POST', '/folders/1/file?path=Boards&name=up.bin', { body: big, type: 'application/octet-stream' })).status, 200);
  assert.ok(big.equals(fs.readFileSync(path.join(nas, 'Boards', 'up.bin'))));
  assert.match(await org(['files', 'mkdir', 'Archive/Boards/New']), /Boards\/New/);
  assert.ok(fs.statSync(path.join(nas, 'Boards', 'New')).isDirectory());
  for (const [m, p] of [['DELETE', '/folders/1/file?path=big.bin'], ['PATCH', '/folders/1/file?path=big.bin']]) assert.equal((await raw(m, p)).status, 404);
});

test('to and from the items: copy and link', async () => {
  await org(['files', 'to-item', 'Archive/big.bin', 'SCH-042', '-k', 'firmware', '-V', '2.0']);
  await org(['files', 'to-item', 'Archive/Boards/note one.txt', 'SCH-042', '--link']);
  const D = (await json('GET', '/sync')).body;
  const copy = D.docs.find(d => d.filename === 'big.bin');
  const link = D.docs.find(d => d.filename === 'note one.txt');
  assert.deepEqual([copy.kind, copy.size, copy.folder_id, D.items[0].firmware], ['firmware', 9 * 1048576 + 123, null, '2.0']);
  assert.equal(copy.sha256, crypto.createHash('sha256').update(fs.readFileSync(path.join(nas, 'big.bin'))).digest('hex'));
  assert.deepEqual([link.folder_id, link.folder_path, link.sha256], [1, 'Boards/note one.txt', null]);
  // The link follows the file; the copy does not.
  fs.writeFileSync(path.join(nas, 'Boards', 'note one.txt'), 'hello again');
  assert.equal(await (await raw('GET', `/docs/${link.id}/file`)).text(), 'hello again');
  await org(['files', 'from-item', String(copy.id), 'Archive/Boards/New']);
  assert.equal(fs.statSync(path.join(nas, 'Boards', 'New', 'big.bin')).size, 9 * 1048576 + 123);
  await refused(['files', 'from-item', String(link.id), 'Archive'], /is a link/);
});

test('only whom it is shared with, bots included', async () => {
  const { code } = (await json('POST', '/admin/invites', { body: {} })).body;
  await raw('POST', '/register', { as: null, body: { code, username: 'marco', password: 'test-password' } });
  marco = (await json('POST', '/auth/token', { as: null, body: { username: 'marco', password: 'test-password', name: 't' } })).body.token;
  assert.ok(marco);
  const link = (await json('GET', '/sync')).body.docs.find(d => d.folder_id);
  assert.deepEqual((await json('GET', '/folders', { as: marco })).body, []);
  for (const p of ['/folders/1/ls', '/folders/1/file?path=big.bin']) assert.equal((await raw('GET', p, { as: marco })).status, 404);
  assert.equal((await raw('GET', `/docs/${link.id}/file`, { as: marco })).status, 403, 'nor through the document that links it');

  const me = (await json('GET', '/me', { as: marco })).body.user.id;
  assert.equal((await raw('PUT', '/shares/folder/1', { as: marco, body: { users: [me] } })).status, 403);
  assert.equal((await raw('PUT', '/shares/folder/1', { body: { users: [me] } })).status, 204);
  assert.equal((await json('GET', '/folders', { as: marco })).body[0].online, true);
  assert.equal(await (await raw('GET', `/docs/${link.id}/file`, { as: marco })).text(), 'hello again');
  assert.equal((await raw('DELETE', '/folders/1', { as: marco })).status, 403, 'seen, not managed');
  assert.equal((await raw('GET', '/folders/link?ids=1', { as: marco })).status, 404, 'nor served by someone else');

  // Bots are made from the app (a session, not a token).
  const login = await raw('POST', '/login', { as: null, body: { username: 'fede', password: 'test-password' } });
  const bot = await (await fetch(`${url}/api/admin/bots`, {
    method: 'POST', body: JSON.stringify({ username: 'robbie', name: 'Robbie' }),
    headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'organizer', Cookie: login.headers.get('set-cookie').split(';')[0] },
  })).json();
  assert.ok(bot.token, JSON.stringify(bot));
  assert.deepEqual((await json('GET', '/folders', { as: bot.token })).body, []);
  assert.equal((await raw('POST', '/folders', { as: bot.token, body: { name: 'mine' } })).status, 403);
  await raw('PUT', '/shares/folder/1', { body: { users: [me, bot.bot.id] } });
  assert.equal((await raw('GET', '/folders/1/ls', { as: bot.token })).status, 200);
  assert.deepEqual([['files', 'Archive/x'], ['files', 'find', 'a', 'b'], ['files', 'put', 'x', 'y'], ['files', 'to-item', 'x', 'y']].map(a => orgAction(a).kind), ['read', 'read', 'change', 'change']);
  const work = path.join(dir, 'work');
  fs.mkdirSync(work);
  await refused(['files', 'connect', nas], /Not available to bots/, { env: { ORG_AGENT_DIR: work } });
  await refused(['files', 'put', path.join(dir, 'outside.txt'), 'Archive'], /Bots can use only the files/, { env: { ORG_AGENT_DIR: work } });
});

test('several folders of the same computer, any folder', async () => {
  const other = path.join(dir, 'elsewhere', 'Archive');
  fs.mkdirSync(other, { recursive: true });
  fs.writeFileSync(path.join(other, 'second.txt'), 'two');
  await refused(['files', 'connect', other], /already connected/); // the same name: it would take the place of the first
  assert.match(await org(['files', 'connect', other, '--name', 'Second']), /Second in/);
  await until(online('Second'), 'the running client takes it by itself');
  await until(online('Archive'), 'and keeps the first');
  assert.match(await org(['files', 'ls', 'Second']), /second\.txt/);
  assert.match(await org(['files', 'ls', 'Archive']), /big\.bin/);
  await org(['files', 'disconnect', 'Second']);
  await until(online('Archive'), 'the first stays');
});

test('connected from the app: chosen on the computer', async () => {
  const host = (await app('GET', '/folders/computers')).body[0]?.host;
  assert.ok(host);
  assert.deepEqual((await json('GET', '/folders/computers', { as: marco })).body, [], 'only one\'s own computers');
  assert.equal((await raw('POST', '/folders/pick', { body: { host } })).status, 403, 'not with a token');
  const pick = async (chosen, opts = {}) => {
    fs.rmSync(choice, { force: true });
    const { body, status } = await app('POST', '/folders/pick', { host, ...opts });
    assert.equal(status, 200, JSON.stringify(body));
    assert.equal((await app('GET', `/folders/pick/${body.id}`)).body.status, 'waiting');
    assert.equal((await app('POST', '/folders/pick', { host })).status, 409, 'one window at a time');
    assert.equal((await raw('GET', `/folders/pick/${body.id}`, { as: marco })).status, 404);
    if (chosen === undefined) await app('DELETE', `/folders/pick/${body.id}`);
    else fs.writeFileSync(choice, chosen);
    let r;
    await until(async () => { r = (await app('GET', `/folders/pick/${body.id}`)).body; return r.status !== 'waiting'; }, 'answer');
    return r;
  };
  assert.match((await pick('')).message, /No folder chosen/);
  assert.match((await pick(undefined)).message, /No folder chosen/);
  assert.match((await pick(os.homedir())).message, /Not the whole computer/);
  // A name already taken: the second gets a number; the folder connected before keeps its own.
  const other = path.join(dir, 'elsewhere', 'Archive');
  const r = await pick(other, { read_only: true });
  assert.deepEqual([r.status, r.name], ['done', 'Archive (2)']);
  await until(online('Archive (2)'), 'connected');
  const f = (await json('GET', '/folders')).body.find(x => x.name === 'Archive (2)');
  assert.equal(f.can_write, 0);
  assert.equal((await pick(other)).name, 'Archive (2)', 'the same one again');
  assert.equal((await json('GET', '/folders')).body.find(x => x.id === f.id).can_write, 1);
  // Disconnected from the app: this computer forgets it too.
  const saved = () => JSON.parse(fs.readFileSync(path.join(dir, 'config/organizer/folders.json'), 'utf8')).folders.map(x => x.name);
  await until(online('Archive (2)'), 'connected');
  await app('DELETE', `/folders/${f.id}`);
  await until(() => !saved().includes('Archive (2)'), 'forgotten');
  await until(online('Archive'), 'the first stays');
});

test('read only, disconnected, connected again', async () => {
  await org(['files', 'connect', nas, '--name', 'Archive', '--read-only']);
  await until(async () => !(await json('GET', '/folders')).body[0].can_write && await online('Archive')(), 'read only');
  await new Promise(r => setTimeout(r, 5000)); // the running client picks up the change
  await until(online('Archive'), 'connected again');
  assert.equal((await raw('POST', '/folders/1/dir', { body: { path: '', name: 'no' } })).status, 403);
  assert.equal((await raw('GET', '/folders/1/ls')).status, 200);
  runner.kill();
  await until(async () => !await online('Archive')(), 'gone');
  assert.equal((await raw('GET', '/folders/1/ls')).status, 409);

  await org(['files', 'disconnect', 'Archive']);
  assert.deepEqual((await json('GET', '/folders')).body, []);
  assert.ok(fs.existsSync(path.join(nas, 'big.bin')));
  assert.match(await org(['files', 'connect', nas, '--name', 'Archive']), /Archive in/);
  const back = (await json('GET', '/folders')).body;
  assert.deepEqual([back[0].id, (await json('GET', '/folders', { as: marco })).body], [1, []], 'the same folder (its links work again), shared with nobody');
});
