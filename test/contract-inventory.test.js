// Contract: inventory (items, alternative codes, assemblies, categories, quantities), projects, the items' history,
// versions and releases, documents (files and links, revisions, downloads, kinds) and the notes on them.
// See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, hasKeys, isError, isIso } from './helpers/server.js';

let srv;
let anna;

const ITEM = ['category', 'code', 'created_at', 'created_by', 'deleted_at', 'deleted_by', 'firmware', 'head', 'id', 'location', 'name',
  'notes', 'qty', 'status', 'updated_at', 'url'];
const PROJECT = ['created_at', 'created_by', 'deleted_at', 'deleted_by', 'hue', 'id', 'name', 'notes', 'parent_id', 'private', 'shared_all',
  'status', 'tag', 'updated_at'];
const SNAPSHOT = ['aliases', 'category', 'children', 'code', 'docs', 'firmware', 'location', 'name', 'notes', 'qty', 'status', 'url'];
const SNAP_DOC = ['filename', 'folder_id', 'folder_path', 'id', 'kind', 'label', 'mime', 'sha256', 'size', 'stored', 'url', 'version'];
const VERSION = ['created_at', 'created_by', 'history_id', 'id', 'item_id', 'note', 'tag'];
const NOTE = ['created_at', 'created_by', 'deleted_at', 'deleted_by', 'doc_id', 'id', 'marks', 'page', 'quote', 'resolved_at', 'shared_all',
  'text', 'updated_at', 'x', 'y', 'z'];

const sync = async opts => (await srv.json('GET', '/sync', undefined, opts)).body;
const item = async code => (await sync()).items.find(i => i.code === code);
const newItem = async (code, fields = {}) => {
  const r = await srv.json('POST', '/items', { code, ...fields });
  assert.equal(r.status, 200, `${code}: ${JSON.stringify(r.body)}`);
  hasKeys(r.body, ['id'], 'new item');
  return r.body.id;
};
// Uploads a file as a document of an item: the body is the file, the rest in the query string.
const upload = async (itemId, data, query, type = 'application/octet-stream') => {
  const r = await srv.json('POST', `/items/${itemId}/docs?${new URLSearchParams(query)}`, undefined, { raw: Buffer.from(data), type });
  assert.equal(r.status, 200, JSON.stringify(r.body));
  hasKeys(r.body, ['id'], 'new document');
  return r.body.id;
};

before(async () => {
  srv = await startServer();
  anna = await srv.addUser('anna');
});

after(() => srv?.stop());

test('items: created, changed, codes checked, quantity and status, deleted and restored', async () => {
  const id = await newItem('SCH-042', { name: 'Motor board', category: 'boards', location: 'drawer 3', qty: 12, url: 'example.com/sch042', notes: 'rev B' });
  const it = await item('SCH-042');
  hasKeys(it, ITEM, 'items[]');
  assert.deepEqual([it.id, it.name, it.category, it.location, it.qty, it.url, it.notes, it.status, it.firmware],
    [id, 'Motor board', 'boards', 'drawer 3', 12, 'https://example.com/sch042', 'rev B', '', '']);
  assert.equal(it.created_by, srv.user.id);

  isError(await srv.json('POST', '/items', { code: 'SCH-042' }), 409, 'Code SCH-042 already exists');
  isError(await srv.json('POST', '/items', { code: '-bad code' }), 400, 'Code: letters, digits and . _ - / (must start and end with a letter or digit)');
  isError(await srv.json('PATCH', `/items/${id}`, { qty: 'many' }), 400, 'Invalid quantity');
  isError(await srv.json('PATCH', `/items/${id}`, { status: 'broken' }), 400, 'Invalid status');
  isError(await srv.json('PATCH', '/items/999999', { name: 'x' }), 404, 'Item not found');

  assert.equal((await srv.json('PATCH', `/items/${id}`, { qty: null, status: 'evaluation' })).status, 204);
  assert.deepEqual([(await item('SCH-042')).qty, (await item('SCH-042')).status], [null, 'evaluation']);
  await srv.json('PATCH', `/items/${id}`, { qty: '7', status: '' });
  assert.equal((await item('SCH-042')).qty, 7);

  // A new code: the #references in the entries follow.
  const e = (await srv.json('POST', '/entries', { text: 'solder #SCH-042 today' })).body.id;
  await srv.json('PATCH', `/items/${id}`, { code: 'SCH-043' });
  assert.equal((await srv.json('GET', `/entries/${e}`)).body.title, 'solder #SCH-043 today');
  await srv.json('PATCH', `/items/${id}`, { code: 'SCH-042' });

  // Deleted: to the trash (its code too), restored.
  const tmp = await newItem('TMP-001');
  assert.equal((await srv.json('DELETE', `/items/${tmp}`)).status, 204);
  assert.equal(await item('TMP-001'), undefined);
  isError(await srv.json('POST', '/items', { code: 'TMP-001' }), 409, 'TMP-001 is in the trash: restore it from there');
  assert.ok((await srv.json('GET', '/trash')).body.items.some(i => i.id === tmp));
  assert.equal((await srv.json('POST', `/trash/item/${tmp}/restore`)).status, 204);
  assert.ok(await item('TMP-001'));
  isError(await srv.json('DELETE', '/items/999999'), 404, 'Item not found');
});

