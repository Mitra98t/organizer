// Contract: visibility between people (everything private to whoever creates it, admins included, except inventory
// and documents), sharing (+person, +all, PUT /api/shares), permissions per area (the 403 answers and their texts),
// the trash. See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, hasKeys, isError, isIso } from './helpers/server.js';

let srv;
let anna; // member
let marco; // member, restricted in the permissions test

const sync = async who => (await srv.json('GET', '/sync', undefined, { cookie: who?.cookie ?? srv.cookie })).body;
const ok = (r, what = 'request') => { assert.ok(r.status < 300, `${what}: ${r.status} ${JSON.stringify(r.body)}`); return r.body; };

before(async () => {
  srv = await startServer();
  anna = await srv.addUser('anna');
  marco = await srv.addUser('marco');
});

after(() => srv?.stop());

test('private by default: what anna creates is not seen by the admin; inventory and documents are everyone\'s', async () => {
  const as = { cookie: anna.cookie };
  const entry = ok(await srv.json('POST', '/entries', { text: 'my own todo @secret #PRV-001' }, as)).id;
  const note = ok(await srv.json('POST', '/entries', { text: 'n: my diary' }, as)).id;
  const mail = ok(await srv.json('POST', '/entries', { text: 'm: to my supplier >sup@example.com' }, as)).id;
  const contact = ok(await srv.json('POST', '/contacts', { name: 'My supplier', email: 'sup@example.com' }, as)).id;
  const item = (await sync(anna)).items.find(i => i.code === 'PRV-001').id;
  const doc = ok(await srv.json('POST', `/items/${item}/docs?name=a.txt`, undefined, { ...as, raw: 'hello', type: 'text/plain' })).id;
  const dnote = ok(await srv.json('POST', `/docs/${doc}/notes`, { text: 'my remark' }, as)).id;

  const s = await sync(); // fede, admin of the workspace
  assert.ok(!s.entries.some(e => [entry, note, mail].includes(e.id)));
  assert.ok(!s.projects.some(p => p.tag === 'secret'));
  assert.ok(!s.contacts.some(c => c.id === contact));
  assert.ok(!s.docNotes.some(n => n.id === dnote));
  assert.ok(!s.mailThreads.some(t => t.created_by === anna.id));
  assert.ok(s.items.some(i => i.id === item) && s.docs.some(d => d.id === doc));
  // Asked directly: not found (it is not said that it exists).
  isError(await srv.json('GET', `/entries/${entry}`), 404, 'Entry not found');
  isError(await srv.json('PATCH', `/contacts/${contact}`, { name: 'x' }), 404, 'Contact not found');
  isError(await srv.json('PATCH', `/doc-notes/${dnote}`, { text: 'x' }), 404, 'Note not found');
  const proj = (await sync(anna)).projects.find(p => p.tag === 'secret').id;
  isError(await srv.json('PATCH', `/projects/${proj}`, { name: 'x' }), 404, 'Project not found');
  // Using her project's @tag: refused, with the reason.
  isError(await srv.json('POST', '/entries', { text: 'mine too @secret' }), 403, '@secret is another user\'s project, not shared with you');
  // The admin cannot share it either.
  isError(await srv.json('PUT', `/shares/entry/${entry}`, { users: [srv.user.id] }), 403, 'Only its creator decides who to share it with');
});

