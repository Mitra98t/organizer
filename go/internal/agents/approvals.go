package agents

import (
	"time"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/util"
)

// Approvals (the 0.34 flow, kept in the database): what the policy says waits for the owner (approve: delete, share,
// write, item.qty…) is asked once; the owner answers in the app: allow (this once), always (the action leaves the
// policy's approve list) or deny. The agent repeats the same request (key) once answered: the answer is used once.
// A request nobody answers is forgotten after a day.

// APPROVAL_TTL: how long a request waits for an answer, and an answer for its request to be repeated.
const APPROVAL_TTL = 24 * time.Hour

// Approval is the outcome of Approve: Status ok (go on), pending (asked, ID is the request: wait for the answer),
// denied (the owner said no: ID is the answer, used up).
type Approval struct {
	Status string
	ID     int64
}

// Approve: may the agent do action now? key identifies the request (the same action on the same thing, so that the
// answer applies to the request that was asked about), what is how people read it ("DELETE /api/entries/12").
func Approve(w *db.WS, a *Agent, action, key, what string) Approval {
	if !a.Policy.NeedsApproval(action) {
		return Approval{Status: "ok"}
	}
	since := util.ISO(time.Now().Add(-APPROVAL_TTL))
	if d := w.Get(`SELECT id, status FROM agent_approvals WHERE agent_id = ? AND key = ? AND status != 'pending' AND used_at IS NULL
    AND decided_at > ? ORDER BY id DESC LIMIT 1`, a.ID, key, since); d != nil {
		w.Exec("UPDATE agent_approvals SET used_at = ? WHERE id = ?", util.Now(), d.Get("id"))
		if d.Str("status") == "deny" {
			return Approval{Status: "denied", ID: d.Int("id")}
		}
		return Approval{Status: "ok", ID: d.Int("id")}
	}
	if p := w.Get("SELECT id FROM agent_approvals WHERE agent_id = ? AND key = ? AND status = 'pending' AND created_at > ? ORDER BY id DESC LIMIT 1",
		a.ID, key, since); p != nil {
		return Approval{Status: "pending", ID: p.Int("id")}
	}
	w.Exec("DELETE FROM agent_approvals WHERE created_at <= ? AND (decided_at IS NULL OR decided_at <= ?)", since, since)
	id := w.Exec("INSERT INTO agent_approvals (agent_id, action, key, what, created_at) VALUES (?, ?, ?, ?, ?)",
		a.ID, action, util.Slice16(key, 0, 400), util.Slice16(what, 0, 400), util.Now()).LastInsertID
	notify.Notify([]int64{a.OwnerID}, notify.Note{WS: w.ID, Kind: "mention", Actor: a.ID, URL: "#/impostazioni/agenti",
		Title: notify.T("{actor} asks for your approval", map[string]any{"actor": nameOf(a)}), Body: notify.Plain(what),
		Tag: "agent-ask-" + util.JSString(w.ID) + "-" + util.JSString(a.ID)})
	return Approval{Status: "pending", ID: id}
}

func nameOf(a *Agent) string {
	if a.Name != "" {
		return a.Name
	}
	return a.Username
}

const approvalCols = "id, agent_id, action, key, what, status, created_at, decided_by, decided_at, used_at"

// ApprovalOf is one of the agent's requests (nil when not its own, or forgotten): for the MCP server's
// approval_get.
func ApprovalOf(w *db.WS, a *Agent, id any) *db.Row {
	return w.Get("SELECT "+approvalCols+" FROM agent_approvals WHERE id = ? AND agent_id = ?", util.JSNumber(id), a.ID)
}

// PendingFor are the requests waiting for the person's answer (those of their agents), oldest first.
func PendingFor(w *db.WS, ownerID int64) []*db.Row {
	return w.All("SELECT "+approvalCols+` FROM agent_approvals WHERE status = 'pending' AND created_at > ?
    AND agent_id IN (SELECT id FROM users WHERE bot = 1 AND bot_owner = ?) ORDER BY id`, util.ISO(time.Now().Add(-APPROVAL_TTL)), ownerID)
}

// Decide is the owner's answer (allow, always, deny) to a request of one of their agents: only its owner answers.
// always also takes the action off the agent's approve list.
func Decide(w *db.WS, u *api.User, id any, decision string) {
	r := w.Get("SELECT "+approvalCols+" FROM agent_approvals WHERE id = ?", util.JSNumber(id))
	if r == nil || r.Str("status") != "pending" {
		util.Fail(404, "This request is no longer waiting")
	}
	a := InWorkspace(w.ID, r.Get("agent_id"))
	if a == nil || u.Agent || a.OwnerID != u.ID {
		util.Fail(403, "Only the agent's owner answers")
	}
	if decision != "allow" && decision != "always" && decision != "deny" {
		util.Fail(400, "The answer is allow, always or deny")
	}
	w.Exec("UPDATE agent_approvals SET status = ?, decided_by = ?, decided_at = ? WHERE id = ?", decision, u.ID, util.Now(), r.Get("id"))
	if decision == "always" {
		a.Policy = a.Policy.Without(r.Str("action"))
		savePolicy(a)
	}
}
