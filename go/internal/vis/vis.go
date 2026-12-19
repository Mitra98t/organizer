// Package vis: who sees what, as SQL conditions. Shared by every module that lists entries, projects, contacts,
// notes, mail or folders.
//
// Everything is private to whoever creates it, except inventory and documents. Entries, projects, contacts and
// notes on documents are shared with some people (+person, shares table) or with everyone (+all, shared_all). This
// applies to admins too. An entry is also seen by whoever has to do it (assignee), a subtask by whoever sees the
// entry above. The *_ANY versions include what is in the trash too (deleted_at set). What an agent creates (users.bot
// = 1 in the copy of the members) is seen by the workspace's admins too, and by its owner (bot_owner). Its owner also
// has over what the agent owns the rights of an owner (Mine, Owns): its mail conversations, and deciding who sees,
// deleting for good, what only the creator decides. Not what others share with the agent, nor what it is assigned.
//
// An agent (package agents) also sees its owner's things as its policy's scope says (agent_scope, kept by package
// agents): everything its owner sees (owner), only what its owner or the owner's agents created (owner-own), or
// nothing of theirs (own: only its own and what is shared with it). With a list of projects (agent_projects,
// limited = 1) its owner's entries, journal notes and mail count only in those projects' trees. Each rule is written
// for a viewer `who` ($uid, or the agent's owner, g.owner_id). The conditions use the named parameter $uid
// (db.P{"uid": id}): for a person the agent part is one lookup that finds nothing.
package vis

import "organizer/internal/db"

func sharedBase(kind, a, who string) string {
	return "(" + a + ".created_by = " + who + " OR " + a + `.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = '` + kind + "' AND s.obj_id = " + a + ".id AND s.user_id = " + who + "))"
}

func botMade(a string) string {
	return "EXISTS (SELECT 1 FROM users b WHERE b.id = " + a + `.created_by AND b.bot = 1
  AND (b.bot_owner = $uid OR EXISTS (SELECT 1 FROM users v WHERE v.id = $uid AND v.is_admin = 1)))`
}

// Mine: the owner (or author) column col is the viewer ($uid) or one of the viewer's agents (an agent owns no agent:
// for an agent it is col = $uid). The agent's account may be gone: its copy among the members stays.
func Mine(col string) string { return "(" + col + " = $uid OR " + ofMyAgent(col) + ")" }

func ofMyAgent(col string) string {
	return "EXISTS (SELECT 1 FROM users mb WHERE mb.id = " + col + " AND mb.bot = 1 AND mb.bot_owner = $uid)"
}

// Owns is Mine in Go: owner is uid or one of uid's agents (for checks on a row already read).
func Owns(w *db.WS, uid, owner int64) bool {
	return owner == uid || (owner != 0 && w.Get("SELECT 1 FROM users WHERE id = ? AND bot = 1 AND bot_owner = ?", owner, uid) != nil)
}

// agentSees: the viewer is an agent whose scope gives it what its owner (g.owner_id) created, or what one of the
// owner's agents created (by), or with scope owner what its owner sees (sees); inProjects limits it to the agent's
// projects when it has a list ("1" where projects do not apply).
func agentSees(owner, by, sees, inProjects string) string {
	return `EXISTS (SELECT 1 FROM agent_scope g WHERE g.agent_id = $uid AND g.scope != 'own'
  AND (g.limited = 0 OR ` + inProjects + `)
  AND (` + owner + " = g.owner_id OR EXISTS (SELECT 1 FROM users ob WHERE ob.id = " + by + ` AND ob.bot = 1 AND ob.bot_owner = g.owner_id)
    OR (g.scope = 'owner' AND ` + sees + ")))"
}

