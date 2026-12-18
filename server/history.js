// The inventory's history: every change to an item (fields, alternative codes, components, documents and their files)
// is kept as the item's whole state after it (itemstate.js), with who made it and when. Nobody saves anything by hand:
// the database's triggers note the items touched (item_dirty) and at the end of each request flushHistory writes
// their new state, only when it differs. Several edits of the same field by the same person within a few minutes
// make one change.
// A version is a point of the history with a name ("v3", "1.2"): the button Version on the item's page. A release
// freezes a tree (an item with its components, at any depth) with one version per item: a copy of each state stays in
// the release, so it can always be read and downloaded as it was, even after the items change or go.
import path from 'node:path';
import fs from 'node:fs';
import { db, tx, UPLOAD_DIR } from './db.js';
import { route, insertId, downloadName, sendStored, PVIS_ANY } from './api.js';
import { itemSnapshot, stateKey, ITEM_FIELDS } from './itemstate.js';
import { zip } from './zip.js';
import { bumpTag, BUMPS } from '../public/js/semver.js';
import { fail, now, str } from './util.js';

const MERGE_MS = 3 * 60e3; // the same field edited again by the same person within this time: one change

// ---------- recording ----------
export function flushHistory(userId = null) {
  const ids = db.prepare('SELECT item_id FROM item_dirty').all().map(r => r.item_id);
  if (!ids.length) return;
  tx(() => {
    db.prepare('DELETE FROM item_dirty').run();
    for (const id of ids) record(id, userId);
  });
}

const lastRow = id => db.prepare('SELECT * FROM item_history WHERE item_id = ? ORDER BY id DESC LIMIT 1').get(id);
const rowBefore = (id, hid) => db.prepare('SELECT * FROM item_history WHERE item_id = ? AND id < ? ORDER BY id DESC LIMIT 1').get(id, hid);
const versioned = hid => !!db.prepare('SELECT 1 FROM item_versions WHERE history_id = ?').get(hid);

function record(id, userId) {
  const snap = itemSnapshot(db, id);
  if (!snap) return; // purged: its history went with it
  const key = stateKey(snap);
  const last = lastRow(id);
  if (last && stateKey(JSON.parse(last.snapshot)) === key) return;
  const at = now();
  // A change with a version or a note stays as it is: what comes after is another one.
  if (last && last.user_id === userId && Date.parse(at) - Date.parse(last.at) < MERGE_MS && !versioned(last.id) && !last.note) {
    const prev = rowBefore(id, last.id);
    if (prev) {
      const before = JSON.parse(prev.snapshot);
      const mid = JSON.parse(last.snapshot);
      const [a, b] = [diffStates(before, mid), diffStates(mid, snap)];
      if (a.length === 1 && b.length === 1 && a[0].k === 'field' && b[0].k === 'field' && a[0].f === b[0].f) {
        // Back to how it was: the change is gone.
        if (stateKey(before) === key) db.prepare('DELETE FROM item_history WHERE id = ?').run(last.id);
        else db.prepare('UPDATE item_history SET snapshot = ?, at = ? WHERE id = ?').run(JSON.stringify(snap), at, last.id);
        return;
      }
    }
  }
  db.prepare('INSERT INTO item_history (item_id, user_id, at, snapshot) VALUES (?, ?, ?, ?)').run(id, userId, at, JSON.stringify(snap));
}

// ---------- differences ----------
const docLabel = d => d.label || d.filename || d.url || `#${d.id}`;
// What changed from state a to state b, as a list the app and the CLI write in words:
// start (the first state), deleted / restored, field (f, from, to), alias+ / alias- (code), child+ / child- (id, code),
// doc+ / doc- (id, name), docfile (id, name, version: a new file in the same document), docmeta (id, name, f, from, to).
export function diffStates(a, b) {
  if (!a) return [{ k: 'start' }];
  const out = [];
  if (!a.deleted && b.deleted) out.push({ k: 'deleted' });
  if (a.deleted && !b.deleted) out.push({ k: 'restored' });
  for (const f of ITEM_FIELDS) if ((a[f] ?? '') !== (b[f] ?? '')) out.push({ k: 'field', f, from: a[f] ?? '', to: b[f] ?? '' });
  const set = l => new Set(l.map(x => x.toLowerCase()));
  const [aa, ba] = [set(a.aliases), set(b.aliases)];
  for (const c of b.aliases) if (!aa.has(c.toLowerCase())) out.push({ k: 'alias+', code: c });
  for (const c of a.aliases) if (!ba.has(c.toLowerCase())) out.push({ k: 'alias-', code: c });
  const ids = l => new Map(l.map(x => [x.id, x]));
  const [ac, bc] = [ids(a.children), ids(b.children)];
  for (const c of b.children) if (!ac.has(c.id)) out.push({ k: 'child+', id: c.id, code: c.code });
  for (const c of a.children) if (!bc.has(c.id)) out.push({ k: 'child-', id: c.id, code: c.code });
  const [ad, bd] = [ids(a.docs), ids(b.docs)];
  for (const d of b.docs) {
    const o = ad.get(d.id);
    if (!o) { out.push({ k: 'doc+', id: d.id, name: docLabel(d), kind: d.kind }); continue; }
    const file = o.sha256 !== d.sha256 || o.stored !== d.stored || o.url !== d.url;
    if (file) out.push({ k: 'docfile', id: d.id, name: docLabel(d), version: d.version || '', from: o.version || '' });
    for (const f of file ? ['label', 'kind'] : ['label', 'kind', 'version']) if ((o[f] ?? '') !== (d[f] ?? '')) out.push({ k: 'docmeta', id: d.id, name: docLabel(d), f, from: o[f] ?? '', to: d[f] ?? '' });
  }
  for (const d of a.docs) if (!bd.has(d.id)) out.push({ k: 'doc-', id: d.id, name: docLabel(d) });
  return out;
}

