// Contract: entries (todos, mails, notes). Created from the quick-bar text, which the server interprets (#CODE @project
// !date +person ++person +all >contact ^ID t: m: n:), changed, done, with updates, projects, dependencies, offline
// creation (client_id), the archive, the links between things ([[kind:ID]], /api/refs, backlinks). See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, hasKeys, isError, isIso } from './helpers/server.js';

let srv;
let anna;
let marco;
const TODAY = '2026-10-27'; // a Tuesday: the relative dates below count from it

const ENTRY = ['archived_at', 'assignee_id', 'awaiting_reply', 'client_id', 'contact', 'created_at', 'created_by', 'deleted_at', 'deleted_by',
  'done_at', 'due', 'eventually', 'id', 'kind', 'mail_cc', 'mail_subject', 'mail_thread', 'notes', 'parent_id', 'pinned', 'private',
  'project_id', 'reply_to', 'shared_all', 'thread_id', 'title', 'updated_at'];
const LINKED = ['done_at', 'due', 'id', 'kind', 'title']; // after / then of GET /api/entries/:id
const BACKLINK = ['awaiting_reply', 'contact', 'done_at', 'due', 'id', 'kind', 'mail_subject', 'parent_id', 'project_id', 'title', 'updated_at'];

const add = async (text, extra = {}, opts) => {
  const r = await srv.json('POST', '/entries', { text, today: TODAY, ...extra }, opts);
  assert.equal(r.status, 200, `${text}: ${JSON.stringify(r.body)}`);
  hasKeys(r.body, ['id'], 'created entry');
  return r.body.id;
};
const get = async (id, opts) => (await srv.json('GET', `/entries/${id}`, undefined, opts)).body;
const sync = async opts => (await srv.json('GET', '/sync', undefined, opts)).body;

before(async () => {
  srv = await startServer();
  anna = await srv.addUser('anna');
  marco = await srv.addUser('marco');
  await srv.json('POST', '/contacts', { name: 'Paolo Buyer', email: 'paolo@example.com' });
});

after(() => srv?.stop());

test('quick bar: #CODE, @project, !date, +person, ++person, all out of the title but #CODE', async () => {
  const id = await add('flash fw 2.3.1 #SCH-042 @rover !2026-11-25 +anna ++marco');
  const e = await get(id);
  hasKeys(e, [...ENTRY, 'after', 'attachments', 'items', 'logs', 'projects', 'subtasks', 'then'], 'GET /entries/:id');
  assert.equal(e.title, 'flash fw 2.3.1 #SCH-042');
  assert.equal(e.kind, 'todo');
  assert.equal(e.due, '2026-11-25');
  assert.equal(e.assignee_id, marco.id); // ++marco: shared and assigned
  assert.equal(e.created_by, srv.user.id);
  assert.deepEqual([e.done_at, e.pinned, e.eventually, e.shared_all, e.notes], [null, 0, 0, 0, '']);
  assert.ok(isIso(e.created_at) && isIso(e.updated_at));
  // @rover did not exist: created, private to fede, main project of the entry.
  assert.deepEqual(e.projects.map(p => [p.tag, p.name]), [['rover', 'rover']]);
  for (const p of e.projects) hasKeys(p, ['id', 'name', 'tag'], 'projects[]');
  assert.equal(e.project_id, e.projects[0].id);
  // #SCH-042 did not exist: created in the inventory, linked.
  assert.deepEqual(e.items.map(i => i.code), ['SCH-042']);
  for (const i of e.items) hasKeys(i, ['code', 'id', 'name'], 'items[]');
  assert.deepEqual([e.logs, e.subtasks, e.after, e.then, e.attachments], [[], [], [], [], []]);
  // Shared with anna (+) and marco (++): both see it, with the shares listed.
  const s = await sync();
  assert.deepEqual(s.shares.filter(x => x.kind === 'entry' && x.obj_id === id).map(x => x.user_id).sort(), [anna.id, marco.id].sort());
  assert.ok((await sync({ cookie: anna.cookie })).entries.some(x => x.id === id));
  assert.equal((await get(id, { cookie: marco.cookie })).id, id);
  // They are told: shared with anna, assigned to marco.
  const told = async who => (await srv.json('GET', '/notifications', undefined, { cookie: who.cookie })).body.find(n => n.url === `#/v/${id}`);
  assert.equal((await told(anna)).title, 'fede shared a todo with you');
  assert.equal((await told(marco)).title, 'fede assigned you a todo');
});