test('alternative codes: unique, lead to the item, removed', async () => {
  const id = (await item('SCH-042')).id;
  assert.equal((await srv.json('POST', `/items/${id}/aliases`, { code: '#SCH-042-ALT' })).status, 204);
  assert.deepEqual((await sync()).itemAliases.filter(a => a.item_id === id), [{ item_id: id, code: 'SCH-042-ALT' }]);
  isError(await srv.json('POST', `/items/${id}/aliases`, { code: 'SCH-042' }), 400, 'It is already the main code');
  const other = await newItem('SCH-050');
  isError(await srv.json('POST', `/items/${other}/aliases`, { code: 'SCH-042-ALT' }), 409, 'SCH-042-ALT is an alternative code of SCH-042');
  isError(await srv.json('POST', '/items', { code: 'SCH-042-ALT' }), 409, 'SCH-042-ALT is an alternative code of SCH-042');
  // #ALTERNATIVE in an entry is the item.
  const e = (await srv.json('POST', '/entries', { text: 'check #SCH-042-ALT' })).body.id;
  assert.deepEqual((await srv.json('GET', `/entries/${e}`)).body.items.map(i => i.code), ['SCH-042']);
  assert.equal((await srv.json('DELETE', `/items/${id}/aliases/SCH-042-ALT`)).status, 204);
  isError(await srv.json('DELETE', `/items/${id}/aliases/SCH-042-ALT`), 404, 'Alternative code not found');
});

test('assemblies: an item contains others (created when missing), removed', async () => {
  const rover = await newItem('ROV-001', { name: 'Rover' });
  assert.equal((await srv.json('POST', `/items/${rover}/children`, { code: 'SCH-042' })).status, 204);
  await srv.json('POST', `/items/${rover}/children`, { code: '#MOT-007' });
  const mot = (await item('MOT-007')).id;
  const sch = (await item('SCH-042')).id;
  assert.deepEqual((await sync()).itemLinks.filter(l => l.parent_id === rover).map(l => l.child_id).sort(), [sch, mot].sort());
  isError(await srv.json('POST', `/items/${rover}/children`, { code: 'ROV-001' }), 400, 'An item cannot contain itself');
  assert.equal((await srv.json('DELETE', `/items/${rover}/children/${mot}`)).status, 204);
  assert.deepEqual((await sync()).itemLinks.filter(l => l.parent_id === rover).map(l => l.child_id), [sch]);
});

test('categories: a colour picked by hand, or automatic', async () => {
  assert.equal((await srv.json('PUT', '/categories/color', { name: 'boards', hue: 200 })).status, 204);
  await srv.json('PUT', '/categories/color', { name: 'boards', hue: 210 });
  assert.deepEqual((await sync()).categoryColors, [{ name: 'boards', hue: 210 }]);
  isError(await srv.json('PUT', '/categories/color', { name: 'boards', hue: 360 }), 400, 'Invalid colour');
  isError(await srv.json('PUT', '/categories/color', { hue: 3 }), 400, 'Missing category');
  await srv.json('PUT', '/categories/color', { name: 'boards', hue: null });
  assert.deepEqual((await sync()).categoryColors, []);
});

