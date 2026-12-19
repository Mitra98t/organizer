// Contract: contacts, feedback, the tour, usage, backup and restore, connected folders (the server's side: the computer's
// side is a CLI connection, see test/folders.test.js), PDFs of link documents downloaded by the server, the bots'
// approvals and scheduled tasks. See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { startServer, hasKeys, isError, isIso, serverBin } from './helpers/server.js';

// The bots are the Node server's (0.35): the Go server has personal agents instead, tested in
// go/internal/agents/agents_test.go (TestApprovals, TestTasksBoards).
const nodeOnly = serverBin ? 'Node only: the Go server has agents instead of bots (go/internal/agents)' : false;

let srv;
let anna;
let site; // a small local site for the PDFs of link documents

const CONTACT = ['company', 'created_at', 'created_by', 'deleted_at', 'deleted_by', 'email', 'hue', 'id', 'name', 'notes', 'phone', 'role',
  'shared_all', 'timeslot', 'updated_at'];
const sync = async who => (await srv.json('GET', '/sync', undefined, { cookie: who?.cookie ?? srv.cookie })).body;

before(async () => {
  site = http.createServer((req, res) => {
    if (req.url === '/sheet.pdf') return res.writeHead(200, { 'Content-Type': 'application/pdf' }).end('%PDF-1.4 the datasheet');
    if (req.url === '/login') return res.writeHead(200, { 'Content-Type': 'text/html' }).end('<html>please log in</html>');
    res.writeHead(404).end();
  });
  await new Promise(r => site.listen(0, '127.0.0.1', r));
  site.url = `http://127.0.0.1:${site.address().port}`;
  // REMOTE_ALLOW_LAN: the local site is on 127.0.0.1, refused otherwise.
  srv = await startServer({ env: { REMOTE_ALLOW_LAN: '1' } });
  anna = await srv.addUser('anna');
});

after(async () => {
  await srv?.stop();
  site?.close();
});

test('contacts: created, changed, coloured, deleted; email checked; private to who creates them', async () => {
  const made = await srv.json('POST', '/contacts', { name: 'Paolo Rossi', email: 'paolo@example.com', phone: '+39 000 000', company: 'Example Srl',
    role: 'buyer', timeslot: 'mornings', notes: 'prefers mail' });
  hasKeys(made.body, ['id']);
  const id = made.body.id;
  let c = (await sync()).contacts.find(x => x.id === id);
  hasKeys(c, CONTACT, 'contacts[]');
  assert.deepEqual([c.name, c.email, c.phone, c.company, c.role, c.timeslot, c.notes, c.hue, c.shared_all, c.created_by],
    ['Paolo Rossi', 'paolo@example.com', '+39 000 000', 'Example Srl', 'buyer', 'mornings', 'prefers mail', null, 0, srv.user.id]);
  assert.ok(isIso(c.created_at));
  assert.ok(!(await sync(anna)).contacts.some(x => x.id === id));

  isError(await srv.json('POST', '/contacts', { phone: '123' }), 400, 'A name or an email is needed');
  isError(await srv.json('POST', '/contacts', { email: 'not an email' }), 400, 'Invalid email');
  assert.ok((await srv.json('POST', '/contacts', { email: 'only@example.com' })).body.id);

  assert.equal((await srv.json('PATCH', `/contacts/${id}`, { role: 'head of purchasing', hue: 120 })).status, 204);
  c = (await sync()).contacts.find(x => x.id === id);
  assert.deepEqual([c.role, c.hue, c.name], ['head of purchasing', 120, 'Paolo Rossi']);
  isError(await srv.json('PATCH', `/contacts/${id}`, { hue: 360 }), 400, 'Invalid colour');
  isError(await srv.json('PATCH', `/contacts/${id}`, { name: 'x' }, { cookie: anna.cookie }), 404, 'Contact not found');

  // >name in a mail becomes the contact's email.
  const mail = (await srv.json('POST', '/entries', { text: 'm: about the order >Paolo' })).body.id;
  assert.equal((await srv.json('GET', `/entries/${mail}`)).body.contact, 'paolo@example.com');
  // The contact's backlinks: the mails to their address.
  assert.deepEqual((await srv.json('GET', `/backlinks/contatto/${id}`)).body.map(e => e.id), [mail]);

  assert.equal((await srv.json('DELETE', `/contacts/${id}`)).status, 204);
  assert.ok(!(await sync()).contacts.some(x => x.id === id));
  isError(await srv.json('DELETE', `/contacts/${id}`), 404, 'Contact not found');
  assert.ok((await srv.json('GET', '/trash')).body.contacts.some(x => x.id === id));
});

