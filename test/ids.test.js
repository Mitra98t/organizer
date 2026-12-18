// Out of reach once gone: a document in the trash is not downloaded, the number of a mail topic or conversation
// deleted for good is never given to a new one (links like #/t/12 would lead elsewhere). And the server's messages
// speak the request's language.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import net from 'node:net';
import path from 'node:path';
import { spawn } from 'node:child_process';

const root = path.resolve(import.meta.dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-ids-test-'));
let server;
let url;
let cookie;

const freePort = () => new Promise(resolve => {
  const s = net.createServer().listen(0, '127.0.0.1', () => {
    const { port } = s.address();
    s.close(() => resolve(port));
  });
});

async function req(method, p, body, { raw, type, lang } = {}) {
  const headers = { 'X-Requested-With': 'organizer', Cookie: cookie, 'Content-Type': type || 'application/json' };
  if (lang) headers['X-Lang'] = lang;
  const r = await fetch(`${url}/api${p}`, { method, headers, body: raw ?? (body && JSON.stringify(body)) });
  const text = await r.text();
  let json = null;
  try { json = text ? JSON.parse(text) : null; } catch { /* a file */ }
  return { status: r.status, body: json };
}

before(async () => {
  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  server = spawn(process.execPath, ['--disable-warning=ExperimentalWarning', 'server/index.js'], {
    cwd: root, stdio: 'ignore', env: { ...process.env, DATA_DIR: path.join(dir, 'data'), PORT: String(port), HOST: '127.0.0.1' },
  });
  for (let i = 0; i < 50; i++) {
    if (await fetch(`${url}/healthz`).then(r => r.ok, () => false)) break;
    await new Promise(r => setTimeout(r, 100));
  }
  const r = await fetch(`${url}/api/setup`, {
    method: 'POST', headers: { 'X-Requested-With': 'organizer', 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: 'fede', password: 'test-password' }),
  });
  cookie = r.headers.get('set-cookie').split(';')[0];
});

after(() => {
  server?.kill();
  fs.rmSync(dir, { recursive: true, force: true });
});

test('a document in the trash is not downloaded; restored, it is again', async () => {
  const item = (await req('POST', '/items', { code: 'SCH-042', name: 'Relay board' })).body.id;
  const doc = (await req('POST', `/items/${item}/docs?name=notes.txt`, null, { raw: 'bench notes', type: 'text/plain' })).body;
  assert.equal((await req('GET', `/docs/${doc.id}/file`)).status, 200);
  assert.equal((await req('DELETE', `/docs/${doc.id}`)).status, 204);
  assert.equal((await req('GET', `/docs/${doc.id}/file`)).status, 404);
  assert.equal((await req('POST', `/trash/doc/${doc.id}/restore`)).status, 204);
  assert.equal((await req('GET', `/docs/${doc.id}/file`)).status, 200);
});

test('the number of a mail topic deleted for good is never given again', async () => {
  const mail = n => req('POST', '/mail/incoming', { message_id: `<m${n}@supplier.example>`, from: `ada${n}@supplier.example`, to: 'fede@lab.example',
    subject: `Quote number ${n}`, body: 'Here it is.', inbox: true }).then(r => r.body.thread);
  const topicOf = async tid => (await req('GET', '/sync')).body.mailThreads.find(t => t.id === tid).topic_id;
  const first = await mail(1);
  const second = await mail(2);
  const gone = await topicOf(second);
  // Merged into the first: the second topic, the highest number, is deleted for good.
  assert.equal((await req('POST', `/mail/topics/${gone}/merge`, { into: await topicOf(first) })).status, 204);
  assert.equal((await req('GET', '/sync')).body.mailTopics.some(t => t.id === gone), false);
  const third = await mail(3);
  assert.ok(await topicOf(third) > gone, 'a new topic takes a new number');
  // Its own topic again ("new"): a new number too.
  const moved = await req('PATCH', `/mail/threads/${second}`, { topic: 'new' });
  assert.ok(moved.body.topic > await topicOf(third));
});

test('the server\'s messages speak the request\'s language: the feedback\'s images limit', async () => {
  const { id } = (await req('POST', '/feedback', { text: 'the bench page is slow' })).body;
  for (let i = 0; i < 6; i++) assert.equal((await req('POST', `/feedback/${id}/files?name=s${i}.png`, null, { raw: 'png', type: 'image/png' })).status, 200);
  const en = await req('POST', `/feedback/${id}/files?name=s7.png`, null, { raw: 'png', type: 'image/png', lang: 'en' });
  assert.deepEqual([en.status, en.body.error], [400, 'At most 6 images']);
  const it = await req('POST', `/feedback/${id}/files?name=s7.png`, null, { raw: 'png', type: 'image/png', lang: 'it' });
  assert.equal(it.body.error, 'Al massimo 6 immagini');
});