// Long texts (the notes) are not sent whole in the list: only that they changed.
const brief = changes => changes.map(c => (c.k === 'field' && c.f === 'notes' ? { k: 'field', f: 'notes' } : c));

// The history of an item, oldest first: each change with what it changed (without the states).
export function historyOf(itemId) {
  let prev = null;
  return db.prepare('SELECT id, user_id, at, note, snapshot FROM item_history WHERE item_id = ? ORDER BY id').all(itemId).map(r => {
    const s = JSON.parse(r.snapshot);
    const changes = brief(diffStates(prev, s));
    prev = s;
    return { id: r.id, item_id: itemId, user_id: r.user_id, at: r.at, note: r.note, changes };
  });
}

// The latest changes of several items (a project's dashboard), newest first.
export function recentHistory(itemIds, limit = 60) {
  if (!itemIds.length) return [];
  const rows = db.prepare(`SELECT id, item_id, user_id, at, note, snapshot FROM item_history WHERE item_id IN (SELECT value FROM json_each(?))
    ORDER BY id DESC LIMIT ?`).all(JSON.stringify(itemIds), limit);
  return rows.map(r => {
    const prev = rowBefore(r.item_id, r.id);
    return { id: r.id, item_id: r.item_id, user_id: r.user_id, at: r.at, note: r.note, changes: brief(diffStates(prev && JSON.parse(prev.snapshot), JSON.parse(r.snapshot))) };
  });
}

// The items of a tree: the root and its components at any depth (not those in the trash; loops are fine).
export function treeItems(rootId) {
  return db.prepare(`WITH RECURSIVE t(id) AS (SELECT ? UNION SELECT l.child_id FROM item_links l JOIN t ON l.parent_id = t.id)
    SELECT t.id FROM t JOIN items i ON i.id = t.id WHERE i.deleted_at IS NULL`).all(+rootId).map(r => r.id);
}

// ---------- routes: history ----------
const liveItem = id => db.prepare('SELECT * FROM items WHERE id = ? AND deleted_at IS NULL').get(+id) || fail(404, 'Item not found');
const historyRow = (itemId, hid) => db.prepare('SELECT * FROM item_history WHERE id = ? AND item_id = ?').get(+hid, +itemId) || fail(404, 'Point of the history not found');

route('GET', '/api/items/:id/history', ({ params }) => {
  const it = liveItem(params.id);
  return { history: historyOf(it.id), versions: versionsOf(it.id) };
}, { area: 'magazzino' });

// One point of the history: the whole state then, and the one before (for the differences).
route('GET', '/api/items/:id/history/:hid', ({ params }) => {
  const r = historyRow(params.id, params.hid);
  const prev = rowBefore(r.item_id, r.id);
  const snapshot = JSON.parse(r.snapshot);
  return { id: r.id, item_id: r.item_id, user_id: r.user_id, at: r.at, note: r.note, snapshot, prev: prev ? JSON.parse(prev.snapshot) : null,
    changes: diffStates(prev && JSON.parse(prev.snapshot), snapshot) };
}, { area: 'magazzino' });

// The note on a change: why it was made, what was tried (empty: no note).
route('PATCH', '/api/items/:id/history/:hid', async ({ params, body }) => {
  const r = historyRow(params.id, params.hid);
  const b = await body();
  if (b.note !== undefined) db.prepare('UPDATE item_history SET note = ? WHERE id = ?').run(str(b.note, 2000), r.id);
  return { id: r.id, note: db.prepare('SELECT note FROM item_history WHERE id = ?').get(r.id).note };
}, { area: 'magazzino' });