test('feedback: sent by anyone with screenshots, seen by whoever runs the instance', async () => {
  const sent = await srv.json('POST', '/feedback', { text: 'the bell does not ring', page: '#/agenda', version: '0.0.0-test', client: 'test-browser' }, { cookie: anna.cookie });
  hasKeys(sent.body, ['id']);
  isError(await srv.json('POST', '/feedback', { text: ' ' }, { cookie: anna.cookie }), 400, 'Write what happened');
  const png = Buffer.from('89504e470d0a1a0a0000000d49484452', 'hex');
  const file = await srv.json('POST', `/feedback/${sent.body.id}/files?name=bell.png`, undefined, { cookie: anna.cookie, raw: png, type: 'image/png' });
  hasKeys(file.body, ['id']);
  isError(await srv.json('POST', `/feedback/${sent.body.id}/files?name=x.txt`, undefined, { cookie: anna.cookie, raw: 'x', type: 'text/plain' }), 400, 'Images only (PNG, JPEG, GIF, WebP)');
  isError(await srv.json('POST', `/feedback/${sent.body.id}/files?name=y.png`, undefined, { raw: png, type: 'image/png' }), 403, 'You cannot add files to this feedback');
  // At most 6 images per feedback.
  for (let i = 2; i <= 6; i++) await srv.json('POST', `/feedback/${sent.body.id}/files?name=more-${i}.png`, undefined, { cookie: anna.cookie, raw: png, type: 'image/png' });
  isError(await srv.json('POST', `/feedback/${sent.body.id}/files?name=seventh.png`, undefined, { cookie: anna.cookie, raw: png, type: 'image/png' }), 400, 'At most 6 images');

  assert.equal((await sync()).feedbackOpen, 1);
  const list = (await srv.json('GET', '/feedback')).body;
  const f = list.find(x => x.id === sent.body.id);
  hasKeys(f, ['client', 'created_at', 'files', 'id', 'page', 'resolved_at', 'status', 'text', 'user_id', 'user_name', 'username', 'version', 'workspace_id'], 'feedback[]');
  assert.deepEqual([f.text, f.page, f.version, f.client, f.status, f.username, f.user_id], ['the bell does not ring', '#/agenda', '0.0.0-test', 'test-browser', 'open', 'anna', anna.id]);
  assert.equal(f.files.length, 6);
  assert.deepEqual([f.files[0].id, f.files[0].name, f.files[0].mime, f.files[0].size], [file.body.id, 'bell.png', 'image/png', png.length]);
  for (const x of f.files) hasKeys(x, ['id', 'mime', 'name', 'size'], 'feedback files[]');
  const img = await srv.call('GET', `/feedback/files/${file.body.id}`, undefined, { cookie: anna.cookie }); // its author sees it too
  assert.equal(img.headers.get('content-type'), 'image/png');
  assert.deepEqual(Buffer.from(await img.arrayBuffer()), png);
  isError(await srv.json('GET', '/feedback', undefined, { cookie: anna.cookie }), 403, 'Only whoever runs the instance sees feedback');

  assert.equal((await srv.json('PATCH', `/feedback/${f.id}`, { status: 'done' })).status, 204);
  assert.deepEqual((await srv.json('GET', '/feedback')).body, []);
  const done = (await srv.json('GET', '/feedback?status=all')).body.find(x => x.id === f.id);
  assert.equal(done.status, 'done');
  assert.ok(isIso(done.resolved_at));
  isError(await srv.json('PATCH', '/feedback/999999', { status: 'done' }), 404, 'Feedback not found');
});

test('tour: "later" is remembered; the demo workspace made, then deleted', async () => {
  assert.equal((await sync(anna)).onboarded, false);
  assert.equal((await srv.json('POST', '/tour/seen', undefined, { cookie: anna.cookie })).status, 204);
  assert.equal((await sync(anna)).onboarded, true);

  const start = await srv.json('POST', '/tour/start');
  hasKeys(start.body, ['ids', 'workspace_id'], 'tour start');
  hasKeys(start.body.ids, ['entry', 'model', 'pdf', 'thread'], 'tour ids');
  assert.ok(Object.values(start.body.ids).every(v => typeof v === 'number'));
  const s = await sync();
  assert.equal(s.tourWs, start.body.workspace_id);
  assert.ok(s.workspaces.some(w => w.id === start.body.workspace_id && w.tour === 1));
  // Again: the same workspace.
  assert.equal((await srv.json('POST', '/tour/start')).body.workspace_id, start.body.workspace_id);
  assert.equal((await srv.json('POST', '/tour/end', { delete: true })).status, 204);
  const after = await sync();
  assert.equal(after.tourWs, null);
  assert.ok(!after.workspaces.some(w => w.id === start.body.workspace_id));
});

