// The state of an inventory item at one moment, as the history keeps it (history.js): its fields, its alternative
// codes, its components and its documents (with the file each one had). Written for a given connection, not for the
// `db` of the request: the migration that starts the history (db.js) uses it too.
export const ITEM_FIELDS = ['code', 'name', 'category', 'firmware', 'location', 'qty', 'url', 'status', 'notes'];
const DOC_FIELDS = ['id', 'kind', 'label', 'version', 'filename', 'mime', 'size', 'sha256', 'stored', 'url', 'folder_id', 'folder_path'];

// null: the item is not there (purged).
export function itemSnapshot(conn, id) {
  const it = conn.prepare('SELECT * FROM items WHERE id = ?').get(+id);
  if (!it) return null;
  const s = Object.fromEntries(ITEM_FIELDS.map(k => [k, it[k] ?? (k === 'qty' ? null : '')]));
  if (it.deleted_at) s.deleted = true;
  s.aliases = conn.prepare('SELECT code FROM item_aliases WHERE item_id = ? ORDER BY code COLLATE NOCASE').all(it.id).map(r => r.code);
  // Components with their code of that moment (for reading); two states differ by which ones, not by their names.
  s.children = conn.prepare(`SELECT i.id, i.code FROM item_links l JOIN items i ON i.id = l.child_id
    WHERE l.parent_id = ? ORDER BY i.code COLLATE NOCASE`).all(it.id).map(r => ({ id: r.id, code: r.code }));
  s.docs = conn.prepare(`SELECT ${DOC_FIELDS.join(', ')} FROM documents WHERE item_id = ? AND deleted_at IS NULL ORDER BY id`).all(it.id)
    .map(d => Object.fromEntries(DOC_FIELDS.map(k => [k, d[k] ?? null])));
  return s;
}

// The same state for the history: component names left out (a component renamed is not a change of this item).
export const stateKey = s => JSON.stringify({ ...s, children: s.children.map(c => c.id) });