// A document's file as it was at that point of the history (also a file since replaced, or a document deleted).
route('GET', '/api/items/:id/history/:hid/docs/:doc/file', ({ res, params, query }) => {
  const d = JSON.parse(historyRow(params.id, params.hid).snapshot).docs.find(x => x.id === +params.doc) || fail(404, 'Document not found');
  sendStored(res, d, { inline: !!query.inline });
}, { area: 'documenti' });

// ---------- routes: versions ----------
export const versionsOf = itemId => db.prepare(`SELECT id, item_id, history_id, tag, note, created_by, created_at FROM item_versions
  WHERE item_id = ? ORDER BY id`).all(itemId);

// The name the next version gets when none is given: major.minor.patch, the highest one of the item with the part
// chosen (bump: patch, minor, major) up by one; the first one is 1.0.0.
export const nextTag = (itemId, bump = 'minor') => bumpTag(db.prepare('SELECT tag FROM item_versions WHERE item_id = ?').all(itemId).map(v => v.tag), bump);

const TAG_OK = /^[\p{L}\d][\p{L}\d._+-]{0,39}$/u;
function checkTag(itemId, tag, self = null) {
  if (!TAG_OK.test(tag)) fail(400, 'Version: up to 40 letters, digits and . _ + - (e.g. 1.2.0, rev-B)');
  if (db.prepare('SELECT 1 FROM item_versions WHERE item_id = ? AND tag = ? AND id IS NOT ?').get(itemId, tag, self)) fail(409, 'Version {tag} already exists', { tag });
  return tag;
}

// A version of the item at a point of its history (history_id), by default its state of now.
export function makeVersion(it, user, { tag, bump, note = '', historyId = null } = {}) {
  flushHistory(user.id); // what was just changed is in the history
  const hid = historyId ? historyRow(it.id, historyId).id : lastRow(it.id)?.id;
  if (!hid) fail(409, 'The item has no history yet');
  const t = checkTag(it.id, str(tag, 40) || nextTag(it.id, BUMPS.includes(bump) ? bump : 'minor'));
  const id = insertId(db.prepare('INSERT INTO item_versions (item_id, history_id, tag, note, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)')
    .run(it.id, hid, t, str(note, 500), user.id, now()));
  return { id, tag: t, history_id: hid };
}

route('POST', '/api/items/:id/versions', async ({ params, user, body }) => {
  const b = await body();
  return makeVersion(liveItem(params.id), user, { tag: b.tag, bump: b.bump, note: b.note, historyId: b.history_id });
}, { area: 'magazzino' });

const versionById = id => db.prepare('SELECT * FROM item_versions WHERE id = ?').get(+id) || fail(404, 'Version not found');

route('PATCH', '/api/item-versions/:id', async ({ params, body }) => {
  const v = versionById(params.id);
  const b = await body();
  if (b.tag !== undefined) db.prepare('UPDATE item_versions SET tag = ? WHERE id = ?').run(checkTag(v.item_id, str(b.tag, 40), v.id), v.id);
  if (b.note !== undefined) db.prepare('UPDATE item_versions SET note = ? WHERE id = ?').run(str(b.note, 500), v.id);
}, { area: 'magazzino' });

// A version used by a release stays: the release names it.
route('DELETE', '/api/item-versions/:id', ({ params }) => {
  const v = versionById(params.id);
  const rel = db.prepare('SELECT r.name FROM release_items ri JOIN releases r ON r.id = ri.release_id WHERE ri.version_id = ? LIMIT 1').get(v.id);
  if (rel) fail(409, 'Version {tag} is part of the release "{name}": delete the release first', { tag: v.tag, name: rel.name });
  db.prepare('DELETE FROM item_versions WHERE id = ?').run(v.id);
}, { area: 'magazzino' });

