package accounts

// Port of test/workspaces.test.js: the data of two workspaces stays separate, roles per workspace.

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/util"
)

func open(t *testing.T) {
	t.Helper()
	t.Setenv("DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.Load()
	Open()
	t.Cleanup(func() {
		db.CloseAll()
		Close()
	})
}

func newAccount(name string) int64 {
	return Acc.Exec("INSERT INTO users (username, name, pass, created_at) VALUES (?, ?, 'x', '2026-01-01')", name, name).LastInsertID
}

// failure runs fn and gives the message it failed with (” if it did not).
func failure(fn func()) (msg string) {
	defer func() {
		if e := recover(); e != nil {
			if he, ok := e.(*util.HttpError); ok {
				msg = he.Message
			} else {
				panic(e)
			}
		}
	}()
	fn()
	return ""
}

func TestWorkspaces(t *testing.T) {
	open(t)

	t.Run("the data of two workspaces stays separate", func(t *testing.T) {
		anna := newAccount("anna")
		a := CreateWorkspace("Lab", anna)
		b := CreateWorkspace("Home", anna)
		if a.Str("file") != "organizer.db" || b.Str("file") != "ws-"+b.Str("id")+".db" {
			t.Fatalf("files: %s %s", a.Str("file"), b.Str("file"))
		}
		add := func(ws *db.Row, title string) {
			Scope(ws).Exec("INSERT INTO entries (kind, title, created_by, created_at, updated_at) VALUES ('todo', ?, ?, '2026-01-01', '2026-01-01')", title, anna)
		}
		add(a, "only in Lab")
		add(b, "only at Home")
		titles := func(ws *db.Row) []string { return db.Strs(Scope(ws).All("SELECT title FROM entries"), "title") }
		if got := titles(a); !slices.Equal(got, []string{"only in Lab"}) {
			t.Errorf("Lab: %v", got)
		}
		if got := titles(b); !slices.Equal(got, []string{"only at Home"}) {
			t.Errorf("Home: %v", got)
		}
		var got []string
		for _, w := range WorkspacesOf(anna) {
			got = append(got, w.Str("name")+":"+w.Str("role"))
		}
		if !slices.Equal(got, []string{"Home:admin", "Lab:admin"}) {
			t.Errorf("workspaces: %v", got)
		}
	})

	t.Run("different roles per workspace and at least one admin", func(t *testing.T) {
		owner := newAccount("owner")
		guest := newAccount("guest")
		ws := CreateWorkspace("Workshop", owner)
		AddMember(ws, guest, "member")
		if RoleIn(ws.Get("id"), guest) != "member" {
			t.Fatal("guest is not a member")
		}
		if msg := failure(func() { RemoveMember(ws, owner) }); !strings.Contains(msg, "only admin") {
			t.Errorf("removing the only admin: %q", msg)
		}
		// The copy of the members in the workspace serves names and foreign keys; whoever leaves stays as a former
		// member.
		RemoveMember(ws, guest)
		if m := Scope(ws).Get("SELECT member FROM users WHERE id = ?", guest); m.Int("member") != 0 {
			t.Errorf("mirror: %v", m)
		}
		if RoleIn(ws.Get("id"), guest) != "" {
			t.Error("guest still has a role")
		}
	})

	t.Run("a transaction of a workspace follows its scope, and rolls back on failure", func(t *testing.T) {
		u := newAccount("tx")
		w := Scope(CreateWorkspace("Tx", u))
		failure(func() {
			w.Tx(func() {
				w.Exec("INSERT INTO items (code, created_at, updated_at) VALUES ('SCH-042', '2026-01-01', '2026-01-01')")
				if w.Get("SELECT COUNT(*) AS n FROM items").Int("n") != 1 {
					t.Error("the transaction does not see its own insert")
				}
				util.Fail(400, "stop")
			})
		})
		if n := w.Get("SELECT COUNT(*) AS n FROM items").Int("n"); n != 0 {
			t.Errorf("rolled back: %d items", n)
		}
		w.Tx(func() {
			w.Exec("INSERT INTO items (code, created_at, updated_at) VALUES ('SCH-042', '2026-01-01', '2026-01-01')")
		})
		if n := w.Get("SELECT COUNT(*) AS n FROM items").Int("n"); n != 1 {
			t.Errorf("committed: %d items", n)
		}
		// The history's triggers noted the item; its first state is what the history would write.
		snap := db.ItemSnapshot(w, w.Get("SELECT id FROM items").Int("id"))
		want := `{"code":"SCH-042","name":"","category":"","firmware":"","location":"","qty":null,"url":"","status":"","notes":"","aliases":[],"children":[],"docs":[]}`
		if got := util.JSON(snap); got != want {
			t.Errorf("snapshot\n got %s\nwant %s", got, want)
		}
		back, _ := db.ParseJSON([]byte(want))
		if db.StateKey(back.(*db.Row)) != db.StateKey(snap) {
			t.Error("state key of a parsed snapshot differs")
		}
	})

	t.Run("permissions are completed and stored in Node's order", func(t *testing.T) {
		owner := newAccount("perm-owner")
		guest := newAccount("perm-guest")
		ws := CreateWorkspace("Perms", owner)
		AddMember(ws, guest, "member")
		SetPerms(ws.Get("id"), guest, map[string]any{"mail": "write", "chat": "none", "canali": "write"})
		stored := Acc.Get("SELECT perms FROM memberships WHERE workspace_id = ? AND user_id = ?", ws.Get("id"), guest).Str("perms")
		want := `{"voci":"write","mail":"write","progetti":"write","magazzino":"write","documenti":"write","contatti":"write","chat":"none","canali":"write","agenti":"none","bot":"none"}`
		if stored != want {
			t.Errorf("stored\n got %s\nwant %s", stored, want)
		}
		if p := PermsIn(ws.Get("id"), guest); p.Joined() != "writewritewritewritewritewritenonewritenonenone" {
			t.Errorf("perms %v", p)
		}
		if PermsIn(ws.Get("id"), owner) != nil {
			t.Error("an admin has restrictions")
		}
	})
}
