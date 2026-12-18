package policy

import (
	"testing"

	"organizer/internal/perms"
)

func TestEffectiveIsTheLowest(t *testing.T) {
	p := Default() // voci write, mail none, …
	p.Areas["mail"] = "write"
	owner := perms.Perms{"voci": "read", "mail": "write"}
	r := DefaultRules()
	r.AreasMax["mail"] = "read"
	got := Effective(p, owner, true, r, nil)
	for area, want := range map[string]string{"voci": "read", "mail": "read", "contatti": "none", "progetti": "read", "canali": "none", "agenti": "none", "bot": "none"} {
		if got[area] != want {
			t.Errorf("%s: %s, want %s", area, got[area], want)
		}
	}
	// An admin owner (nil): the policy and the ceiling.
	if got := Effective(p, nil, true, DefaultRules(), nil); got["voci"] != "write" || got["contatti"] != "none" {
		t.Errorf("admin owner: %v", got)
	}
	// The owner left: nothing.
	if got := Effective(p, nil, false, DefaultRules(), nil); got["voci"] != "none" {
		t.Errorf("owner gone: %v", got)
	}
	// The agent's own membership restricted by an admin.
	if got := Effective(p, nil, true, DefaultRules(), perms.Perms{"voci": "read"}); got["voci"] != "read" {
		t.Errorf("membership: %v", got)
	}
}

func TestParseAndApply(t *testing.T) {
	// Stored: a missing area is none (whitelist).
	p := Parse(`{"areas":{"voci":"write"},"scope":"own","approve":["delete"],"maxPerHour":50}`)
	if p.Areas["voci"] != "write" || p.Areas["chat"] != "none" || p.Scope != "own" || p.MaxPerHour != 50 || p.Projects != nil {
		t.Errorf("parsed: %+v", p)
	}
	if Parse("").Scope != "owner" || Parse("not json").MaxPerHour != 300 {
		t.Error("defaults")
	}
	p2, msg := Apply(p, map[string]any{"projects": []any{3.0, 3.0, 7.0}, "tools": []any{"task_*", "search"}})
	if msg != "" || len(p2.Projects) != 2 || !p2.ToolAllowed("task_list") || p2.ToolAllowed("entry_create") || !p2.ToolAllowed("search") {
		t.Errorf("applied: %+v %s", p2, msg)
	}
	for _, bad := range []map[string]any{
		{"areas": map[string]any{"voci": "all"}}, {"areas": map[string]any{"weather": "read"}}, {"scope": "everything"},
		{"projects": []any{-1.0}}, {"tools": []any{"rm -rf"}}, {"approve": "delete"}, {"maxPerHour": 0.0},
	} {
		if _, msg := Apply(p, bad); msg == "" {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestApprovals(t *testing.T) {
	p := Default() // delete, share
	if !p.NeedsApproval("delete") || p.NeedsApproval("write") || p.NeedsApproval("item.qty") {
		t.Error("default approvals")
	}
	p.Approve = []string{"write"}
	if !p.NeedsApproval("delete") || !p.NeedsApproval("item.qty") || p.NeedsApproval("read") {
		t.Error("write covers every change")
	}
	p.Approve = []string{"item"}
	if !p.NeedsApproval("item.qty") {
		t.Error("item covers item.qty")
	}
	if q := Default().Without("delete"); q.NeedsApproval("delete") || !q.NeedsApproval("share") {
		t.Error("always")
	}
}

func TestFromBot(t *testing.T) {
	p := FromBot(map[string]any{"approvals": "ask", "maxPerHour": 50.0}, perms.Perms{"voci": "write", "mail": "none"}, "owner-own")
	if p.Scope != "owner-own" || p.MaxPerHour != 50 || !p.NeedsApproval("write") || p.Areas["mail"] != "none" || p.Areas["chat"] != "write" {
		t.Errorf("ask: %+v", p)
	}
	if p := FromBot(map[string]any{"approvals": "all"}, nil, "own"); p.NeedsApproval("delete") || p.MaxPerHour != 200 {
		t.Errorf("all: %+v", p)
	}
	if p := FromBot(map[string]any{}, nil, "owner"); !p.NeedsApproval("delete") || p.NeedsApproval("write") {
		t.Errorf("edits (default): %+v", p)
	}
}

func TestRules(t *testing.T) {
	r := ParseRules(`{"crossOwner":"off","areasMax":{"mail":"none"}}`)
	if r.CrossOwner != "off" || !r.Channels || r.MaxAgentsPerPerson != 5 || r.AreasMax["mail"] != "none" || r.AreasMax["voci"] != "write" {
		t.Errorf("rules: %+v", r)
	}
}
