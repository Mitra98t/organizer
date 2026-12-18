// Package usage: usage per person (port of server/usage.js), for whoever runs the instance (Settings → Access and
// usage): per day and area how many sections were opened (views, sent by the app when the page changes) and how
// many changes were saved (writes, counted here for every request that changes something; through a token they
// count as "api"). Only numbers: never what was read or written. The sessions keep the address and browser of their
// last use. Also the API requests: those with a token and those without login, one by one.
package usage

import (
	"log"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/util"
)

const KEEP_DAYS = 400

func day() string { return util.Now()[:10] }

var (
	mu sync.Mutex
	n  int
)

// Record counts a view or a write (kind "views" or "writes") of an area for the user today. Never stops a request.
func Record(userID int64, area, kind string) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("usage not written %v", e)
		}
	}()
	t := util.Now()
	views, writes := 0, 0
	if kind == "views" {
		views = 1
	}
	if kind == "writes" {
		writes = 1
	}
	accounts.Acc.Exec(`INSERT INTO usage_daily (user_id, day, area, views, writes, first_at, last_at) VALUES (?, ?, ?, ?, ?, ?, ?)
      ON CONFLICT (user_id, day, area) DO UPDATE SET views = views + excluded.views, writes = writes + excluded.writes, last_at = excluded.last_at`,
		userID, day(), area, views, writes, t, t)
	mu.Lock()
	n++
	prune := n%500 == 1
	mu.Unlock()
	if prune {
		accounts.Acc.Exec("DELETE FROM usage_daily WHERE day < ?", util.ISO(time.Now().Add(-KEEP_DAYS * 24 * time.Hour))[:10])
	}
}

// After every request of someone signed in: the session's last use (once a minute) and, for changes, the area.
var skip = map[string]bool{"usage": true, "logout": true, "events": true, "login": true, "refs": true, "notifications": true, "push": true, "tour": true}

// The first part of the path → the app's area (as the sections in the sidebar), when the route does not say it.
var segArea = map[string]string{
	"entries": "voci", "logs": "voci", "shares": "voci", "attachments": "mail", "items": "magazzino", "categories": "magazzino",
	"docs": "documenti", "doc-notes": "documenti", "doc-kinds": "documenti", "projects": "progetti", "contacts": "contatti",
	"trash": "cestino", "me": "impostazioni", "tokens": "impostazioni", "workspaces": "impostazioni", "admin": "impostazioni",
	"invites": "impostazioni", "import": "impostazioni", "feedback": "impostazioni",
}

var touched = map[string]int64{} // session token → last time written

// NoteRequest is called after a request that went through (index.js noteRequest).
func NoteRequest(r *http.Request, user *api.User, token string, route *api.RouteDef, path string, bearer bool) {
	if user == nil {
		return
	}
	if token != "" {
		mu.Lock()
		due := util.NowMs()-touched[token] > 60e3
		if due {
			touched[token] = util.NowMs()
			if len(touched) > 5000 {
				touched = map[string]int64{}
			}
		}
		mu.Unlock()
		if due {
			accounts.TouchSession(token, util.Str(util.ClientIP(r), 64), util.Str(r.Header.Get("User-Agent"), 200))
		}
	}
	if r.Method == "GET" {
		return
	}
	seg := ""
	if parts := strings.Split(path, "/"); len(parts) > 2 {
		seg = parts[2]
	}
	if skip[seg] {
		return
	}
	area := "api"
	if !bearer {
		switch {
		case route.Area != "":
			area = route.Area
		case segArea[seg] != "":
			area = segArea[seg]
		default:
			area = seg
		}
	}
	Record(user.ID, area, "writes")
}

// Every request of someone signed in, when its answer is over (status and time known, errors too): counted per
// person and day (app or token, errors); with a token also written one by one in api_log, without the query (it
// may hold searched text) and without bodies.
const API_KEEP_DAYS = 90

