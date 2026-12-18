// The inventory's history (server/history.js) through a real server: every change kept with its author, edits of the
// same field merged, new revisions of a document, versions, releases frozen with their files, trees in projects.
// Also the bots' scheduled tasks and the private chats, and the schedule of cli/lib/schedule.js.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import net from 'node:net';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { isDue, nextRun, lastSlot } from '../cli/lib/schedule.js';
import { mayCall } from '../cli/lib/cmd-agent.js';

const root = path.resolve(import.meta.dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-history-test-'));
let server;
let url;
let cookie;

const freePort = () => new Promise(resolve => {
  const s = net.createServer().listen(0, '127.0.0.1', () => { const { port } = s.address(); s.close(() => resolve(port)); });
});

async function req(method, p, body, { token, as = cookie, raw } = {}) {
  const headers = { 'X-Requested-With': 'organizer' };
  if (token) headers.Authorization = `Bearer ${token}`;
  else headers.Cookie = as;
  if (raw === undefined) headers['Content-Type'] = 'application/json';
  else headers['Content-Type'] = 'text/plain';
  const r = await fetch(`${url}/api${p}`, { method, headers, body: raw ?? (body && JSON.stringify(body)) });
  const type = r.headers.get('content-type') || '';
  const text = type.includes('json') ? await r.text() : null;
  return { status: r.status, body: text ? JSON.parse(text) : null, res: r };
}
const file = async p => (await fetch(`${url}/api${p}`, { headers: { Cookie: cookie } })).text();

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

const history = async id => (await req('GET', `/items/${id}/history`)).body;
const kinds = h => h.changes.map(c => (c.k === 'field' ? `field:${c.f}` : c.k));

test('history: every change with its author; edits of one field merged; revisions keep the old file', async () => {
  const board = (await req('POST', '/items', { code: 'SCH-042', name: 'Motor board' })).body.id;
  let h = await history(board);
  assert.equal(h.history.length, 1);
  assert.deepEqual(kinds(h.history[0]), ['start']);

  // Same field twice in a row: one change, from the first value to the last; back to how it was: gone.
  await req('PATCH', `/items/${board}`, { name: 'Motor board A' });
  await req('PATCH', `/items/${board}`, { name: 'Motor board B' });
  h = await history(board);
  assert.equal(h.history.length, 2);
  assert.deepEqual(h.history[1].changes, [{ k: 'field', f: 'name', from: 'Motor board', to: 'Motor board B' }]);
  await req('PATCH', `/items/${board}`, { name: 'Motor board' });
  assert.equal((await history(board)).history.length, 1);

  // Components, alternative codes, documents: each its own point; nothing when nothing changes.
  await req('PATCH', `/items/${board}`, { qty: 4, location: 'Shelf B2' });
  await req('POST', `/items/${board}/children`, { code: 'CAB-JTAG' });
  await req('POST', `/items/${board}/aliases`, { code: 'MB-1' });
  await req('PATCH', `/items/${board}`, { qty: 4 });
  const doc = (await req('POST', `/items/${board}/docs?name=fw_1.0.txt&kind=firmware&version=1.0`, null, { raw: 'firmware one' })).body.id;
  h = await history(board);
  assert.deepEqual(h.history.slice(1).map(kinds), [['field:location', 'field:qty'], ['child+'], ['alias+'], ['field:firmware', 'doc+']]);

  // A new revision: the same document, another file; the item's firmware follows; the old file is still there.
  assert.equal((await req('POST', `/docs/${doc}/file?name=fw_1.1.txt&version=1.1`, null, { raw: 'firmware two' })).status, 200);
  h = await history(board);
  const last = h.history.at(-1);
  assert.deepEqual(kinds(last), ['field:firmware', 'docfile']);
  assert.equal(await file(`/docs/${doc}/file`), 'firmware two');
  const before = h.history.at(-2).id;
  assert.equal(await file(`/items/${board}/history/${before}/docs/${doc}/file`), 'firmware one');
  const point = (await req('GET', `/items/${board}/history/${before}`)).body;
  assert.equal(point.snapshot.firmware, '1.0');
  assert.equal(point.snapshot.children[0].code, 'CAB-JTAG');

  // Who: the person of the request.
  assert.ok(h.history.every(x => x.user_id === h.history[0].user_id));
});

test('versions: named points in major.minor.patch, the next one by the kind of change', async () => {
  const sync = (await req('GET', '/sync')).body;
  const board = sync.items.find(i => i.code === 'SCH-042');
  const v1 = (await req('POST', `/items/${board.id}/versions`, {})).body;
  assert.equal(v1.tag, '1.0.0');
  assert.equal((await req('POST', `/items/${board.id}/versions`, { tag: '1.0.0' })).status, 409);
  await req('PATCH', `/items/${board.id}`, { location: 'Shelf B1' });
  const v2 = (await req('POST', `/items/${board.id}/versions`, { note: 'moved' })).body;
  assert.equal(v2.tag, '1.1.0'); // minor by default
  assert.ok(v2.history_id > v1.history_id);
  const s2 = (await req('GET', '/sync')).body;
  assert.equal(s2.items.find(i => i.id === board.id).head, v2.history_id); // no changes since 1.1.0
  assert.equal((await req('POST', `/items/${board.id}/versions`, { tag: 'bad tag!' })).status, 400);
});

test('notes on the changes: written afterwards, and a change with a note is not merged with the next one', async () => {
  const id = (await req('POST', '/items', { code: 'SCH-079', name: 'Fan board' })).body.id;
  await req('PATCH', `/items/${id}`, { location: 'Shelf C1' });
  let h = (await req('GET', `/items/${id}/history`)).body.history;
  const pt = h.at(-1);
  assert.equal(pt.note, '');
  assert.equal((await req('PATCH', `/items/${id}/history/${pt.id}`, { note: '  moved for the EMC test ' })).body.note, 'moved for the EMC test');
  assert.equal((await req('PATCH', `/items/${id}/history/99999`, { note: 'x' })).status, 404);
  await req('PATCH', `/items/${id}`, { location: 'Shelf C2' }); // same field, same person, within 3 minutes
  h = (await req('GET', `/items/${id}/history`)).body.history;
  assert.equal(h.length, 3);
  assert.deepEqual(h.map(p => p.note), ['', 'moved for the EMC test', '']);
  assert.equal((await req('GET', `/items/${id}/history/${pt.id}`)).body.note, 'moved for the EMC test');
});

test('new revisions: the item\'s firmware is the file just uploaded, also on an older document', async () => {
  const id = (await req('POST', '/items', { code: 'SCH-078', name: 'Relay board' })).body.id;
  const fw = async () => (await req('GET', '/sync')).body.items.find(i => i.id === id).firmware;
  const a = (await req('POST', `/items/${id}/docs?name=fw_1.0.txt&kind=firmware&version=1.0`, null, { raw: 'one' })).body.id;
  const b = (await req('POST', `/items/${id}/docs?name=fw_0.9.txt&kind=firmware&version=0.9`, null, { raw: 'old' })).body.id;
  await req('POST', `/docs/${a}/file?name=fw_1.1.txt&version=1.1`, null, { raw: 'two' });
  assert.equal(await fw(), '1.1');
  await req('POST', `/docs/${b}/file?name=fw_0.9.1.txt&version=0.9.1`, null, { raw: 'old fix' });
  assert.equal(await fw(), '0.9.1');
  const docs = (await req('GET', '/sync')).body.docs.filter(d => d.item_id === id);
  assert.equal(docs.length, 2); // the same two documents, with their new files
});

test('versions: the next name follows the highest one of the item', async () => {
  const id = (await req('POST', '/items', { code: 'SCH-077', name: 'Probe' })).body.id;
  const tag = async body => (await req('POST', `/items/${id}/versions`, body)).body.tag;
  assert.equal(await tag({ bump: 'major' }), '1.0.0'); // the first one is always 1.0.0
  assert.equal(await tag({ bump: 'patch' }), '1.0.1');
  assert.equal(await tag({ tag: 'rev-B' }), 'rev-B'); // a name by hand does not count
  assert.equal(await tag({ bump: 'major' }), '2.0.0');
  assert.equal(await tag({ tag: 'v3' }), 'v3'); // v3 = 3.0.0, its "v" stays
  assert.equal(await tag({}), 'v3.1.0');
  assert.equal(await tag({ bump: 'patch' }), 'v3.1.1');
  assert.equal(await tag({ bump: 'nonsense' }), 'v3.2.0');
});

test('releases: a tree frozen at the versions chosen, its files downloadable as they were', async () => {
  const rover = (await req('POST', '/items', { code: 'PRD-ROVER', name: 'Rover' })).body.id;
  await req('POST', `/items/${rover}/children`, { code: 'SCH-042' });
  let D = (await req('GET', '/sync')).body;
  const board = D.items.find(i => i.code === 'SCH-042');
  const jtag = D.items.find(i => i.code === 'CAB-JTAG');
  const v1 = D.itemVersions.find(v => v.item_id === board.id && v.tag === '1.0.0');

  // The board at 1.0.0, the rest as it is now (versions made where needed).
  const r1 = (await req('POST', '/releases', { item_id: rover, name: 'Rover R1', pick: { [board.id]: v1.id } })).body.id;
  const rel = (await req('GET', `/releases/${r1}`)).body;
  assert.deepEqual(rel.items.map(x => [x.code, x.tag]).sort(), [['CAB-JTAG', '1.0.0'], ['PRD-ROVER', '1.0.0'], ['SCH-042', '1.0.0']]);
  assert.equal(rel.items.find(x => x.code === 'SCH-042').snapshot.location, 'Shelf B2'); // as it was in 1.0.0
  assert.equal(rel.items.find(x => x.code === 'SCH-042').changed, true); // it moved since
  assert.deepEqual(rel.links.sort(), [[board.id, jtag.id], [rover, board.id]].sort());
  assert.equal((await req('POST', '/releases', { item_id: rover, name: 'X', pick: { [board.id]: 99999 } })).status, 400);

  // A release again without changes reuses the versions; the version in a release cannot go.
  const r2 = (await req('POST', '/releases', { item_id: rover, name: 'Rover R2' })).body.id;
  D = (await req('GET', '/sync')).body;
  assert.deepEqual(D.releaseItems.filter(x => x.release_id === r2).map(x => x.tag).sort(), ['1.0.0', '1.0.0', '1.1.0']);
  assert.equal((await req('DELETE', `/item-versions/${v1.id}`)).status, 409);

  // The .zip: release.txt and the board's file as it was released.
  const zip = await (await fetch(`${url}/api/releases/${r1}/files.zip`, { headers: { Cookie: cookie } })).arrayBuffer();
  const text = Buffer.from(zip).toString('latin1');
  assert.match(text, /release\.txt/);
  assert.match(text, /SCH-042 1\.0\.0\/fw_1\.1\.txt|SCH-042 1\.0\.0\/fw_1\.0\.txt/);

  // Deleted document, trash emptied: the file stays, because the history and the releases name it.
  const doc = D.docs.find(d => d.item_id === board.id);
  await req('DELETE', `/docs/${doc.id}`);
  assert.equal((await req('DELETE', `/trash/doc/${doc.id}`)).status, 204);
  const firstPoint = (await history(board.id)).history.find(x => x.changes.some(c => c.k === 'doc+')).id;
  assert.equal(await file(`/items/${board.id}/history/${firstPoint}/docs/${doc.id}/file`), 'firmware one');
  assert.equal(await file(`/releases/${r2}/items/${board.id}/docs/${doc.id}/file`), 'firmware two');
});

test('projects: whole trees, and the activity of their items', async () => {
  const p = (await req('POST', '/projects', { name: 'Rover' })).body.id;
  assert.equal((await req('POST', `/projects/${p}/trees`, { code: 'NOPE' })).status, 404);
  await req('POST', `/projects/${p}/trees`, { code: 'PRD-ROVER' });
  const D = (await req('GET', '/sync')).body;
  assert.equal(D.projectTrees.length, 1);
  const act = (await req('GET', `/projects/${p}/activity`)).body;
  assert.equal(new Set(act.items).size, 3); // rover, board, cable
  assert.ok(act.history.length > 3);
  assert.ok(act.history[0].id > act.history.at(-1).id); // newest first
});

test('bots: who may call them, scheduled tasks, private chats', async () => {
  const made = (await req('POST', '/admin/bots', { username: 'claude', name: 'Claude' })).body;
  const bot = made.bot.id;
  const token = made.token;
  let b = (await req('GET', '/admin/bots')).body.find(x => x.id === bot);
  assert.deepEqual(b.conf.callers, []); // a new bot: only its owner
  assert.equal((await req('PATCH', `/admin/bots/${bot}`, { callers: 'all' })).status, 204);
  b = (await req('GET', '/admin/bots')).body.find(x => x.id === bot);
  assert.equal(b.conf.callers, 'all');
  const me = (await req('GET', '/me')).body.user;
  assert.equal(mayCall({ callers: [] }, { owner_id: me.id }, { id: me.id }), true);
  assert.equal(mayCall({ callers: [] }, { owner_id: me.id }, { id: 999 }), false);
  assert.equal(mayCall({ callers: [999] }, { owner_id: me.id }, { id: 999 }), true);

  // Tasks: checked, listed with the bot, read by its agent; without a channel, the private chat with whoever made it.
  assert.equal((await req('POST', `/admin/bots/${bot}/tasks`, { title: 'x', prompt: 'y', kind: 'every', every: 1 })).status, 400);
  assert.equal((await req('POST', `/admin/bots/${bot}/tasks`, { title: 'x', prompt: 'y', kind: 'daily', at: '25:00' })).status, 400);
  const t = (await req('POST', `/admin/bots/${bot}/tasks`, { title: 'Morning', prompt: 'the todos of today', kind: 'daily', at: '8:30', days: '15x' })).body.id;
  const mine = (await req('GET', '/bots/tasks', null, { token })).body;
  assert.equal(mine.length, 1);
  assert.deepEqual([mine[0].at, mine[0].days, mine[0].direct], ['08:30', '15', true]);
  const D = (await req('GET', '/sync')).body;
  const dm = D.chatChannels.find(c => c.id === mine[0].channel_id);
  assert.equal(dm.direct, 1);
  assert.deepEqual(dm.members.map(m => m.user_id).sort(), [me.id, bot].sort());

  // Run now, then the agent says how it went.
  await req('POST', `/admin/bot-tasks/${t}/run`);
  let x = (await req('GET', '/bots/tasks', null, { token })).body[0];
  assert.ok(x.run_now && isDue(x));
  await req('POST', `/bots/tasks/${t}/ran`, { status: 'running' }, { token });
  x = (await req('GET', '/bots/tasks', null, { token })).body[0];
  assert.equal(x.run_now, null);
  assert.equal(isDue(x), false); // running
  await req('POST', `/bots/tasks/${t}/ran`, { status: 'ok' }, { token });
  assert.equal((await req('GET', '/admin/bots')).body.find(y => y.id === bot).tasks[0].last_status, 'ok');

  // Private chats: the same one again; with somebody else's bot or oneself, no.
  assert.equal((await req('POST', '/chat/direct', { user_id: bot })).body.id, dm.id);
  assert.equal((await req('POST', '/chat/direct', { user_id: me.id })).status, 400);
  assert.equal((await req('POST', '/chat/direct', { user_id: me.id }, { token })).body.id, dm.id); // the bot, with its owner
  assert.equal((await req('POST', '/chat', { channel: dm.name, text: 'done' }, { token })).status, 200);
  // A link written with the CLI's name of a conversation (t206) is stored as the app's ([[mail:206]]).
  await req('POST', '/chat', { channel: dm.name, text: 'see [[mail:t206]] and [[voce:3]]' }, { token });
  const said = (await req('GET', `/chat?channel=${dm.id}`)).body.at(-1).text;
  assert.equal(said, 'see [[mail:206]] and [[voce:3]]');
  await req('DELETE', `/admin/bot-tasks/${t}`);
  assert.equal((await req('GET', '/bots/tasks', null, { token })).body.length, 0);
});

test('schedule: every N minutes from the last run, daily at a time on some days, missed runs not made up', () => {
  const at = s => new Date(s);
  const every = { kind: 'every', every: 60, active: 1, created_at: at('2026-12-14T08:00:00').toISOString() };
  assert.equal(isDue(every, at('2026-12-14T08:30:00')), false);
  assert.equal(isDue(every, at('2026-12-14T09:00:00')), true);
  assert.equal(isDue({ ...every, last_run_at: at('2026-12-14T09:10:00').toISOString() }, at('2026-12-14T10:00:00')), false);
  assert.equal(nextRun({ ...every, last_run_at: at('2026-12-14T09:10:00').toISOString() }, at('2026-12-14T09:20:00')).getTime(), at('2026-12-14T10:10:00').getTime());
  assert.equal(isDue({ ...every, active: 0 }, at('2026-12-14T12:00:00')), false);

  // Monday to Friday at 08:30 (14 December 2026 is a Monday).
  const daily = { kind: 'daily', at: '08:30', days: '12345', active: 1, created_at: at('2026-12-13T10:00:00').toISOString() };
  assert.equal(isDue(daily, at('2026-12-14T08:29:00')), false);
  assert.equal(isDue(daily, at('2026-12-14T08:31:00')), true);
  assert.equal(isDue({ ...daily, last_run_at: at('2026-12-14T08:31:00').toISOString() }, at('2026-12-14T09:00:00')), false);
  assert.equal(isDue(daily, at('2026-12-14T10:00:00')), false); // missed by more than an hour: waits for tomorrow
  assert.equal(nextRun(daily, at('2026-12-18T09:00:00')).getTime(), at('2026-12-21T08:30:00').getTime()); // Friday → Monday
  assert.equal(lastSlot(daily, at('2026-12-20T12:00:00')).getTime(), at('2026-12-18T08:30:00').getTime()); // Sunday → Friday
  assert.equal(nextRun({ ...daily, active: 0 }), null);
  // Run now also for a task switched off.
  assert.equal(isDue({ ...daily, active: 0, run_now: at('2026-12-14T11:00:00').toISOString() }, at('2026-12-14T11:00:10')), true);
});

test('the app shows the next run with the same schedule as the agent', () => {
  const body = f => fs.readFileSync(path.join(root, f), 'utf8').split('\n').filter(l => !l.startsWith('//')).join('\n');
  assert.equal(body('public/js/schedule.js'), body('cli/lib/schedule.js'));
});