test('quick bar: relative dates, kinds, recipients, everyone, eventually, unknown names, subtasks', async () => {
  assert.equal((await get(await add('call the supplier !fri'))).due, '2026-10-30');
  assert.equal((await get(await add('order parts !tomorrow'))).due, '2026-10-28');
  assert.equal((await get(await add('review !3d'))).due, '2026-10-30');
  assert.equal((await get(await add('stock check !25/11'))).due, '2026-11-25');
  // n: a journal note, its dates look back; m: a mail, >name becomes the contact's email.
  const note = await get(await add('n: met the supplier !mon'));
  assert.deepEqual([note.kind, note.due, note.title], ['note', '2026-10-26', 'met the supplier']);
  const mail = await get(await add('m: offer for the boards >Paolo'));
  assert.deepEqual([mail.kind, mail.contact, mail.title], ['mail', 'paolo@example.com', 'offer for the boards']);
  assert.equal(typeof mail.thread_id, 'number'); // every mail is in a conversation
  assert.equal((await get(await add('m: direct >someone@example.com'))).contact, 'someone@example.com');
  // The request's kind when the text has no prefix.
  assert.equal((await get(await add('just a thought', { kind: 'note' }))).kind, 'note');

  const all = await get(await add('team meeting +all'));
  assert.equal(all.shared_all, 1);
  assert.ok((await sync({ cookie: anna.cookie })).entries.some(x => x.id === all.id));
  const later = await get(await add('repaint the lab !eventually'));
  assert.deepEqual([later.eventually, later.due], [1, null]);
  // Names that are nobody stay in the title.
  assert.equal((await get(await add('ask +nobody about it'))).title, 'ask about it +nobody');

  // Subtasks: one level only (a subtask of a subtask goes under the top entry), a todo, the parent's project.
  const parent = await add('assemble rover @rover');
  const sub = await get(await add('mount wheels', { parent_id: parent }));
  assert.deepEqual([sub.parent_id, sub.kind, sub.project_id], [parent, 'todo', (await get(parent)).project_id]);
  assert.equal((await get(await add('tighten screws', { parent_id: sub.id }))).parent_id, parent);
  assert.deepEqual((await get(parent)).subtasks.map(x => x.title), ['mount wheels', 'tighten screws']);

  isError(await srv.json('POST', '/entries', { text: '   ' }), 400, 'Write at least a few words');
  isError(await srv.json('POST', '/entries', { text: '@rover !fri +anna' }), 400, 'Write at least a few words');
  isError(await srv.json('POST', '/entries', { text: 'under nothing', parent_id: 999999 }), 404, 'Entry not found');
});