test('projects: created private, changed, items and trees linked, activity, deleted', async () => {
  const made = await srv.json('POST', '/projects', { name: 'Mars Rover' });
  hasKeys(made.body, ['id', 'tag']);
  assert.equal(made.body.tag, 'mars-rover'); // derived from the name
  const id = made.body.id;
  isError(await srv.json('POST', '/projects', { name: 'Again', tag: 'mars-rover' }), 409, 'A project @mars-rover already exists');
  isError(await srv.json('POST', '/projects', { name: '' }), 400, 'The name is required');
  isError(await srv.json('POST', '/projects', { name: 'Shared', share: ['ghost'] }), 400, 'There is nobody called +ghost in this workspace');
  const sub = (await srv.json('POST', '/projects', { name: 'Wheels', parent_id: id, share: ['anna'] })).body.id;

  let p = (await sync()).projects.find(x => x.id === id);
  hasKeys(p, PROJECT, 'projects[]');
  assert.deepEqual([p.name, p.status, p.hue, p.parent_id, p.notes], ['Mars Rover', 'open', null, null, '']);
  // Private: anna sees only the subproject shared with her.
  assert.deepEqual((await sync({ cookie: anna.cookie })).projects.map(x => x.id), [sub]);

  assert.equal((await srv.json('PATCH', `/projects/${id}`, { name: 'Mars Rover II', tag: 'rover2', status: 'paused', notes: 'phase 2', hue: 40 })).status, 204);
  p = (await sync()).projects.find(x => x.id === id);
  assert.deepEqual([p.name, p.tag, p.status, p.notes, p.hue], ['Mars Rover II', 'rover2', 'paused', 'phase 2', 40]);
  isError(await srv.json('PATCH', `/projects/${id}`, { status: 'done' }), 400, 'Invalid status');
  isError(await srv.json('PATCH', `/projects/${id}`, { hue: 400 }), 400, 'Invalid colour');
  isError(await srv.json('PATCH', `/projects/${id}`, { parent_id: sub }), 400, 'A project cannot be inside itself or one of its subprojects');
  isError(await srv.json('PATCH', `/projects/${id}`, { tag: 'wheels' }), 409, 'A project @wheels already exists');
  isError(await srv.json('PATCH', `/projects/${id}`, { name: 'x' }, { cookie: anna.cookie }), 404, 'Project not found');

  // Items by hand (created when missing) and whole trees.
  const linked = await srv.json('POST', `/projects/${id}/items`, { code: 'PRJ-100' });
  hasKeys(linked.body, ['item_id']);
  const prj = linked.body.item_id;
  assert.ok((await sync()).projectItems.some(x => x.project_id === id && x.item_id === prj));
  const rover = (await item('ROV-001')).id;
  const tree = await srv.json('POST', `/projects/${id}/trees`, { code: 'ROV-001' });
  assert.deepEqual(tree.body, { item_id: rover });
  isError(await srv.json('POST', `/projects/${id}/trees`, { code: 'NOPE-1' }), 404, 'Item NOPE-1 not found');
  assert.ok((await sync()).projectTrees.some(x => x.project_id === id && x.item_id === rover));
  // The activity: the items followed (by hand and in the trees) and their latest changes, newest first.
  await srv.json('PATCH', `/items/${prj}`, { name: 'Bracket' });
  const act = await srv.json('GET', `/projects/${id}/activity`);
  hasKeys(act.body, ['history', 'items'], 'activity');
  const sch = (await item('SCH-042')).id;
  assert.deepEqual(act.body.items.sort(), [prj, rover, sch].sort());
  for (const h of act.body.history) hasKeys(h, ['at', 'changes', 'id', 'item_id', 'note', 'user_id'], 'activity.history[]');
  assert.equal(act.body.history[0].item_id, prj);
  assert.deepEqual(act.body.history[0].changes, [{ k: 'field', f: 'name', from: '', to: 'Bracket' }]);

  assert.equal((await srv.json('DELETE', `/projects/${id}/items/${prj}`)).status, 204);
  assert.equal((await srv.json('DELETE', `/projects/${id}/trees/${rover}`)).status, 204);
  const s = await sync();
  assert.ok(!s.projectItems.some(x => x.project_id === id) && !s.projectTrees.some(x => x.project_id === id));

  // Deleting: only its creator (or an admin); to the trash.
  const hers = (await srv.json('POST', '/projects', { name: 'Hers', share: ['fede'] }, { cookie: anna.cookie })).body.id;
  assert.equal((await srv.json('DELETE', `/projects/${hers}`)).status, 204); // fede is admin
  const mine = (await srv.json('POST', '/projects', { name: 'Mine', share: ['anna'] })).body.id;
  isError(await srv.json('DELETE', `/projects/${mine}`, undefined, { cookie: anna.cookie }), 403, 'Only the project\'s creator (or an admin) can delete it');
  assert.equal((await srv.json('DELETE', `/projects/${id}`)).status, 204);
  assert.ok(!(await sync()).projects.some(x => x.id === id));
  isError(await srv.json('POST', '/projects', { name: 'Back', tag: 'rover2' }), 409, '@rover2 is in the trash: restore it from there');
});