var (
	tokenNames = map[int64]string{} // token id → name
	calls      int
	// Public calls that went well and come from every visit (the login page asks who is signed in, the CLI and the
	// app ask the version): not written one by one.
	routine = map[string]bool{"GET /api/info": true, "GET /api/me": true, "GET /api/changelog": true}
	// At most 60 lines a minute per address without login (a scanner does not fill the database); the others are
	// counted.
	perIP = map[string][2]int64{} // ip → minute, n
	// dropped counts the lines not written for that limit.
	dropped int64
)

// DroppedCount: how many API lines were not written because of the limit per address.
func DroppedCount() int64 {
	mu.Lock()
	defer mu.Unlock()
	return dropped
}

// NoteAPICall writes the request when its answer is over. status 0 = no answer was sent.
func NoteAPICall(r *http.Request, status int, user *api.User, route *api.RouteDef, path string, bearer bool, ms float64) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("API request not written %v", e)
		}
	}()
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	if user != nil {
		accounts.Acc.Exec(`INSERT INTO request_daily (user_id, day, app, api, errors) VALUES (?, ?, ?, ?, ?)
        ON CONFLICT (user_id, day) DO UPDATE SET app = app + excluded.app, api = api + excluded.api, errors = errors + excluded.errors`,
			user.ID, day(), b2i(!bearer), b2i(bearer), b2i(status >= 400))
		if !bearer {
			return // the app's own requests: only counted
		}
	} else if status < 400 && route != nil && routine[r.Method+" "+route.Pattern] {
		return
	}
	ip := util.Str(util.ClientIP(r), 64)
	if user == nil {
		minute := util.NowMs() / 60e3
		mu.Lock()
		c, ok := perIP[ip]
		if ok && c[0] == minute && c[1] >= 60 {
			dropped++
			mu.Unlock()
			return
		}
		if ok && c[0] == minute {
			perIP[ip] = [2]int64{minute, c[1] + 1}
		} else {
			perIP[ip] = [2]int64{minute, 1}
		}
		if len(perIP) > 5000 {
			perIP = map[string][2]int64{}
		}
		mu.Unlock()
	}
	var tokenID any
	tokenName := ""
	if user != nil && user.APIToken != 0 {
		tokenID = user.APIToken
		mu.Lock()
		name, ok := tokenNames[user.APIToken]
		mu.Unlock()
		if !ok {
			name = accounts.Acc.Get("SELECT name FROM api_tokens WHERE id = ?", user.APIToken).Str("name")
			mu.Lock()
			tokenNames[user.APIToken] = name
			mu.Unlock()
		}
		tokenName = name
	} else if bearer {
		tokenName = "(invalid token)"
	}
	var uid any
	if user != nil {
		uid = user.ID
	}
	pattern := "(unknown)"
	if route != nil {
		pattern = route.Pattern
	}
	accounts.Acc.Exec(`INSERT INTO api_log (at, user_id, token_id, token_name, method, route, path, status, ms, ip, agent) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		util.Now(), uid, tokenID, tokenName, util.Str(r.Method, 10), pattern, util.Str(path, 300), status, int64(math.Round(ms)), ip, util.Str(r.Header.Get("User-Agent"), 200))
	mu.Lock()
	calls++
	prune := calls%1000 == 1
	mu.Unlock()
	if prune {
		accounts.Acc.Exec("DELETE FROM api_log WHERE at < ?", util.ISO(time.Now().Add(-API_KEEP_DAYS*24*time.Hour)))
		accounts.Acc.Exec("DELETE FROM request_daily WHERE day < ?", util.ISO(time.Now().Add(-KEEP_DAYS * 24 * time.Hour))[:10])
	}
}

var pageRe = regexp.MustCompile(`^[a-z]{1,20}$`)

func init() {
	// The app tells which section was opened (the page's group in the sidebar: agenda, mail, magazzino…).
	api.Route("POST", "/api/usage", func(c *api.Ctx) any {
		b := c.Body()
		page := ""
		if b.Truthy("page") {
			page = util.JSString(b.Get("page"))
		}
		if !pageRe.MatchString(page) {
			util.Fail(400, "Invalid page")
		}
		Record(c.User.ID, page, "views")
		return nil
	}, api.NoWS, api.Quiet)
}
