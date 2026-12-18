// Package policy: what an agent may do (its policy, users.policy) and what a workspace allows any agent (its ceiling,
// workspaces.agent_rules), as data: parsing, defaults, validation and the permissions they give. No database here,
// so that both the accounts migration (which converts the bots of 0.34) and package agents (which enforces it) use
// the same rules. See docs/design/AGENTS.md.
package policy

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"

	"organizer/internal/perms"
	"organizer/internal/util"
)

// SCOPES: what of its owner's things an agent sees. owner: everything its owner sees (also what others shared with
// the owner: they shared with the person, and the person delegates); owner-own: only what its owner (or one of the
// owner's agents) created; own: only what the agent created or was shared with it.
var SCOPES = []string{"owner", "owner-own", "own"}

// ACTIONS of a tool or a request: read and write are the area's levels; delete and share need write; send (mail) is
// never allowed to an agent: it writes the draft and hands it over to a person.
var ACTIONS = []string{"read", "write", "delete", "send", "share"}

// CROSS: how far agents may talk beyond their owner's circle. off: only their owner and the owner's agents; people:
// also other people (with a link they consented to), not other people's agents; all: also other people's agents.
var CROSS = []string{"off", "people", "all"}

// Policy is an agent's whitelist: everything not granted is denied.
type Policy struct {
	// Areas: the level per area (perms.AREA_KEYS), none|read|write; at most its owner's and the ceiling's.
	Areas map[string]string `json:"areas"`
	Scope string            `json:"scope"`
	// Projects: nil = all; otherwise entries, journal notes and mail of its owner are seen only in these projects'
	// trees (what the agent itself made or was shared with it stays visible).
	Projects []int64 `json:"projects"`
	// Tools: nil = every MCP tool its areas allow; otherwise only these (a trailing * matches a prefix: "task_*").
	Tools []string `json:"tools"`
	// Approve: the actions that wait for the owner's OK in the app (delete, share, write, item.qty…).
	Approve []string `json:"approve"`
	// MaxPerHour: requests (tool calls) per hour; beyond it 429 with when to retry.
	MaxPerHour int `json:"maxPerHour"`
}

// Default is a new agent's policy: it works on its owner's todos and journal and in the chat, reads projects,
// inventory and documents, nothing of contacts and mail; deleting and sharing wait for the owner.
func Default() Policy {
	return Policy{
		Areas: map[string]string{"voci": "write", "progetti": "read", "magazzino": "read", "documenti": "read",
			"contatti": "none", "mail": "none", "chat": "write"},
		Scope: "owner", Approve: []string{"delete", "share"}, MaxPerHour: 300,
	}
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Parse reads a stored policy (users.policy); empty or broken = the default. An area missing from the stored areas
// is none (whitelist).
func Parse(s string) Policy {
	if strings.TrimSpace(s) == "" {
		return Default()
	}
	var raw map[string]any
	if json.Unmarshal([]byte(s), &raw) != nil || raw == nil {
		return Default()
	}
	p := Policy{Areas: map[string]string{}, Scope: "owner", Approve: []string{}, MaxPerHour: 300}
	if p2, err := Apply(p, raw); err == "" {
		p = p2
	}
	return Complete(p)
}

// Complete fills what a policy lacks: every area (none when missing), a valid scope, a non-nil approve list.
func Complete(p Policy) Policy {
	areas := map[string]string{}
	for _, a := range perms.AREA_KEYS {
		l := p.Areas[a]
		if _, ok := perms.RANK[l]; !ok {
			l = "none"
		}
		areas[a] = l
	}
	p.Areas = areas
	if !has(SCOPES, p.Scope) {
		p.Scope = "owner"
	}
	if p.Approve == nil {
		p.Approve = []string{}
	}
	if p.MaxPerHour <= 0 {
		p.MaxPerHour = 300
	}
	return p
}

// JSON is the policy as stored.
func (p Policy) JSON() string { return util.JSON(p) }

var (
	toolRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,59}\*?$|^\*$`)
	approveRe = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,39}$`)
)