test('patch: title tokens, due words, done, pinned, notes, kinds, archived notes only', async () => {
  const id = await add('flash the bootloader !2026-11-02');
  const patch = async b => srv.json('PATCH', `/entries/${id}`, { today: TODAY, ...b });

  // The title takes the quick-bar tokens: !fri moves the due date, and a postponement leaves a line in the history.
  assert.equal((await patch({ title: 'flash the bootloader v2 !fri' })).status, 204);
  let e = await get(id);
  assert.deepEqual([e.title, e.due], ['flash the bootloader v2', '2026-10-30']);
  assert.deepEqual(e.logs.map(l => [l.text, l.system]), [['due date 02/11 → 30/10', 1]]);
  for (const l of e.logs) hasKeys(l, ['created_at', 'entry_id', 'id', 'system', 'text', 'user_id'], 'logs[]');

  // due: a date, a quick-bar word, "no" or null, "eventually".
  await patch({ due: 'tomorrow' });
  assert.equal((await get(id)).due, '2026-10-28');
  await patch({ due: '2026-12-01' });
  assert.equal((await get(id)).due, '2026-12-01');
  await patch({ due: 'eventually' });
  e = await get(id);
  assert.deepEqual([e.due, e.eventually], [null, 1]);
  await patch({ due: null });
  e = await get(id);
  assert.deepEqual([e.due, e.eventually], [null, 0]);
  isError(await patch({ due: 'banana' }), 400, 'Invalid date');

  await patch({ notes: 'use the [[voce:1]] procedure', pinned: true });
  e = await get(id);
  assert.deepEqual([e.notes, e.pinned], ['use the [[voce:1]] procedure', 1]);
  await patch({ done: true });
  e = await get(id);
  assert.ok(isIso(e.done_at));
  await patch({ done: false });
  assert.equal((await get(id)).done_at, null);

  isError(await patch({ title: '!fri' }), 400, 'The title cannot be empty');
  isError(await patch({ kind: 'task' }), 400, 'Invalid kind');
  isError(await patch({ archived: true }), 400, 'Only notes can be archived');
  // A note is archived and brought back.
  const note = await add('n: lab notes');
  assert.equal((await srv.json('PATCH', `/entries/${note}`, { archived: true })).status, 204);
  assert.ok(isIso((await get(note)).archived_at));
  await srv.json('PATCH', `/entries/${note}`, { archived: false });
  assert.equal((await get(note)).archived_at, null);

  // A mail marked done is sent: it awaits a reply until said otherwise ("reply received" in its history).
  const mail = await add('m: ask for the quote >paolo@example.com');
  await srv.json('PATCH', `/entries/${mail}`, { done: true });
  assert.equal((await get(mail)).awaiting_reply, 1);
  await srv.json('PATCH', `/entries/${mail}`, { awaiting: false });
  e = await get(mail);
  assert.equal(e.awaiting_reply, 0);
  assert.deepEqual(e.logs.map(l => [l.text, l.system]), [['reply received', 1]]);
  // Mail fields.
  await srv.json('PATCH', `/entries/${mail}`, { contact: 'a@example.com, b@example.com', mail_cc: 'c@example.com', mail_subject: 'Quote request' });
  e = await get(mail);
  assert.deepEqual([e.contact, e.mail_cc, e.mail_subject], ['a@example.com, b@example.com', 'c@example.com', 'Quote request']);

  isError(await srv.json('PATCH', '/entries/999999', { title: 'x' }), 404, 'Entry not found');
  // Someone who does not see it: not found.
  isError(await srv.json('PATCH', `/entries/${id}`, { title: 'x' }, { cookie: anna.cookie }), 404, 'Entry not found');
});

test('updates: a line in the history; !date and ++person in it change the entry; deleted by the author or an admin', async () => {
  const id = await add('find the reset loop +anna');
  assert.equal((await srv.json('POST', `/entries/${id}/log`, { text: 'it is the watchdog !tomorrow ++marco', today: TODAY })).status, 204);
  const e = await get(id);
  assert.equal(e.due, '2026-10-28');
  assert.equal(e.assignee_id, marco.id);
  assert.deepEqual(e.logs.map(l => [l.text, l.system, l.user_id]), [['it is the watchdog', 0, srv.user.id]]);
  isError(await srv.json('POST', `/entries/${id}/log`, { text: '  ' }), 400, 'Write something');

  // anna sees the entry and writes an update: fede (admin) can delete it, she cannot delete fede's.
  await srv.json('POST', `/entries/${id}/log`, { text: 'confirmed on the bench' }, { cookie: anna.cookie });
  const logs = (await get(id)).logs;
  const mine = logs.find(l => l.user_id === srv.user.id).id;
  const hers = logs.find(l => l.user_id === anna.id).id;
  isError(await srv.json('DELETE', `/logs/${mine}`, undefined, { cookie: anna.cookie }), 403, 'You can only delete your own updates');
  assert.equal((await srv.json('DELETE', `/logs/${hers}`)).status, 204);
  assert.equal((await srv.json('DELETE', `/logs/${mine}`)).status, 204);
  assert.deepEqual((await get(id)).logs, []);
  isError(await srv.json('DELETE', `/logs/${mine}`), 404, 'Update not found');
});

