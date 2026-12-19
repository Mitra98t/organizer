// Package access: the access log: who got in, who tried and failed, from where. In
// accounts.db (one for the whole instance), seen only by whoever runs it (IsOwner): Settings → Access, or the
// server's terminal. Events: login (app or program), login_failed, login_blocked (too many attempts), logout, setup,
// register, register_failed, password_changed, password_failed (wrong current password), password_reset (from the
// server's terminal), token_created, token_revoked, token_refused (a request with an unknown or revoked token),
// agent_paused, agent_resumed, agent_deleted (an agent, by its owner or, by set, by a workspace admin).
// From package devices: device_hello (a new device introduced itself), device_paired (approved, or waiting
// for an admin's OK), device_refused (a request from a device that is not approved, a wrong pairing code, a login on
// a device of someone else), device_revoked.
package access

import (
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/config"
	"organizer/internal/notify"
	"organizer/internal/util"
)

var ACCESS_EVENTS = []string{"login", "login_failed", "login_blocked", "logout", "setup", "register", "register_failed",
	"password_changed", "password_failed", "password_reset", "token_created", "token_revoked", "token_refused",
	"agent_paused", "agent_resumed", "agent_deleted", "device_hello", "device_paired", "device_refused", "device_revoked"}
var FAILED = []string{"login_failed", "login_blocked", "register_failed", "password_failed", "token_refused", "device_refused"}

// FailedIn is the SQL list of the failed events: 'login_failed', 'login_blocked', …
var FailedIn = "'" + strings.Join(FAILED, "', '") + "'"

const KEEP_DAYS = 365

// Behind Cloudflare the country of the address comes in a header; trusted only together with the real address
// (CLIENT_IP_HEADER: the app is then reachable only through the tunnel).
func trustCF() bool { return config.ClientIPHeader != "" }

var (
	mu       sync.Mutex
	written  int
	lastSeen = map[string]int64{}
)

// Who is the account of an event: UserID 0 = none; Username is what was typed (any JSON value); By (0 = the account
// itself) who did it to the account: a workspace admin on someone else's agent.
type Who struct {
	UserID   int64
	Username any
	By       int64
}

// Log writes an event; r nil = the server's terminal. It never stops a login: a failure is only logged.
func Log(r *http.Request, event string, who Who) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("access log not written %v", e)
		}
	}()
	ip, country, agent := "", "", "server terminal"
	if r != nil {
		ip = util.Str(util.ClientIP(r), 64)
		if trustCF() {
			country = util.Str(r.Header.Get("Cf-Ipcountry"), 4)
		}
		agent = util.Str(r.Header.Get("User-Agent"), 200)
	}
	var uid, by any
	if who.UserID != 0 {
		uid = who.UserID
	}
	if who.By != 0 {
		by = who.By
	}
	accounts.Acc.Exec(`INSERT INTO access_log (at, event, user_id, username, ip, country, agent, by_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		util.Now(), event, uid, util.Str(who.Username, 64), ip, country, agent, by)
	mu.Lock()
	written++
	prune := written%200 == 1
	mu.Unlock()
	if prune {
		accounts.Acc.Exec("DELETE FROM access_log WHERE at < ?", util.ISO(time.Now().Add(-KEEP_DAYS*24*time.Hour)))
	}
}

// FailedSince: how many failed attempts since a moment (ISO).
func FailedSince(at string) int64 {
	return accounts.Acc.Get("SELECT COUNT(*) AS n FROM access_log WHERE at > ? AND event IN ("+FailedIn+")", at).Int("n")
}

// LogOnce: repeated events of one source (blocked attempts, refused tokens) are written at most once a minute each.
func LogOnce(r *http.Request, event, key string, who Who) {
	k := event + "|" + key
	mu.Lock()
	if util.NowMs()-lastSeen[k] < 60e3 {
		mu.Unlock()
		return
	}
	lastSeen[k] = util.NowMs()
	if len(lastSeen) > 5000 {
		lastSeen = map[string]int64{}
	}
	mu.Unlock()
	Log(r, event, who)
}

// AlertBlocked: an account blocked for too many wrong passwords, whoever runs the instance is told (once per account
// and address every 15 minutes, like the block).
func AlertBlocked(r *http.Request, username any) {
	k := "alert|" + util.ClientIP(r) + "|" + strings.ToLower(util.JSString(username))
	mu.Lock()
	if util.NowMs()-lastSeen[k] < 15*60e3 {
		mu.Unlock()
		return
	}
	lastSeen[k] = util.NowMs()
	mu.Unlock()
	first := accounts.Acc.Get("SELECT id FROM workspaces WHERE deleted_at IS NULL ORDER BY id LIMIT 1")
	if first == nil {
		return
	}
	var owners []int64
	for _, o := range accounts.Acc.All("SELECT user_id FROM memberships WHERE workspace_id = ? AND role = 'admin'", first.Get("id")) {
		owners = append(owners, o.Int("user_id"))
	}
	country := ""
	if trustCF() {
		country = util.Str(r.Header.Get("Cf-Ipcountry"), 4)
	}
	if country != "" {
		country = " (" + country + ")"
	}
	notify.Notify(owners, notify.Note{
		Kind:  "security",
		Title: notify.T(`Too many wrong passwords for "{name}"`, map[string]any{"name": util.Str(username, 64)}),
		Body:  notify.T("Login blocked for 15 minutes for {ip}{country}. Settings → Access shows the attempts.", map[string]any{"ip": util.ClientIP(r), "country": country}),
		URL:   "#/impostazioni/accessi",
		Tag:   "access-blocked",
	})
}
