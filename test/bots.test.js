// Bots: accounts for a program, one per workspace, with tokens bound to it. A bot called from workspace A cannot read
// nor write B; the admins see what it creates; it has no password.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import net from 'node:net';
import path from 'node:path';
import { spawn } from 'node:child_process';

const root = path.resolve(import.meta.dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-bots-test-'));
let server;
let url;
let cookie;

const freePort = () => new Promise(resolve => {
  const s = net.createServer().listen(0, '127.0.0.1', () => {
    const { port } = s.address();
    s.close(() => resolve(port));
  });
});

// As the person (cookie) or with a token (bearer), optionally asking for a workspace.
async function req(method, p, body, { token, ws } = {}) {
  const headers = { 'Content-Type': 'application/json', 'X-Requested-With': 'organizer' };
  if (token) headers.Authorization = `Bearer ${token}`;
  else headers.Cookie = cookie;
  if (ws) headers['X-Workspace'] = String(ws);
  const r = await fetch(`${url}/api${p}`, { method, headers, body: body && JSON.stringify(body) });
  const text = await r.text();
  return { status: r.status, body: text ? JSON.parse(text) : null, headers: r.headers };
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
  assert.equal(r.status, 200);
  cookie = r.headers.get('set-cookie').split(';')[0];
});

after(() => {
  server?.kill();
  fs.rmSync(dir, { recursive: true, force: true });
});

test('bots: one per workspace, with its own token; nothing outside it', async () => {
  const A = (await req('GET', '/me')).body.workspace.id;
  const B = (await req('POST', '/workspaces', { name: 'Lab B' })).body.id;
  await req('POST', `/workspaces/${A}/switch`);

  // A bot in A: its token is shown once, it is a member, marked as a bot, of that workspace.
  const made = await req('POST', '/admin/bots', { username: 'claude', name: 'Claude' });
  assert.equal(made.status, 200);
  const tA = made.body.token;
  const botId = made.body.bot.id;
  assert.equal(made.body.bot.kind, 'bot');
  assert.equal(made.body.bot.workspace_id, A);
  let me = (await req('GET', '/me', null, { token: tA })).body;
  assert.equal(me.user.username, 'claude');
  assert.equal(me.bound, A);
  assert.deepEqual(me.workspaces.map(w => w.id), [A]);
  const sync = (await req('GET', '/sync')).body;
  assert.equal(sync.users.find(u => u.id === botId).bot, 1);
  assert.equal((await req('POST', '/admin/bots', { username: 'claude' })).status, 409); // already there

  // A "claude" in B too: a different account, with its own token; the first one still works in A.
  await req('POST', `/workspaces/${B}/switch`);
  const again = await req('POST', '/admin/bots', { username: 'claude', name: 'Claude of B' });
  assert.equal(again.status, 200);
  const botB = again.body.bot.id;
  assert.notEqual(botB, botId);
  assert.equal(again.body.bot.workspace_id, B);
  const tB = again.body.token;
  me = (await req('GET', '/me', null, { token: tB })).body;
  assert.equal(me.user.id, botB);
  assert.equal(me.bound, B);

  // Each token stays in its own workspace: asking for the other one is refused.
  assert.equal((await req('GET', '/sync', null, { token: tA, ws: B })).status, 403);
  assert.equal((await req('GET', '/sync', null, { token: tB, ws: A })).status, 403);
  assert.equal((await req('POST', '/entries', { text: 'in A from the B token' }, { token: tB, ws: A })).status, 403);
  // The routes outside the workspaces are closed (workspaces, account, personal mail).
  assert.equal((await req('POST', '/workspaces', { name: 'mine' }, { token: tA })).status, 403);
  assert.equal((await req('POST', `/workspaces/${B}/switch`, null, { token: tA })).status, 403);
  assert.equal((await req('PATCH', '/me', { name: 'x' }, { token: tA })).status, 403);
  assert.equal((await req('GET', '/mail/workspaces', null, { token: tA })).status, 403);
  assert.deepEqual((await req('GET', '/workspaces', null, { token: tB })).body.map(w => w.id), [B]);

  // What the bot writes in A has its name and is seen by the admins of A, not by the B token.
  const e = await req('POST', '/entries', { text: 'check the bracket drawings' }, { token: tA });
  assert.equal(e.status, 200);
  await req('POST', `/workspaces/${A}/switch`);
  const seen = (await req('GET', '/sync')).body.entries.find(x => x.id === e.body.id);
  assert.equal(seen?.created_by, botId);
  assert.equal((await req('GET', '/sync', null, { token: tB })).body.entries.some(x => x.title === 'check the bracket drawings'), false);

  // Mentioned in B: the notification reaches B's bot, not A's.
  await req('POST', `/workspaces/${B}/switch`);
  assert.equal((await req('POST', '/entries', { text: 'look at the PSU +claude' })).status, 200);
  const nB = (await req('GET', '/notifications?unread=1', null, { token: tB })).body;
  assert.equal(nB.length, 1);
  assert.equal(nB[0].workspace_id, B);
  assert.equal((await req('GET', '/notifications', null, { token: tA })).body.length, 0);
  assert.equal((await req('GET', '/sync', null, { token: tA })).body.notifUnread, 0);

  // No password: neither the app nor the CLI let it in; it cannot become admin nor get a password.
  const login = await fetch(`${url}/api/login`, { method: 'POST', headers: { 'X-Requested-With': 'organizer', 'Content-Type': 'application/json' }, body: JSON.stringify({ username: 'claude', password: 'anything-at-all' }) });
  assert.equal(login.status, 401);
  assert.equal((await req('PATCH', `/admin/users/${botB}`, { is_admin: true })).status, 400);
  assert.equal((await req('PATCH', `/admin/users/${botB}`, { reset_password: true })).status, 400);
  // A token cannot manage bots; any admin renames it.
  assert.equal((await req('POST', '/admin/bots', { username: 'other' }, { token: tA })).status, 403);
  assert.equal((await req('PATCH', `/admin/bots/${botB}`, { name: 'Claudio' })).status, 204);
  assert.equal((await req('PATCH', `/admin/bots/${botId}`, { name: 'x' })).status, 404); // A's bot is not B's

  // New token in B: the old one stops working; removed from B, its account goes; A's bot stays.
  const list = (await req('GET', '/admin/bots')).body;
  assert.deepEqual(list.map(b => [b.id, b.name, b.tokens.length]), [[botB, 'Claudio', 1]]);
  const tB2 = (await req('POST', `/admin/bots/${botB}/token`)).body.token;
  assert.equal((await req('GET', '/sync', null, { token: tB })).status, 401);
  assert.equal((await req('GET', '/sync', null, { token: tB2 })).status, 200);
  assert.equal((await req('DELETE', `/admin/users/${botB}`)).status, 204);
  assert.equal((await req('GET', '/sync', null, { token: tB2 })).status, 401);
  assert.deepEqual((await req('GET', '/admin/bots')).body, []);
  assert.equal((await req('GET', '/sync', null, { token: tA })).status, 200);
  await req('POST', `/workspaces/${A}/switch`);
  assert.deepEqual((await req('GET', '/admin/bots')).body.map(b => b.id), [botId]);

  // Someone else's username cannot be taken as a bot.
  assert.equal((await req('POST', '/admin/bots', { username: 'fede' })).status, 409);
});