test('projects of an entry: the first is the main one; removing it promotes the next', async () => {
  const p = async tag => (await srv.json('POST', '/projects', { name: tag, tag })).body.id;
  const [a, b, c] = [await p('alpha'), await p('beta'), await p('gamma')];
  const id = await add('shared work');
  assert.equal((await srv.json('POST', `/entries/${id}/projects`, { project_id: a })).status, 204);
  await srv.json('POST', `/entries/${id}/projects`, { project_id: b });
  await srv.json('POST', `/entries/${id}/projects`, { project_id: c });
  assert.equal((await get(id)).project_id, a);
  assert.deepEqual((await sync()).entryProjects.filter(x => x.entry_id === id).map(x => x.project_id), [b, c]);
  assert.equal((await srv.json('DELETE', `/entries/${id}/projects/${a}`)).status, 204);
  assert.equal((await get(id)).project_id, b);
  assert.deepEqual((await sync()).entryProjects.filter(x => x.entry_id === id).map(x => x.project_id), [c]);
  await srv.json('DELETE', `/entries/${id}/projects/${c}`);
  assert.deepEqual((await sync()).entryProjects.filter(x => x.entry_id === id), []);
  isError(await srv.json('POST', `/entries/${id}/projects`, { project_id: 999999 }), 404, 'Project not found');
});

test('dependencies: waits for, waited by, no loops, not notes', async () => {
  const lands = await add('parts arrive');
  const build = await add(`build the bench ^${lands}`);
  const test2 = await add('test on the bench');
  assert.equal((await srv.json('POST', `/entries/${test2}/after`, { after_id: build })).status, 204);
  const b = await get(build);
  assert.deepEqual(b.after.map(x => x.id), [lands]);
  assert.deepEqual(b.then.map(x => x.id), [test2]);
  for (const x of [...b.after, ...b.then]) hasKeys(x, LINKED, 'after/then');
  assert.ok((await sync()).entryDeps.some(d => d.entry_id === build && d.after_id === lands));

  isError(await srv.json('POST', `/entries/${lands}/after`, { after_id: test2 }), 400, '"test on the bench" already waits for this entry: they would wait for each other');
  isError(await srv.json('POST', `/entries/${lands}/after`, { after_id: lands }), 400, 'An entry cannot wait for itself');
  const note = await add('n: a note');
  isError(await srv.json('POST', `/entries/${note}/after`, { after_id: lands }), 400, 'Only todos and mails can wait for each other');

  assert.equal((await srv.json('PUT', `/entries/${test2}/after`, { after_ids: [lands] })).status, 204);
  assert.deepEqual((await get(test2)).after.map(x => x.id), [lands]);
  assert.equal((await srv.json('DELETE', `/entries/${test2}/after/${lands}`)).status, 204);
  assert.deepEqual((await get(test2)).after, []);
  // Done: who waited only for it is told (here fede himself, so the assignee marco).
  const wait = await add(`calibrate ++marco ^${lands}`);
  await srv.json('PATCH', `/entries/${lands}`, { done: true });
  const n = (await srv.json('GET', '/notifications', undefined, { cookie: marco.cookie })).body.find(x => x.url === `#/v/${wait}`);
  assert.equal(n.title, 'fede completed "parts arrive": you can go on');
});

test('client_id: an entry sent twice (offline) is created once; a todo can arrive already done', async () => {
  const first = await srv.json('POST', '/entries', { text: 'written on the train', client_id: 'c-0001' });
  const again = await srv.json('POST', '/entries', { text: 'written on the train', client_id: 'c-0001' });
  assert.equal(again.body.id, first.body.id);
  assert.equal((await sync()).entries.filter(e => e.title === 'written on the train').length, 1);
  assert.equal((await get(first.body.id)).client_id, 'c-0001');
  // The same client_id of another person is another entry.
  const hers = await srv.json('POST', '/entries', { text: 'written on the train', client_id: 'c-0001' }, { cookie: anna.cookie });
  assert.notEqual(hers.body.id, first.body.id);
  // Done while offline, at its time.
  const done = await get(await add('fixed the cable', { done: '2026-10-27T08:30:00.000Z' }));
  assert.equal(done.done_at, '2026-10-27T08:30:00.000Z');
  assert.ok(isIso((await get(await add('fixed the plug', { done: true }))).done_at));
});

