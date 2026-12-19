package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"organizer/internal/db"
	"organizer/internal/util"
)

// The agents' log (agent_log): every request of an agent, through the API or as an MCP tool call: what (tool: the
// route, "POST /api/entries", or the tool's name), a digest of its arguments (not the arguments: the log is for
// counting and for the owner to see what it did, not a copy of the data), the outcome (an HTTP status) and how long it
// took. Kept LOG_DAYS days. It is also the rate limit: requests in the last hour against the policy's maxPerHour.

const LOG_DAYS = 30

// FREE are the requests that do not count against an agent's requests per hour, though they are in its log: keeping
// in touch (the data, the event stream, who it is, the MCP inbox waiting for something new) is not work, and an agent
// that listens all day must not run out of requests for what it is there to do. "inbox (wait)" is how the MCP server
// logs the inbox's long-polls (an inbox asked without waiting counts).
var FREE = []string{"GET /api/sync", "GET /api/events", "GET /api/me", "inbox (wait)"}

// Free: the request (a route as the guard logs it, or an MCP tool) does not count against maxPerHour.
func Free(tool string) bool {
	for _, f := range FREE {
		if f == tool {
			return true
		}
	}
	return false
}

// freeSQL is FREE as a SQL list, for Spend.
var freeSQL = func() string {
	out := ""
	for i, f := range FREE {
		if i > 0 {
			out += ", "
		}
		out += "'" + f + "'"
	}
	return out
}()

// Digest is a short fingerprint of a request's arguments.
func Digest(s string) string {
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}

// Log notes a request of the agent.
func Log(w *db.WS, agentID int64, tool, args string, status int, ms int64) {
	id := w.Exec("INSERT INTO agent_log (agent_id, at, tool, args, status, ms) VALUES (?, ?, ?, ?, ?, ?)",
		agentID, util.Now(), util.Slice16(tool, 0, 120), Digest(args), status, ms).LastInsertID
	if id%500 == 0 {
		w.Exec("DELETE FROM agent_log WHERE at < ?", util.ISO(time.Now().Add(-LOG_DAYS*24*time.Hour)))
	}
}

// Spend: whether the agent may make one more request now. 0 = yes; otherwise how many seconds until it may (the
// oldest request of the last hour leaves the window). Refused requests (429) and the FREE ones do not count.
func Spend(w *db.WS, a *Agent) int {
	since := time.Now().Add(-time.Hour)
	r := w.Get("SELECT COUNT(*) AS n, MIN(at) AS first FROM agent_log WHERE agent_id = ? AND at > ? AND status != 429 AND tool NOT IN ("+freeSQL+")",
		a.ID, util.ISO(since))
	if r.Int("n") < int64(a.Policy.MaxPerHour) {
		return 0
	}
	first, ok := util.ParseISO(r.Str("first"))
	if !ok {
		return 60
	}
	return max(1, int(time.Until(first.Add(time.Hour)).Seconds())+1)
}

// LogOf is the agent's log, newest first (before: an id, for the next page).
func LogOf(w *db.WS, agentID int64, limit int, before int64) []*db.Row {
	if before <= 0 {
		before = 1 << 62
	}
	return w.All("SELECT id, at, tool, args, status, ms FROM agent_log WHERE agent_id = ? AND id < ? ORDER BY id DESC LIMIT ?", agentID, before, limit)
}
