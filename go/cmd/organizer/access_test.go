package main

// Port of test/access.test.js: logins, failed attempts, blocks and refused tokens, seen only by whoever runs the
// instance. The parts that need the entries (POST /api/entries, GET /api/entries/:id) run once that module is in.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"organizer/internal/api"
	"organizer/internal/apitest"
)

func hasRoute(method, path string) bool {
	r, _ := api.Find(method, path)
	return r != nil
}

func rows(v any, key string) []map[string]any {
	var out []map[string]any
	list, _ := apitest.Path(v, key).([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, m)
	}
	return out
}

func TestAccess(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")

	t.Run("access log: logins, failures, blocks and tokens, for the owner only", func(t *testing.T) {
		// Wrong password, unknown account, then a good login.
		if _, st := s.Login("fede", "wrong-password"); st != 401 {
			t.Fatalf("wrong password: %d", st)
		}
		if _, st := s.Login("nobody", "whatever-1"); st != 401 {
			t.Fatalf("unknown account: %d", st)
		}
		if _, st := s.Login("fede", "test-password"); st != 200 {
			t.Fatalf("login: %d", st)
		}
		// Ten wrong attempts on one account block it: then the block is written and the owner is told.
		for i := 0; i < 10; i++ {
			s.Login("ghost", fmt.Sprintf("try-%d", i))
		}
		if _, st := s.Login("ghost", "again"); st != 429 {
			t.Fatalf("blocked: %d", st)
		}
		// A request with a token that does not exist.
		if st, _ := s.WithToken("org_nope").JSON("GET", "/api/sync", nil); st != 401 {
			t.Fatalf("bad token: %d", st)
		}
		// A wrong current password when changing it.
		if st, _ := fede.JSON("PATCH", "/api/me", map[string]any{"current": "not-it", "password": "new-password-1"}); st != 400 {
			t.Fatalf("wrong current password: %d", st)
		}

		st, log := fede.JSON("GET", "/api/admin/access", nil)
		if st != 200 {
			t.Fatalf("access log: %d", st)
		}
		var events []string
		for _, r := range rows(log, "rows") {
			u, _ := r["username"].(string)
			events = append(events, fmt.Sprintf("%s:%s", r["event"], u))
		}
		for _, e := range []string{"setup:fede", "login_failed:fede", "login_failed:nobody", "login:fede", "login_blocked:ghost", "token_refused:", "password_failed:fede"} {
			if !slices.Contains(events, e) {
				t.Errorf("%s not in %v", e, events)
			}
		}
		for _, r := range rows(log, "rows") {
			if r["event"] == "login_failed" && r["username"] == "nobody" && r["user_id"] != nil {
				t.Errorf("unknown account with a user id: %v", r)
			}
			if ip, _ := r["ip"].(string); ip == "" {
				t.Errorf("no address: %v", r) // the address is always there
			}
		}
		failed24h, _ := apitest.Path(log, "failed24h").(float64)
		if failed24h < 13 {
			t.Errorf("failed24h %v", failed24h)
		}
		_, failedOnly := fede.JSON("GET", "/api/admin/access?failed=1", nil)
		failed := apitest.Path(log, "failed").([]any)
		for _, r := range rows(failedOnly, "rows") {
			if !slices.Contains(failed, r["event"]) {
				t.Errorf("not a failure: %v", r["event"])
			}
		}

		_, sync := fede.JSON("GET", "/api/sync", nil)
		if apitest.Path(sync, "accessFailed") != failed24h {
			t.Errorf("accessFailed %v, log %v", apitest.Path(sync, "accessFailed"), failed24h)
		}
		security := false
		for _, n := range rows(sync, "notifications") {
			if title, _ := n["title"].(string); n["kind"] == "security" && strings.Contains(title, "ghost") {
				security = true
			}
		}
		if !security {
			t.Errorf("no security notification: %v", apitest.Path(sync, "notifications"))
		}

		// Someone else (not whoever runs the instance) does not see it.
		_, inv := fede.JSON("POST", "/api/admin/invites", nil)
		marco := s.Register(apitest.Path(inv, "code").(string), "marco", "marco-password")
		if st, _ := marco.JSON("GET", "/api/admin/access", nil); st != 403 {
			t.Errorf("marco sees the access log: %d", st)
		}
		_, theirs := marco.JSON("GET", "/api/sync", nil)
		if m, _ := theirs.(map[string]any); m == nil || m["accessFailed"] != nil {
			t.Errorf("accessFailed for marco: %v", theirs)
		}
		_, log = fede.JSON("GET", "/api/admin/access", nil)
		found := false
		for _, r := range rows(log, "rows") {
			found = found || r["event"] == "register" && r["username"] == "marco"
		}
		if !found {
			t.Error("register not written")
		}
	})

	t.Run("usage per person: sections opened, changes per area, devices, who involved whom; owner only", func(t *testing.T) {
		_, me := fede.JSON("GET", "/api/me", nil)
		ownerID := apitest.Path(me, "user", "id")
		if st, _ := fede.JSON("POST", "/api/usage", map[string]any{"page": "agenda"}); st != 204 {
			t.Fatalf("usage: %d", st)
		}
		fede.JSON("POST", "/api/usage", map[string]any{"page": "agenda"})
		fede.JSON("POST", "/api/usage", map[string]any{"page": "mail"})
		if st, _ := fede.JSON("POST", "/api/usage", map[string]any{"page": "../etc"}); st != 400 {
			t.Errorf("bad page: %d", st)
		}
		entries := hasRoute("POST", "/api/entries")
		if entries {
			// A change (entries are the "voci" area) that also mentions marco: it reaches him.
			if st, _ := fede.JSON("POST", "/api/entries", map[string]any{"text": "check the bench ++marco"}); st != 200 {
				t.Errorf("entry: %d", st)
			}
		} else {
			// Without the entries: another change, in the settings area.
			fede.JSON("PATCH", "/api/me", map[string]any{"name": "Fede"})
		}

		st, r := fede.JSON("GET", "/api/admin/usage?days=7", nil)
		if st != 200 {
			t.Fatalf("usage: %d", st)
		}
		var mine, marco map[string]any
		for _, u := range rows(r, "users") {
			if u["id"] == ownerID {
				mine = u
			}
			if u["username"] == "marco" {
				marco = u
			}
		}
		area := func(a string) map[string]any {
			for _, x := range rows(mine, "areas") {
				if x["area"] == a {
					return x
				}
			}
			return map[string]any{"views": 0.0, "writes": 0.0}
		}
		if area("agenda")["views"] != 2.0 || area("mail")["views"] != 1.0 {
			t.Errorf("views: %v", mine["areas"])
		}
		if entries {
			if w, _ := area("voci")["writes"].(float64); w < 1 {
				t.Errorf("voci writes: %v", mine["areas"])
			}
		} else if w, _ := area("impostazioni")["writes"].(float64); w < 1 {
			t.Errorf("settings writes: %v", mine["areas"])
		}
		if mine["activeDays"] != 1.0 || mine["lastUse"] == nil || mine["lastLogin"] == nil {
			t.Errorf("activeDays/lastUse/lastLogin: %v %v %v", mine["activeDays"], mine["lastUse"], mine["lastLogin"])
		}
		withIP := false
		for _, s := range rows(mine, "sessions") {
			withIP = withIP || s["ip"] != ""
		}
		if !withIP {
			t.Error("no session with its address")
		}
		if entries {
			involved := false
			for _, i := range rows(mine, "involved") {
				involved = involved || i["user_id"] == marco["id"] && i["n"].(float64) >= 1
			}
			if !involved {
				t.Errorf("marco not involved: %v", mine["involved"])
			}
		}
		if len(rows(mine, "workspaces")) < 1 {
			t.Error("no workspaces")
		}
		marcoC, _ := s.Login("marco", "marco-password")
		if st, _ := marcoC.JSON("GET", "/api/admin/usage", nil); st != 403 {
			t.Errorf("marco sees the usage: %d", st)
		}
	})

	t.Run("API requests: with a token and without login are written; the app is only counted", func(t *testing.T) {
		_, tok := fede.JSON("POST", "/api/tokens", map[string]any{"name": "test bot"})
		bot := s.WithToken(apitest.Path(tok, "token").(string))
		bot.Headers["User-Agent"] = "test-bot/1.0"
		if st, _ := bot.JSON("GET", "/api/sync", nil); st != 200 {
			t.Fatalf("bot sync: %d", st)
		}
		// Without the entries module: another route of the token that ends in 404.
		missing := "/api/entries/999999"
		if !hasRoute("GET", missing) {
			missing = "/api/tokens/999999"
			if st, _ := bot.JSON("DELETE", missing, nil); st != 404 {
				t.Errorf("missing token: %d", st)
			}
		} else if st, _ := bot.JSON("GET", missing, nil); st != 404 {
			t.Errorf("missing entry: %d", st)
		}
		// Without login: refused, an endpoint that does not exist, and the routine ones that are not written.
		anon := s.Anon()
		if st, _ := anon.JSON("GET", "/api/sync", nil); st != 401 {
			t.Errorf("anon sync: %d", st)
		}
		if st, _ := anon.JSON("GET", "/api/wp-admin", nil); st != 404 {
			t.Errorf("wp-admin: %d", st)
		}
		if st, _ := anon.JSON("GET", "/api/info", nil); st != 200 {
			t.Errorf("info: %d", st)
		}
		if st, _ := s.WithToken("org_fake").JSON("GET", "/api/sync", nil); st != 401 {
			t.Errorf("fake token: %d", st)
		}
		fede.JSON("GET", "/api/sync", nil) // the app's own request
		time.Sleep(100 * time.Millisecond) // written when the answer is over

		_, r := fede.JSON("GET", "/api/admin/requests", nil)
		var viaBot []map[string]any
		all := rows(r, "rows")
		for _, x := range all {
			if x["token_name"] == "test bot" {
				viaBot = append(viaBot, x)
			}
		}
		some := func(list []map[string]any, f func(map[string]any) bool) bool { return slices.ContainsFunc(list, f) }
		if !some(viaBot, func(x map[string]any) bool {
			return x["path"] == "/api/sync" && x["status"] == 200.0 && x["route"] == "/api/sync" && x["agent"] == "test-bot/1.0"
		}) {
			t.Errorf("bot sync not written: %v", viaBot)
		}
		if !some(viaBot, func(x map[string]any) bool {
			return x["status"] == 404.0 && (x["route"] == "/api/entries/:id" || x["route"] == "/api/tokens/:id")
		}) {
			t.Errorf("bot 404 not written: %v", viaBot)
		}
		if !some(all, func(x map[string]any) bool {
			return x["method"] == "GET" && x["path"] == "/api/wp-admin" && x["route"] == "(unknown)"
		}) {
			t.Error("unknown endpoint not written")
		}
		if !some(all, func(x map[string]any) bool {
			return x["path"] == "/api/sync" && x["status"] == 401.0 && x["user_id"] == nil && x["token_name"] == ""
		}) {
			t.Error("refused sync not written")
		}
		if !some(all, func(x map[string]any) bool { return x["token_name"] == "(invalid token)" }) {
			t.Error("invalid token not written")
		}
		if some(all, func(x map[string]any) bool { return x["path"] == "/api/info" }) {
			t.Error("routine /api/info written")
		}
		if n := apitest.Path(r, "anon", "n").(float64); n < 3 || apitest.Path(r, "anon", "refused").(float64) < 3 {
			t.Errorf("anon: %v", apitest.Path(r, "anon"))
		}
		if !some(rows(r, "tokens"), func(x map[string]any) bool {
			return x["token_name"] == "test bot" && x["n"].(float64) >= 2 && x["errors"].(float64) >= 1
		}) {
			t.Errorf("tokens: %v", apitest.Path(r, "tokens"))
		}
		_, anonOnly := fede.JSON("GET", "/api/admin/requests?who=anon&errors=1", nil)
		ao := rows(anonOnly, "rows")
		if len(ao) == 0 || some(ao, func(x map[string]any) bool { return x["user_id"] != nil || x["status"].(float64) < 400 }) {
			t.Errorf("anon errors: %v", ao)
		}
		_, u := fede.JSON("GET", "/api/admin/usage?days=7", nil)
		for _, x := range rows(u, "users") {
			if x["username"] == "fede" {
				req := x["requests"].(map[string]any)
				if req["app"].(float64) < 1 || req["api"].(float64) < 2 || req["errors"].(float64) < 1 {
					t.Errorf("requests: %v", req)
				}
			}
		}
	})
}