test('archive: done more than 30 days ago, out of /api/sync, searched by text', async () => {
  const old = await add('replaced the old fan', { done: '2025-01-10T10:00:00.000Z' });
  assert.ok(!(await sync()).entries.some(e => e.id === old));
  const r = await srv.json('GET', '/archive?q=old fan');
  assert.equal(r.status, 200);
  assert.deepEqual(r.body.map(e => e.id), [old]);
  for (const e of r.body) hasKeys(e, ENTRY, 'archive[]');
  assert.deepEqual((await srv.json('GET', '/archive?q=nothing-like-this')).body, []);
  // Still readable on its own.
  assert.equal((await get(old)).title, 'replaced the old fan');
  // Not someone else's.
  assert.deepEqual((await srv.json('GET', '/archive?q=old fan', undefined, { cookie: anna.cookie })).body, []);
});

test('links: [[kind:ID]] resolved by /api/refs (ok, hidden, gone) and backlinks', async () => {
  const proj = (await srv.json('POST', '/projects', { name: 'Links', tag: 'links' })).body.id;
  const target = await add('the target entry #LNK-001');
  const item = (await sync()).items.find(i => i.code === 'LNK-001').id;
  const gone = await add('to be deleted');
  await srv.json('DELETE', `/entries/${gone}`);
  const quoting = await add(`see [[voce:${target}]] and [[progetto:${proj}]] for #LNK-001`);

  const refs = await srv.json('POST', '/refs', { refs: [['voce', target], ['progetto', proj], ['voce', gone], ['voce', 999999], ['progetto', 999999]] });
  assert.equal(refs.status, 200);
  assert.deepEqual(refs.body, {
    [`voce:${target}`]: { status: 'ok', kind: 'todo', title: 'the target entry #LNK-001', done: false },
    [`progetto:${proj}`]: { status: 'ok' },
    [`voce:${gone}`]: { status: 'gone' },
    'voce:999999': { status: 'gone' },
    'progetto:999999': { status: 'gone' },
  });
  // To anna (not shared with her) they exist, nothing more.
  assert.deepEqual((await srv.json('POST', '/refs', { refs: [['voce', target], ['progetto', proj]] }, { cookie: anna.cookie })).body,
    { [`voce:${target}`]: { status: 'hidden' }, [`progetto:${proj}`]: { status: 'hidden' } });

  const back = await srv.json('GET', `/backlinks/voce/${target}`);
  assert.deepEqual(back.body.map(e => e.id), [quoting]);
  for (const e of back.body) hasKeys(e, BACKLINK, 'backlinks[]');
  assert.deepEqual((await srv.json('GET', `/backlinks/progetto/${proj}`)).body.map(e => e.id), [quoting]);
  // An item: the entries with #CODE.
  assert.deepEqual((await srv.json('GET', `/backlinks/articolo/${item}`)).body.map(e => e.id).sort(), [target, quoting].sort());
  assert.deepEqual((await srv.json('GET', `/backlinks/voce/${target}`, undefined, { cookie: anna.cookie })).body, []);
  isError(await srv.json('GET', `/backlinks/nothing/${target}`), 404, 'Unknown kind');
});

test('delete: to the trash with the subtasks; restored together', async () => {
  const id = await add('prepare the demo');
  const sub = await add('charge the batteries', { parent_id: id });
  assert.equal((await srv.json('DELETE', `/entries/${id}`)).status, 204);
  const s = await sync();
  assert.ok(!s.entries.some(e => e.id === id || e.id === sub));
  isError(await srv.json('GET', `/entries/${id}`), 404, 'Entry not found');
  const trash = (await srv.json('GET', '/trash')).body;
  assert.ok(trash.entries.some(e => e.id === id));
  assert.ok(!trash.entries.some(e => e.id === sub), 'a subtask deleted with its parent is not listed alone');
  assert.equal((await srv.json('POST', `/trash/entry/${id}/restore`)).status, 204);
  assert.deepEqual((await get(id)).subtasks.map(x => x.id), [sub]);
  isError(await srv.json('DELETE', `/entries/${id}`, undefined, { cookie: anna.cookie }), 404, 'Entry not found');
});