test('usage: the app says which section was opened', async () => {
  assert.equal((await srv.json('POST', '/usage', { page: 'magazzino' })).status, 204);
  isError(await srv.json('POST', '/usage', { page: 'Not/A/Page' }), 400, 'Invalid page');
  const me = (await srv.json('GET', '/admin/usage?days=1')).body.users.find(u => u.id === srv.user.id);
  assert.ok(me.areas.some(a => a.area === 'magazzino' && a.views >= 1));
});

test('backup and restore: the workspace\'s database downloaded, and put back', async () => {
  const keep = (await srv.json('POST', '/entries', { text: 'in the backup' })).body.id;
  const r = await srv.call('GET', '/admin/backup');
  assert.equal(r.status, 200);
  assert.equal(r.headers.get('content-type'), 'application/octet-stream');
  assert.match(r.headers.get('content-disposition'), /^attachment; filename="organizer-\d{4}-\d{2}-\d{2}-\d{2}-\d{2}\.db"$/);
  const db = Buffer.from(await r.arrayBuffer());
  assert.equal(db.subarray(0, 16).toString('latin1'), 'SQLite format 3\0'); // an SQLite database

  const lost = (await srv.json('POST', '/entries', { text: 'after the backup' })).body.id;
  isError(await srv.json('POST', '/admin/restore', undefined, { raw: 'not a database at all, really', type: 'application/octet-stream' }), 400, 'The file is not an SQLite database');
  isError(await srv.json('POST', '/admin/restore', undefined, { cookie: anna.cookie, raw: db }), 403, 'Workspace admins only');
  const restored = await srv.json('POST', '/admin/restore', undefined, { raw: db });
  assert.equal(restored.status, 200);
  hasKeys(restored.body, ['missing', 'safetyCopy', 'users'], 'restore');
  assert.equal(restored.body.users, 2); // the workspace's members
  assert.equal(restored.body.missing, 0); // no document without its file
  assert.match(restored.body.safetyCopy, /^pre-restore-ws\d+-.+\.db$/);
  const ids = (await sync()).entries.map(e => e.id);
  assert.ok(ids.includes(keep) && !ids.includes(lost));
  // The sessions are not in the backup: still logged in, both.
  assert.equal((await srv.json('GET', '/sync', undefined, { cookie: anna.cookie })).status, 200);
});

test('connected folders, the server\'s side: registered by the computer, renamed, shared, offline, disconnected', async () => {
  const token = await srv.token('lab-pc');
  const made = await srv.json('POST', '/folders', { name: 'Archive', host: 'lab-pc', write: true }, { token });
  assert.deepEqual(Object.keys(made.body).sort(), ['id', 'name']);
  const id = made.body.id;
  // The same name again from the same computer: the same folder (it comes back with its links); from another: 409.
  assert.equal((await srv.json('POST', '/folders', { name: 'archive', host: 'lab-pc', write: false }, { token })).body.id, id);
  isError(await srv.json('POST', '/folders', { name: 'Archive', host: 'other-pc' }, { token }), 409, 'You already have a folder with this name, on lab-pc: choose another name');

  const list = (await srv.json('GET', '/folders')).body;
  assert.deepEqual(list.map(f => [f.id, f.name, f.host, f.can_write, f.online, f.created_by]), [[id, 'archive', 'lab-pc', 0, false, srv.user.id]]);
  for (const f of list) hasKeys(f, ['can_write', 'created_at', 'created_by', 'host', 'id', 'name', 'online', 'shared_all'], 'folders[]');
  // Not connected now: 409 with the reason.
  isError(await srv.json('GET', `/folders/${id}/ls?path=`), 409, serverBin ? 'The folder is not connected now: lab-pc must be on, with the Organizer desktop app or org running' : 'The folder is not connected now: lab-pc must be on, with org running');

  assert.equal((await srv.json('PATCH', `/folders/${id}`, { name: 'Lab archive' })).status, 204);
  assert.equal((await srv.json('GET', '/folders')).body[0].name, 'Lab archive');
  const other = (await srv.json('POST', '/folders', { name: 'Scans', host: 'lab-pc' }, { token })).body.id;
  isError(await srv.json('PATCH', `/folders/${other}`, { name: 'lab ARCHIVE' }), 409, 'You already have a folder with this name');

  // Private until shared; only whoever connected it renames, shares, disconnects.
  isError(await srv.json('PATCH', `/folders/${id}`, { name: 'x' }, { cookie: anna.cookie }), 404, 'Folder not found');
  assert.equal((await srv.json('PUT', `/shares/folder/${id}`, { users: [anna.id] })).status, 204);
  assert.deepEqual((await srv.json('GET', '/folders', undefined, { cookie: anna.cookie })).body.map(f => f.id), [id]);
  isError(await srv.json('PATCH', `/folders/${id}`, { name: 'x' }, { cookie: anna.cookie }), 403, 'Only whoever connected the folder can do this');
  assert.equal((await srv.json('DELETE', `/folders/${id}`)).status, 204);
  assert.deepEqual((await srv.json('GET', '/folders', undefined, { cookie: anna.cookie })).body, []);
  isError(await srv.json('DELETE', `/folders/${id}`), 404, 'Folder not found');
});