test('a bot\'s folder is chosen from the app and read by its agent', async () => {
  const made = await req('POST', '/admin/bots', { username: 'dirbot' });
  const t = made.body.token;
  const id = made.body.bot.id;
  assert.equal((await req('GET', '/me', null, { token: t })).body.user.agent_dir, null);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_dir: 'relative/path' })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_dir: '~/bots/lab' })).status, 204);
  assert.equal((await req('GET', '/me', null, { token: t })).body.user.agent_dir, '~/bots/lab');
  assert.equal((await req('GET', '/admin/bots')).body.find(b => b.id === id).agent_dir, '~/bots/lab');
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_dir: '' })).status, 204);
  assert.equal((await req('GET', '/me', null, { token: t })).body.user.agent_dir, null);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_dir: '/x', name: 'Dir bot' })).status, 204);
  assert.equal((await req('GET', '/sync')).body.users.find(u => u.id === id).name, 'Dir bot');
});

test('a bot\'s model and effort are chosen from the app and read by its agent', async () => {
  const made = await req('POST', '/admin/bots', { username: 'modelbot' });
  const t = made.body.token;
  const id = made.body.bot.id;
  const me = async () => (await req('GET', '/me', null, { token: t })).body.user;
  assert.equal((await me()).agent_model, null);
  assert.equal((await me()).agent_effort, null);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_model: 'opus; rm -rf' })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_effort: 'huge' })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_model: 'sonnet', agent_effort: 'high' })).status, 204);
  assert.deepEqual([(await me()).agent_model, (await me()).agent_effort], ['sonnet', 'high']);
  const listed = (await req('GET', '/admin/bots')).body.find(b => b.id === id);
  assert.deepEqual([listed.agent_model, listed.agent_effort], ['sonnet', 'high']);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_model: 'claude-opus-5-5' })).status, 204);
  assert.equal((await me()).agent_model, 'claude-opus-5-5');
  assert.equal((await me()).agent_effort, 'high', 'a change of the model leaves the effort');
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { agent_model: '', agent_effort: '' })).status, 204);
  assert.deepEqual([(await me()).agent_model, (await me()).agent_effort], [null, null]);
});