test('sharing: +person and +all in the text, the "Visible to" list replaced by its creator, notifications', async () => {
  const as = { cookie: anna.cookie };
  const entry = ok(await srv.json('POST', '/entries', { text: 'shared todo +fede' }, as)).id;
  assert.ok((await sync()).entries.some(e => e.id === entry));
  const all = ok(await srv.json('POST', '/entries', { text: 'for everyone +all' }, as)).id;
  assert.ok((await sync(marco)).entries.some(e => e.id === all && e.shared_all === 1));

  // PUT /api/shares/:kind/:id: the whole list, by the creator; 204.
  const contact = ok(await srv.json('POST', '/contacts', { name: 'Lab supplier' }, as)).id;
  const project = ok(await srv.json('POST', '/projects', { name: 'Lab move' }, as)).id;
  const item = ok(await srv.json('POST', '/items', { code: 'SHR-001' }, as)).id;
  const doc = ok(await srv.json('POST', `/items/${item}/docs?name=a.txt`, undefined, { ...as, raw: 'x', type: 'text/plain' })).id;
  const dnote = ok(await srv.json('POST', `/docs/${doc}/notes`, { text: 'remark' }, as)).id;
  for (const [kind, id] of [['contact', contact], ['project', project], ['docnote', dnote], ['entry', entry]]) {
    assert.equal((await srv.json('PUT', `/shares/${kind}/${id}`, { users: [marco.id] }, as)).status, 204, kind);
  }
  let s = await sync(marco);
  assert.ok(s.contacts.some(c => c.id === contact) && s.projects.some(p => p.id === project) && s.docNotes.some(n => n.id === dnote));
  assert.ok(s.entries.some(e => e.id === entry));
  assert.ok(s.shares.some(x => x.kind === 'project' && x.obj_id === project && x.user_id === marco.id));
  // Replaced: fede is no longer in the entry's list, marco is.
  assert.ok(!(await sync()).entries.some(e => e.id === entry));
  // Who is added is told (not who already was).
  const n = (await srv.json('GET', '/notifications', undefined, { cookie: marco.cookie })).body;
  assert.ok(n.some(x => x.title === 'anna shared a project with you' && x.url === `#/p/${project}`));
  assert.ok(n.some(x => x.title === 'anna shared a contact with you' && x.url === `#/contatti/${contact}`));
  // "all": everyone; then nobody again.
  await srv.json('PUT', `/shares/contact/${contact}`, { users: [], all: true }, as);
  assert.equal((await sync()).contacts.find(c => c.id === contact).shared_all, 1);
  await srv.json('PUT', `/shares/contact/${contact}`, { users: [], all: false }, as);
  assert.ok(!(await sync()).contacts.some(c => c.id === contact));
  assert.ok(!(await sync(marco)).contacts.some(c => c.id === contact));

  isError(await srv.json('PUT', `/shares/project/${project}`, { users: [srv.user.id] }, { cookie: marco.cookie }), 403, 'Only its creator decides who to share it with');
  isError(await srv.json('PUT', `/shares/widget/${project}`, { users: [] }, as), 404, 'Unknown kind');
  isError(await srv.json('PUT', '/shares/project/999999', { users: [] }, as), 404, 'Not found');
  // Adding with +person in the title of someone else's entry: only its creator shares.
  isError(await srv.json('PATCH', `/entries/${entry}`, { title: 'shared todo +fede' }, { cookie: marco.cookie }), 403, 'Only the entry\'s creator decides who to share it with');
});

test('who else sees an entry: its assignee, and whoever sees the entry above a subtask', async () => {
  const parent = ok(await srv.json('POST', '/entries', { text: 'prepare the fair ++anna' })).id;
  const sub = ok(await srv.json('POST', '/entries', { text: 'print the posters', parent_id: parent })).id;
  const s = await sync(anna);
  assert.ok(s.entries.some(e => e.id === parent && e.assignee_id === anna.id));
  assert.ok(s.entries.some(e => e.id === sub));
  assert.ok(!(await sync(marco)).entries.some(e => e.id === parent || e.id === sub));
  // Assigned from the menu (assignee_id): the new assignee sees it.
  const solo = ok(await srv.json('POST', '/entries', { text: 'water the plants' })).id;
  await srv.json('PATCH', `/entries/${solo}`, { assignee_id: marco.id });
  assert.ok((await sync(marco)).entries.some(e => e.id === solo));
});

