package agents

import (
	"organizer/internal/agents/policy"
	"organizer/internal/db"
)

// Links: who talks to whom. Principals are people and agents; a message (chat message, mention, task, assignment,
// share) from one to another goes through only if:
//   - neither is an agent (people talk freely, as before);
//   - an agent and its owner, or two agents of the same owner (always);
//   - otherwise an active link (agent_links) of the agent with the other side, in the right direction: opened by
//     the agent's owner, active once the other side consented (the person, the other agent's owner, a channel's
//     managers), and allowed by the workspace's ceiling (lowering it suspends the links above it; raising it again
//     brings them back: the suspension is not stored, it is read from the rules).
// Reading is separate: a link lets messages through, what an agent reads is still its policy and the usual sharing.

// principal: a member of the workspace as the links see it (from its copy of the members: an agent is bot = 1 with
// its owner in bot_owner).
type principal struct {
	ID    int64
	Agent bool
	Owner int64
}

func principalOf(w *db.WS, id int64) *principal {
	r := w.Get("SELECT id, bot, bot_owner FROM users WHERE id = ?", id)
	if r == nil {
		return nil
	}
	return &principal{ID: r.Int("id"), Agent: r.Truthy("bot"), Owner: r.Int("bot_owner")}
}

func (p *principal) kind() string {
	if p.Agent {
		return "agent"
	}
	return "person"
}

// Suspended: the ceiling does not allow a link of this kind now (a person: crossOwner off; another person's agent:
// crossOwner not all; a channel: channels off).
func Suspended(r policy.Rules, peerKind string) bool {
	switch peerKind {
	case "person":
		return r.CrossOwner == "off"
	case "agent":
		return r.CrossOwner != "all"
	case "channel":
		return !r.Channels
	}
	return true
}

// StatusOf is a link's status as it works now: pending (waiting for consent), active, suspended (by the ceiling).
func StatusOf(r policy.Rules, l *db.Row) string {
	if l.Str("status") != "active" {
		return "pending"
	}
	if Suspended(r, l.Str("peer_kind")) {
		return "suspended"
	}
	return "active"
}

// linked: the agent has a working link with the peer in that direction (out: the agent speaks; in: the peer does).
func linked(w *db.WS, r policy.Rules, agentID int64, peerKind string, peerID int64, out bool) bool {
	dir := "in"
	if out {
		dir = "out"
	}
	l := w.Get("SELECT status, peer_kind FROM agent_links WHERE agent_id = ? AND peer_kind = ? AND peer_id = ? AND direction IN (?, 'both')",
		agentID, peerKind, peerID, dir)
	return l != nil && StatusOf(r, l) == "active"
}

// Talk: from may send to (a message, a mention, a task, an assignment, a share). People among themselves always;
// an agent with its owner and its owner's other agents always; anything else involving an agent through a link.
func Talk(w *db.WS, from, to int64) bool {
	if from == to {
		return true
	}
	a, b := principalOf(w, from), principalOf(w, to)
	if a == nil || b == nil {
		return false
	}
	if !a.Agent && !b.Agent {
		return true
	}
	if a.Agent && a.Owner == b.ID || b.Agent && b.Owner == a.ID || a.Agent && b.Agent && a.Owner == b.Owner {
		return true
	}
	r := RulesOf(w.ID)
	if a.Agent && linked(w, r, a.ID, b.kind(), b.ID, true) {
		return true
	}
	return b.Agent && linked(w, r, b.ID, a.kind(), a.ID, false)
}

// directOther is the other member of a private chat (0 when the channel is not a private chat of two).
func directOther(w *db.WS, channelID, me int64) int64 {
	c := w.Get("SELECT direct FROM chat_channels WHERE id = ? AND deleted_at IS NULL", channelID)
	if c == nil || !c.Truthy("direct") {
		return 0
	}
	return w.Get("SELECT user_id FROM chat_members WHERE channel_id = ? AND user_id != ?", channelID, me).Int("user_id")
}

// TalkChannel: the agent may write in the channel: a private chat with someone it talks to, or a channel it has a
// working link with (its managers consented).
func TalkChannel(w *db.WS, agentID, channelID int64) bool {
	if other := directOther(w, channelID, agentID); other != 0 {
		return Talk(w, agentID, other)
	}
	return linked(w, RulesOf(w.ID), agentID, "channel", channelID, true)
}