test('history: the changes of an item, one point with its state, notes on changes', async () => {
  const id = await newItem('HIS-001', { name: 'Sensor' });
  await srv.json('PATCH', `/items/${id}`, { location: 'shelf A' });
  const h = await srv.json('GET', `/items/${id}/history`);
  hasKeys(h.body, ['history', 'versions'], 'history');
  for (const x of h.body.history) hasKeys(x, ['at', 'changes', 'id', 'item_id', 'note', 'user_id'], 'history[]');
  assert.deepEqual(h.body.history.map(x => x.changes.map(c => c.k)), [['start'], ['field']]);
  const last = h.body.history.at(-1);
  assert.deepEqual(last.changes, [{ k: 'field', f: 'location', from: '', to: 'shelf A' }]);
  assert.equal(last.user_id, srv.user.id);
  assert.ok(isIso(last.at));

  const point = await srv.json('GET', `/items/${id}/history/${last.id}`);
  hasKeys(point.body, ['at', 'changes', 'id', 'item_id', 'note', 'prev', 'snapshot', 'user_id'], 'history point');
  hasKeys(point.body.snapshot, SNAPSHOT, 'snapshot');
  assert.deepEqual([point.body.snapshot.location, point.body.prev.location], ['shelf A', '']);
  isError(await srv.json('GET', `/items/${id}/history/999999`), 404, 'Point of the history not found');

  const noted = await srv.json('PATCH', `/items/${id}/history/${last.id}`, { note: 'moved for the audit' });
  assert.deepEqual(noted.body, { id: last.id, note: 'moved for the audit' });
  assert.equal((await srv.json('GET', `/items/${id}/history`)).body.history.at(-1).note, 'moved for the audit');
});

