package entries_test

import (
	"testing"

	"organizer/internal/apitest"
	"organizer/internal/entries"
	"organizer/internal/util"
)

type who struct {
	c  *apitest.Client
	id float64
}

func people(t *testing.T) (*apitest.Server, who, who, who) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	reg := func(name string) *apitest.Client {
		_, inv := fede.Obj("POST", "/api/admin/invites", nil)
		return s.Register(inv["code"].(string), name, "test-password")
	}
	anna, marco := reg("anna"), reg("marco")
	id := func(c *apitest.Client) float64 {
		_, me := c.Obj("GET", "/api/me", nil)
		return apitest.Path(me, "user", "id").(float64)
	}
	return s, who{fede, id(fede)}, who{anna, id(anna)}, who{marco, id(marco)}
}

func add(t *testing.T, c *apitest.Client, body map[string]any) float64 {
	t.Helper()
	if body["today"] == nil {
		body["today"] = "2026-10-27"
	}
	st, v := c.Obj("POST", "/api/entries", body)
	if st != 200 {
		t.Fatalf("POST /api/entries %v: %d %v", body, st, v)
	}
	return v["id"].(float64)
}

func sees(t *testing.T, c *apitest.Client, id float64) bool {
	t.Helper()
	_, s := c.Obj("GET", "/api/sync", nil)
	for _, e := range s["entries"].([]any) {
		if e.(map[string]any)["id"] == id {
			return true
		}
	}
	return false
}

// Everything is private to whoever creates it (admins included); +person and +all share it; the assignee sees
// it; a subtask is seen by whoever sees the entry above.
func TestVisibility(t *testing.T) {
	_, fede, anna, marco := people(t)
	private := add(t, anna.c, map[string]any{"text": "anna's own"})
	if sees(t, fede.c, private) || !sees(t, anna.c, private) {
		t.Error("private entry: seen by the admin, or not by its creator")
	}
	if st, _ := fede.c.JSON("GET", "/api/entries/"+idStr(private), nil); st != 404 {
		t.Errorf("private entry asked directly: %d", st)
	}
	shared := add(t, anna.c, map[string]any{"text": "for fede +fede"})
	if !sees(t, fede.c, shared) || sees(t, marco.c, shared) {
		t.Error("+fede: not seen by fede, or seen by marco")
	}
	all := add(t, anna.c, map[string]any{"text": "for everyone +all"})
	if !sees(t, marco.c, all) {
		t.Error("+all not seen by marco")
	}
	assigned := add(t, anna.c, map[string]any{"text": "do it", "assignee_id": marco.id})
	if !sees(t, marco.c, assigned) || sees(t, fede.c, assigned) {
		t.Error("assignee does not see it, or someone else does")
	}
	sub := add(t, anna.c, map[string]any{"text": "a step", "parent_id": shared})
	if !sees(t, fede.c, sub) || sees(t, marco.c, sub) {
		t.Error("subtask: not seen by who sees the parent, or seen by someone else")
	}
	// The "Visible to" list: only its creator replaces it.
	if st, _ := fede.c.JSON("PUT", "/api/shares/entry/"+idStr(shared), map[string]any{"users": []any{marco.id}}); st != 403 {
		t.Errorf("PUT shares by someone else: %d", st)
	}
	if st, _ := anna.c.JSON("PUT", "/api/shares/entry/"+idStr(shared), map[string]any{"users": []any{marco.id}}); st != 204 {
		t.Errorf("PUT shares by the creator: %d", st)
	}
	if sees(t, fede.c, shared) || !sees(t, marco.c, shared) {
		t.Error("the list given replaces the previous one")
	}
}

// An entry created offline and sent twice (client_id) is created once; another person's same client_id is theirs.
func TestClientIDIsIdempotent(t *testing.T) {
	_, fede, anna, _ := people(t)
	a := add(t, fede.c, map[string]any{"text": "written offline", "client_id": "c-42", "done": "2026-10-20T08:00:00.000Z"})
	b := add(t, fede.c, map[string]any{"text": "sent again", "client_id": "c-42"})
	if a != b {
		t.Errorf("same client_id: %v then %v", a, b)
	}
	if c := add(t, anna.c, map[string]any{"text": "anna's", "client_id": "c-42"}); c == a {
		t.Error("another person's client_id gave fede's entry")
	}
	_, e := fede.c.Obj("GET", "/api/entries/"+idStr(a), nil)
	if e["title"] != "written offline" || e["done_at"] != "2026-10-20T08:00:00.000Z" || e["client_id"] != "c-42" {
		t.Errorf("entry: %v", e)
	}
}

func TestCleanSubject(t *testing.T) {
	for in, want := range map[string]string{"Re: R: Fwd: I: offer": "offer", "  RE[2]: AW: sv : x ": "x", "Reply": "Reply", "ſv: x": "ſv: x"} {
		if got := entries.CleanSubject(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func idStr(id float64) string { return util.NumberToString(id) }