// HearsIn: the agent takes part in the channel through a link (in or both): people there may mention it.
func HearsIn(w *db.WS, agentID, channelID int64) bool {
	return linked(w, RulesOf(w.ID), agentID, "channel", channelID, false)
}

// Reaches: a message of from in the channel reaches to (a notification, an agent's inbox). mentioned: to was named
// in it (+name; in a private chat every message is for the other). People reach each other as always. An agent hears
// a channel it takes part in through a link (HearsIn), and is reached by a mention only from someone it talks to;
// what its owner writes elsewhere is not for it unless it is mentioned. A person is reached by an agent the way
// checkChat let the agent write: talking to them, or through the channel's link.
func Reaches(w *db.WS, from, to, channelID int64, mentioned bool) bool {
	f, t := principalOf(w, from), principalOf(w, to)
	if f == nil || t == nil {
		return false
	}
	if !f.Agent && !t.Agent {
		return true
	}
	if t.Agent {
		return HearsIn(w, to, channelID) || mentioned && Talk(w, from, to)
	}
	return Talk(w, from, to) || TalkChannel(w, from, channelID)
}

// LinkView is a link as the app shows it: its status as it works now and the names of both sides.
func LinkView(w *db.WS, r policy.Rules, l *db.Row) *db.Row {
	out := l.Clone()
	out.Set("status", StatusOf(r, l))
	out.Set("owner_id", w.Get("SELECT bot_owner FROM users WHERE id = ?", l.Get("agent_id")).Get("bot_owner"))
	return out
}

const linkCols = "id, agent_id, peer_kind, peer_id, direction, status, created_by, created_at, consent_by, consent_at"

// LinksFor are the links that concern the user: those of their agents, those with them, those with their agents
// and, for whoever manages the channels, those with channels. For an agent: its own and those with it.
func LinksFor(w *db.WS, uid int64, agent bool, managesChannels bool) []*db.Row {
	r := RulesOf(w.ID)
	var rows []*db.Row
	if agent {
		rows = w.All("SELECT "+linkCols+" FROM agent_links WHERE agent_id = $uid OR (peer_kind = 'agent' AND peer_id = $uid) ORDER BY id", db.P{"uid": uid})
	} else {
		ch := "0"
		if managesChannels {
			ch = "1"
		}
		rows = w.All("SELECT "+linkCols+` FROM agent_links WHERE agent_id IN (SELECT id FROM users WHERE bot = 1 AND bot_owner = $uid)
      OR (peer_kind = 'person' AND peer_id = $uid)
      OR (peer_kind = 'agent' AND peer_id IN (SELECT id FROM users WHERE bot = 1 AND bot_owner = $uid))
      OR (peer_kind = 'channel' AND `+ch+` = 1) ORDER BY id`, db.P{"uid": uid})
	}
	out := make([]*db.Row, 0, len(rows))
	for _, l := range rows {
		out = append(out, LinkView(w, r, l))
	}
	return out
}

// Peers are whom the agent may talk to now: its owner, its owner's other agents and the working links (for the MCP
// server's peers tool): kind (person, agent, channel), id, how (owner, sibling, link) and direction.
func Peers(w *db.WS, a *Agent) []*db.Row {
	out := []*db.Row{db.NewRow("kind", "person", "id", a.OwnerID, "how", "owner", "direction", "both")}
	for _, s := range Siblings(a) {
		out = append(out, db.NewRow("kind", "agent", "id", s.ID, "how", "sibling", "direction", "both"))
	}
	r := RulesOf(w.ID)
	for _, l := range w.All("SELECT "+linkCols+" FROM agent_links WHERE agent_id = ? ORDER BY id", a.ID) {
		if StatusOf(r, l) == "active" {
			out = append(out, db.NewRow("kind", l.Get("peer_kind"), "id", l.Get("peer_id"), "how", "link", "direction", l.Get("direction")))
		}
	}
	// Links other people's agents opened with this one (their direction is from their side).
	for _, l := range w.All("SELECT "+linkCols+" FROM agent_links WHERE peer_kind = 'agent' AND peer_id = ? ORDER BY id", a.ID) {
		if StatusOf(r, l) == "active" {
			dir := l.Str("direction")
			switch dir {
			case "in":
				dir = "out"
			case "out":
				dir = "in"
			}
			out = append(out, db.NewRow("kind", "agent", "id", l.Get("agent_id"), "how", "link", "direction", dir))
		}
	}
	return out
}