test('versions and releases: named, renamed, used by a release, released tree downloadable, deleted', async () => {
  const root = await newItem('REL-001', { name: 'Rover kit' });
  await srv.json('POST', `/items/${root}/children`, { code: 'REL-002' });
  const child = (await item('REL-002')).id;
  await upload(child, 'firmware 1.0', { name: 'fw.bin', kind: 'firmware', version: '1.0' });

  const v = await srv.json('POST', `/items/${root}/versions`, {});
  hasKeys(v.body, ['history_id', 'id', 'tag'], 'new version');
  assert.equal(v.body.tag, '1.0.0');
  await srv.json('PATCH', `/items/${root}`, { name: 'Rover kit B' });
  assert.equal((await srv.json('POST', `/items/${root}/versions`, { bump: 'patch' })).body.tag, '1.0.1');
  isError(await srv.json('POST', `/items/${root}/versions`, { tag: 'bad tag!' }), 400, 'Version: up to 40 letters, digits and . _ + - (e.g. 1.2.0, rev-B)');

  assert.equal((await srv.json('PATCH', `/item-versions/${v.body.id}`, { tag: 'rev-A', note: 'first build' })).status, 204);
  const versions = (await srv.json('GET', `/items/${root}/history`)).body.versions;
  for (const x of versions) hasKeys(x, VERSION, 'versions[]');
  assert.deepEqual(versions.map(x => [x.tag, x.note]), [['rev-A', 'first build'], ['1.0.1', '']]);
  isError(await srv.json('PATCH', `/item-versions/${v.body.id}`, { tag: '1.0.1' }), 409, 'Version 1.0.1 already exists');
  isError(await srv.json('PATCH', '/item-versions/999999', { note: 'x' }), 404, 'Version not found');

  // A release of the tree: the root at rev-A, the child as it is now (a version is made for it).
  const rel = await srv.json('POST', '/releases', { item_id: root, name: 'Kit R1', notes: 'for the fair', pick: { [root]: v.body.id } });
  hasKeys(rel.body, ['id']);
  const r = await srv.json('GET', `/releases/${rel.body.id}`);
  hasKeys(r.body, ['created_at', 'created_by', 'id', 'item_id', 'items', 'links', 'name', 'notes'], 'release');
  assert.deepEqual([r.body.name, r.body.notes, r.body.item_id, r.body.links], ['Kit R1', 'for the fair', root, [[root, child]]]);
  for (const x of r.body.items) {
    hasKeys(x, ['changed', 'code', 'exists', 'item_id', 'snapshot', 'tag', 'version_id'], 'release.items[]');
    hasKeys(x.snapshot, SNAPSHOT, 'release item snapshot');
  }
  const byCode = Object.fromEntries(r.body.items.map(x => [x.code, x]));
  assert.deepEqual([byCode['REL-001'].tag, byCode['REL-001'].changed, byCode['REL-001'].snapshot.name], ['rev-A', true, 'Rover kit']);
  assert.deepEqual([byCode['REL-002'].tag, byCode['REL-002'].changed, byCode['REL-002'].exists], ['1.0.0', false, true]);
  const doc = byCode['REL-002'].snapshot.docs[0];
  hasKeys(doc, SNAP_DOC, 'snapshot.docs[]');
  const file = await srv.call('GET', `/releases/${rel.body.id}/items/${child}/docs/${doc.id}/file`);
  assert.equal(await file.text(), 'firmware 1.0');
  const zip = await srv.call('GET', `/releases/${rel.body.id}/files.zip`);
  assert.equal(zip.headers.get('content-type'), 'application/zip');
  assert.match(zip.headers.get('content-disposition'), /filename="Kit R1\.zip"/);
  assert.equal(Buffer.from(await zip.arrayBuffer()).subarray(0, 2).toString(), 'PK');

  const s = await sync();
  assert.ok(s.releases.some(x => x.id === rel.body.id && x.name === 'Kit R1'));
  assert.ok(s.releaseItems.some(x => x.release_id === rel.body.id && x.item_id === root && x.version_id === v.body.id && x.tag === 'rev-A'));

  // A version used by a release stays.
  isError(await srv.json('DELETE', `/item-versions/${v.body.id}`), 409, 'Version rev-A is part of the release "Kit R1": delete the release first');
  assert.equal((await srv.json('PATCH', `/releases/${rel.body.id}`, { name: 'Kit R1 final', notes: '' })).status, 204);
  assert.deepEqual([(await srv.json('GET', `/releases/${rel.body.id}`)).body.name, (await srv.json('GET', `/releases/${rel.body.id}`)).body.notes], ['Kit R1 final', '']);
  isError(await srv.json('POST', '/releases', { item_id: root, name: ' ' }), 400, 'The release needs a name');
  assert.equal((await srv.json('DELETE', `/releases/${rel.body.id}`)).status, 204);
  isError(await srv.json('GET', `/releases/${rel.body.id}`), 404, 'Release not found');
  assert.equal((await srv.json('DELETE', `/item-versions/${v.body.id}`)).status, 204);
  assert.ok(!(await sync()).itemVersions.some(x => x.id === v.body.id));
});