test('a mail conversation shared with +person: read only, drafts for its owner to send', async () => {
  const made = await req('POST', '/admin/bots', { username: 'mailbot', name: 'Mail bot' });
  const t = made.body.token;
  const bot = made.body.bot.id;
  const me = (await req('GET', '/me')).body.user.id;
  const r = await req('POST', '/mail/incoming', { message_id: '<q1@supplier.example>', from: 'Ada Bianchi <ada@supplier.example>', to: 'fede@lab.example',
    subject: 'Quote for 40 relays', body: 'Here is the quote for SCH-042.', inbox: true });
  assert.equal(r.status, 200);
  const tid = r.body.thread;
  const sync = async token => (await req('GET', '/sync', null, { token })).body;
  const msg = (await sync()).mailMsgs.find(m => m.thread_id === tid);
  assert.equal(msg.read_at, null);

  // Not shared: the bot sees nothing of it.
  assert.equal((await sync(t)).mailThreads.some(x => x.id === tid), false);
  assert.equal((await req('GET', `/mail/threads/${tid}`, null, { token: t })).status, 404);
  assert.equal((await req('PUT', `/shares/mail/${tid}`, { users: [me] }, { token: t })).status, 403, 'only its owner shares it');

  // Shared: the bot reads it (everything read for it), under the owner's topic, and is told.
  assert.equal((await req('PUT', `/shares/mail/${tid}`, { users: [bot] })).status, 204);
  const s = await sync(t);
  const th = s.mailThreads.find(x => x.id === tid);
  assert.equal(th.created_by, me);
  assert.ok(s.mailTopics.some(x => x.id === th.topic_id && x.created_by === me));
  assert.ok(s.mailMsgs.find(m => m.id === msg.id).read_at);
  assert.ok(s.shares.some(x => x.kind === 'mail' && x.obj_id === tid && x.user_id === bot));
  const full = await req('GET', `/mail/threads/${tid}`, null, { token: t });
  assert.equal(full.body.messages[0].body, 'Here is the quote for SCH-042.');
  assert.equal((await req('GET', `/mail/topics/${th.topic_id}`, null, { token: t })).body.threads.length, 1);
  const note = (await req('GET', '/notifications?unread=1', null, { token: t })).body.find(n => n.url === `#/t/${th.topic_id}?th=${tid}`);
  assert.ok(note, 'the bot is told');

  // Read only: opening it does not read it for the owner; archiving, renaming, links are the owner's.
  assert.equal((await req('PATCH', `/mail/messages/${msg.id}`, { read: true }, { token: t })).status, 204);
  assert.equal((await sync()).mailMsgs.find(m => m.id === msg.id).read_at, null);
  assert.equal((await req('PATCH', `/mail/threads/${tid}`, { archived: true }, { token: t })).status, 404);
  assert.equal((await req('POST', `/mail/threads/${tid}/links`, { kind: 'progetto', id: 1 }, { token: t })).status, 404);

  // A reply prepared by the bot: shared with the owner, who is told; only the owner sends it (a bot never sends).
  const d = await req('POST', `/mail/messages/${msg.id}/reply`, { all: false }, { token: t });
  assert.equal(d.status, 200);
  const draft = (await req('GET', `/entries/${d.body.id}`)).body;
  assert.deepEqual([draft.thread_id, draft.created_by, draft.contact], [tid, bot, 'ada@supplier.example']);
  assert.ok((await req('GET', '/notifications?unread=1')).body.some(n => n.url === `#/t/${th.topic_id}?th=${tid}` && n.actor_id === bot));
  assert.equal((await req('POST', `/entries/${d.body.id}/compose`, null, { token: t })).status, 403);
  assert.equal((await req('POST', `/entries/${d.body.id}/send`, null, { token: t })).status, 403);
  assert.equal((await req('POST', `/mail/threads/${tid}/draft`, null, { token: t })).status, 200);

  // Links: the bot it is shared with adds them (org mail link); taking one away is the owner's, or a bot acting for them.
  const item = (await req('POST', '/items', { code: 'MAIL-LNK-1', name: 'Relay' })).body.id;
  assert.equal((await req('POST', `/mail/threads/${tid}/links`, { kind: 'articolo', id: item }, { token: t })).status, 204);
  assert.ok((await sync()).threadLinks.some(l => l.thread_id === tid && l.kind === 'articolo' && l.target_id === item));
  assert.equal((await req('POST', `/mail/topics/${th.topic_id}/links`, { kind: 'articolo', id: item }, { token: t })).status, 204, 'the topic too');
  assert.equal((await req('DELETE', `/mail/threads/${tid}/links/articolo/${item}`, null, { token: t })).status, 403);
  assert.equal((await req('PUT', `/bots/${bot}/access/${me}`, { areas: ['mail'], scope: 'created' })).status, 204);
  assert.equal((await req('DELETE', `/mail/threads/${tid}/links/articolo/${item}`, null, { token: t })).status, 204, 'acting for the owner');
  assert.equal((await req('DELETE', `/mail/topics/${th.topic_id}/links/articolo/${item}`, null, { token: t })).status, 204);
  await req('PUT', `/bots/${bot}/access/${me}`, { areas: [] });

  // No longer shared: gone for the bot (its drafts stay its own).
  assert.equal((await req('PUT', `/shares/mail/${tid}`, { users: [] })).status, 204);
  assert.equal((await req('GET', `/mail/threads/${tid}`, null, { token: t })).status, 404);
  assert.equal((await sync(t)).mailThreads.some(x => x.id === tid), false);

  // Deleted for good: its shares go with it (its number may be given to a new conversation).
  assert.equal((await req('PUT', `/shares/mail/${tid}`, { users: [bot] })).status, 204);
  assert.equal((await req('DELETE', `/mail/threads/${tid}`)).status, 204);
  assert.equal((await req('GET', `/mail/threads/${tid}`, null, { token: t })).status, 404);
  assert.equal((await req('DELETE', `/trash/thread/${tid}`)).status, 204);
  const r2 = await req('POST', '/mail/incoming', { message_id: '<q2@other.example>', from: 'x@other.example', subject: 'Something else entirely', body: 'new', inbox: true });
  assert.equal((await sync(t)).mailThreads.some(x => x.id === r2.body.thread), false, 'a new conversation with the same number is not shared');
});

test('a new mail written by a bot is sent by its person: the conversation becomes theirs, the bot still sees it', async () => {
  const made = await req('POST', '/admin/bots', { username: 'scribe', name: 'Scribe' });
  const t = made.body.token;
  const me = (await req('GET', '/me')).body.user.id;
  const m = await req('POST', '/entries', { text: 'm: samples of SCH-042 for the bench +fede' }, { token: t });
  assert.equal(m.status, 200);
  await req('PATCH', `/entries/${m.body.id}`, { contact: 'lab@supplier.example', mail_subject: 'Samples' }, { token: t });
  const tid = (await req('GET', `/entries/${m.body.id}`)).body.thread_id;
  assert.equal((await req('POST', `/entries/${m.body.id}/compose`, null, { token: t })).status, 403, 'a bot never sends');

  // The person sends it from their Thunderbird (the extension's stream open: it is connected).
  const ctrl = new AbortController();
  const stream = await fetch(`${url}/api/mail/stream`, { headers: { Cookie: cookie }, signal: ctrl.signal });
  const reader = stream.body.pipeThrough(new TextDecoderStream()).getReader();
  assert.match((await reader.read()).value, /event: hello/);
  try {
    assert.equal((await req('POST', `/entries/${m.body.id}/send`)).status, 200);
    assert.equal((await req('POST', `/entries/${m.body.id}/compose`)).status, 204);
    const ws = (await req('GET', '/me')).body.workspace.id;
    const out = (await req('GET', '/mail/outbox')).body.find(o => o.subject === 'Samples');
    assert.equal((await req('POST', `/mail/outbox/${ws}/${out.id}/claim`)).status, 204);
    assert.equal((await req('POST', '/mail/sent', { ws, outbox_id: out.id, message_id: '<s1@lab.example>', to: 'lab@supplier.example', subject: 'Samples' })).status, 204);
  } finally {
    ctrl.abort();
  }
  const th = (await req('GET', '/sync')).body.mailThreads.find(x => x.id === tid);
  assert.equal(th.created_by, me, 'the replies arrive to the person: the conversation is theirs');
  assert.deepEqual((await req('GET', '/mail/watch')).body.includes('s1@lab.example'), true);
  const seen = await req('GET', `/mail/threads/${tid}`, null, { token: t });
  assert.equal(seen.status, 200, 'the bot that wrote it still sees it');
  assert.deepEqual(seen.body.messages.map(x => x.message_id), ['s1@lab.example']);

  // Now that it went out, a new draft in it is a reply: it leaves from the person's Thunderbird only.
  const d = await req('POST', `/mail/messages/${seen.body.messages[0].id}/reply`, { all: false }, { token: t });
  assert.equal(d.status, 200);
  assert.equal((await req('POST', `/entries/${d.body.id}/send`)).status, 200);
});

