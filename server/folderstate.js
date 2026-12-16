// Connected folders (server/folders.js): a folder of somebody's computer, e.g. a file server mounted there, reached
// through the CLI that runs on that computer (org files run). Here what the rest of the server needs: who sees them
// and which are connected now. No routes, so api.js can import it.
import { db } from './db.js';

// Private to whoever connected it, until shared with +person or everyone. No access by role, and none through a bot's
// access to a person's things (bot_access): a bot sees a folder only when it is shared with it.
export const FVIS = `f.deleted_at IS NULL AND (f.created_by = $uid OR f.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'folder' AND s.obj_id = f.id AND s.user_id = $uid))`;

// "workspace:folder" → { res, userId }: the open connection of the computer that has the folder.
export const links = new Map();
export const linkKey = (ws, id) => `${ws}:${id}`;

export const foldersSync = (ws, uid) => db.prepare(`SELECT f.id, f.name, f.host, f.can_write, f.created_by, f.shared_all, f.created_at
  FROM folders f WHERE ${FVIS} ORDER BY f.name COLLATE NOCASE`).all({ uid }).map(f => ({ ...f, online: links.has(linkKey(ws, f.id)) }));