test('documents: upload, download with its name, links, revisions, move and copy, zip, delete', async () => {
  const id = await newItem('DOC-001', { name: 'Driver board' });
  const fw = await upload(id, 'fw 2.3.1', { name: 'driver_fw.bin', kind: 'firmware', version: '2.3.1', label: 'Driver firmware' });
  let d = (await sync()).docs.find(x => x.id === fw);
  assert.deepEqual([d.item_id, d.kind, d.label, d.version, d.filename, d.mime, d.size, d.url, d.created_by],
    [id, 'firmware', 'Driver firmware', '2.3.1', 'driver_fw.bin', 'application/octet-stream', 8, null, srv.user.id]);
  assert.match(d.sha256, /^[0-9a-f]{64}$/);
  assert.equal((await item('DOC-001')).firmware, '2.3.1'); // a firmware with a version gives the item its version

  // Download: the label with the original extension; not shown inline unless safe.
  let r = await srv.call('GET', `/docs/${fw}/file`);
  assert.equal(r.status, 200);
  assert.equal(r.headers.get('content-type'), 'application/octet-stream');
  assert.equal(r.headers.get('content-disposition'), 'attachment; filename="Driver firmware.bin"; filename*=UTF-8\'\'Driver%20firmware.bin');
  assert.equal(await r.text(), 'fw 2.3.1');
  const pdf = await upload(id, '%PDF-1.4 fake', { name: 'datasheet.pdf', kind: 'datasheet' }, 'application/pdf');
  r = await srv.call('GET', `/docs/${pdf}/file?inline=1`);
  assert.equal(r.headers.get('content-type'), 'application/pdf');
  assert.match(r.headers.get('content-disposition'), /^inline; filename="datasheet\.pdf"/);
  await r.arrayBuffer();
  // An unknown kind is "altro" (other).
  const other = await upload(id, 'x', { name: 'notes.txt', kind: 'nonsense' }, 'text/plain');
  assert.equal((await sync()).docs.find(x => x.id === other).kind, 'altro');
  isError(await srv.json('POST', `/items/${id}/docs?name=empty.bin`, undefined, { raw: Buffer.alloc(0) }), 400, 'Empty file');
  isError(await srv.json('POST', '/items/999999/docs?name=x.bin', undefined, { raw: 'x' }), 404, 'Item not found');
  isError(await srv.json('GET', '/docs/999999/file'), 404, 'Document not found');

  // A link (no name in the query string, a JSON body).
  const link = (await srv.json('POST', `/items/${id}/docs`, { url: 'https://example.com/wiki/driver', kind: 'manuale', label: 'Wiki' })).body.id;
  d = (await sync()).docs.find(x => x.id === link);
  assert.deepEqual([d.url, d.kind, d.label, d.filename, d.size], ['https://example.com/wiki/driver', 'manuale', 'Wiki', null, null]);
  isError(await srv.json('POST', `/items/${id}/docs`, { url: 'ftp://example.com/x' }), 400, 'The link must start with http:// or https://');

  // A new revision: same document, another file; the firmware of the item follows.
  const rev = await srv.json('POST', `/docs/${fw}/file?name=driver_fw_240.bin&version=2.4.0`, undefined, { raw: Buffer.from('fw 2.4.0') });
  assert.deepEqual(rev.body, { id: fw });
  d = (await sync()).docs.find(x => x.id === fw);
  assert.deepEqual([d.filename, d.version, d.label, d.size], ['driver_fw_240.bin', '2.4.0', 'Driver firmware', 8]);
  assert.equal((await item('DOC-001')).firmware, '2.4.0');
  assert.equal(await (await srv.call('GET', `/docs/${fw}/file`)).text(), 'fw 2.4.0');
  isError(await srv.json('POST', `/docs/${link}/file?name=x.bin`, undefined, { raw: 'x' }), 400, 'A link has no file to replace');
  // The old file stays in the history.
  const h = (await srv.json('GET', `/items/${id}/history`)).body.history;
  const before = h.find(x => x.changes.some(c => c.k === 'docfile'));
  assert.deepEqual(before.changes.find(c => c.k === 'docfile'), { k: 'docfile', id: fw, name: 'Driver firmware', version: '2.4.0', from: '2.3.1' });
  const prevPoint = h[h.indexOf(before) - 1];
  assert.equal(await (await srv.call('GET', `/items/${id}/history/${prevPoint.id}/docs/${fw}/file`)).text(), 'fw 2.3.1');

  // Renamed, another kind, moved; copied to another item.
  assert.equal((await srv.json('PATCH', `/docs/${pdf}`, { label: 'Datasheet rev B', kind: 'schema', version: 'B' })).status, 204);
  d = (await sync()).docs.find(x => x.id === pdf);
  assert.deepEqual([d.label, d.kind, d.version], ['Datasheet rev B', 'schema', 'B']);
  const target = await newItem('DOC-002');
  await srv.json('PATCH', `/docs/${pdf}`, { item_id: target });
  assert.equal((await sync()).docs.find(x => x.id === pdf).item_id, target);
  isError(await srv.json('PATCH', `/docs/${pdf}`, { item_id: 999999 }), 404, 'Item not found');
  const copy = await srv.json('POST', `/docs/${fw}/copy`, { item_id: target });
  hasKeys(copy.body, ['id']);
  assert.notEqual(copy.body.id, fw);
  assert.equal(await (await srv.call('GET', `/docs/${copy.body.id}/file`)).text(), 'fw 2.4.0');
  assert.equal((await item('DOC-002')).firmware, '2.4.0');

  // All the files of an item in a .zip; none: 404.
  r = await srv.call('GET', `/items/${id}/docs.zip`);
  assert.equal(r.headers.get('content-type'), 'application/zip');
  assert.match(r.headers.get('content-disposition'), /filename="DOC-001-documents\.zip"/);
  assert.equal(Buffer.from(await r.arrayBuffer()).subarray(0, 2).toString(), 'PK');
  isError(await srv.json('GET', `/items/${await newItem('DOC-003')}/docs.zip`), 404, 'The item has no files to download');

  // Deleted: to the trash, restored.
  assert.equal((await srv.json('DELETE', `/docs/${other}`)).status, 204);
  assert.ok(!(await sync()).docs.some(x => x.id === other));
  // NOTE node behaviour: a document in the trash still downloads with GET /api/docs/:id/file (the query does not look
  // at deleted_at), while the other document routes answer 404 for it.
  assert.equal(await (await srv.call('GET', `/docs/${other}/file`)).text(), 'x');
  isError(await srv.json('PATCH', `/docs/${other}`, { label: 'x' }), 404, 'Document not found');
  const t = (await srv.json('GET', '/trash')).body.docs.find(x => x.id === other);
  assert.equal(t.item_code, 'DOC-001');
  assert.equal((await srv.json('POST', `/trash/doc/${other}/restore`)).status, 204);
  assert.ok((await sync()).docs.some(x => x.id === other));
  isError(await srv.json('DELETE', '/docs/999999'), 404, 'Document not found');
});