test('a whole mail topic shared: all its conversations, also those that join it later', async () => {
  const made = await req('POST', '/admin/bots', { username: 'topicbot' });
  const t = made.body.token;
  const bot = made.body.bot.id;
  const sync = async token => (await req('GET', '/sync', null, { token })).body;
  const incoming = (id, subject, body) => req('POST', '/mail/incoming', { message_id: `<${id}@maker.example>`, from: 'Bruno <bruno@maker.example>', to: 'fede@lab.example', subject, body, inbox: true });
  const a = (await incoming('tp1', 'Enclosure for the rover', 'First drawing attached.')).body.thread;
  const b = (await incoming('tp2', 'Rover enclosure: colours', 'Grey or black?')).body.thread;
  const topic = (await sync()).mailThreads.find(x => x.id === a).topic_id;
  const me = (await req('GET', '/me')).body.user.id;
  assert.equal((await req('PUT', `/shares/mailtopic/${topic}`, { users: [me] }, { token: t })).status, 403, 'only its owner shares it');

  assert.equal((await req('PUT', `/shares/mailtopic/${topic}`, { users: [bot] })).status, 204);
  let s = await sync(t);
  assert.ok(s.mailThreads.some(x => x.id === a));
  assert.equal(s.mailThreads.some(x => x.id === b), false, 'another topic stays private');
  assert.ok(s.shares.some(x => x.kind === 'mailtopic' && x.obj_id === topic && x.user_id === bot));
  assert.ok((await req('GET', '/notifications?unread=1', null, { token: t })).body.some(n => n.url === `#/t/${topic}`), 'the bot is told');
  // A conversation moved into the topic later: shared too; the search finds it.
  assert.equal((await req('PATCH', `/mail/threads/${b}`, { topic })).body.topic, topic);
  s = await sync(t);
  assert.ok(s.mailThreads.some(x => x.id === b));
  assert.equal((await req('GET', `/mail/threads/${b}`, null, { token: t })).body.messages[0].body, 'Grey or black?');
  assert.deepEqual((await req('GET', '/mail/search?q=colours', null, { token: t })).body, [b]);
  // Read only, as a conversation shared by itself.
  assert.equal((await req('PATCH', `/mail/threads/${b}`, { archived: true }, { token: t })).status, 404);
  // [[topic:ID]]: a link to the whole topic. Its name for whoever sees it, "not shared" for the others; the topic
  // knows where it is mentioned.
  const ref = async token => (await req('POST', '/refs', { refs: [['topic', topic]] }, { token })).body[`topic:${topic}`];
  assert.deepEqual(await ref(), { status: 'ok', title: 'Enclosure for the rover', threads: 2 });
  assert.deepEqual(await ref(t), { status: 'ok', title: 'Enclosure for the rover', threads: 2 });
  const cite = (await req('POST', '/entries', { text: `send the enclosure files, see [[topic:${topic}]]` })).body.id;
  assert.deepEqual((await req('GET', `/backlinks/topic/${topic}`)).body.map(e => e.id), [cite]);
  // No longer shared: gone; everyone (+all) works the same.
  assert.equal((await req('PUT', `/shares/mailtopic/${topic}`, { users: [] })).status, 204);
  assert.equal((await ref(t)).status, 'hidden');
  assert.equal((await req('POST', '/refs', { refs: [['topic', 999999]] })).body['topic:999999'].status, 'gone');
  assert.equal((await sync(t)).mailThreads.some(x => x.id === a || x.id === b), false);
  assert.equal((await req('PUT', `/shares/mailtopic/${topic}`, { users: [], all: true })).status, 204);
  assert.equal((await sync(t)).mailThreads.filter(x => x.id === a || x.id === b).length, 2);
  assert.equal((await sync()).mailTopics.find(x => x.id === topic).shared_all, 1);
});

test('tokens of a person can be bound to one workspace too', async () => {
  const me = (await req('GET', '/me')).body;
  const [A, B] = me.workspaces.map(w => w.id);
  const t = (await req('POST', '/tokens', { name: 'script', workspace: A })).body;
  assert.equal(t.workspace_id, A);
  assert.equal((await req('GET', '/sync', null, { token: t.token, ws: B })).status, 403);
  assert.equal((await req('GET', '/sync', null, { token: t.token })).status, 200);
  assert.deepEqual((await req('GET', '/workspaces', null, { token: t.token })).body.map(w => w.id), [A]);
  // An unbound one still works everywhere.
  const free = (await req('POST', '/tokens', { name: 'all' })).body;
  assert.equal((await req('GET', '/sync', null, { token: free.token, ws: B })).status, 200);
});