// ---------- routes: releases ----------
// A new release of the tree of item_id: pick says the version of each item of the tree (version id), or "new" for its
// state of now (a version is made if its last one is not already that state); items not in pick are taken as "new".
export function createRelease(root, user, { name, notes = '', pick = {} }) {
  name = str(name, 120) || fail(400, 'The release needs a name');
  flushHistory(user.id);
  return tx(() => {
    const items = treeItems(root.id);
    const rows = items.map(id => {
      const it = db.prepare('SELECT id, code FROM items WHERE id = ?').get(id);
      const want = pick[id] ?? pick[String(id)] ?? 'new';
      let v;
      if (want === 'new') {
        const head = lastRow(id);
        const last = db.prepare('SELECT * FROM item_versions WHERE item_id = ? ORDER BY id DESC LIMIT 1').get(id);
        v = last && head && last.history_id === head.id ? last : versionById(makeVersion(it, user, { note: name }).id);
      } else {
        v = db.prepare('SELECT * FROM item_versions WHERE id = ? AND item_id = ?').get(+want, id) || fail(400, 'The version chosen for {code} is not one of its versions', { code: it.code });
      }
      const snap = db.prepare('SELECT snapshot FROM item_history WHERE id = ?').get(v.history_id).snapshot;
      return { item_id: id, version_id: v.id, tag: v.tag, code: JSON.parse(snap).code, snapshot: snap };
    });
    const set = new Set(items);
    const links = db.prepare('SELECT parent_id, child_id FROM item_links').all()
      .filter(l => set.has(l.parent_id) && set.has(l.child_id)).map(l => [l.parent_id, l.child_id]);
    const id = insertId(db.prepare('INSERT INTO releases (item_id, name, notes, links, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)')
      .run(root.id, name, str(notes, 4000), JSON.stringify(links), user.id, now()));
    const ins = db.prepare('INSERT INTO release_items (release_id, item_id, version_id, tag, code, snapshot) VALUES (?, ?, ?, ?, ?, ?)');
    for (const r of rows) ins.run(id, r.item_id, r.version_id, r.tag, r.code, r.snapshot);
    return { id };
  });
}

route('POST', '/api/releases', async ({ user, body }) => {
  const b = await body();
  return createRelease(liveItem(b.item_id), user, { name: b.name, notes: b.notes, pick: b.pick && typeof b.pick === 'object' ? b.pick : {} });
}, { area: 'magazzino' });

const releaseById = id => db.prepare('SELECT * FROM releases WHERE id = ?').get(+id) || fail(404, 'Release not found');
const releaseItems = rid => db.prepare('SELECT item_id, version_id, tag, code, snapshot FROM release_items WHERE release_id = ? ORDER BY code COLLATE NOCASE').all(rid);

// A release with the state of each of its items as it was released (and, for each, whether it changed since).
route('GET', '/api/releases/:id', ({ params }) => {
  const r = releaseById(params.id);
  return {
    ...r, links: JSON.parse(r.links),
    items: releaseItems(r.id).map(x => {
      const head = lastRow(x.item_id);
      const vh = x.version_id && db.prepare('SELECT history_id FROM item_versions WHERE id = ?').get(x.version_id)?.history_id;
      return { ...x, snapshot: JSON.parse(x.snapshot), exists: !!db.prepare('SELECT 1 FROM items WHERE id = ? AND deleted_at IS NULL').get(x.item_id),
        changed: !!head && (!vh || head.id > vh) };
    }),
  };
}, { area: 'magazzino' });

route('PATCH', '/api/releases/:id', async ({ params, body }) => {
  const r = releaseById(params.id);
  const b = await body();
  if (b.name !== undefined) db.prepare('UPDATE releases SET name = ? WHERE id = ?').run(str(b.name, 120) || r.name, r.id);
  if (b.notes !== undefined) db.prepare('UPDATE releases SET notes = ? WHERE id = ?').run(str(b.notes, 4000), r.id);
}, { area: 'magazzino' });

route('DELETE', '/api/releases/:id', ({ params }) => {
  db.prepare('DELETE FROM releases WHERE id = ?').run(releaseById(params.id).id);
}, { area: 'magazzino' });

route('GET', '/api/releases/:id/items/:item/docs/:doc/file', ({ res, params, query }) => {
  const x = db.prepare('SELECT snapshot FROM release_items WHERE release_id = ? AND item_id = ?').get(+params.id, +params.item) || fail(404, 'Item not found');
  const d = JSON.parse(x.snapshot).docs.find(y => y.id === +params.doc) || fail(404, 'Document not found');
  sendStored(res, d, { inline: !!query.inline });
}, { area: 'documenti' });