test('document kinds: added by the workspace, deleted (their documents become "altro")', async () => {
  const added = await srv.json('POST', '/doc-kinds', { name: 'Gerber Files' });
  assert.deepEqual(added.body, { name: 'gerber-files' });
  isError(await srv.json('POST', '/doc-kinds', { name: 'gerber-files' }), 409, 'The kind "gerber-files" already exists');
  isError(await srv.json('POST', '/doc-kinds', { name: 'firmware' }), 409, 'The kind "firmware" already exists');
  isError(await srv.json('POST', '/doc-kinds', { name: 'a/b' }), 400, 'Kind: one word, with letters, digits, - and _');
  const id = await newItem('KND-001');
  const doc = await upload(id, 'gerbers', { name: 'board.zip', kind: 'gerber-files' }, 'application/zip');
  assert.equal((await sync()).docs.find(x => x.id === doc).kind, 'gerber-files');
  assert.ok((await sync()).docKinds.includes('gerber-files'));
  assert.equal((await srv.json('DELETE', '/doc-kinds/gerber-files')).status, 204);
  const s = await sync();
  assert.equal(s.docs.find(x => x.id === doc).kind, 'altro');
  assert.ok(!s.docKinds.includes('gerber-files'));
  isError(await srv.json('DELETE', '/doc-kinds/firmware'), 404, 'Only added kinds can be deleted');
});