test('link documents: the PDF downloaded by the server; a page instead of a PDF refused', async () => {
  const item = (await srv.json('POST', '/items', { code: 'RMT-001' })).body.id;
  const pdf = (await srv.json('POST', `/items/${item}/docs`, { url: `${site.url}/sheet.pdf`, kind: 'datasheet' })).body.id;
  const r = await srv.call('GET', `/docs/${pdf}/remote`);
  assert.equal(r.status, 200);
  assert.equal(r.headers.get('content-type'), 'application/pdf');
  assert.equal(await r.text(), '%PDF-1.4 the datasheet');
  const page = (await srv.json('POST', `/items/${item}/docs`, { url: `${site.url}/login`, kind: 'datasheet' })).body.id;
  isError(await srv.json('GET', `/docs/${page}/remote`), 415, 'The link does not return a PDF (the site may show a page or an anti-bot protection)');
  const file = (await srv.json('POST', `/items/${item}/docs?name=a.bin`, undefined, { raw: 'x' })).body.id;
  isError(await srv.json('GET', `/docs/${file}/remote`), 404, 'Document not found'); // not a link
});

test('bots: an approval given up by the agent, a scheduled task changed', { skip: nodeOnly }, async () => {
  const made = (await srv.json('POST', '/admin/bots', { username: 'helper', name: 'Helper' })).body;
  const bot = made.bot.id;
  const as = { token: made.token };
  // The agent asks, then stops waiting: the request goes.
  const ask = await srv.json('POST', '/bots/approvals', { what: 'org rm 12', key: 'org rm', for: srv.user.id }, as);
  hasKeys(ask.body, ['id']);
  assert.ok((await sync()).botApprovals.some(a => a.id === ask.body.id));
  assert.equal((await srv.json('DELETE', `/bots/approvals/${ask.body.id}`, undefined, as)).status, 204);
  assert.ok(!(await sync()).botApprovals.some(a => a.id === ask.body.id));
  isError(await srv.json('POST', `/bots/approvals/${ask.body.id}`, { decision: 'allow' }), 404, 'This request is no longer waiting');
  isError(await srv.json('POST', '/bots/approvals', { what: 'x' }), 403, 'Only bots');

  // A task: daily at a time, then every N minutes, switched off.
  const task = await srv.json('POST', `/admin/bots/${bot}/tasks`, { title: 'Morning report', prompt: 'What is due today?', kind: 'daily', at: '8:30', days: '12345' });
  hasKeys(task.body, ['id']);
  const tasks = () => srv.json('GET', '/admin/bots').then(r => r.body.find(b => b.id === bot).tasks);
  let t = (await tasks())[0];
  hasKeys(t, ['active', 'at', 'bot_id', 'channel_id', 'created_at', 'created_by', 'days', 'every', 'id', 'kind', 'last_run_at', 'last_status', 'prompt',
    'run_now', 'title', 'updated_at'], 'tasks[]');
  assert.deepEqual([t.title, t.kind, t.at, t.days, t.every, t.active], ['Morning report', 'daily', '08:30', '12345', null, 1]);
  assert.equal((await srv.json('PATCH', `/admin/bot-tasks/${t.id}`, { kind: 'every', every: 60, active: false, title: 'Hourly check' })).status, 204);
  t = (await tasks())[0];
  assert.deepEqual([t.title, t.kind, t.every, t.active], ['Hourly check', 'every', 60, 0]);
  isError(await srv.json('PATCH', `/admin/bot-tasks/${t.id}`, { every: 2 }), 400, 'Every: from 5 minutes to 31 days');
  isError(await srv.json('PATCH', `/admin/bot-tasks/${t.id}`, { at: '25:00' }), 400, 'The time is HH:MM');
  isError(await srv.json('PATCH', '/admin/bot-tasks/999999', { title: 'x' }), 404, 'Task not found');
  // The bot reads its tasks (a task without a channel reports in the private chat with who made it).
  const mine = (await srv.json('GET', '/bots/tasks', undefined, as)).body;
  assert.equal(mine[0].direct, true);
  assert.equal(typeof mine[0].channel_id, 'number');
});