test('org agent add keeps only bots\' tokens, readable only by the user', async () => {
  const { spawnSync } = await import('node:child_process');
  const cfg = fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-agent-cfg-'));
  const org = (args, input) => spawnSync(process.execPath, ['--disable-warning=ExperimentalWarning', 'cli/bin/org.js', ...args], {
    cwd: root, input, encoding: 'utf8', env: { ...process.env, XDG_CONFIG_HOME: cfg, ORG_LANG: 'en', ORGANIZER_URL: '', ORGANIZER_TOKEN: '' },
  });
  try {
    const person = (await req('POST', '/tokens', { name: 'mine' })).body.token;
    const refused = org(['agent', 'add', url, '--token-stdin'], person);
    assert.notEqual(refused.status, 0);
    assert.match(refused.stderr + refused.stdout, /not a bot's/);
    const bot = (await req('POST', '/admin/bots', { username: 'helper', name: 'Helper' })).body.token;
    const ok = org(['agent', 'add', url, '--token-stdin'], bot);
    assert.equal(ok.status, 0, ok.stderr);
    const files = fs.readdirSync(path.join(cfg, 'organizer', 'agents'));
    assert.equal(files.length, 1);
    assert.equal(fs.statSync(path.join(cfg, 'organizer', 'agents', files[0])).mode & 0o777, 0o600);
    assert.match(org(['agent', 'ls']).stdout, /@helper/);
  } finally {
    fs.rmSync(cfg, { recursive: true, force: true });
  }
});

test('a bot says when it is answering: the others see it until it is done', async () => {
  const t = (await req('POST', '/admin/bots', { username: 'busybot' })).body.token;
  const id = (await req('GET', '/me', null, { token: t })).body.user.id;
  assert.equal((await req('POST', '/bots/working', { working: true })).status, 403); // only bots
  const me = (await req('GET', '/me')).body.user.id;
  assert.equal((await req('POST', '/bots/working', { working: true, where: '#general', for: me }, { token: t })).status, 204);
  await req('POST', '/bots/working', { step: { kind: 'run', text: 'org ls' } }, { token: t });
  let w = (await req('GET', '/sync')).body.botsWorking;
  assert.deepEqual(w.map(b => [b.user_id, b.where, b.done, b.steps.map(s => s.text)]), [[id, '#general', false, ['org ls']]]);
  // Someone else who did not ask sees that it is answering, not the steps.
  const other = (await req('POST', '/admin/bots', { username: 'otherbot' })).body.token;
  assert.equal((await req('GET', '/sync', null, { token: other })).body.botsWorking[0].steps, null);
  // Done: it stays a while as done, with its steps; no more steps are added.
  await req('POST', '/bots/working', { working: false }, { token: t });
  await req('POST', '/bots/working', { step: { kind: 'say', text: 'late' } }, { token: t });
  w = (await req('GET', '/sync')).body.botsWorking;
  assert.deepEqual(w.map(b => [b.done, b.steps.length]), [[true, 1]]);
});

test('in agent mode the CLI keeps to Organizer: no files outside the folder, no editor, no sign-in', async () => {
  const { spawnSync } = await import('node:child_process');
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-agent-work-'));
  const token = (await req('POST', '/admin/bots', { username: 'sandboxed' })).body.token;
  const org = args => spawnSync(process.execPath, ['--disable-warning=ExperimentalWarning', path.join(root, 'cli/bin/org.js'), ...args], {
    cwd: work, encoding: 'utf8', env: { ...process.env, ORGANIZER_URL: url, ORGANIZER_TOKEN: token, ORG_AGENT_DIR: work, ORG_LANG: 'en' },
  });
  try {
    // A file inside its folder is fine.
    fs.writeFileSync(path.join(work, 'note.json'), JSON.stringify({ text: 'from a file in the folder' }));
    const made = org(['api', 'POST', '/entries', '@note.json']);
    assert.equal(made.status, 0, made.stderr);
    const id = JSON.parse(made.stdout).id;
    for (const args of [['api', 'POST', '/entries', '@/etc/hosts'], ['doc', 'up', 'X-1', '/etc/hosts'], ['edit', String(id)], ['login', url], ['agent', 'ls']]) {
      const r = org(args);
      assert.notEqual(r.status, 0, args.join(' '));
      assert.match(r.stderr + r.stdout, /only the files of their own folder|Not available to bots/, args.join(' '));
    }
    assert.equal(org(['edit', String(id), '--title', 'renamed by the bot']).status, 0); // with the options, no editor
    assert.equal(org(['whoami']).status, 0);
  } finally {
    fs.rmSync(work, { recursive: true, force: true });
  }
});

test('Settings → Agents: folders, programs, web, MCP, limits, paused, instructions; read by the agent with /api/me', async () => {
  const made = await req('POST', '/admin/bots', { username: 'confbot' });
  const t = made.body.token;
  const id = made.body.bot.id;
  const conf = async () => (await req('GET', '/admin/bots')).body.find(b => b.id === id).conf;
  // The defaults: a folder of its own, kicad-cli python3 node, the web, all the MCP servers, 200 an hour, 10 minutes, active.
  assert.deepEqual(await conf(), { dirs: [], programs: ['kicad-cli', 'python3', 'node'], web: true, mcp: null, maxPerHour: 200, followMinutes: 10, botTurns: 3, paused: false, prompt: '', engine: 'claude', engineCommand: '', approvals: 'edits', always: [], sessionMinutes: 30, callers: [] });
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { dirs: ['relative/path'] })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { programs: ['rm -rf /'] })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { mcp: ['bad name!'] })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, {
    dirs: ['~/bots/lab', '/srv/kicad', '~/bots/lab'], programs: ['kicad-cli', 'git', 'kicad-cli'], web: false, mcp: ['solidcraft'], maxPerHour: 5000, followMinutes: 0, botTurns: 99, paused: true,
  })).status, 204);
  assert.deepEqual(await conf(), { dirs: ['~/bots/lab', '/srv/kicad'], programs: ['kicad-cli', 'git'], web: false, mcp: ['solidcraft'], maxPerHour: 2000, followMinutes: 0, botTurns: 50, paused: true, prompt: '', engine: 'claude', engineCommand: '', approvals: 'edits', always: [], sessionMinutes: 30, callers: [] });
  // The agent reads them (and the first folder as agent_dir, for agents of before).
  const me = (await req('GET', '/me', null, { token: t })).body.user;
  assert.equal(me.agent_dir, '~/bots/lab');
  assert.equal(JSON.parse(me.agent_conf).paused, true);
  // Its instructions (who it is, how it behaves): trimmed, Windows line ends made plain, at most 4000 characters.
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { prompt: 'x'.repeat(4001) })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { prompt: '  You are the lab assistant.\r\nUse informal tone.  ' })).status, 204);
  assert.equal((await conf()).prompt, 'You are the lab assistant.\nUse informal tone.');
  assert.equal(JSON.parse((await req('GET', '/me', null, { token: t })).body.user.agent_conf).prompt, 'You are the lab assistant.\nUse informal tone.');
  // Only what is given changes.
  await req('PATCH', `/admin/bots/${id}`, { paused: false });
  assert.equal((await conf()).prompt, 'You are the lab assistant.\nUse informal tone.');
  assert.deepEqual((await conf()).programs, ['kicad-cli', 'git']);
  assert.equal((await conf()).paused, false);
  // The engine: Claude Code through ACP (default), as before, or another ACP agent with its command.
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { engine: 'gpt' })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { engine: 'claude-classic' })).status, 400, 'claude -p is no more');
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { engineCommand: 'a\nb' })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { engine: 'acp', engineCommand: ' codex-acp ' })).status, 204);
  assert.deepEqual([(await conf()).engine, (await conf()).engineCommand], ['acp', 'codex-acp']);
  // Renamed: the name shown changes, the username to mention stays.
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { name: 'Lab helper' })).status, 204);
  const renamed = (await req('GET', '/admin/bots')).body.find(b => b.id === id);
  assert.deepEqual([renamed.name, renamed.username], ['Lab helper', 'confbot']);
  // Heartbeat: only bots; then the page shows where the agent is.
  assert.equal((await req('POST', '/bots/heartbeat', { host: 'x' })).status, 403);
  assert.equal((await req('POST', '/bots/heartbeat', { host: 'lab-mac', version: '1.2.3', programs: { 'kicad-cli': true, git: false }, mcp: ['solidcraft'] }, { token: t })).status, 204);
  const agent = (await req('GET', '/admin/bots')).body.find(b => b.id === id).agent;
  assert.deepEqual([agent.host, agent.version, agent.programs, agent.mcp], ['lab-mac', '1.2.3', { 'kicad-cli': true, git: false }, ['solidcraft']]);
  // Removed from the page: its token stops working.
  assert.equal((await req('DELETE', `/admin/bots/${id}`)).status, 204);
  assert.equal((await req('GET', '/me', null, { token: t })).status, 401);
});