// inAgentProjects: one of the projects (a SQL list of project ids, as a SELECT) or one above it is among the agent's.
func inAgentProjects(projects string) string {
	return `EXISTS (WITH RECURSIVE up(id) AS (SELECT x FROM (` + projects + `) WHERE x IS NOT NULL
    UNION SELECT pp.parent_id FROM projects pp JOIN up ON pp.id = up.id WHERE pp.parent_id IS NOT NULL)
  SELECT 1 FROM up JOIN agent_projects ap ON ap.project_id = up.id AND ap.agent_id = g.agent_id)`
}

var (
	entryProjects = inAgentProjects(`SELECT e.project_id AS x UNION SELECT ep.project_id FROM entry_projects ep WHERE ep.entry_id = e.id
    UNION SELECT pe.project_id FROM entries pe WHERE pe.id = e.parent_id`)
	projectProjects = inAgentProjects(`SELECT p.id AS x`)
	threadProjects  = inAgentProjects(`SELECT l.target_id AS x FROM mail_thread_links l WHERE l.thread_id = t.id AND l.kind = 'progetto' AND l.hidden = 0
    UNION SELECT tl.target_id FROM mail_topic_links tl WHERE tl.topic_id = t.topic_id AND tl.kind = 'progetto'`)
)

// agentPart is the part of a condition about agents: owner (the row's owner column), by (its author column), sees
// (the row as seen by someone, given that someone's SQL) and inProjects (the agent's projects).
func agentPart(owner, by string, sees func(who string) string, inProjects string) string {
	return agentSees(owner, by, sees("g.owner_id"), inProjects)
}

func sharedWith(kind, a, inProjects string) string {
	return "(" + sharedBase(kind, a, "$uid") + " OR " + botMade(a) + " OR " +
		agentPart(a+".created_by", a+".created_by", func(who string) string { return sharedBase(kind, a, who) }, inProjects) + ")"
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
// drafts; no admin sees them by role. Those of one's agents are one's own (Mine; not those shared with the agent).
func threadBase(who string) string {
	return "(t.owner_id = " + who + ` OR t.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'mail' AND s.obj_id = t.id AND s.user_id = ` + who + `)
  OR EXISTS (SELECT 1 FROM mail_topics tp WHERE tp.id = t.topic_id AND tp.owner_id = t.owner_id AND (tp.shared_all = 1
    OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'mailtopic' AND s.obj_id = tp.id AND s.user_id = ` + who + "))))"
}

var (
	// VIS_ANY: entries (alias e); PVIS_ANY: projects (alias p); CVIS_ANY: contacts (alias c); NVIS_ANY: notes on
	// documents (alias n); TVIS_ANY: mail conversations (alias t: an agent sees its owner's by its scope, in its
	// projects, the conversation's or its topic's, when it has a list). A list of projects does not limit contacts
	// and notes on documents.
	VIS_ANY  = "(" + entrySees("$uid") + " OR " + botMade("e") + " OR " + agentPart("e.created_by", "e.created_by", entrySees, entryProjects) + ")"
	PVIS_ANY = sharedWith("project", "p", projectProjects)
	CVIS_ANY = sharedWith("contact", "c", "1")
	NVIS_ANY = sharedWith("docnote", "n", "1")
	TVIS_ANY = "(" + threadBase("$uid") + " OR " + ofMyAgent("t.owner_id") + " OR " + agentPart("t.owner_id", "t.owner_id", threadBase, threadProjects) + ")"
	// VIS: entries not in the trash.
	VIS = "e.deleted_at IS NULL AND " + VIS_ANY
	// PVIS: projects not in the trash.
	PVIS = "p.deleted_at IS NULL AND " + PVIS_ANY
)

// FVIS: connected folders (alias f), private to whoever connected it, until shared with +person or everyone. No
// access by role, and none through an agent's scope: an agent sees a folder only when it is shared with it.
const FVIS = `f.deleted_at IS NULL AND (f.created_by = $uid OR f.shared_all = 1
  OR EXISTS (SELECT 1 FROM shares s WHERE s.kind = 'folder' AND s.obj_id = f.id AND s.user_id = $uid))`
