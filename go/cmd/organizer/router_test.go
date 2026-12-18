package main

import (
	"fmt"
	"strings"
	"testing"

	"organizer/internal/apitest"
	"organizer/internal/i18n"
	"organizer/internal/perms"
	"organizer/internal/util"
)

func errorOf(v any) string { s, _ := apitest.Path(v, "error").(string); return s }

// The rules of index.js handleApi: CSRF header, tokens and their workspace, admins, translated errors.
func TestRouterRules(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")

	// With the cookie, a change without X-Requested-With is refused (a form on another site cannot set it).
	if st, v := fede.JSON("POST", "/api/workspaces", map[string]any{"name": "X"}, map[string]string{"X-Requested-With": ""}); st != 403 || errorOf(v) != "Invalid request" {
		t.Errorf("CSRF: %d %v", st, v)
	}
	// Errors in the request's language: X-Lang, otherwise Accept-Language.
	if _, v := s.Anon().JSON("GET", "/api/sync", nil, map[string]string{"X-Lang": "it"}); errorOf(v) != "Accesso richiesto" {
		t.Errorf("X-Lang: %v", v)
	}
	if _, v := s.Anon().JSON("GET", "/api/nope", nil, map[string]string{"Accept-Language": "it-IT,it;q=0.9"}); errorOf(v) != "Endpoint inesistente" {
		t.Errorf("Accept-Language: %v", v)
	}
	// Placeholders: {ws}; {_area} translated too.
	_, tok := fede.Obj("POST", "/api/tokens", map[string]any{"name": "bot", "workspace": 1})
	bound := s.WithToken(tok["token"].(string))
	if st, v := bound.JSON("GET", "/api/me", nil, map[string]string{"X-Workspace": "7"}); st != 403 || errorOf(v) != "This token works only in its own workspace" {
		t.Errorf("bound token elsewhere: %d %v", st, v)
	}
	_, tok2 := fede.Obj("POST", "/api/tokens", map[string]any{"name": "cli"})
	free := s.WithToken(tok2["token"].(string))
	if st, v := free.JSON("GET", "/api/me", nil, map[string]string{"X-Workspace": "7", "X-Lang": "it"}); st != 403 || errorOf(v) != "Non fai parte del workspace 7" {
		t.Errorf("not in workspace: %d %v", st, v)
	}
	// A bound token: the routes outside the workspaces are closed, except those that limit themselves to it.
	if st, _ := bound.JSON("POST", "/api/workspaces", map[string]any{"name": "Other"}); st != 403 {
		t.Errorf("bound token creates a workspace: %d", st)
	}
	if st, v := bound.JSON("GET", "/api/workspaces", nil); st != 200 || len(v.([]any)) != 1 {
		t.Errorf("bound token lists: %d %v", st, v)
	}
	if _, v := bound.Obj("GET", "/api/me", nil); v["bound"] != 1.0 {
		t.Errorf("bound: %v", v["bound"])
	}
	// Tokens do not need X-Requested-With.
	if st, _ := free.JSON("PATCH", "/api/tokens/current", map[string]any{"name": "laptop"}, map[string]string{"X-Requested-With": ""}); st != 200 {
		t.Errorf("token without X-Requested-With: %d", st)
	}
	// Workspace admins only; a member without a workspace gets 409 on workspace routes.
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	marco := s.Register(inv["code"].(string), "marco", "marco-password")
	if st, v := marco.JSON("GET", "/api/admin/invites", nil); st != 403 || errorOf(v) != "Workspace admins only" {
		t.Errorf("admin only: %d %v", st, v)
	}
	if st, _ := marco.JSON("POST", "/api/workspaces/1/leave", nil); st != 204 {
		t.Fatalf("leave: %d", st)
	}
	if st, v := marco.JSON("GET", "/api/sync", nil); st != 409 || errorOf(v) != "You are not in any workspace" {
		t.Errorf("no workspace: %d %v", st, v)
	}
	// Permissions: an admin restricts marco; what an area needs is raised (writing documents needs reading the
	// inventory), and admins cannot be restricted.
	_, inv = fede.Obj("POST", "/api/admin/invites", nil)
	if st, _ := marco.JSON("POST", "/api/invites/"+inv["code"].(string)+"/accept", nil); st != 200 {
		t.Fatalf("accept: %d", st)
	}
	_, me := marco.Obj("GET", "/api/me", nil)
	marcoID := fmt.Sprint(apitest.Path(me, "user", "id"))
	st, p := fede.Obj("PATCH", "/api/admin/users/"+marcoID, map[string]any{"perms": map[string]any{"magazzino": "none", "chat": "none"}})
	if st != 200 || apitest.Path(p, "perms", "magazzino") != "read" || apitest.Path(p, "perms", "chat") != "none" || apitest.Path(p, "perms", "canali") != "none" {
		t.Errorf("perms: %d %v", st, p)
	}
	_, sync := marco.Obj("GET", "/api/sync", nil)
	if apitest.Path(sync, "perms", "chat") != "none" {
		t.Errorf("sync perms: %v", sync["perms"])
	}
	_, sync = fede.Obj("GET", "/api/sync", nil)
	if apitest.Path(sync, "memberPerms", marcoID, "chat") != "none" {
		t.Errorf("memberPerms: %v", sync["memberPerms"])
	}
	if st, v := fede.JSON("PATCH", "/api/admin/users/1", map[string]any{"perms": map[string]any{"chat": "none"}}); st != 400 || !strings.HasPrefix(errorOf(v), "Admins always") {
		t.Errorf("restricting an admin: %d %v", st, v)
	}
	// A reset password works and ends marco's sessions.
	_, pw := fede.Obj("PATCH", "/api/admin/users/"+marcoID, map[string]any{"reset_password": true})
	if st, _ := marco.JSON("GET", "/api/me", nil); st != 200 {
		t.Errorf("me: %d", st)
	}
	if _, v := marco.Obj("GET", "/api/me", nil); v["user"] != nil {
		t.Errorf("marco still signed in: %v", v["user"])
	}
	if _, st := s.Login("marco", pw["password"].(string)); st != 200 {
		t.Errorf("new password: %d", st)
	}
}

// AssertCan's message names the area in the reader's language.
func TestAssertCanMessage(t *testing.T) {
	defer func() {
		he, _ := recover().(*util.HttpError)
		if he == nil || he.Status != 403 || i18n.TrIn("it", he.Message, he.Vars) != "Non hai il permesso di vedere l'area Magazzino in questo workspace" {
			t.Fatalf("%v", he)
		}
	}()
	perms.AssertCan(perms.Perms{"magazzino": "none"}, "magazzino")
}