test('approvals and stop: the bot asks, whoever asked it answers; Always only by who manages the agents', async () => {
  const made = await req('POST', '/admin/bots', { username: 'askbot' });
  const t = made.body.token;
  const id = made.body.bot.id;
  const me = (await req('GET', '/me')).body.user.id;
  const sync = async () => (await req('GET', '/sync')).body;
  assert.equal((await req('POST', '/bots/approvals', { what: 'org rm 1' })).status, 403, 'only bots ask');
  assert.equal((await req('POST', `/bots/${id}/stop`)).status, 404, 'not answering');
  assert.equal((await req('POST', '/bots/working', { working: true, where: '#general', channel: 1, for: me }, { token: t })).status, 204);
  const ask = await req('POST', '/bots/approvals', { what: 'org item rm SCH-099', key: 'org item rm' }, { token: t });
  assert.equal(ask.status, 200);
  const a = (await sync()).botApprovals.find(x => x.id === ask.body.id);
  assert.deepEqual([a.bot, a.for, a.channel, a.what], [id, me, 1, 'org item rm SCH-099'], 'who asked and where, from the answer in progress');
  assert.ok((await req('GET', '/notifications?unread=1')).body.some(n => n.actor_id === id && n.url === '#/chat?c=1'), 'whoever asked is told');
  assert.deepEqual((await req('GET', '/bots/control', null, { token: t })).body, { stop: null, decisions: {} });
  assert.equal((await req('POST', `/bots/approvals/${a.id}`, { decision: 'maybe' })).status, 400);
  assert.equal((await req('POST', `/bots/approvals/${a.id}`, { decision: 'always' })).status, 204);
  assert.deepEqual((await req('GET', '/bots/control', null, { token: t })).body.decisions, { [a.id]: 'always' });
  assert.deepEqual((await req('GET', '/admin/bots')).body.find(b => b.id === id).conf.always, ['org item rm'], 'remembered for the bot');
  assert.equal((await req('POST', `/bots/approvals/${a.id}`, { decision: 'deny' })).status, 404, 'answered once');
  assert.equal((await sync()).botApprovals.some(x => x.id === a.id), false);
  // Stop: seen by the agent; the answer's end takes its requests away.
  assert.equal((await req('POST', `/bots/${id}/stop`)).status, 204);
  assert.equal((await req('GET', '/bots/control', null, { token: t })).body.stop, me);
  assert.equal((await sync()).botsWorking.find(b => b.user_id === id).stopped, true);
  const again = (await req('POST', '/bots/approvals', { what: 'uname -a', key: 'run uname' }, { token: t })).body.id;
  assert.equal((await req('POST', '/bots/working', { working: false }, { token: t })).status, 204);
  assert.equal((await sync()).botApprovals.some(x => x.id === again), false);
  // The levels.
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { approvals: 'sometimes' })).status, 400);
  assert.equal((await req('PATCH', `/admin/bots/${id}`, { approvals: 'ask', always: [] })).status, 204);
  const conf = (await req('GET', '/admin/bots')).body.find(b => b.id === id).conf;
  assert.deepEqual([conf.approvals, conf.always], ['ask', []]);
});

