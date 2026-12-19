package accounts

// Contract: approved devices (docs/design/DEVICES.md), a feature of the Go server only. The HTTP flow end to end,
// as a browser lives it: the device cookie set by the server, the gate in front of an unknown device (only the
// pairing page and its endpoints), hello → pending with a code → paired from a device already approved → the app;
// an invite that approves the device registering with it; revocation. (test/contract-devices.test.js)

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	. "organizer/contract"
)

// GET /api/devices/state and POST /api/devices/hello.
var STATE = []string{"code", "expires", "name", "platform", "required", "status"}

// A device in GET /api/devices (and /api/sync's devices).
var DEVICE = []string{"approved_at", "approved_by", "approved_by_name", "created_at", "current", "id", "last_country", "last_seen", "name",
	"platform", "status", "tokens", "user_id", "user_name", "username"}

const CODE = `^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$`

// browser has its own cookies (sid and dev), kept from the answers as a browser keeps them.
type browser struct {
	srv *Srv
	mu  sync.Mutex
	jar map[string]string
}

func newBrowser(srv *Srv) *browser { return &browser{srv: srv, jar: map[string]string{}} }

// call sends a request with the browser's cookies (path with /api/); lang is X-Lang. The body is decoded JSON, or
// the text (a page or a file).
func (b *browser) call(t *testing.T, method, path string, body any, lang ...string) Res {
	t.Helper()
	var rd io.Reader
	h := http.Header{}
	h.Set("X-Requested-With", "organizer")
	b.mu.Lock()
	var pairs []string
	for k, v := range b.jar {
		pairs = append(pairs, k+"="+v)
	}
	b.mu.Unlock()
	sort.Strings(pairs)
	if len(pairs) > 0 {
		h.Set("Cookie", strings.Join(pairs, "; "))
	}
	if len(lang) > 0 {
		h.Set("X-Lang", lang[0])
	}
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
		h.Set("Content-Type", "application/json")
	}
	req, err := http.NewRequest(method, b.srv.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = h
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b.mu.Lock()
	for _, sc := range res.Header.Values("Set-Cookie") {
		pair := strings.SplitN(sc, ";", 2)[0]
		k, v, _ := strings.Cut(pair, "=")
		if v != "" {
			b.jar[k] = v
		} else {
			delete(b.jar, k)
		}
	}
	b.mu.Unlock()
	data, _ := io.ReadAll(res.Body)
	var parsed any = string(data)
	var v any
	if json.Unmarshal(data, &v) == nil {
		parsed = v
	}
	return Res{Status: res.StatusCode, Body: parsed, Bytes: data, Header: res.Header}
}

// refused is the gate's answer.
func refused(t *testing.T, r Res, device ...string) {
	t.Helper()
	dev, msg := "pending", "Device not approved"
	if len(device) > 0 {
		dev = device[0]
	}
	if len(device) > 1 {
		msg = device[1]
	}
	if r.Status != 403 {
		t.Errorf("status %d (expected 403): %s", r.Status, r.Bytes)
		return
	}
	Equal(t, r.Body, map[string]any{"error": msg, "device": dev})
}