// Apply changes p with the fields given in b (a request's body or a stored policy): only those present. The
// message is the reason when something is invalid ("" = fine).
func Apply(p Policy, b map[string]any) (Policy, string) {
	if v, ok := b["areas"]; ok {
		m, ok := v.(map[string]any)
		if !ok {
			return p, "The areas are an object: area → none, read or write"
		}
		areas := map[string]string{}
		for k, l := range p.Areas {
			areas[k] = l
		}
		for k, l := range m {
			if _, ok := perms.AREAS[k]; !ok {
				return p, "Unknown area"
			}
			s, _ := l.(string)
			if _, ok := perms.RANK[s]; !ok {
				return p, "The level of an area is none, read or write"
			}
			areas[k] = s
		}
		p.Areas = areas
	}
	if v, ok := b["scope"]; ok {
		s, _ := v.(string)
		if !has(SCOPES, s) {
			return p, "The scope is owner, owner-own or own"
		}
		p.Scope = s
	}
	if v, ok := b["projects"]; ok {
		if v == nil {
			p.Projects = nil
		} else {
			list, ok := v.([]any)
			if !ok || len(list) > 200 {
				return p, "The projects are null (all) or a list of project ids"
			}
			ids := []int64{}
			for _, x := range list {
				n := util.JSNumber(x)
				if n != math.Trunc(n) || n <= 0 {
					return p, "The projects are null (all) or a list of project ids"
				}
				if !hasID(ids, int64(n)) {
					ids = append(ids, int64(n))
				}
			}
			p.Projects = ids
		}
	}
	if v, ok := b["tools"]; ok {
		if v == nil {
			p.Tools = nil
		} else {
			list, ok := v.([]any)
			if !ok || len(list) > 100 {
				return p, "The tools are null (all) or a list of tool names"
			}
			tools := []string{}
			for _, x := range list {
				s, _ := x.(string)
				if !toolRe.MatchString(s) {
					return p, "The tools are null (all) or a list of tool names"
				}
				if !has(tools, s) {
					tools = append(tools, s)
				}
			}
			p.Tools = tools
		}
	}
	if v, ok := b["approve"]; ok {
		list, ok := v.([]any)
		if !ok || len(list) > 30 {
			return p, "What waits for approval is a list of actions (delete, share, write…)"
		}
		out := []string{}
		for _, x := range list {
			s, _ := x.(string)
			if !approveRe.MatchString(s) {
				return p, "What waits for approval is a list of actions (delete, share, write…)"
			}
			if !has(out, s) {
				out = append(out, s)
			}
		}
		p.Approve = out
	}
	if v, ok := b["maxPerHour"]; ok {
		n := math.Round(util.JSNumber(v))
		if !(n >= 1 && n <= 5000) {
			return p, "The requests per hour go from 1 to 5000"
		}
		p.MaxPerHour = int(n)
	}
	return p, ""
}

func hasID(list []int64, id int64) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}

// ToolAllowed: the tool is in the policy's list (nil = all). A name ending in * matches a prefix.
func (p Policy) ToolAllowed(tool string) bool {
	if p.Tools == nil {
		return true
	}
	for _, t := range p.Tools {
		if t == tool || t == "*" || strings.HasSuffix(t, "*") && strings.HasPrefix(tool, strings.TrimSuffix(t, "*")) {
			return true
		}
	}
	return false
}

// NeedsApproval: the action waits for the owner's OK. "write" covers every change (delete and share included).
func (p Policy) NeedsApproval(action string) bool {
	if has(p.Approve, action) {
		return true
	}
	base, _, _ := strings.Cut(action, ".")
	if base != action && has(p.Approve, base) {
		return true
	}
	return action != "read" && has(p.Approve, "write")
}

// Without is the policy without action among those to approve (the owner's "always").
func (p Policy) Without(action string) Policy {
	out := []string{}
	for _, a := range p.Approve {
		if a != action {
			out = append(out, a)
		}
	}
	p.Approve = out
	return p
}

// ---------- the ceiling of a workspace ----------

// Rules are what a workspace's admins allow any agent (workspaces.agent_rules).
type Rules struct {
	CrossOwner         string            `json:"crossOwner"`
	Channels           bool              `json:"channels"`
	MaxAgentsPerPerson int               `json:"maxAgentsPerPerson"`
	AreasMax           map[string]string `json:"areasMax"`
}

// DefaultRules: agents may talk to other people (with links they consent to) and join channels, not to other
// people's agents; five agents per person; every area up to write (each agent's policy and owner still apply).
func DefaultRules() Rules {
	r := Rules{CrossOwner: "people", Channels: true, MaxAgentsPerPerson: 5, AreasMax: map[string]string{}}
	for _, a := range perms.AREA_KEYS {
		r.AreasMax[a] = "write"
	}
	return r
}

