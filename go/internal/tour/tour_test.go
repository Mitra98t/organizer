package tour_test

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/tour"

	_ "organizer/internal/chat"
	_ "organizer/internal/contacts"
	_ "organizer/internal/core"
	_ "organizer/internal/documents"
	_ "organizer/internal/entries"
	_ "organizer/internal/history"
	_ "organizer/internal/workspaces"
)

// The tour's workspace in Italian: the fake people, the content in the request's language, the sample files, the
// items' history started; resumed the second time; deleted at the end.
func TestTour(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	if _, v := fede.Obj("GET", "/api/sync", nil); v["onboarded"] != false {
		t.Fatalf("onboarded: %v", v["onboarded"])
	}
	st, start := fede.Obj("POST", "/api/tour/start", nil, map[string]string{"X-Lang": "it"})
	if st != 200 {
		t.Fatalf("start: %d %v", st, start)
	}
	wsID := start["workspace_id"]
	ids := start["ids"].(map[string]any)
	for _, k := range []string{"pdf", "model", "entry"} {
		if _, ok := ids[k].(float64); !ok {
			t.Errorf("ids.%s: %v", k, ids[k])
		}
	}
	if tour.NewThread == nil && ids["thread"] != nil {
		t.Errorf("a thread without the mail package: %v", ids["thread"])
	}
	if _, again := fede.Obj("POST", "/api/tour/start", nil); again["workspace_id"] != wsID {
		t.Errorf("not resumed: %v", again)
	}

	ws := accounts.Scope(accounts.WorkspaceByID(wsID))
	if n := ws.Get("SELECT COUNT(*) AS n FROM users WHERE member = 1").Int("n"); n != 3 {
		t.Errorf("members: %d", n)
	}
	if ws.Get("SELECT 1 FROM entries WHERE title LIKE 'calibrare sensori%' AND assignee_id = 1") == nil {
		t.Error("Anna's todo, in Italian and assigned to fede, is missing")
	}
	if n := ws.Get("SELECT COUNT(*) AS n FROM item_history").Int("n"); n != 6 {
		t.Errorf("history points: %d", n)
	}
	if ws.Get("SELECT 1 FROM item_dirty") != nil {
		t.Error("item_dirty not empty")
	}
	if got := ws.Get("SELECT name FROM chat_channels WHERE id = 1").Str("name"); got != "generale" {
		t.Errorf("channel: %q", got)
	}
	if ws.Get("SELECT 1 FROM doc_notes WHERE z IS NOT NULL") == nil {
		t.Error("the note on the 3D model is missing")
	}
	fede.JSON("POST", "/api/workspaces/"+fmt.Sprint(wsID)+"/switch", nil)
	res := fede.Do("GET", "/api/docs/"+fmt.Sprint(ids["pdf"])+"/file", nil)
	pdf, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(string(pdf), "%PDF-1.4\n") || !strings.Contains(string(pdf), "(SCH-042 - Scheda controllo motori) Tj") {
		t.Errorf("pdf: %s %.300s", res.Header.Get("Content-Type"), pdf)
	}

	if st, _ := fede.JSON("POST", "/api/tour/end", map[string]any{"delete": true}); st != 204 {
		t.Errorf("end: %d", st)
	}
	_, after := fede.Obj("GET", "/api/sync", nil)
	if after["tourWs"] != nil || after["onboarded"] != true {
		t.Errorf("after: tourWs %v onboarded %v", after["tourWs"], after["onboarded"])
	}
}