// The whole release in a .zip: a folder per item (CODE tag) with its files as they were, and release.txt with the list.
route('GET', '/api/releases/:id/files.zip', ({ res, params }) => {
  const r = releaseById(params.id);
  const items = releaseItems(r.id);
  const safe = s => String(s).replace(/[\\/:*?"<>|\r\n]+/g, '_');
  const files = [];
  const lines = [`${r.name}`, `${r.created_at.slice(0, 10)}`, ''];
  for (const x of items) {
    const s = JSON.parse(x.snapshot);
    lines.push(`${x.code}  ${x.tag}${s.name ? `  ${s.name}` : ''}`);
    const used = new Set();
    for (const d of s.docs) {
      if (d.url) { lines.push(`    ${docLabel(d)}: ${d.url}`); continue; }
      if (!d.stored) continue;
      const file = path.join(UPLOAD_DIR, d.stored);
      if (!fs.existsSync(file)) continue;
      let name = downloadName(d);
      const ext = path.extname(name);
      for (let n = 2; used.has(name.toLowerCase()); n++) name = `${path.basename(name, ext).replace(/ \(\d+\)$/, '')} (${n})${ext}`;
      used.add(name.toLowerCase());
      files.push({ name: `${safe(`${x.code} ${x.tag}`)}/${name}`, data: fs.readFileSync(file) });
      lines.push(`    ${name}${d.version ? `  (${d.version})` : ''}  sha256 ${d.sha256 || '?'}`);
    }
  }
  files.unshift({ name: 'release.txt', data: Buffer.from(`${lines.join('\n')}\n`) });
  const body = zip(files);
  res.writeHead(200, {
    'Content-Type': 'application/zip', 'Content-Length': body.length, 'Cache-Control': 'no-store',
    'Content-Disposition': `attachment; filename="${safe(r.name).replace(/[^\x20-\x7e]|"/g, '_')}.zip"; filename*=UTF-8''${encodeURIComponent(`${safe(r.name)}.zip`)}`,
  });
  res.end(body);
}, { area: 'documenti' });

// ---------- projects ----------
// Whole trees linked to a project (besides single items): the project's page follows all their items, their
// changes, versions and releases.
const visibleProject = (id, uid) => db.prepare(`SELECT p.* FROM projects p WHERE p.id = $id AND p.deleted_at IS NULL AND ${PVIS_ANY}`)
  .get({ id: +id, uid }) || fail(404, 'Project not found');

route('POST', '/api/projects/:id/trees', async ({ params, user, body }) => {
  const p = visibleProject(params.id, user.id);
  const code = str((await body()).code, 64).replace(/^#/, '');
  const it = db.prepare(`SELECT id FROM items WHERE code = $c AND deleted_at IS NULL UNION ALL
    SELECT i.id FROM item_aliases a JOIN items i ON i.id = a.item_id WHERE a.code = $c AND i.deleted_at IS NULL`).get({ c: code })
    || fail(404, 'Item {code} not found', { code });
  db.prepare('INSERT OR IGNORE INTO project_trees (project_id, item_id, created_at) VALUES (?, ?, ?)').run(p.id, it.id, now());
  return { item_id: it.id };
}, { area: 'progetti' });

route('DELETE', '/api/projects/:id/trees/:item', ({ params, user }) => {
  const p = visibleProject(params.id, user.id);
  db.prepare('DELETE FROM project_trees WHERE project_id = ? AND item_id = ?').run(p.id, +params.item);
}, { area: 'progetti' });

// The items a project follows: linked by hand, and all those of its trees (with ?deep=1 its subprojects' too).
export function projectItemIds(projectId, deep = false) {
  const pids = deep ? db.prepare(`WITH RECURSIVE t(id) AS (SELECT ? UNION SELECT p.id FROM projects p JOIN t ON p.parent_id = t.id
    WHERE p.deleted_at IS NULL) SELECT id FROM t`).all(projectId).map(r => r.id) : [projectId];
  const ids = new Set();
  for (const pid of pids) {
    for (const r of db.prepare('SELECT item_id FROM project_items WHERE project_id = ?').all(pid)) ids.add(r.item_id);
    for (const r of db.prepare('SELECT item_id FROM project_trees WHERE project_id = ?').all(pid)) for (const id of treeItems(r.item_id)) ids.add(id);
  }
  return [...ids];
}

// The project's dashboard: the latest changes of its items.
route('GET', '/api/projects/:id/activity', ({ params, user, query }) => {
  const p = visibleProject(params.id, user.id);
  const items = projectItemIds(p.id, !!query.deep);
  return { items, history: recentHistory(items, Math.min(200, +query.limit || 60)) };
}, { area: 'magazzino', level: 'read' });

// ---------- files ----------
// A file still needed: by a document, by a point of some item's history or by a release (purging the trash keeps it).
export const fileKept = stored => !!db.prepare(`SELECT 1 FROM documents WHERE stored = $s
  UNION ALL SELECT 1 FROM item_history WHERE instr(snapshot, $s) > 0
  UNION ALL SELECT 1 FROM release_items WHERE instr(snapshot, $s) > 0
  UNION ALL SELECT 1 FROM mail_attachments WHERE stored = $s LIMIT 1`).get({ s: stored });