test('permissions per area: reading and writing refused with the reason, dependencies raised, quiet text for #CODE', async () => {
  const as = { cookie: marco.cookie };
  // marco: no mail, no chat, contacts read only, projects and inventory read only.
  const set = ok(await srv.json('PATCH', `/admin/users/${marco.id}`, { perms: { mail: 'none', chat: 'none', contatti: 'read', progetti: 'read', magazzino: 'read', documenti: 'none' } }));
  assert.deepEqual(set.perms, { voci: 'write', mail: 'none', progetti: 'read', magazzino: 'read', documenti: 'none', contatti: 'read', chat: 'none', canali: 'none', agenti: 'none', bot: 'none' });
  // A dependency is raised: writing todos needs reading projects and inventory.
  const raised = ok(await srv.json('PATCH', `/admin/users/${anna.id}`, { perms: { progetti: 'none', magazzino: 'none' } }));
  assert.deepEqual([raised.perms.voci, raised.perms.progetti, raised.perms.magazzino], ['write', 'read', 'read']);
  await srv.json('PATCH', `/admin/users/${anna.id}`, { perms: null });

  isError(await srv.json('POST', '/contacts', { name: 'x' }, as), 403, 'You are not allowed to change the Contacts area in this workspace');
  isError(await srv.json('POST', '/contacts', { name: 'x' }, { ...as, lang: 'it' }), 403, 'Non hai il permesso di modificare l\'area Contatti in questo workspace');
  isError(await srv.json('GET', '/chat', undefined, as), 403, 'You are not allowed to see the Chat area in this workspace');
  isError(await srv.json('POST', '/entries', { text: 'm: offer >a@example.com' }, as), 403, 'You are not allowed to change the Mail area in this workspace');
  isError(await srv.json('POST', '/items', { code: 'PRM-001' }, as), 403, 'You are not allowed to change the Inventory area in this workspace');
  isError(await srv.json('POST', '/projects', { name: 'Mine' }, as), 403, 'You are not allowed to change the Projects area in this workspace');
  isError(await srv.json('GET', '/folders', undefined, as), 403, 'You are not allowed to see the Documents area in this workspace');
  // The trash: the areas he cannot read come empty.
  const trash = (await srv.json('GET', '/trash', undefined, as)).body;
  assert.deepEqual([trash.threads, trash.docs, trash.docNotes], [[], [], []]);
  // @new needs to write projects; #NEW without inventory writes stays text (the entry is made).
  isError(await srv.json('POST', '/entries', { text: 'plan @newplan' }, as), 403, 'Project @newplan does not exist and you are not allowed to create projects');
  const e = ok(await srv.json('POST', '/entries', { text: 'order #PRM-999 soon' }, as)).id;
  const got = (await srv.json('GET', `/entries/${e}`, undefined, as)).body;
  assert.deepEqual([got.title, got.items], ['order #PRM-999 soon', []]);
  assert.ok(!(await sync()).items.some(i => i.code === 'PRM-999'));
  // Admin routes.
  isError(await srv.json('GET', '/admin/invites', undefined, as), 403, 'Workspace admins only');
  isError(await srv.json('DELETE', '/trash', undefined, as), 403, 'Workspace admins only');
  isError(await srv.json('GET', '/admin/backup', undefined, as), 403, 'Workspace admins only');
  await srv.json('PATCH', `/admin/users/${marco.id}`, { perms: null });
});

test('trash: listed per person, restored, deleted for good by creator/deleter/admin, emptied by an admin', async () => {
  const as = { cookie: anna.cookie };
  const t = await srv.json('GET', '/trash', undefined, as);
  hasKeys(t.body, ['contacts', 'days', 'docNotes', 'docs', 'entries', 'items', 'projects', 'threads'], 'trash');
  assert.equal(t.body.days, 30);

  const entry = ok(await srv.json('POST', '/entries', { text: 'to throw away +marco' }, as)).id;
  const contact = ok(await srv.json('POST', '/contacts', { name: 'Old supplier' }, as)).id;
  const project = ok(await srv.json('POST', '/projects', { name: 'Old project' }, as)).id;
  await srv.json('DELETE', `/entries/${entry}`, undefined, as);
  await srv.json('DELETE', `/contacts/${contact}`, undefined, as);
  await srv.json('DELETE', `/projects/${project}`, undefined, as);
  const mine = (await srv.json('GET', '/trash', undefined, as)).body;
  const e = mine.entries.find(x => x.id === entry);
  assert.ok(isIso(e.deleted_at));
  assert.equal(e.deleted_by, anna.id);
  assert.ok(mine.contacts.some(x => x.id === contact) && mine.projects.some(x => x.id === project));
  assert.ok((await sync(anna)).trashCount >= 3);
  // Private in the trash too.
  const theirs = (await srv.json('GET', '/trash')).body;
  assert.ok(!theirs.entries.some(x => x.id === entry) && !theirs.contacts.some(x => x.id === contact));

  assert.equal((await srv.json('POST', `/trash/contact/${contact}/restore`, undefined, as)).status, 204);
  assert.ok((await sync(anna)).contacts.some(x => x.id === contact));
  isError(await srv.json('POST', `/trash/contact/${contact}/restore`, undefined, as), 404, 'Item not found in the trash');
  isError(await srv.json('POST', `/trash/widget/${contact}/restore`, undefined, as), 404, 'Unknown kind');

  // marco sees the entry (shared) but neither created nor deleted it: he cannot delete it for good.
  isError(await srv.json('DELETE', `/trash/entry/${entry}`, undefined, { cookie: marco.cookie }), 403, 'Only whoever created or deleted it (or an admin) can delete it for good');
  assert.equal((await srv.json('DELETE', `/trash/entry/${entry}`, undefined, as)).status, 204);
  isError(await srv.json('POST', `/trash/entry/${entry}/restore`, undefined, as), 404, 'Item not found in the trash');

  // Emptied by an admin: everyone's trash.
  assert.equal((await srv.json('DELETE', '/trash')).status, 204);
  assert.deepEqual((await srv.json('GET', '/trash', undefined, as)).body.projects, []);
  assert.equal((await sync(anna)).trashCount, 0);
});
