package accounts

// Access log: logins, failed attempts, blocks, refused tokens; usage per person; API requests. Seen only by whoever
// runs the instance.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	. "organizer/contract"
)

func TestAccess(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	login := func(t *testing.T, username, password string) Res {
		t.Helper()
		return srv.JSON(t, "POST", "/login", map[string]any{"username": username, "password": password}, NoCookie)
	}
	// anon is a request of someone without login, nor the app's header (a plain fetch).
	anon := func(t *testing.T, p string, opts ...Opt) Res {
		t.Helper()
		return srv.JSON(t, "GET", p, nil, append([]Opt{NoCookie, NoCSRF}, opts...)...)
	}

	t.Run("access log: logins, failures, blocks and tokens, for the owner only", func(t *testing.T) {
		// Wrong password, unknown account, then a good login.
		Equal(t, login(t, "fede", "wrong-password").Status, 401)
		Equal(t, login(t, "nobody", "whatever-1").Status, 401)
		Equal(t, login(t, "fede", "test-password").Status, 200)
		// Ten wrong attempts on one account block it: then the block is written and the owner is told.
		for i := 0; i < 10; i++ {
			login(t, "ghost", fmt.Sprintf("try-%d", i))
		}
		Equal(t, login(t, "ghost", "again").Status, 429)
		// A request with a token that does not exist.
		Equal(t, anon(t, "/sync", Header("Authorization", "Bearer org_nope")).Status, 401)
		// A wrong current password when changing it.
		Equal(t, srv.JSON(t, "PATCH", "/me", map[string]any{"current": "not-it", "password": "new-password-1"}).Status, 400)

		log := srv.JSON(t, "GET", "/admin/access", nil)
		Equal(t, log.Status, 200)
		var events []string
		for _, r := range log.List("rows") {
			m := r.(map[string]any)
			u, _ := m["username"].(string)
			events = append(events, fmt.Sprintf("%v:%s", m["event"], u))
		}
		for _, e := range []string{"setup:fede", "login_failed:fede", "login_failed:nobody", "login:fede", "login_blocked:ghost", "token_refused:", "password_failed:fede"} {
			True(t, slices.Contains(events, e), e, " in ", strings.Join(events, ", "))
		}
		var nobody map[string]any
		allIP := true
		for _, r := range log.List("rows") {
			m := r.(map[string]any)
			if m["event"] == "login_failed" && m["username"] == "nobody" && nobody == nil {
				nobody = m
			}
			ip, _ := m["ip"].(string)
			allIP = allIP && ip != ""
		}
		if True(t, nobody != nil, "nobody's failed login") {
			Equal(t, nobody["user_id"], nil)
		}
		True(t, allIP, "the address is always there")
		True(t, log.Num("failed24h") >= 13, "failed24h >= 13: ", log.Get("failed24h"))
		failedOnly := srv.JSON(t, "GET", "/admin/access?failed=1", nil)
		failed := log.List("failed")
		for _, r := range failedOnly.List("rows") {
			True(t, slices.Contains(failed, Path(r, "event")), "only failures: ", Path(r, "event"))
		}

		sync := srv.JSON(t, "GET", "/sync", nil)
		Equal(t, sync.Get("accessFailed"), log.Get("failed24h"))
		told := false
		for _, n := range sync.List("notifications") {
			m := n.(map[string]any)
			title, _ := m["title"].(string)
			told = told || (m["kind"] == "security" && strings.Contains(title, "ghost"))
		}
		True(t, told, "the owner is told of the block")

		// Someone else (not whoever runs the instance) does not see it.
		code := srv.JSON(t, "POST", "/admin/invites", nil).Str("code")
		reg := srv.JSON(t, "POST", "/register", map[string]any{"code": code, "username": "marco", "password": "marco-password"}, NoCookie)
		Equal(t, reg.Status, 200)
		marco := cookieOfRes(reg)
		Equal(t, srv.JSON(t, "GET", "/admin/access", nil, Cookie(marco)).Status, 403)
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Cookie(marco)).Get("accessFailed"), nil)
		registered := false
		for _, r := range srv.JSON(t, "GET", "/admin/access", nil).List("rows") {
			m := r.(map[string]any)
			registered = registered || (m["event"] == "register" && m["username"] == "marco")
		}
		True(t, registered, "marco's registration is written")
	})

	t.Run("usage per person: sections opened, changes per area, devices, who involved whom; owner only", func(t *testing.T) {
		owner := srv.JSON(t, "GET", "/me", nil).Obj("user")
		Equal(t, srv.JSON(t, "POST", "/usage", map[string]any{"page": "agenda"}).Status, 204)
		srv.JSON(t, "POST", "/usage", map[string]any{"page": "agenda"})
		srv.JSON(t, "POST", "/usage", map[string]any{"page": "mail"})
		Equal(t, srv.JSON(t, "POST", "/usage", map[string]any{"page": "../etc"}).Status, 400)
		// A change (entries are the "voci" area) that also mentions marco: it reaches him.
		Equal(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "check the bench ++marco"}).Status, 200)

		r := srv.JSON(t, "GET", "/admin/usage?days=7", nil)
		Equal(t, r.Status, 200)
		me := Find(r.Get("users"), "id", owner["id"])
		area := func(a string) map[string]any {
			if x := Find(me["areas"], "area", a); x != nil {
				return x
			}
			return map[string]any{"views": 0.0, "writes": 0.0}
		}
		Equal(t, area("agenda")["views"], 2)
		Equal(t, area("mail")["views"], 1)
		w, _ := area("voci")["writes"].(float64)
		True(t, w >= 1, "writes in voci")
		Equal(t, me["activeDays"], 1)
		True(t, me["lastUse"] != nil && me["lastUse"] != "" && me["lastLogin"] != nil && me["lastLogin"] != "", "lastUse and lastLogin")
		withIP := false
		for _, s := range Path(me, "sessions").([]any) {
			ip, _ := Path(s, "ip").(string)
			withIP = withIP || ip != ""
		}
		True(t, withIP, "the session in use, with its address")
		marco := Find(r.Get("users"), "username", "marco")
		involved := false
		for _, i := range Path(me, "involved").([]any) {
			n, _ := Path(i, "n").(float64)
			involved = involved || (Path(i, "user_id") == marco["id"] && n >= 1)
		}
		True(t, involved, "fede involved marco")
		ws, _ := me["workspaces"].([]any)
		True(t, len(ws) >= 1, "workspaces")

		marcoCookie := cookieOfRes(login(t, "marco", "marco-password"))
		Equal(t, srv.JSON(t, "GET", "/admin/usage", nil, Cookie(marcoCookie)).Status, 403)
	})

	t.Run("API requests: with a token and without login (refused, unknown endpoints) are written; the app is only counted", func(t *testing.T) {
		token := srv.JSON(t, "POST", "/tokens", map[string]any{"name": "test script"}).Str("token")
		script := func(p string) Res {
			t.Helper()
			return srv.JSON(t, "GET", p, nil, Token(token), Header("User-Agent", "test-script/1.0"))
		}
		Equal(t, script("/sync").Status, 200)
		Equal(t, script("/entries/999999").Status, 404)
		// Without login: refused, an endpoint that does not exist, and the routine ones that are not written.
		Equal(t, anon(t, "/sync").Status, 401)
		Equal(t, anon(t, "/wp-admin").Status, 404)
		Equal(t, anon(t, "/info").Status, 200)
		Equal(t, anon(t, "/sync", Header("Authorization", "Bearer org_fake")).Status, 401)
		srv.JSON(t, "GET", "/sync", nil)   // the app's own request
		time.Sleep(100 * time.Millisecond) // written when the answer is over

		r := srv.JSON(t, "GET", "/admin/requests", nil)
		rows := r.List("rows")
		some := func(rows []any, f func(m map[string]any) bool) bool {
			for _, x := range rows {
				if f(x.(map[string]any)) {
					return true
				}
			}
			return false
		}
		var viaBot []any
		for _, x := range rows {
			if Path(x, "token_name") == "test script" {
				viaBot = append(viaBot, x)
			}
		}
		True(t, some(viaBot, func(x map[string]any) bool {
			return x["path"] == "/api/sync" && x["status"] == 200.0 && x["route"] == "/api/sync" && x["agent"] == "test-script/1.0"
		}), "the token's sync")
		True(t, some(viaBot, func(x map[string]any) bool { return x["route"] == "/api/entries/:id" && x["status"] == 404.0 }), "the token's 404")
		wp := Find(rows, "path", "/api/wp-admin")
		True(t, wp != nil && wp["method"] == "GET" && wp["route"] == "(unknown)", "the unknown endpoint: ", wp)
		True(t, some(rows, func(x map[string]any) bool {
			return x["path"] == "/api/sync" && x["status"] == 401.0 && x["user_id"] == nil && x["token_name"] == ""
		}), "the refused sync without login")
		True(t, some(rows, func(x map[string]any) bool { return x["token_name"] == "(invalid token)" }), "the invalid token")
		True(t, !some(rows, func(x map[string]any) bool { return x["path"] == "/api/info" }), "routine, not written")
		True(t, r.Num("anon", "n") >= 3 && r.Num("anon", "refused") >= 3, "anon: ", r.Get("anon"))
		True(t, some(r.List("tokens"), func(x map[string]any) bool {
			n, _ := x["n"].(float64)
			e, _ := x["errors"].(float64)
			return x["token_name"] == "test script" && n >= 2 && e >= 1
		}), "the token's counts")
		anonOnly := srv.JSON(t, "GET", "/admin/requests?who=anon&errors=1", nil).List("rows")
		True(t, len(anonOnly) > 0 && !some(anonOnly, func(x map[string]any) bool {
			s, _ := x["status"].(float64)
			return x["user_id"] != nil || s < 400
		}), "only anonymous errors")

		me := Find(srv.JSON(t, "GET", "/admin/usage?days=7", nil).Get("users"), "username", "fede")
		app, _ := Path(me, "requests", "app").(float64)
		api, _ := Path(me, "requests", "api").(float64)
		errs, _ := Path(me, "requests", "errors").(float64)
		True(t, app >= 1 && api >= 2 && errs >= 1, "fede's requests: ", me["requests"])
	})
}