test('notes on documents: general, pinned to a point, highlighted text; private until shared; resolved, deleted', async () => {
  const id = await newItem('NOT-001');
  const doc = await upload(id, '%PDF-1.4 fake', { name: 'manual.pdf', kind: 'manuale' }, 'application/pdf');
  const general = await srv.json('POST', `/docs/${doc}/notes`, { text: 'the whole manual is for rev A' });
  hasKeys(general.body, ['id']);
  const pin = (await srv.json('POST', `/docs/${doc}/notes`, { text: 'wrong pinout here +anna', page: 2, x: 0.25, y: 0.75,
    quote: 'Pin  3 is   GND', marks: [[2, 0.1, 0.2, 0.3, 0.05]] })).body.id;

  let notes = (await sync()).docNotes;
  for (const n of notes) hasKeys(n, NOTE, 'docNotes[]');
  const g = notes.find(n => n.id === general.body.id);
  assert.deepEqual([g.page, g.x, g.y, g.z, g.quote, g.marks, g.resolved_at], [null, null, null, null, null, null, null]);
  const p = notes.find(n => n.id === pin);
  // +anna shares it and does not stay in the text; the quote is one line; marks are a JSON text.
  assert.deepEqual([p.text, p.page, p.x, p.y, p.quote, JSON.parse(p.marks)], ['wrong pinout here', 2, 0.25, 0.75, 'Pin 3 is GND', [[2, 0.1, 0.2, 0.3, 0.05]]]);
  assert.deepEqual((await sync({ cookie: anna.cookie })).docNotes.map(n => n.id), [pin]);
  const told = (await srv.json('GET', '/notifications', undefined, { cookie: anna.cookie })).body.find(n => n.url === `#/d/${doc}?n=${pin}`);
  assert.equal(told.title, 'fede mentioned you in a note on manual.pdf');

  isError(await srv.json('POST', `/docs/${doc}/notes`, { text: '' }), 400, 'Write the note');
  isError(await srv.json('POST', `/docs/${doc}/notes`, { text: 'x', page: 1, x: 2, y: 0 }), 400, 'Invalid position');
  isError(await srv.json('POST', `/docs/${doc}/notes`, { text: 'x', page: 1, x: 0.1, y: 0.1, marks: [[1, 0.1]] }), 400, 'Invalid highlight');
  isError(await srv.json('POST', '/docs/999999/notes', { text: 'x' }), 404, 'Document not found');

  // Changed, moved, resolved; anna (shared with) can resolve, not share it further.
  assert.equal((await srv.json('PATCH', `/doc-notes/${pin}`, { text: 'pinout fixed in rev B', page: 3, x: 0.5, y: 0.5 })).status, 204);
  await srv.json('PATCH', `/doc-notes/${pin}`, { resolved: true }, { cookie: anna.cookie });
  notes = (await sync()).docNotes;
  const q = notes.find(n => n.id === pin);
  assert.deepEqual([q.text, q.page, q.x], ['pinout fixed in rev B', 3, 0.5]);
  assert.ok(isIso(q.resolved_at));
  isError(await srv.json('PATCH', `/doc-notes/${pin}`, { text: 'for +fede too' }, { cookie: anna.cookie }), 403, 'Only the note\'s author decides who to share it with');
  isError(await srv.json('PATCH', `/doc-notes/${pin}`, { text: '' }), 400, 'The note cannot be empty');
  isError(await srv.json('PATCH', `/doc-notes/${general.body.id}`, { resolved: true }, { cookie: anna.cookie }), 404, 'Note not found');

  assert.equal((await srv.json('DELETE', `/doc-notes/${pin}`)).status, 204);
  assert.ok(!(await sync()).docNotes.some(n => n.id === pin));
  assert.ok((await srv.json('GET', '/trash')).body.docNotes.some(n => n.id === pin));
  isError(await srv.json('DELETE', `/doc-notes/${pin}`), 404, 'Note not found');
  assert.equal((await srv.json('POST', `/trash/docnote/${pin}/restore`)).status, 204);
  assert.ok((await sync()).docNotes.some(n => n.id === pin));
});
