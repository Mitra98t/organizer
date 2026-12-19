package accounts

// Contract: accounts and sessions (setup, login, logout, invites, the account), the CSRF header, the error answers,
// API tokens, workspaces, the admin's people. (test/contract-auth.test.js)

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	. "organizer/contract"
)

// GET /api/me → user: the account.
var ACCOUNT = []string{"agent_conf", "agent_dir", "agent_effort", "agent_model", "id", "kind", "lang", "last_workspace_id", "name", "owner_id",
	"username", "workspace_id"}

var TOKEN_ROW = []string{"created_at", "current", "hint", "id", "last_agent", "last_used_at", "name", "workspace_id", "workspace_name"}

// meAnon is GET /api/me without a session on a server already set up.
var meAnon = map[string]any{"user": nil, "setup": false, "workspaces": []any{}, "workspace": nil, "bound": nil}

func TestAuth(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")

	t.Run("setup: only once, on an empty server; the first account is admin of its first workspace", func(t *testing.T) {
		fresh := Start(t, Opts{NoSetup: true})
		defer fresh.Stop()
		me := fresh.JSON(t, "GET", "/me", nil, NoCookie)
		Equal(t, me.Body, map[string]any{"user": nil, "setup": true, "workspaces": []any{}, "workspace": nil, "bound": nil})
		IsError(t, fresh.JSON(t, "POST", "/setup", map[string]any{"username": "x", "password": PASSWORD}, NoCookie), 400,
			`Username: 2-32 characters among letters, digits, . _ - (not "all" nor "tutti")`)
		IsError(t, fresh.JSON(t, "POST", "/setup", map[string]any{"username": "all", "password": PASSWORD}, NoCookie), 400, regexp.MustCompile(`not "all"`))
		IsError(t, fresh.JSON(t, "POST", "/setup", map[string]any{"username": "fede", "password": "short"}, NoCookie), 400, "The password needs at least 8 characters")
		r := fresh.JSON(t, "POST", "/setup", map[string]any{"username": "fede", "password": PASSWORD, "workspace": "Lab"}, NoCookie)
		Equal(t, r.Status, 200)
		// The session cookie: sid, HttpOnly, the whole site.
		Match(t, r.Header.Get("Set-Cookie"), `^sid=[^;]+; Path=/; HttpOnly; SameSite=Lax; Max-Age=\d+`, "set-cookie")
		HasKeys(t, r.Body, []string{"user"})
		HasKeys(t, r.Get("user"), ACCOUNT, "user")
		Equal(t, []any{r.Get("user", "username"), r.Get("user", "name"), r.Get("user", "kind")}, []any{"fede", "fede", "person"})
		cookie := cookieOfRes(r)
		mine := fresh.JSON(t, "GET", "/me", nil, Cookie(cookie))
		Equal(t, mine.Get("workspaces"), []any{map[string]any{"id": mine.Get("workspace", "id"), "name": "Lab", "role": "admin", "tour": 0}})
		IsError(t, fresh.JSON(t, "POST", "/setup", map[string]any{"username": "other", "password": PASSWORD}, NoCookie), 403, "Setup already done")
	})

	t.Run("me: without a session, with a session", func(t *testing.T) {
		Equal(t, srv.JSON(t, "GET", "/me", nil, NoCookie).Body, meAnon)
		me := srv.JSON(t, "GET", "/me", nil)
		HasKeys(t, me.Body, []string{"bound", "setup", "user", "workspace", "workspaces"}, "me")
		HasKeys(t, me.Get("user"), ACCOUNT, "me.user")
		Equal(t, me.Get("user", "id"), srv.User["id"])
		Equal(t, me.Get("setup"), false)
		Equal(t, me.Get("bound"), nil)
		HasKeys(t, me.Get("workspace"), []string{"id", "name", "role"}, "me.workspace")
		// The default name of the first one.
		Equal(t, me.Get("workspace"), map[string]any{"id": me.Get("workspaces", 0, "id"), "name": "Main", "role": "admin"})
		for _, w := range me.List("workspaces") {
			HasKeys(t, w, []string{"id", "name", "role", "tour"}, "me.workspaces[]")
		}
	})

	t.Run("login and logout: wrong credentials, the session, closed by logout", func(t *testing.T) {
		IsError(t, srv.JSON(t, "POST", "/login", map[string]any{"username": "anna", "password": "not-her-password"}, NoCookie), 401, "Wrong credentials")
		IsError(t, srv.JSON(t, "POST", "/login", map[string]any{"username": "nobody", "password": PASSWORD}, NoCookie), 401, "Wrong credentials")
		r := srv.JSON(t, "POST", "/login", map[string]any{"username": "anna", "password": PASSWORD}, NoCookie)
		Equal(t, r.Status, 200)
		HasKeys(t, r.Body, []string{"user"})
		Equal(t, r.Get("user", "username"), "anna")
		cookie := cookieOfRes(r)
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Cookie(cookie)).Status, 200)

		out := srv.JSON(t, "POST", "/logout", nil, Cookie(cookie))
		Equal(t, out.Status, 200)
		Equal(t, out.Body, map[string]any{"ok": true})
		Match(t, out.Header.Get("Set-Cookie"), `^sid=; .*Max-Age=0`, "set-cookie")
		IsError(t, srv.JSON(t, "GET", "/sync", nil, Cookie(cookie)), 401, "Login required")
		// Without a session it is fine too.
		Equal(t, srv.JSON(t, "POST", "/logout", nil, NoCookie).Status, 200)
	})

	t.Run("errors: the JSON shape, the CSRF header, unknown endpoints, invalid JSON, the language", func(t *testing.T) {
		// A change with the cookie needs the app's header: a form of another site cannot set it.
		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "from a form"}, NoCSRF), 403, "Invalid request")
		IsError(t, srv.JSON(t, "GET", "/no-such-thing", nil), 404, "No such endpoint")
		IsError(t, srv.JSON(t, "DELETE", "/sync", nil), 404, "No such endpoint") // a known path with another method
		IsError(t, srv.JSON(t, "POST", "/entries", nil, Raw("{not json", "application/json")), 400, "Invalid JSON")
		IsError(t, srv.JSON(t, "GET", "/entries/999999", nil), 404, "Entry not found")
		// The language: X-Lang (the app, the CLI), otherwise Accept-Language.
		IsError(t, srv.JSON(t, "GET", "/sync", nil, NoCookie, Lang("it")), 401, "Accesso richiesto")
		IsError(t, srv.JSON(t, "GET", "/sync", nil, NoCookie, Header("Accept-Language", "it-IT,it;q=0.9")), 401, "Accesso richiesto")
		IsError(t, srv.JSON(t, "GET", "/entries/999999", nil, Lang("it")), 404, "Voce non trovata")
		IsError(t, srv.JSON(t, "GET", "/admin/invites", nil, Cookie(anna.Cookie), Lang("it")), 403, "Solo per gli admin del workspace")

		health := srv.JSON(t, "GET", "/healthz", nil, NoCookie)
		Equal(t, []any{health.Status, health.Body}, []any{200, map[string]any{"ok": true}})
	})

	t.Run("info and changelog: without a session, and the What's new page", func(t *testing.T) {
		info := srv.JSON(t, "GET", "/info", nil, NoCookie).Obj()
		// minApp: the oldest native app this server works with (semver; the app asks to be updated below it).
		min, _ := info["minApp"].(string)
		Match(t, min, `^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`, "minApp")
		delete(info, "minApp")
		Equal(t, info, map[string]any{"app": "organizer", "version": Version(t), "api": 1})
		r := srv.JSON(t, "GET", "/changelog", nil)
		Equal(t, r.Status, 200)
		Match(t, r.Header.Get("Content-Type"), `^text/markdown`, "content-type")
		changelog, err := os.ReadFile(filepath.Join(Root, "CHANGELOG.md"))
		if err != nil {
			t.Fatal(err)
		}
		True(t, r.Text() == string(changelog), "the changelog is CHANGELOG.md")
		IsError(t, srv.JSON(t, "GET", "/changelog", nil, NoCookie), 401, "Login required")
	})

	t.Run("invites: seen without a session, used to register or by someone already in, deleted", func(t *testing.T) {
		inv := srv.JSON(t, "POST", "/admin/invites", nil)
		HasKeys(t, inv.Body, []string{"code", "expires_at"}, "invite")
		code := inv.Str("code")
		Match(t, code, `^[A-Z0-9]{10}$`, "code") // typed by hand: upper case letters and digits
		True(t, IsISO(inv.Get("expires_at")), "expires_at is ISO")
		list := srv.JSON(t, "GET", "/admin/invites", nil).List()
		for _, i := range list {
			HasKeys(t, i, []string{"code", "created_at", "expires_at"}, "invites[]")
		}
		True(t, Find(list, "code", code) != nil, "the invite is listed")
		// Members cannot see nor make them.
		IsError(t, srv.JSON(t, "POST", "/admin/invites", nil, Cookie(anna.Cookie)), 403, "Workspace admins only")

		Equal(t, srv.JSON(t, "GET", "/invites/"+code, nil, NoCookie).Body, map[string]any{"workspace": "Main"})
		// Lower case works too (codes are written by hand).
		Equal(t, srv.JSON(t, "GET", "/invites/"+strings.ToLower(code), nil, NoCookie).Status, 200)
		IsError(t, srv.JSON(t, "GET", "/invites/NOPE123456", nil, NoCookie), 404, "Invalid or expired invite")
		IsError(t, srv.JSON(t, "POST", "/register", map[string]any{"code": "NOPE123456", "username": "luca", "password": PASSWORD}, NoCookie), 400, "Invalid or expired invite")
		IsError(t, srv.JSON(t, "POST", "/register", map[string]any{"code": code, "username": "anna", "password": PASSWORD}, NoCookie), 409, "Username already taken")

		// Deleted: it no longer works.
		Equal(t, srv.JSON(t, "DELETE", "/admin/invites/"+code, nil).Status, 204)
		IsError(t, srv.JSON(t, "GET", "/invites/"+code, nil, NoCookie), 404, "Invalid or expired invite")

		// Register: a member of the workspace, logged in.
		inv2 := srv.JSON(t, "POST", "/admin/invites", nil).Str("code")
		reg := srv.JSON(t, "POST", "/register", map[string]any{"code": inv2, "username": "marco", "password": PASSWORD, "name": "Marco"}, NoCookie)
		Equal(t, reg.Status, 200)
		marco := cookieOfRes(reg)
		Equal(t, reg.Get("user", "name"), "Marco")
		Equal(t, srv.JSON(t, "GET", "/me", nil, Cookie(marco)).Get("workspace", "role"), "member")
		// An invite is used once.
		IsError(t, srv.JSON(t, "GET", "/invites/"+inv2, nil, NoCookie), 404, "Invalid or expired invite")

		// Someone already in the app accepts an invite to another workspace: they join it and it becomes their active one.
		home := srv.JSON(t, "POST", "/workspaces", map[string]any{"name": "Home lab"}, Cookie(marco)).Num("id")
		inv3 := srv.JSON(t, "POST", "/admin/invites", nil, Cookie(marco)).Str("code")
		acc := srv.JSON(t, "POST", "/invites/"+inv3+"/accept", nil)
		Equal(t, acc.Body, map[string]any{"workspace": map[string]any{"id": home, "name": "Home lab"}})
		Equal(t, srv.JSON(t, "GET", "/me", nil).Get("workspace"), map[string]any{"id": home, "name": "Home lab", "role": "member"})
		IsError(t, srv.JSON(t, "POST", "/invites/"+inv3+"/accept", nil), 400, "Invalid or expired invite")
		main := Find(srv.JSON(t, "GET", "/workspaces", nil).Body, "name", "Main")["id"]
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/switch", main), nil).Body, map[string]any{"id": main})
		Equal(t, srv.JSON(t, "GET", "/me", nil).Get("workspace", "id"), main)
	})

	t.Run("the account: name, password, rules for the contacts not to suggest", func(t *testing.T) {
		c := srv.Login(t, "anna", PASSWORD)
		named := srv.JSON(t, "PATCH", "/me", map[string]any{"name": "Anna B"}, Cookie(c))
		Equal(t, named.Status, 200)
		HasKeys(t, named.Body, []string{"user"})
		Equal(t, named.Get("user", "name"), "Anna B")
		Equal(t, Find(srv.JSON(t, "GET", "/sync", nil).Get("users"), "username", "anna")["name"], "Anna B")

		IsError(t, srv.JSON(t, "PATCH", "/me", map[string]any{"current": "wrong-one", "password": "new-password-1"}, Cookie(c)), 400, "Wrong current password")
		IsError(t, srv.JSON(t, "PATCH", "/me", map[string]any{"current": PASSWORD, "password": "short"}, Cookie(c)), 400, "The password needs at least 8 characters")
		Equal(t, srv.JSON(t, "PATCH", "/me", map[string]any{"current": PASSWORD, "password": "new-password-1"}, Cookie(c)).Status, 200)
		srv.Login(t, "anna", "new-password-1")
		Equal(t, srv.JSON(t, "PATCH", "/me", map[string]any{"current": "new-password-1", "password": PASSWORD}, Cookie(c)).Status, 200)

		srv.JSON(t, "PATCH", "/me", map[string]any{"mailIgnore": []any{"Noreply@", "noreply@", " newsletter "}}, Cookie(c))
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Cookie(c)).Get("mailIgnore"), []any{"noreply@", "newsletter"})
	})

	t.Run("tokens: made from the app, listed, named by themselves, bound to a workspace, revoked", func(t *testing.T) {
		made := srv.JSON(t, "POST", "/tokens", map[string]any{"name": "backup script"})
		Equal(t, made.Status, 200)
		HasKeys(t, made.Body, []string{"id", "name", "token", "workspace_id"}, "token")
		token, id := made.Str("token"), made.Get("id")
		Match(t, token, `^org_[\w-]{20,}$`, "token")
		Equal(t, made.Get("workspace_id"), nil)
		IsError(t, srv.JSON(t, "POST", "/tokens", map[string]any{}), 400, `Give the token a name (e.g. "telegram bot")`)
		IsError(t, srv.JSON(t, "POST", "/tokens", map[string]any{"name": "from a token"}, Token(token)), 403, "Tokens are created from the app or with username and password")

		// A token needs no X-Requested-With.
		Equal(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "from the script"}, Token(token)).Status, 200)
		list := srv.JSON(t, "GET", "/tokens", nil, Token(token)).List()
		for _, x := range list {
			HasKeys(t, x, TOKEN_ROW, "tokens[]")
		}
		row := Find(list, "id", id)
		Equal(t, []any{row["name"], row["hint"], row["current"]}, []any{"backup script", token[len(token)-4:], true})
		True(t, IsISO(row["last_used_at"]), "last_used_at is ISO")
		Equal(t, Find(srv.JSON(t, "GET", "/tokens", nil).Body, "id", id)["current"], false) // from the app

		// The token in use renames itself (the CLI writes the computer's name).
		Equal(t, srv.JSON(t, "PATCH", "/tokens/current", map[string]any{"name": "lab-pc"}, Token(token)).Body, map[string]any{"id": id, "name": "lab-pc"})
		IsError(t, srv.JSON(t, "PATCH", "/tokens/current", map[string]any{"name": "x"}), 400, "Only with a token")

		// With username and password (the CLI's login): the token and the account.
		cli := srv.JSON(t, "POST", "/auth/token", map[string]any{"username": "fede", "password": PASSWORD, "name": "cli"}, NoCookie)
		HasKeys(t, cli.Body, []string{"id", "name", "token", "user", "workspace_id"}, "auth/token")
		HasKeys(t, cli.Get("user"), ACCOUNT, "auth/token user")
		IsError(t, srv.JSON(t, "POST", "/auth/token", map[string]any{"username": "fede", "password": "wrong-password"}, NoCookie), 401, "Wrong credentials")

		// Bound to a workspace: only there.
		me := srv.JSON(t, "GET", "/me", nil)
		ws := me.Get("workspace", "id")
		other := srv.JSON(t, "POST", "/workspaces", map[string]any{"name": "Side"}).Get("id")
		srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/switch", ws), nil)
		bound := srv.JSON(t, "POST", "/tokens", map[string]any{"name": "bound", "workspace": ws})
		Equal(t, bound.Get("workspace_id"), ws)
		btok := bound.Str("token")
		bme := srv.JSON(t, "GET", "/me", nil, Token(btok))
		Equal(t, bme.Get("bound"), ws)
		Equal(t, Pluck(bme.Get("workspaces"), "id"), []any{ws})
		IsError(t, srv.JSON(t, "GET", "/sync", nil, Token(btok), WS(other)), 403, nil)
		IsError(t, srv.JSON(t, "POST", "/workspaces", map[string]any{"name": "no"}, Token(btok)), 403, "This token works only inside its workspace")
		IsError(t, srv.JSON(t, "POST", "/tokens", map[string]any{"name": "x", "workspace": 999}), 403, "You are not in workspace 999")
		// X-Workspace picks the workspace of a free token; one the person is not in → 403.
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Token(token), WS(other)).Get("workspace", "id"), other)
		IsError(t, srv.JSON(t, "GET", "/sync", nil, Token(token), WS(999)), 403, nil)

		// Revoked: 401 on anything; revoking again 404.
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/tokens/%v", id), nil).Status, 204)
		IsError(t, srv.JSON(t, "GET", "/me", nil, Token(token)), 401, "Invalid or revoked token")
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/tokens/%v", id), nil), 404, "Token not found")
	})

	t.Run("workspaces: listed, created, switched, renamed, left, deleted", func(t *testing.T) {
		list := srv.JSON(t, "GET", "/workspaces", nil).List()
		for _, w := range list {
			HasKeys(t, w, []string{"id", "name", "role", "tour"}, "workspaces[]")
		}
		main := Find(list, "name", "Main")["id"]

		IsError(t, srv.JSON(t, "POST", "/workspaces", map[string]any{"name": "  "}), 400, "Give the workspace a name")
		made := srv.JSON(t, "POST", "/workspaces", map[string]any{"name": "Lab B"})
		HasKeys(t, made.Body, []string{"id"})
		b := made.Get("id")
		// The new one is the active one, with its own (empty) data.
		Equal(t, srv.JSON(t, "GET", "/me", nil).Get("workspace", "id"), b)
		s := srv.JSON(t, "GET", "/sync", nil)
		Equal(t, []any{s.Get("workspace", "name"), len(s.List("entries")), len(s.List("chatChannels"))}, []any{"Lab B", 0, 1})

		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/workspaces/%v", b), map[string]any{"name": "Lab Bee"}).Status, 204)
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/workspaces/%v", b), map[string]any{"name": ""}), 400, "The name cannot be empty")
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/workspaces/%v", main), map[string]any{"name": "Mine"}, Cookie(anna.Cookie)), 403, "Only workspace admins can do that")
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/workspaces/%v", b), map[string]any{"name": "x"}, Cookie(anna.Cookie)), 404, "Workspace not found")
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/switch", b), nil, Cookie(anna.Cookie)), 404, "Workspace not found")

		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/workspaces/%v", b), map[string]any{"confirm": "Lab"}), 400, "To delete it, type the workspace's name exactly")
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/workspaces/%v", b), map[string]any{"confirm": "Lab Bee"}).Status, 204)
		True(t, Find(srv.JSON(t, "GET", "/workspaces", nil).Body, "id", b) == nil, "the deleted workspace is not listed")
		// The session was in it: it goes back to another workspace of the person (the last one used).
		now := srv.JSON(t, "GET", "/sync", nil).Get("workspace", "id")
		True(t, Norm(now) != Norm(b) && Find(list, "id", now) != nil, "back in another workspace of the person")
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/switch", main), nil).Body, map[string]any{"id": main})

		// Leaving: a member goes (and is in no workspace any more); the only admin cannot.
		c := srv.AddUser(t, "luca").Cookie
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/leave", main), nil, Cookie(c)).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/workspaces", nil, Cookie(c)).Body, []any{})
		IsError(t, srv.JSON(t, "GET", "/sync", nil, Cookie(c)), 409, "You are not in any workspace")
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/leave", main), nil), 400, "They are the only admin of the workspace: make someone else admin first")
	})

	t.Run("admin: roles, permissions, password reset, removal", func(t *testing.T) {
		main := Find(srv.JSON(t, "GET", "/workspaces", nil).Body, "name", "Main")["id"]
		srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/switch", main), nil) // the session's active workspace: Main, whatever came before
		luigi := srv.AddUser(t, "luigi")
		user := fmt.Sprintf("/admin/users/%v", luigi.ID)
		// Admin and back.
		Equal(t, srv.JSON(t, "PATCH", user, map[string]any{"is_admin": true}).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/me", nil, Cookie(luigi.Cookie)).Get("workspace", "role"), "admin")
		IsError(t, srv.JSON(t, "PATCH", user, map[string]any{"perms": map[string]any{"mail": "none"}}), 400,
			"Admins always have access to everything: remove the admin role first")
		Equal(t, srv.JSON(t, "PATCH", user, map[string]any{"is_admin": false}).Status, 204)
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/admin/users/%v", srv.User["id"]), map[string]any{"is_admin": false}), 400, "You are the only admin: make someone else admin first")
		// Permissions: null = everything again.
		Equal(t, srv.JSON(t, "PATCH", user, map[string]any{"perms": nil}).Body, map[string]any{"perms": nil})

		// Reset: a new password, every session and token of the person closed.
		tok := srv.Token(t, "luigi", luigi.Cookie, nil)
		reset := srv.JSON(t, "PATCH", user, map[string]any{"reset_password": true})
		HasKeys(t, reset.Body, []string{"password"})
		Match(t, reset.Str("password"), `^[A-Z0-9]{12}$`, "password")
		IsError(t, srv.JSON(t, "GET", "/sync", nil, Cookie(luigi.Cookie)), 401, "Login required")
		IsError(t, srv.JSON(t, "GET", "/sync", nil, Token(tok)), 401, "Invalid or revoked token")
		srv.Login(t, "luigi", reset.Str("password"))

		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/admin/users/%v", srv.User["id"]), nil), 400, `To leave, use "Leave the workspace"`)
		Equal(t, srv.JSON(t, "DELETE", user, nil).Status, 204)
		IsError(t, srv.JSON(t, "DELETE", user, nil), 404, "Not a member of this workspace")
		// A former member stays among the users (for the names), not a member.
		u := Find(srv.JSON(t, "GET", "/sync", nil).Get("users"), "id", luigi.ID)
		Equal(t, u["member"], 0)
		IsError(t, srv.JSON(t, "PATCH", user, map[string]any{"is_admin": true}), 404, "Not a member of this workspace")
	})
}

// cookieOfRes is the session cookie a Res sets ("sid=…"), "" when none.
func cookieOfRes(r Res) string {
	for _, c := range r.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "sid=") {
			return strings.SplitN(c, ";", 2)[0]
		}
	}
	return ""
}