// ParseRules reads workspaces.agent_rules (empty = the defaults; what is missing keeps its default).
func ParseRules(s string) Rules {
	r := DefaultRules()
	if strings.TrimSpace(s) == "" {
		return r
	}
	var raw map[string]any
	if json.Unmarshal([]byte(s), &raw) != nil || raw == nil {
		return r
	}
	if r2, err := ApplyRules(r, raw); err == "" {
		r = r2
	}
	return r
}

// ApplyRules changes r with the fields given in b; the message is the reason when something is invalid.
func ApplyRules(r Rules, b map[string]any) (Rules, string) {
	if v, ok := b["crossOwner"]; ok {
		s, _ := v.(string)
		if !has(CROSS, s) {
			return r, "Talking beyond the owner's agents is off, people or all"
		}
		r.CrossOwner = s
	}
	if v, ok := b["channels"]; ok {
		r.Channels = util.Truthy(v)
	}
	if v, ok := b["maxAgentsPerPerson"]; ok {
		n := math.Round(util.JSNumber(v))
		if !(n >= 0 && n <= 100) {
			return r, "Agents per person: from 0 to 100"
		}
		r.MaxAgentsPerPerson = int(n)
	}
	if v, ok := b["areasMax"]; ok {
		m, ok := v.(map[string]any)
		if !ok {
			return r, "The areas are an object: area → none, read or write"
		}
		areas := map[string]string{}
		for k, l := range r.AreasMax {
			areas[k] = l
		}
		for k, l := range m {
			if _, ok := perms.AREAS[k]; !ok {
				return r, "Unknown area"
			}
			s, _ := l.(string)
			if _, ok := perms.RANK[s]; !ok {
				return r, "The level of an area is none, read or write"
			}
			areas[k] = s
		}
		r.AreasMax = areas
	}
	return r, ""
}

// JSON is the ceiling as stored.
func (r Rules) JSON() string { return util.JSON(r) }

// ---------- what an agent may do in the end ----------

func lower(a, b string) string {
	if perms.RANK[a] < perms.RANK[b] {
		return a
	}
	return b
}

// Effective is the permissions an agent has: per area the lowest of its policy, its owner's permissions (nil =
// everything; ownerIn false = the owner left the workspace: nothing), the ceiling and its own membership's (nil =
// everything). The capabilities (channels, agents, bots) are never an agent's. Not normalized: an agent gets no
// area because another one needs it.
func Effective(p Policy, owner perms.Perms, ownerIn bool, r Rules, member perms.Perms) perms.Perms {
	out := perms.Perms{}
	for _, a := range perms.AREA_KEYS {
		l := p.Areas[a]
		if _, ok := perms.RANK[l]; !ok {
			l = "none"
		}
		if !ownerIn {
			l = "none"
		} else if owner != nil {
			l = lower(l, level(owner, a))
		}
		if m, ok := r.AreasMax[a]; ok {
			l = lower(l, m)
		}
		if member != nil {
			l = lower(l, level(member, a))
		}
		out[a] = l
	}
	for _, c := range perms.CAP_KEYS {
		out[c] = "none"
	}
	return out
}

func level(p perms.Perms, area string) string {
	l, ok := p[area]
	if !ok {
		return "write"
	}
	return l
}

// LevelOf is the level an action needs: read for read, write for the rest.
func LevelOf(action string) string {
	if action == "read" {
		return "read"
	}
	return "write"
}

// ---------- the bots of 0.34 ----------

// FromBot is the policy of a 0.34 bot (users.agent_conf, its membership's permissions member, nil = everything, and
// scope from its bot_access to its owner's things): the areas of its permissions, its approvals (ask: every change;
// edits: deletions; all: nothing) as the actions to approve, maxPerHour kept.
func FromBot(conf map[string]any, member perms.Perms, scope string) Policy {
	p := Policy{Areas: map[string]string{}, Scope: scope, Approve: []string{}, MaxPerHour: 200}
	for _, a := range perms.AREA_KEYS {
		p.Areas[a] = level(member, a)
	}
	approvals, _ := conf["approvals"].(string)
	switch approvals {
	case "ask":
		p.Approve = []string{"write", "delete", "share"}
	case "all":
	default: // edits, the default of 0.34
		p.Approve = []string{"delete"}
	}
	if n := util.JSNumber(conf["maxPerHour"]); n >= 1 && n <= 5000 && n == math.Trunc(n) {
		p.MaxPerHour = int(n)
	}
	return Complete(p)
}
