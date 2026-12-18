// Package devices: approved devices (docs/design/DEVICES.md). With the feature on, a server exposed on the internet
// answers only the devices its people approved: a stolen password alone gets nowhere, and an unknown device reaches
// only the pairing page and the few endpoints it needs (Check, called by the router before anything else).
//
// A device is a browser or an app install. It introduces itself (POST /api/devices/hello) and gets a secret, kept in
// the HttpOnly cookie `dev` (the database has its sha256 only), and a pairing code that its person types on a device
// of theirs already approved. Sessions and API tokens remember the device they were made on and die with it.
//
// Not in Node: the Node server knows nothing of devices (it opens the same accounts.db and ignores the tables).
package devices

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/auth"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/i18n"
	"organizer/internal/util"
)

const (
	CookieName = "dev"
	// CookieMaxAge: as long as the browsers allow (400 days); renewed once a day on a device in use (Attach), so it
	// never loses it.
	CookieMaxAge = 400 * 24 * 3600
	// CodeTTL: how long a pairing code can be typed. A new one can be asked any time (hello again).
	CodeTTL = 15 * time.Minute
	// RecentLogin: approving a device needs a login this recent, otherwise the password again.
	RecentLogin = 10 * time.Minute
	// The letters of pairing codes: no 0/O, 1/I/L to confuse (as invite codes). 32 of them: a byte modulo 32 is even.
	alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// Device is the device of a request (its `dev` cookie): Status pending, approved or revoked; UserID 0 while
// nobody has claimed it. A pending device with a UserID waits for an admin's OK (the instance's option).
type Device struct {
	ID       int64
	UserID   int64
	Status   string
	Name     string
	Platform string
	secret   string // the cookie's value: it recomputes the pairing code (codeOf)
	row      *db.Row
}

// Approved: the device may use the app (and its person may sign in on it).
func (d *Device) Approved() bool { return d != nil && d.Status == "approved" && d.UserID != 0 }

// Waiting: claimed by its person, the admin's OK still missing.
func (d *Device) Waiting() bool { return d != nil && d.Status == "pending" && d.UserID != 0 }

// State is what the device's page shows: none (no cookie, or one this server does not know), pending, waiting,
// approved, revoked.
func (d *Device) State() string {
	switch {
	case d == nil:
		return "none"
	case d.Waiting():
		return "waiting"
	}
	return d.Status
}

func fromRow(row *db.Row, secret string) *Device {
	return &Device{ID: row.Int("id"), UserID: row.Int("user_id"), Status: row.Str("status"), Name: row.Str("name"),
		Platform: row.Str("platform"), secret: secret, row: row}
}

// ---------- the instance's switches ----------

func setting(key string) string {
	return accounts.Acc.Get("SELECT value FROM instance_settings WHERE key = ?", key).Str("value")
}

func setSetting(key, value string) {
	accounts.Acc.Exec(`INSERT INTO instance_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
}

// Enabled is the instance's setting (Settings → Devices), whatever DEVICES says.
func Enabled() bool { return setting("devices") == "on" }

// Required: approved devices are in force (the setting is on and DEVICES=off does not override it).
func Required() bool { return !config.DevicesOff && Enabled() }

// AdminOK: the instance's option "every new device also needs an admin's OK".
func AdminOK() bool { return setting("devices_admin_ok") == "on" }

// gated: Required, and there is someone to protect (before the first account the setup must be reachable).
func gated() bool { return Required() && accounts.UserCount() > 0 }

// ---------- the request's device ----------

type ctxKey struct{}

// Attach finds the request's device (cookie `dev`) and keeps it in the request's context (Of), noting when and
// from where it was last seen; once a day it sends the cookie again (browsers keep a cookie 400 days at most from
// when it was set). The router calls it for every request.
func Attach(w http.ResponseWriter, r *http.Request) *http.Request {
	secret := util.ParseCookies(r.Header.Get("Cookie"))[CookieName]
	if secret == "" {
		return r
	}
	row := accounts.Acc.Get("SELECT * FROM devices WHERE secret_hash = ?", accounts.Sha(secret))
	if row == nil {
		return r
	}
	d := fromRow(row, secret)
	if touch(r, d) && d.Status != "revoked" {
		w.Header().Add("Set-Cookie", Cookie(r, secret))
	}
	return r.WithContext(context.WithValue(r.Context(), ctxKey{}, d))
}

// Of is the request's device (nil: no cookie, or one this server does not know).
func Of(r *http.Request) *Device {
	d, _ := r.Context().Value(ctxKey{}).(*Device)
	return d
}

// country of the request: Cloudflare's header, trusted only behind the tunnel (as the access log does).
func country(r *http.Request) string {
	if config.ClientIPHeader == "" {
		return ""
	}
	return util.Str(r.Header.Get("Cf-Ipcountry"), 4)
}

// touch notes the device's last use, at most once a minute (no write on every request): true when the previous
// one was more than a day ago (time to renew the cookie).
func touch(r *http.Request, d *Device) bool {
	last, ok := util.ParseISO(d.row.Str("last_seen"))
	if ok && util.NowMs()-last.UnixMilli() < 60e3 {
		return false
	}
	accounts.Acc.Exec("UPDATE devices SET last_seen = ?, last_ip = ?, last_country = ? WHERE id = ?",
		util.Now(), util.Str(util.ClientIP(r), 64), country(r), d.ID)
	return !ok || util.NowMs()-last.UnixMilli() > 24*3600e3
}

// Cookie is the Set-Cookie value for a device secret. Strict: no other site can make a request that carries it (the
// app is same-origin with its API, also in the native apps' webview).
func Cookie(r *http.Request, secret string) string {
	c := CookieName + "=" + secret + "; Path=/; HttpOnly; SameSite=Strict; Max-Age=" + strconv.Itoa(CookieMaxAge)
	if util.IsHTTPS(r) {
		c += "; Secure"
	}
	return c
}

// ---------- the gate ----------

// Verdict of Check: Pass (go on as without devices), Page (answer with the pairing page), Deny (403).
type Verdict int

const (
	Pass Verdict = iota
	Page
	Deny
)

// staticOpen: the files of the pairing page. The app itself (index.html, its scripts) stays closed.
var staticOpen = map[string]bool{
	"/device.html": true, "/js/device.js": true, "/css/device.css": true,
	"/icons/icon.svg": true, "/icons/icon-192.png": true, "/icons/apple-touch-icon.png": true,
}

// BearerRe is an API token's Authorization header (the router uses it too: one reading for both).
var BearerRe = regexp.MustCompile(`(?i)^Bearer\s+(\S+)$`)

// apiOpen: what a device that is not approved may call. /api/info lets the native apps recognise the server.
var apiOpen = map[string]bool{
	"POST /api/devices/hello": true, "GET /api/devices/state": true, "GET /api/info": true,
}

// Check is the gate: what a request may reach given its device (after Attach). /healthz is answered before it.
//   - feature off (or no account yet): everything, as before;
//   - an approved device: everything (the session must still be its person's: SessionOK);
//   - an API token (Bearer, /api/ only): the token is the credential, checked by the router (and refused when its
//     device was revoked);
//   - otherwise only the pairing page and its files, hello, state, /api/info, and the registration with an invite
//     from a device that said hello (the invite approves it). "/" and "/index.html" answer the pairing page, so an
//     invite link (/#/registrati?code=…) opens it with its code.
func Check(r *http.Request, path string) Verdict {
	if !gated() {
		return Pass
	}
	d := Of(r)
	if d.Approved() {
		return Pass
	}
	if strings.HasPrefix(path, "/api/") {
		// The router's own reading of the header: whatever passes here as a token is then checked as one (401 when
		// it is not valid), never read as a request with the cookie.
		if BearerRe.MatchString(r.Header.Get("Authorization")) {
			return Pass
		}
		if apiOpen[r.Method+" "+path] {
			return Pass
		}
		if r.Method == "POST" && path == "/api/register" && d != nil && d.Status == "pending" && d.UserID == 0 {
			return Pass
		}
		return Deny
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		if path == "/" || path == "/index.html" {
			return Page
		}
		if staticOpen[path] {
			return Pass
		}
	}
	return Deny
}

// Refuse answers a request the gate stopped: 403 {error, device: "pending"|"revoked"}, noted in the access log (at
// most once a minute per address).
func Refuse(w http.ResponseWriter, r *http.Request, lang string) {
	d := Of(r)
	state := "pending"
	if d != nil && d.Status == "revoked" {
		state = "revoked"
	}
	var uid int64
	if d != nil {
		uid = d.UserID
	}
	access.LogOnce(r, "device_refused", util.ClientIP(r), access.Who{UserID: uid})
	util.SendJSON(w, r, 403, map[string]any{"error": i18n.TrIn(lang, "Device not approved", nil), "device": state})
}

// SessionOK: whether the session (cookie token, of account uid) may be used by this request. With the feature on a
// session works only on the approved device of its own person, and only on the one it was made on; a session from
// before (no device) becomes bound to the first approved device of its person that uses it.
func SessionOK(r *http.Request, token string, uid int64) bool {
	if !Required() {
		return true
	}
	d := Of(r)
	if !d.Approved() || d.UserID != uid {
		return false
	}
	s := accounts.Acc.Get("SELECT device_id FROM sessions WHERE token_hash = ?", accounts.Sha(token))
	if s == nil {
		return false
	}
	switch s.Int("device_id") {
	case d.ID:
		return true
	case 0:
		accounts.Acc.Exec("UPDATE sessions SET device_id = ? WHERE token_hash = ? AND device_id IS NULL", d.ID, accounts.Sha(token))
		return true
	}
	return false
}

// ---------- what other packages call ----------

// ForLogin is the device a new session (or a token made with the password, /api/auth/token) of account uid is
// bound to: the request's device when it is uid's and approved. With the feature on there must be one (the gate
// already stopped unknown devices: this stops a device approved for someone else).
func ForLogin(c *api.Ctx, uid int64) int64 {
	d := Of(c.R)
	if d.Approved() && d.UserID == uid {
		return d.ID
	}
	if Required() {
		access.Log(c.R, "device_refused", access.Who{UserID: uid})
		util.Fail(403, "This device is not approved for this account")
	}
	return 0
}

// ForToken is the device a token made from the app is listed under (the request's, approved, of the person);
// with the feature on a token can be made only from such a device.
func ForToken(c *api.Ctx) int64 {
	d := Of(c.R)
	if d.Approved() && d.UserID == c.User.ID {
		return d.ID
	}
	if Required() {
		util.Fail(403, "Tokens are made from an approved device")
	}
	return 0
}

// AtSetup: the device that creates the first account is approved for it (with the feature on); the session's
// device.
func AtSetup(c *api.Ctx, uid int64) int64 {
	if !Required() {
		return 0
	}
	return claimHere(c, uid, uid)
}

// CheckRegister runs before an invite makes an account: a device already approved belongs to someone, it cannot
// become the new person's too.
func CheckRegister(c *api.Ctx) {
	if Required() && Of(c.R).Approved() {
		util.Fail(403, "This device already belongs to an account: open the invite in a private window or on another device")
	}
}

// AtRegister: the invite is the trust, the device that registers with it is approved for the new account
// (invitedBy: who made the invite, noted as the approver). The session's device.
func AtRegister(c *api.Ctx, uid, invitedBy int64) int64 {
	if !Required() {
		return 0
	}
	if invitedBy == 0 {
		invitedBy = uid
	}
	return claimHere(c, uid, invitedBy)
}

// claimHere approves the request's device for uid: the pending one that said hello, or a new one (its cookie set
// on the answer) when there is none.
func claimHere(c *api.Ctx, uid, by int64) int64 {
	d := Of(c.R)
	if d.Approved() && d.UserID == uid {
		return d.ID
	}
	if d != nil && d.Status == "pending" && d.UserID == 0 {
		approve(d.ID, uid, by)
		access.Log(c.R, "device_paired", access.Who{UserID: uid})
		return d.ID
	}
	secret := newSecret()
	ua := c.Header("User-Agent")
	id := accounts.Acc.Exec(`INSERT INTO devices (secret_hash, user_id, name, platform, status, approved_by, approved_at, created_at, last_seen, last_ip, last_country)
    VALUES (?, ?, ?, ?, 'approved', ?, ?, ?, ?, ?, ?)`,
		accounts.Sha(secret), uid, NameFromAgent(ua), PlatformFromAgent(ua), by, util.Now(), util.Now(), util.Now(),
		util.Str(util.ClientIP(c.R), 64), country(c.R)).LastInsertID
	c.W.Header().Add("Set-Cookie", Cookie(c.R, secret))
	access.Log(c.R, "device_paired", access.Who{UserID: uid})
	attachTokens(uid)
	return id
}

// approve makes a device uid's and approved (by: who approved it; 0 = the server's terminal).
func approve(id, uid, by int64) {
	var approver any
	if by != 0 {
		approver = by
	}
	accounts.Acc.Exec(`UPDATE devices SET user_id = ?, status = 'approved', approved_by = ?, approved_at = ?,
    code_hash = NULL, code_nonce = NULL, code_expires = NULL WHERE id = ?`, uid, approver, util.Now(), id)
	attachTokens(uid)
}

// attachTokens: tokens made before the feature (no device) are listed under their person's first approved device,
// so revoking it ends them too. Bots' tokens have no device (bots have none).
func attachTokens(uid int64) {
	if !Enabled() {
		return
	}
	accounts.Acc.Exec(`UPDATE api_tokens SET device_id = (SELECT d.id FROM devices d WHERE d.user_id = api_tokens.user_id AND d.status = 'approved'
    ORDER BY d.approved_at, d.id LIMIT 1) WHERE device_id IS NULL AND (? = 0 OR user_id = ?)`, uid, uid)
}

func newSecret() string { return base64.RawURLEncoding.EncodeToString(auth.RandomBytes(32)) }

// ---------- pairing codes ----------

// codeOf: the pairing code is derived from the device's secret and a random nonce, so the database never holds
// it (only its hash, to find the device) and only the device itself can show it again (GET /api/devices/state).
func codeOf(secret, nonce string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(nonce))
	sum := m.Sum(nil)
	out := make([]byte, 8)
	for i := range out {
		out[i] = alphabet[int(sum[i])%len(alphabet)]
	}
	return string(out)
}

// Display: 4F7K9QX2 → 4F7K-9QX2.
func Display(code string) string {
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// NormCode is a code as typed: case, dashes and spaces do not matter.
func NormCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// newCode gives a pending device a fresh code (the previous one stops working).
func newCode(d *Device) {
	for {
		nonce := hex.EncodeToString(auth.RandomBytes(16))
		h := accounts.Sha(codeOf(d.secret, nonce))
		// Two pending devices with the same code: one chance in 10^12, still never let a code find two.
		if accounts.Acc.Get("SELECT 1 FROM devices WHERE code_hash = ? AND id != ?", h, d.ID) != nil {
			continue
		}
		accounts.Acc.Exec("UPDATE devices SET code_hash = ?, code_nonce = ?, code_expires = ? WHERE id = ?",
			h, nonce, util.ISO(time.Now().Add(CodeTTL)), d.ID)
		return
	}
}

// ---------- attempt limits ----------

// limiter counts events per key in a window: hello per address, wrong codes per device and per address.
type limiter struct {
	mu     sync.Mutex
	max    int
	window int64 // ms
	hits   map[string]*hit
}

type hit struct {
	n int
	t int64
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window.Milliseconds(), hits: map[string]*hit{}}
}

func (l *limiter) get(key string) *hit {
	h := l.hits[key]
	if h == nil || util.NowMs()-h.t > l.window {
		h = &hit{t: util.NowMs()}
		l.hits[key] = h
		if len(l.hits) > 10000 { // never grows without end: an attacker with many addresses starts over
			l.hits = map[string]*hit{key: h}
		}
	}
	return h
}

// full: the key has used its attempts.
func (l *limiter) full(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.get(key).n >= l.max
}

// note counts one: true when this one used the last attempt.
func (l *limiter) note(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.get(key)
	h.n++
	return h.n == l.max
}

func (l *limiter) reset() {
	l.mu.Lock()
	l.hits = map[string]*hit{}
	l.mu.Unlock()
}

var (
	// hello is cheap for us but each one is a row: per address, generous for an office behind one address.
	helloLimit = newLimiter(30, 15*time.Minute)
	// Wrong pairing codes (and wrong passwords when approving): 5 per approving device and per address.
	codeLimit = newLimiter(5, 15*time.Minute)
)

// ResetLimits forgets every count (tests: one process runs many servers from the same address).
func ResetLimits() {
	helloLimit.reset()
	codeLimit.reset()
}

// ---------- names ----------

// NameFromAgent: "Firefox on macOS" from a User-Agent, for a device that did not give its name.
func NameFromAgent(ua string) string {
	browser := ""
	switch {
	case strings.Contains(ua, "organizer-cli"):
		return "CLI"
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	os := PlatformFromAgent(ua)
	switch {
	case browser != "" && os != "":
		return browser + " on " + osName[os]
	case browser != "":
		return browser
	case os != "":
		return osName[os]
	}
	return "Device"
}

var osName = map[string]string{"ios": "iOS", "android": "Android", "macos": "macOS", "windows": "Windows", "linux": "Linux"}

// PlatformFromAgent: ios, android, macos, windows, linux or "".
func PlatformFromAgent(ua string) string {
	switch {
	case strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPad"):
		return "ios"
	case strings.Contains(ua, "Android"):
		return "android"
	case strings.Contains(ua, "Mac OS X") || strings.Contains(ua, "Macintosh"):
		return "macos"
	case strings.Contains(ua, "Windows"):
		return "windows"
	case strings.Contains(ua, "Linux"):
		return "linux"
	}
	return ""
}