test('managing the agents: admins, and the members given the permission (never a bot)', async () => {
  const code = (await req('POST', '/admin/invites')).body.code;
  const r = await fetch(`${url}/api/register`, {
    method: 'POST', headers: { 'X-Requested-With': 'organizer', 'Content-Type': 'application/json' },
    body: JSON.stringify({ code, username: 'luca', password: 'luca-password' }),
  });
  assert.equal(r.status, 200);
  const luca = r.headers.get('set-cookie').split(';')[0];
  const asLuca = async (method, p, body) => {
    const x = await fetch(`${url}/api${p}`, { method, headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'organizer', Cookie: luca }, body: body && JSON.stringify(body) });
    return { status: x.status, body: await x.json().catch(() => null) };
  };
  const lucaId = (await asLuca('GET', '/me')).body.user.id;
  assert.equal((await asLuca('GET', '/sync')).body.canManageBots, false);
  assert.equal((await asLuca('GET', '/admin/bots')).status, 403);
  assert.equal((await asLuca('POST', '/admin/bots', { username: 'lucabot' })).status, 403);
  // Given the permission: he sees and manages the bots, without becoming admin.
  assert.equal((await req('PATCH', `/admin/users/${lucaId}`, { perms: { agenti: 'write' } })).status, 200);
  assert.equal((await asLuca('GET', '/sync')).body.canManageBots, true);
  const made = await asLuca('POST', '/admin/bots', { username: 'lucabot' });
  assert.equal(made.status, 200);
  assert.equal((await asLuca('PATCH', `/admin/bots/${made.body.bot.id}`, { paused: true })).status, 204);
  assert.equal((await asLuca('GET', '/admin/invites')).status, 403); // still not an admin
  // A bot cannot get it.
  await req('PATCH', `/admin/users/${made.body.bot.id}`, { perms: { agenti: 'write' } });
  assert.equal((await req('GET', '/sync', null, { token: made.body.token })).body.canManageBots, false);
  assert.equal((await req('GET', '/admin/bots', null, { token: made.body.token })).status, 403);
});