func TestDevices(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{NoSetup: true, Env: map[string]string{"DEVICES": ""}}) // a new instance: devices on
	fede := newBrowser(srv)                                                     // the first account's browser
	if r := fede.call(t, "POST", "/api/setup", map[string]any{"username": "fede", "password": PASSWORD}); r.Status != 200 {
		t.Fatalf("setup: %d %s", r.Status, r.Bytes)
	}

	t.Run("setup: the device that creates the first account is approved, its cookie HttpOnly and SameSite=Strict", func(t *testing.T) {
		True(t, fede.jar["sid"] != "" && fede.jar["dev"] != "", "session and device cookies")
		mine := fede.call(t, "GET", "/api/devices", nil)
		Equal(t, mine.Status, 200)
		Equal(t, len(mine.List()), 1)
		HasKeys(t, mine.Get(0), DEVICE, "device")
		Equal(t, mine.Get(0, "status"), "approved")
		Equal(t, mine.Get(0, "current"), true)
		Equal(t, mine.Get(0, "tokens"), []any{})
		sync := fede.call(t, "GET", "/api/sync", nil)
		Equal(t, sync.Status, 200)
		Equal(t, sync.Get("deviceRequired"), true)
		Equal(t, len(sync.List("devices")), 1)

		hello := newBrowser(srv).call(t, "POST", "/api/devices/hello", map[string]any{})
		set := ""
		for _, c := range hello.Header.Values("Set-Cookie") {
			if strings.HasPrefix(c, "dev=") {
				set = c
				break
			}
		}
		Match(t, set, `^dev=[A-Za-z0-9_-]{43}; Path=/; HttpOnly; SameSite=Strict; Max-Age=\d+`, "the device cookie")
	})

	t.Run("an unknown device reaches only the pairing page and its endpoints", func(t *testing.T) {
		eve := newBrowser(srv)
		refused(t, eve.call(t, "GET", "/api/me", nil))
		refused(t, eve.call(t, "POST", "/api/login", map[string]any{"username": "fede", "password": PASSWORD}))
		refused(t, eve.call(t, "POST", "/api/setup", map[string]any{"username": "eve", "password": PASSWORD}))
		refused(t, eve.call(t, "GET", "/api/invites/ABCD2345", nil))
		refused(t, eve.call(t, "GET", "/api/sync", nil))
		refused(t, eve.call(t, "GET", "/js/app.js", nil))
		refused(t, eve.call(t, "GET", "/api/me", nil, "it"), "pending", "Dispositivo non approvato")
		// fede's session cookie alone (stolen) is not enough.
		thief := newBrowser(srv)
		thief.jar["sid"] = fede.jar["sid"]
		refused(t, thief.call(t, "GET", "/api/sync", nil))

		Equal(t, eve.call(t, "GET", "/healthz", nil).Body, map[string]any{"ok": true})
		Equal(t, eve.call(t, "GET", "/api/info", nil).Get("app"), "organizer")
		for _, p := range []string{"/device.html", "/js/device.js", "/css/device.css"} {
			Equal(t, eve.call(t, "GET", p, nil).Status, 200, p)
		}
		// The app's address answers the pairing page.
		page := eve.call(t, "GET", "/", nil)
		Equal(t, page.Status, 200)
		Match(t, page.Text(), `js/device\.js`, "the pairing page")
		state := eve.call(t, "GET", "/api/devices/state", nil)
		HasKeys(t, state.Body, STATE, "state")
		Equal(t, state.Body, map[string]any{"status": "none", "required": true, "code": nil, "expires": nil, "name": nil, "platform": nil})
	})

	t.Run("hello → pending with a code → paired from an approved device → the app", func(t *testing.T) {
		phone := newBrowser(srv)
		hello := phone.call(t, "POST", "/api/devices/hello", map[string]any{"name": "phone", "platform": "android"})
		Equal(t, hello.Status, 200)
		HasKeys(t, hello.Body, STATE, "hello")
		Equal(t, hello.Get("status"), "pending")
		code := hello.Str("code")
		Match(t, code, CODE, "code")
		True(t, IsISO(hello.Get("expires")), "expires is ISO")
		exp, _ := time.Parse(time.RFC3339Nano, hello.Str("expires"))
		True(t, time.Until(exp) > 14*time.Minute, "the code lasts more than 14 minutes")
		Equal(t, hello.Get("name"), "phone")
		// The state shows the same code again (to this device only).
		Equal(t, phone.call(t, "GET", "/api/devices/state", nil).Get("code"), code)
		refused(t, phone.call(t, "GET", "/api/sync", nil))

		// Wrong code: 400; the right one, typed in lower case without the dash.
		Equal(t, fede.call(t, "POST", "/api/devices/approve", map[string]any{"code": "AAAA-AAAA"}).Status, 400)
		ok := fede.call(t, "POST", "/api/devices/approve", map[string]any{"code": strings.ToLower(strings.Replace(code, "-", "", 1))})
		Equal(t, ok.Status, 200, string(ok.Bytes))
		HasKeys(t, ok.Body, []string{"device"})
		HasKeys(t, ok.Get("device"), DEVICE, "approved device")
		Equal(t, []any{ok.Get("device", "status"), ok.Get("device", "name"), ok.Get("device", "username")}, []any{"approved", "phone", "fede"})

		now := phone.call(t, "GET", "/api/devices/state", nil)
		Equal(t, []any{now.Get("status"), now.Get("code")}, []any{"approved", nil})
		// The app now, and the login on it.
		app := phone.call(t, "GET", "/", nil)
		Match(t, app.Text(), `js/app\.js`, "the app")
		Equal(t, phone.call(t, "GET", "/api/me", nil).Get("user"), nil)
		Equal(t, phone.call(t, "POST", "/api/login", map[string]any{"username": "fede", "password": PASSWORD}).Status, 200)
		sync := phone.call(t, "GET", "/api/sync", nil)
		Equal(t, sync.Status, 200)
		Equal(t, Find(sync.Get("devices"), "current", true)["name"], "phone")

		// A token made on the phone is listed under it and works without any cookie.
		tok := phone.call(t, "POST", "/api/tokens", map[string]any{"name": "script"})
		Equal(t, tok.Status, 200)
		token := tok.Str("token")
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Token(token), NoCookie).Status, 200)
		list := fede.call(t, "GET", "/api/devices", nil)
		phoneRow := Find(list.Body, "name", "phone")
		HasKeys(t, Path(phoneRow, "tokens", 0), []string{"created_at", "hint", "id", "last_used_at", "name", "workspace_id"}, "token under a device")

		// Revoked: the phone's session and its token stop at once.
		Equal(t, fede.call(t, "DELETE", fmt.Sprintf("/api/devices/%v", phoneRow["id"]), nil).Status, 204)
		refused(t, phone.call(t, "GET", "/api/sync", nil), "revoked")
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Token(token), NoCookie).Status, 401)
		Equal(t, phone.call(t, "GET", "/api/devices/state", nil).Get("status"), "revoked")
		Equal(t, fede.call(t, "GET", "/api/sync", nil).Status, 200)
	})

	t.Run("an invite approves the device that registers with it", func(t *testing.T) {
		inv := fede.call(t, "POST", "/api/admin/invites", nil)
		Equal(t, inv.Status, 200)
		code := inv.Str("code")
		anna := newBrowser(srv)
		// Without hello first, not even the registration.
		refused(t, anna.call(t, "POST", "/api/register", map[string]any{"code": code, "username": "anna", "password": PASSWORD}))
		hello := anna.call(t, "POST", "/api/devices/hello", map[string]any{})
		Equal(t, hello.Get("status"), "pending")
		// The invite link opens the pairing page (the code is in the hash, the page shows the sign-up form).
		Match(t, anna.call(t, "GET", "/", nil).Text(), `js/device\.js`, "the pairing page")
		reg := anna.call(t, "POST", "/api/register", map[string]any{"code": code, "username": "anna", "password": PASSWORD})
		Equal(t, reg.Status, 200, string(reg.Bytes))
		Equal(t, anna.call(t, "GET", "/api/devices/state", nil).Get("status"), "approved")
		Equal(t, anna.call(t, "GET", "/api/sync", nil).Status, 200)
		// anna's device is hers: fede cannot sign in on it.
		r := anna.call(t, "POST", "/api/login", map[string]any{"username": "fede", "password": PASSWORD})
		Equal(t, r.Status, 403)
		Equal(t, r.Body, map[string]any{"error": "This device is not approved for this account"})
	})

	// The 10-minute rule for approving (else the password) needs an old session: the Go tests cover it
	// (internal/devices). Here the owner's settings and an approval for nobody.
	t.Run("the owner's settings; approving a code for someone who does not exist", func(t *testing.T) {
		tablet := newBrowser(srv)
		hello := tablet.call(t, "POST", "/api/devices/hello", map[string]any{})
		Equal(t, fede.call(t, "POST", "/api/devices/approve", map[string]any{"code": hello.Get("code"), "user": "nobody-here"}).Status, 404)
		Equal(t, tablet.call(t, "GET", "/api/devices/state", nil).Get("status"), "pending")
		settings := fede.call(t, "GET", "/api/admin/devices/settings", nil)
		Equal(t, settings.Status, 200)
		HasKeys(t, settings.Body, []string{"adminOk", "enabled", "forcedOff", "required", "withoutDevice"}, "settings")
		Equal(t, []any{settings.Get("enabled"), settings.Get("required"), settings.Get("forcedOff")}, []any{true, true, false})
	})
}
