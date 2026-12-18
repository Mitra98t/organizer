package agents

import (
	"time"

	"organizer/internal/api"
	"organizer/internal/chat"
	"organizer/internal/db"
	"organizer/internal/util"
)

func init() {
	// /api/sync: the agents of the workspace (one's own in full), the tasks one sees, the links that concern one, the
	// ceiling, the requests waiting for one's answer (for an agent: its own still waiting).
	api.Sync("agents", func(s *api.SyncReq) map[string]any {
		w, u := s.C.WS, s.C.User
		var approvals []*db.Row
		if u.Agent {
			approvals = w.All("SELECT "+approvalCols+" FROM agent_approvals WHERE agent_id = ? AND status = 'pending' AND created_at > ? ORDER BY id",
				u.ID, util.ISO(time.Now().Add(-APPROVAL_TTL)))
		} else {
			approvals = PendingFor(w, u.ID)
		}
		return map[string]any{
			"agents":         AgentsFor(w.ID, u.ID),
			"agentTasks":     TasksOf(w, u),
			"agentLinks":     LinksFor(w, u.ID, u.Agent, !u.Agent && chat.CanManageChannels(u)),
			"agentRules":     RulesOf(w.ID),
			"agentApprovals": approvals,
		}
	})
}
