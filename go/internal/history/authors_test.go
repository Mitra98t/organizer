package history_test

import (
	"fmt"
	"sync"
	"testing"

	"organizer/internal/apitest"
	_ "organizer/internal/core"
	_ "organizer/internal/entries"
	_ "organizer/internal/history"
)

// Two people change items at the same moment: each change is written in the history with its own author. Node served
// one request at a time; here requests run in parallel, and without the workspace's writer (db.WS.Locking) one
// request's flush could take the other's items and sign them.
func TestAuthorsOfParallelChanges(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	anna := s.Register(inv["code"].(string), "anna", "anna-password")
	idOf := func(c *apitest.Client) any {
		_, me := c.Obj("GET", "/api/me", nil)
		return apitest.Path(me, "user", "id")
	}
	who := map[*apitest.Client]any{fede: idOf(fede), anna: idOf(anna)}

	const n = 60
	items := make([]any, n)
	for i := range items {
		status, it := fede.Obj("POST", "/api/items", map[string]any{"code": fmt.Sprintf("SCH-%03d", i), "name": "Relay board"})
		if status != 200 {
			t.Fatalf("POST /api/items: %d", status)
		}
		items[i] = it["id"]
	}
	// Even items changed by fede, odd ones by anna, all at once, several times.
	by := func(i int) *apitest.Client {
		if i%2 == 0 {
			return fede
		}
		return anna
	}
	for round := range 2 {
		var wg sync.WaitGroup
		for i, id := range items {
			wg.Add(1)
			go func() {
				defer wg.Done()
				by(i).Do("PATCH", fmt.Sprintf("/api/items/%v", id), map[string]any{"name": fmt.Sprintf("Relay board rev %d", round)}).Body.Close()
			}()
		}
		wg.Wait()
	}
	for i, id := range items {
		_, h := fede.Obj("GET", fmt.Sprintf("/api/items/%v/history", id), nil)
		rows := h["history"].([]any)
		// Edits of one field by one person close together are merged in one state: the last one is the change's.
		if got := rows[len(rows)-1].(map[string]any)["user_id"]; got != who[by(i)] {
			t.Errorf("item %d: last change signed by %v, made by %v", i, got, who[by(i)])
		}
		for _, r := range rows[1:] {
			if got := r.(map[string]any)["user_id"]; got != who[by(i)] {
				t.Errorf("item %d: a change signed by %v, only %v changed it", i, got, who[by(i)])
			}
		}
	}
}