test('access of bots to people\'s things: per person and area, what they create or all they see; bots of one\'s own', async () => {
  const member = async username => {
    const code = (await req('POST', '/admin/invites')).body.code;
    const r = await fetch(`${url}/api/register`, {
      method: 'POST', headers: { 'X-Requested-With': 'organizer', 'Content-Type': 'application/json' },
      body: JSON.stringify({ code, username, password: `${username}-password` }),
    });
    assert.equal(r.status, 200);
    const cookie = r.headers.get('set-cookie').split(';')[0];
    const as = async (method, p, body) => {
      const x = await fetch(`${url}/api${p}`, { method, headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'organizer', Cookie: cookie }, body: body && JSON.stringify(body) });
      return { status: x.status, body: await x.json().catch(() => null) };
    };
    return { as, id: (await as('GET', '/me')).body.user.id };
  };
  const giulia = await member('giulia');
  const nino = await member('nino');
  const mavis = (await req('POST', '/admin/bots', { username: 'mavis' })).body;
  const sees = async token => (await req('GET', '/sync', null, { token })).body.entries.map(e => e.title);
  const todo = (await giulia.as('POST', '/entries', { text: 'order the enclosure screws' })).body.id;
  await giulia.as('POST', '/entries', { text: 'thoughts on the rover layout', kind: 'note' });
  await nino.as('POST', '/entries', { text: 'check the PSU with +giulia' });
  assert.ok(todo);
  assert.equal((await sees(mavis.token)).some(t => /enclosure|rover layout|PSU/.test(t)), false, 'nothing of theirs without access');

  // What Giulia creates, todos only: her todo, not her note, not what Nino shared with her.
  assert.equal((await req('PUT', `/bots/${mavis.bot.id}/access/${giulia.id}`, { areas: ['todo'], scope: 'created' })).status, 204);
  let t = await sees(mavis.token);
  assert.ok(t.includes('order the enclosure screws'));
  assert.equal(t.some(x => /rover layout|PSU/.test(x)), false);
  // Everything she sees, todos and journal: also what Nino shared with her; nothing else of Nino's.
  assert.equal((await req('PUT', `/bots/${mavis.bot.id}/access/${giulia.id}`, { areas: ['todo', 'note'], scope: 'sees' })).status, 204);
  t = await sees(mavis.token);
  assert.ok(['order the enclosure screws', 'thoughts on the rover layout'].every(x => t.includes(x)) && t.some(x => /check the PSU/.test(x)));
  // Giulia is told, and sees which bots see her things; Nino sees nothing of it.
  assert.ok((await giulia.as('GET', '/notifications?unread=1')).body.some(n => n.kind === 'security' && n.url === '#/impostazioni/privacy'));
  assert.deepEqual((await giulia.as('GET', '/sync')).body.botAccess.map(g => [g.bot_id, g.area, g.scope]).sort(), [[mavis.bot.id, 'note', 'sees'], [mavis.bot.id, 'todo', 'sees']]);
  assert.deepEqual((await nino.as('GET', '/sync')).body.botAccess, []);
  assert.equal((await req('PUT', `/bots/${mavis.bot.id}/access/${giulia.id}`, { areas: ['secrets'] })).status, 400);
  assert.equal((await req('PUT', `/bots/${mavis.bot.id}/access/${mavis.bot.id}`, { areas: ['todo'] })).status, 400, 'not another bot\'s things');

  // A bot of her own: only with the permission; she manages it and gives it access to her things only.
  assert.equal((await giulia.as('POST', '/admin/bots', { username: 'gbot' })).status, 403);
  assert.equal((await req('PATCH', `/admin/users/${giulia.id}`, { perms: { bot: 'write' } })).status, 200);
  const gbot = (await giulia.as('POST', '/admin/bots', { username: 'gbot' })).body;
  assert.ok(gbot.token);
  assert.deepEqual((await giulia.as('GET', '/admin/bots')).body.map(b => b.username), ['gbot'], 'only her own');
  assert.equal((await giulia.as('PATCH', `/admin/bots/${mavis.bot.id}`, { paused: true })).status, 403);
  assert.equal((await giulia.as('PUT', `/bots/${gbot.bot.id}/access/${giulia.id}`, { areas: ['todo'], scope: 'created' })).status, 204);
  assert.equal((await giulia.as('PUT', `/bots/${gbot.bot.id}/access/${nino.id}`, { areas: ['todo'] })).status, 403);
  assert.equal((await giulia.as('PUT', `/bots/${mavis.bot.id}/access/${giulia.id}`, { areas: [] })).status, 403, 'not on someone else\'s bot');
  assert.ok((await sees(gbot.token)).includes('order the enclosure screws'));
  // What her bot creates she sees (as the admins do); Nino does not.
  await req('POST', '/entries', { text: 'draft bill of materials' }, { token: gbot.token });
  assert.ok((await giulia.as('GET', '/sync')).body.entries.some(e => e.title === 'draft bill of materials'));
  assert.equal((await nino.as('GET', '/sync')).body.entries.some(e => e.title === 'draft bill of materials'), false);

  // Mail: the received conversations too (the admin's here).
  const me = (await req('GET', '/me')).body.user.id;
  const th = (await req('POST', '/mail/incoming', { message_id: '<acc1@vendor.example>', from: 'Vendor <sales@vendor.example>', to: 'fede@lab.example', subject: 'Price list 2027', body: 'Attached.', inbox: true })).body.thread;
  const threads = async () => (await req('GET', '/sync', null, { token: mavis.token })).body.mailThreads.map(x => x.id);
  assert.equal((await threads()).includes(th), false);
  assert.equal((await req('PUT', `/bots/${mavis.bot.id}/access/${me}`, { areas: ['mail'], scope: 'created' })).status, 204);
  assert.ok((await threads()).includes(th));
  assert.equal((await req('GET', `/mail/threads/${th}`, null, { token: mavis.token })).body.messages[0].body, 'Attached.');
  await req('PUT', `/bots/${mavis.bot.id}/access/${me}`, { areas: [] });
  assert.equal((await threads()).includes(th), false);

  // Taken away: gone. Removing the bot takes its access with it.
  assert.equal((await req('PUT', `/bots/${mavis.bot.id}/access/${giulia.id}`, { areas: [] })).status, 204);
  assert.equal((await sees(mavis.token)).some(x => /enclosure|rover layout|PSU/.test(x)), false);
  assert.equal((await giulia.as('DELETE', `/admin/bots/${gbot.bot.id}`)).status, 204);
  assert.deepEqual((await giulia.as('GET', '/sync')).body.botAccess, []);
});

test('bots talking to bots: the messages in a row since a person wrote count toward the limit', async () => {
  const { botStreak } = await import('../cli/lib/cmd-agent.js');
  const users = [{ id: 1 }, { id: 2, bot: 1 }, { id: 3, bot: 1 }];
  const D = { me: { id: 2 }, userById: new Map(users.map(u => [u.id, u])), chat: [] };
  const say = (user_id, channel_id = 9) => D.chat.push({ user_id, channel_id });
  say(2); say(1); say(2); say(3); say(1, 8); say(2); say(3);
  assert.equal(botStreak(D, { id: 9 }), 2); // its two answers after the person's message
  assert.equal(botStreak(D, { id: 8 }), 0); // another channel: a person wrote last
  say(1);
  assert.equal(botStreak(D, { id: 9 }), 0); // a person wrote: it starts again
});

test('the agent explains the [[links]] to Claude: name and command, or that it is not shared', async () => {
  const { explainRefs } = await import('../cli/lib/cmd-agent.js');
  const D = {
    entryById: new Map([[5, { id: 5, title: 'check #SCH-042' }]]), docById: new Map(), itemById: new Map(),
    projectById: new Map([[2, { id: 2, name: 'Rover', tag: 'rover' }]]), contacts: [], docNotes: [],
    mailThreads: [{ id: 9, topic_id: 4, subject: 'Quote' }, { id: 10, topic_id: 4, subject: 'Colours' }], mailTopics: [{ id: 4, title: 'Enclosure' }],
  };
  const out = explainRefs(D, 'see [[topic:4]] and [[topic:7]], [[mail:9]], [[voce:5]], [[progetto:2]]');
  assert.match(out, /«Enclosure» \(mail topic 4, 2 conversations you see: org mail topic 4 --full/);
  assert.match(out, /\[mail topic 7: not shared with you/);
  assert.match(out, /«Quote» \(mail conversation t9: org mail thread t9\)/);
  assert.match(out, /«check SCH-042» \(entry 5: org show 5\)/);
  assert.match(out, /«Rover» \(project @rover: org proj show rover\)/);
});
