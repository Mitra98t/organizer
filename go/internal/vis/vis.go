// Package vis: who sees what, as SQL conditions (port of the visibility block of server/api.js and of FVIS in
// server/folderstate.js). Shared by every module that lists entries, projects, contacts, notes, mail or folders.
//
// Everything is private to whoever creates it, except inventory and documents. Entries, projects, contacts and
// notes on documents are shared with some people (+person, shares table) or with everyone (+all, shared_all). This
// applies to admins too. An entry is also seen by whoever has to do it (assignee), a subtask by whoever sees the
// entry above. The *_ANY versions include what is in the trash too (deleted_at set). What a bot creates is seen by
// the workspace's admins too, and by whoever made the bot (see bots). A bot also sees what it was given access to
// (bot_access, Settings → Agents): in an area, what a person created (scope created) or everything that person sees
// (scope sees). Each rule is written for a viewer `who` ($uid, or the person of an access, g.person_id).
// The conditions use the named parameter $uid (db.P{"uid": id}).
package vis

func sharedBase(kind, a, who string) string {
	return "(" + a + ".created_by = " + who + " OR " + a + `.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = '` + kind + "' AND s.obj_id = " + a + ".id AND s.user_id = " + who + "))"
}

func botMade(a string) string {
	return "EXISTS (SELECT 1 FROM users b WHERE b.id = " + a + `.created_by AND b.bot = 1
  AND (b.bot_owner = $uid OR EXISTS (SELECT 1 FROM users v WHERE v.id = $uid AND v.is_admin = 1)))`
}

func granted(area, owner, sees string) string {
	return "EXISTS (SELECT 1 FROM bot_access g WHERE g.bot_id = $uid AND g.area = " + area + `
  AND (` + owner + " = g.person_id OR (g.scope = 'sees' AND " + sees + ")))"
}

func sharedWith(kind, a, area string) string {
	return "(" + sharedBase(kind, a, "$uid") + " OR " + botMade(a) + " OR " + granted("'"+area+"'", a+".created_by", sharedBase(kind, a, "g.person_id")) + ")"
}

// TRASH_ALONE: entries to list on their own in the trash: not subtasks deleted with their parent, nor mails deleted
// with their thread (they come back with them). Also for the count in /api/sync.
const TRASH_ALONE = `(e.parent_id IS NULL OR NOT EXISTS (SELECT 1 FROM entries x WHERE x.id = e.parent_id AND x.deleted_at = e.deleted_at))
  AND NOT EXISTS (SELECT 1 FROM mail_threads t WHERE t.id = e.thread_id AND t.deleted_at = e.deleted_at)`

func entryBase(a, who string) string {
	return "(" + sharedBase("entry", a, who) + " OR " + a + ".assignee_id = " + who + ")"
}

func entrySees(who string) string {
	return "(" + entryBase("e", who) + `
  OR (e.parent_id IS NOT NULL AND EXISTS (SELECT 1 FROM entries pe WHERE pe.id = e.parent_id AND ` + entryBase("pe", who) + ")))"
}

// Mail conversations: of their owner (owner_id, not created_by), shared like the rest, one by one or with their
// whole topic (kind 'mailtopic': also the conversations that join it later). The others only read them and prepare
// drafts; no admin sees them by role.
func threadBase(who string) string {
	return "(t.owner_id = " + who + ` OR t.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'mail' AND s.obj_id = t.id AND s.user_id = ` + who + `)
  OR EXISTS (SELECT 1 FROM mail_topics tp WHERE tp.id = t.topic_id AND tp.owner_id = t.owner_id AND (tp.shared_all = 1
    OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'mailtopic' AND s.obj_id = tp.id AND s.user_id = ` + who + "))))"
}

var (
	// VIS_ANY: entries (alias e); the area of an access is the entry's kind (todo, note, mail).
	VIS_ANY = "(" + entrySees("$uid") + " OR " + botMade("e") + " OR " + granted("e.kind", "e.created_by", entrySees("g.person_id")) + ")"
	// PVIS_ANY: projects (alias p).
	PVIS_ANY = sharedWith("project", "p", "projects")
	// CVIS_ANY: contacts (alias c).
	CVIS_ANY = sharedWith("contact", "c", "contacts")
	// NVIS_ANY: notes on documents (alias n).
	NVIS_ANY = sharedWith("docnote", "n", "docnotes")
	// VIS: entries not in the trash.
	VIS = "e.deleted_at IS NULL AND " + VIS_ANY
	// TVIS_ANY: mail conversations (alias t). A bot with access to a person's mail: their conversations (scope
	// created) or all those they see (scope sees).
	TVIS_ANY = "(" + threadBase("$uid") + " OR " + granted("'mail'", "t.owner_id", threadBase("g.person_id")) + ")"
	// PVIS: projects not in the trash.
	PVIS = "p.deleted_at IS NULL AND " + PVIS_ANY
)

// FVIS: connected folders (alias f), private to whoever connected it, until shared with +person or everyone. No
// access by role, and none through a bot's access to a person's things (bot_access): a bot sees a folder only when
// it is shared with it.
const FVIS = `f.deleted_at IS NULL AND (f.created_by = $uid OR f.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'folder' AND s.obj_id = f.id AND s.user_id = $uid))`
