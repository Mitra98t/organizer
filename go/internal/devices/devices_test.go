package devices_test

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"organizer/internal/accounts"
	_ "organizer/internal/agents"
	"organizer/internal/apitest"
	_ "organizer/internal/core"
	"organizer/internal/devices"
	_ "organizer/internal/tokens"
	"organizer/internal/util"
)

const pw = "test-password"

// denied: the gate's answer to a device that is not approved.
func denied(t *testing.T, what string, st int, v map[string]any) {
	t.Helper()
	if st != 403 || v["device"] == nil || v["error"] != "Device not approved" {
		t.Errorf("%s: %d %v, want 403 Device not approved", what, st, v)
	}
}

// invite makes an invite code as admin.
func invite(t *testing.T, admin *apitest.Client) string {
	t.Helper()
	st, inv := admin.Obj("POST", "/api/admin/invites", nil)
	if st != 200 {
		t.Fatalf("invite: %d %v", st, inv)
	}
	return inv["code"].(string)
}

// pair: a new device, approved by `by` with its code (for `user` when given): the device's client.
func pair(t *testing.T, s *apitest.Server, by *apitest.Client, user string) *apitest.Client {
	t.Helper()
	dev, state := s.NewDevice("phone")
	body := map[string]any{"code": state["code"]}
	if user != "" {
		body["user"] = user
	}
	if st, v := by.Obj("POST", "/api/devices/approve", body); st != 200 {
		t.Fatalf("approve: %d %v", st, v)
	}
	return dev
}

// register: a person joins with an invite from a new device (which the invite approves).
func register(t *testing.T, s *apitest.Server, admin *apitest.Client, name string) *apitest.Client {
	t.Helper()
	dev, _ := s.NewDevice(name + "'s laptop")
	if st := dev.Register(invite(t, admin), name, pw); st != 200 {
		t.Fatalf("register %s: %d", name, st)
	}
	return dev
}

// status of a GET (a file, not JSON).
func status(c *apitest.Client, path string) int {
	res := c.Do("GET", path, nil)
	res.Body.Close()
	return res.StatusCode
}

func notes(uid int64, title string) int64 {
	return accounts.Acc.Get("SELECT COUNT(*) AS n FROM notifications WHERE user_id = ? AND title LIKE ?", uid, title+"%").Int("n")
}

func accessEvents(event string) int64 {
	return accounts.Acc.Get("SELECT COUNT(*) AS n FROM access_log WHERE event = ?", event).Int("n")
}

func TestOffIsAsBefore(t *testing.T) {
	s := apitest.Start(t) // DEVICES=off
	fede := s.Setup("fede", pw)
	if fede.Device != "" {
		t.Errorf("a device cookie with the feature off: %s", fede.Device)
	}
	if _, st := s.Login("fede", pw); st != 200 {
		t.Errorf("login: %d", st)
	}
	st, sync := fede.Obj("GET", "/api/sync", nil)
	if st != 200 || sync["devices"] != nil || sync["deviceRequired"] != nil {
		t.Errorf("sync with the feature off: %d devices=%v required=%v", st, sync["devices"], sync["deviceRequired"])
	}
	if st := status(s.Anon(), "/js/app.js"); st != 200 {
		t.Errorf("the app's files: %d", st)
	}
	_, state := s.Anon().Obj("GET", "/api/devices/state", nil)
	if state["required"] != false || state["status"] != "none" {
		t.Errorf("state: %v", state)
	}
	// The instance's setting says on (a new instance) but DEVICES=off wins, and it cannot be turned on.
	_, set := fede.Obj("GET", "/api/admin/devices/settings", nil)
	if set["enabled"] != true || set["forcedOff"] != true || set["required"] != false {
		t.Errorf("settings: %v", set)
	}
	accounts.Acc.Exec("UPDATE instance_settings SET value = 'off' WHERE key = 'devices'")
	if st, v := fede.Obj("PATCH", "/api/admin/devices/settings", map[string]any{"enabled": true}); st != 409 {
		t.Errorf("turning on with DEVICES=off: %d %v", st, v)
	}
}

func TestSetupApprovesTheFirstDevice(t *testing.T) {
	s := apitest.StartDevices(t)
	// Before the first account nothing is closed: the setup must be reachable.
	if st := status(s.Anon(), "/js/app.js"); st != 200 {
		t.Errorf("app before setup: %d", st)
	}
	fede := s.Setup("fede", pw)
	if fede.Device == "" {
		t.Fatal("setup set no device cookie")
	}
	st, list := fede.JSON("GET", "/api/devices", nil)
	if st != 200 || apitest.Path(list, 0, "status") != "approved" || apitest.Path(list, 0, "current") != true {
		t.Errorf("devices after setup: %d %v", st, list)
	}
	_, sync := fede.Obj("GET", "/api/sync", nil)
	if sync["deviceRequired"] != true || len(sync["devices"].([]any)) != 1 {
		t.Errorf("sync: required=%v devices=%v", sync["deviceRequired"], sync["devices"])
	}
	if accessEvents("device_paired") != 1 {
		t.Errorf("device_paired at setup: %d", accessEvents("device_paired"))
	}
}

func TestUnknownDeviceReachesOnlyPairing(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	code := invite(t, fede)
	anon := s.Anon()

	st, v := anon.Obj("GET", "/api/me", nil)
	denied(t, "me", st, v)
	st, v = anon.Obj("POST", "/api/login", map[string]any{"username": "fede", "password": pw})
	denied(t, "login with the right password", st, v)
	st, v = anon.Obj("POST", "/api/setup", map[string]any{"username": "eve", "password": pw})
	denied(t, "setup again", st, v)
	st, v = anon.Obj("GET", "/api/invites/"+code, nil)
	denied(t, "reading an invite", st, v)
	st, v = anon.Obj("POST", "/api/register", map[string]any{"code": code, "username": "eve", "password": pw})
	denied(t, "register without hello", st, v)
	st, v = anon.Obj("POST", "/api/auth/token", map[string]any{"username": "fede", "password": pw})
	denied(t, "token with the password", st, v)
	// fede's own session, from a device that is not approved (a stolen cookie): refused too.
	thief := s.Anon()
	thief.Cookie = fede.Cookie
	st, v = thief.Obj("GET", "/api/sync", nil)
	denied(t, "a session from another device", st, v)
	st, v = anon.Obj("GET", "/js/app.js", nil)
	denied(t, "the app's scripts", st, v)
	// Something that only looks like a token is not one: no way around the gate.
	st, v = thief.Obj("GET", "/api/invites/"+code, nil, map[string]string{"Authorization": "Bearer org_x org_y"})
	denied(t, "a malformed Authorization", st, v)
	if st, _ := anon.Obj("GET", "/api/invites/"+code, nil, map[string]string{"Authorization": "Bearer org_unknown"}); st != 401 {
		t.Errorf("an unknown token: %d", st)
	}
	// A device that said hello is pending: the same.
	dev, state := s.NewDevice("laptop")
	if state["status"] != "pending" || state["required"] != true || len(state["code"].(string)) != 9 {
		t.Errorf("hello: %v", state)
	}
	st, v = dev.Obj("GET", "/api/sync", nil)
	if denied(t, "pending device", st, v); v["device"] != "pending" {
		t.Errorf("device state in the refusal: %v", v)
	}

	// What stays open.
	for _, p := range []string{"/healthz", "/api/info", "/api/devices/state", "/js/device.js", "/css/device.css", "/icons/icon.svg"} {
		if res := anon.Do("GET", p, nil); res.StatusCode != 200 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	// "/" is the pairing page (an invite link /#/registrati?code=… lands there with its code).
	for _, p := range []string{"/", "/index.html"} {
		res := anon.Do("GET", p, nil)
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(body), "js/device.js") {
			t.Errorf("%s: %d, not the pairing page", p, res.StatusCode)
		}
	}
	// The same code again from the state (the device recomputes it), never another device's.
	_, again := dev.Obj("GET", "/api/devices/state", nil)
	if again["code"] != state["code"] {
		t.Errorf("state's code %v, hello's %v", again["code"], state["code"])
	}
	_, other := s.Anon().Obj("GET", "/api/devices/state", nil)
	if other["code"] != nil || other["status"] != "none" {
		t.Errorf("state without a device: %v", other)
	}
	if accessEvents("device_refused") == 0 || accessEvents("device_hello") != 1 {
		t.Errorf("access log: refused %d hello %d", accessEvents("device_refused"), accessEvents("device_hello"))
	}
}

func TestPairingFromAnApprovedDevice(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	dev, state := s.NewDevice("phone")
	// A new code replaces the old one.
	_, renewed := dev.Obj("POST", "/api/devices/hello", map[string]any{"name": "phone"})
	if renewed["code"] == state["code"] || renewed["code"] == nil {
		t.Errorf("new code: %v → %v", state["code"], renewed["code"])
	}
	if st, v := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"]}); st != 400 {
		t.Errorf("the replaced code: %d %v", st, v)
	}
	// Typed in lower case, without the dash.
	typed := strings.ToLower(strings.ReplaceAll(renewed["code"].(string), "-", ""))
	st, v := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": typed})
	if st != 200 || apitest.Path(v, "device", "status") != "approved" || apitest.Path(v, "device", "name") != "phone" {
		t.Fatalf("approve: %d %v", st, v)
	}
	_, now := dev.Obj("GET", "/api/devices/state", nil)
	if now["status"] != "approved" || now["code"] != nil {
		t.Errorf("state once approved: %v", now)
	}
	// The device now shows the login, and is fede's only.
	if _, st := dev.Login("fede", pw); st != 200 {
		t.Errorf("login on the paired device: %d", st)
	}
	if st, _ := dev.JSON("GET", "/api/sync", nil); st != 200 {
		t.Errorf("sync on the paired device: %d", st)
	}
	if notes(1, "New device") != 1 || accessEvents("device_paired") != 2 {
		t.Errorf("notification %d, access log %d", notes(1, "New device"), accessEvents("device_paired"))
	}
	// A used code does not work twice.
	if st, _ := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": typed}); st != 400 {
		t.Errorf("code used twice: %d", st)
	}
	// An expired code does not work.
	late, lateState := s.NewDevice("tablet")
	accounts.Acc.Exec("UPDATE devices SET code_expires = ? WHERE secret_hash = ?", util.ISO(time.Now().Add(-time.Minute)),
		accounts.Sha(strings.TrimPrefix(late.Device, "dev=")))
	if st, _ := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": lateState["code"]}); st != 400 {
		t.Errorf("expired code: %d", st)
	}
	if _, st := late.Obj("GET", "/api/devices/state", nil); st["code"] != nil {
		t.Errorf("an expired code is not shown: %v", st)
	}
}

func TestApprovalNeedsARecentLogin(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	accounts.Acc.Exec("UPDATE sessions SET created_at = ?", util.ISO(time.Now().Add(-11*time.Minute)))
	_, state := s.NewDevice("phone")
	st, v := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"]})
	if st != 403 || v["password"] != "required" {
		t.Errorf("old login, no password: %d %v", st, v)
	}
	if st, _ := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"], "password": "wrong-password"}); st != 400 {
		t.Errorf("wrong password: %d", st)
	}
	if st, v := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"], "password": pw}); st != 200 {
		t.Errorf("with the password: %d %v", st, v)
	}
	// An API token cannot approve devices.
	_, tok := fede.Obj("POST", "/api/tokens", map[string]any{"name": "cli"})
	_, state = s.NewDevice("tablet")
	if st, _ := s.WithToken(tok["token"].(string)).Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"], "password": pw}); st != 403 {
		t.Errorf("approve with a token: %d", st)
	}
}

func TestWrongCodesAreThrottled(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	_, state := s.NewDevice("phone")
	for i := 0; i < 5; i++ {
		if st, _ := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": fmt.Sprintf("AAAA-AAA%d", i+2)}); st != 400 {
			t.Fatalf("wrong code %d: %d", i, st)
		}
	}
	// Blocked now, even with the right code.
	if st, _ := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"]}); st != 429 {
		t.Errorf("after 5 wrong codes: %d", st)
	}
	if notes(1, "Many wrong pairing codes") != 1 {
		t.Errorf("security notification: %d", notes(1, "Many wrong pairing codes"))
	}
	if n := accessEvents("device_refused"); n < 5 {
		t.Errorf("device_refused: %d", n)
	}
	// hello per address.
	devices.ResetLimits()
	for i := 0; i < 30; i++ {
		s.Anon().Do("POST", "/api/devices/hello", nil).Body.Close()
	}
	if st, _ := s.Anon().Obj("POST", "/api/devices/hello", nil); st != 429 {
		t.Errorf("hello beyond the limit: %d", st)
	}
}

func TestInviteApprovesTheRegisteringDevice(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	anna := register(t, s, fede, "anna")
	_, list := anna.JSON("GET", "/api/devices", nil)
	if apitest.Path(list, 0, "status") != "approved" || apitest.Path(list, 0, "approved_by_name") != "fede" {
		t.Errorf("anna's device: %v", list)
	}
	// From a device that is already someone's, an invite cannot make another account.
	if st := fede.Register(invite(t, fede), "marco", pw); st != 403 {
		t.Errorf("register on fede's device: %d", st)
	}
	// fede cannot sign in on anna's device, nor anna on fede's.
	if _, st := anna.Login("fede", pw); st != 403 {
		t.Errorf("fede on anna's device: %d", st)
	}
	other := s.Anon()
	other.Device = fede.Device
	if _, st := other.Login("anna", pw); st != 403 {
		t.Errorf("anna on fede's device: %d", st)
	}
}

func TestOthersDevicesNeedAnAdmin(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	anna := register(t, s, fede, "anna") // a member
	annaID := apitest.Path(func() any { _, v := anna.JSON("GET", "/api/me", nil); return v }(), "user", "id")

	// anna cannot approve a device for fede.
	_, state := s.NewDevice("stolen laptop")
	if st, _ := anna.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"], "user": "fede"}); st != 403 {
		t.Errorf("a member approving for someone else: %d", st)
	}
	// fede (admin) approves a code for anna, who lost her device.
	lost := pair(t, s, fede, "anna")
	if _, st := lost.Login("anna", pw); st != 200 {
		t.Errorf("anna on the device fede approved: %d", st)
	}
	if _, st := lost.Login("fede", pw); st != 403 {
		t.Errorf("fede on anna's device: %d", st)
	}
	if notes(int64(annaID.(float64)), "New device") != 1 {
		t.Errorf("anna notified: %d", notes(int64(annaID.(float64)), "New device"))
	}
	// The admin's view: everyone of the workspace; a member has none.
	_, view := fede.Obj("GET", "/api/admin/devices", nil)
	if len(view["devices"].([]any)) != 3 || len(view["withoutDevice"].([]any)) != 0 {
		t.Errorf("admin view: %v", view)
	}
	if st, _ := anna.Obj("GET", "/api/admin/devices", nil); st != 403 {
		t.Errorf("member's admin view: %d", st)
	}
	if st, _ := anna.Obj("GET", "/api/admin/devices?all=1", nil); st != 403 {
		t.Errorf("member's view of all: %d", st)
	}
	// anna cannot revoke fede's device; fede can revoke anna's.
	fedeDev := apitest.Path(func() any { _, v := fede.JSON("GET", "/api/devices", nil); return v }(), 0, "id")
	if st, _ := anna.JSON("DELETE", fmt.Sprintf("/api/devices/%v", fedeDev), nil); st != 404 {
		t.Errorf("anna revoking fede's device: %d", st)
	}
	annaDev := apitest.Path(func() any { _, v := lost.JSON("GET", "/api/devices", nil); return v }(), 0, "id")
	if st, _ := fede.JSON("DELETE", fmt.Sprintf("/api/devices/%v", annaDev), nil); st != 204 {
		t.Errorf("admin revoking anna's device: %d", st)
	}
}

func TestRevokingEndsSessionsAndTokens(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	phone := pair(t, s, fede, "")
	phone.Login("fede", pw)
	st, tok := phone.Obj("POST", "/api/tokens", map[string]any{"name": "script"})
	if st != 200 {
		t.Fatalf("token from the phone: %d", st)
	}
	bot := s.WithToken(tok["token"].(string))
	if st, _ := bot.JSON("GET", "/api/sync", nil); st != 200 {
		t.Fatalf("token without a device cookie: %d", st)
	}
	// Listed under the phone.
	_, list := fede.JSON("GET", "/api/devices", nil)
	var phoneID any
	for _, d := range list.([]any) {
		if d.(map[string]any)["name"] == "phone" {
			phoneID = d.(map[string]any)["id"]
			if len(d.(map[string]any)["tokens"].([]any)) != 1 {
				t.Errorf("phone's tokens: %v", d)
			}
		}
	}
	// A session works only on its own device: the phone's sid on fede's computer is refused.
	swapped := s.Anon()
	swapped.Device, swapped.Cookie = fede.Device, phone.Cookie
	if st, _ := swapped.JSON("GET", "/api/sync", nil); st != 401 {
		t.Errorf("the phone's session on another device: %d", st)
	}

	if st, _ := fede.JSON("DELETE", fmt.Sprintf("/api/devices/%v", phoneID), nil); st != 204 {
		t.Fatalf("revoke: %d", st)
	}
	st, v := phone.Obj("GET", "/api/sync", nil)
	if st != 403 || v["device"] != "revoked" {
		t.Errorf("the revoked phone: %d %v", st, v)
	}
	if st, _ := bot.JSON("GET", "/api/sync", nil); st != 401 {
		t.Errorf("the revoked phone's token: %d", st)
	}
	if accounts.Acc.Get("SELECT COUNT(*) AS n FROM sessions WHERE device_id = ?", phoneID).Int("n") != 0 {
		t.Error("the phone's sessions are still there")
	}
	if notes(1, "Device revoked") != 1 || accessEvents("device_revoked") != 1 {
		t.Errorf("notification %d, access log %d", notes(1, "Device revoked"), accessEvents("device_revoked"))
	}
	// fede's computer goes on.
	if st, _ := fede.JSON("GET", "/api/sync", nil); st != 200 {
		t.Errorf("fede's other device: %d", st)
	}
	// The revoked device pairs again from scratch: a new device.
	_, again := phone.Obj("POST", "/api/devices/hello", nil)
	if again["status"] != "pending" || again["code"] == nil {
		t.Errorf("hello after revocation: %v", again)
	}
}

func TestTokensComeFromAnApprovedDevice(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	// The CLI with the password: only as a device (hello, paired from the app).
	cli, state := s.NewDevice("cli")
	fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"]})
	st, tok := cli.Obj("POST", "/api/auth/token", map[string]any{"username": "fede", "password": pw, "name": "cli"})
	if st != 200 || tok["token"] == nil {
		t.Fatalf("token from the paired CLI: %d %v", st, tok)
	}
	if d := accounts.Acc.Get("SELECT device_id FROM api_tokens WHERE name = 'cli'").Int("device_id"); d == 0 {
		t.Error("the CLI's token has no device")
	}
	// A token cannot make tokens, nor log in as a device.
	if st, _ := s.WithToken(tok["token"].(string)).Obj("POST", "/api/tokens", map[string]any{"name": "x"}); st != 403 {
		t.Errorf("token from a token: %d", st)
	}
}

func TestTurningItOnForAnInstanceInUse(t *testing.T) {
	s := apitest.StartDevices(t)
	// An instance in use: the feature off, people and tokens made before.
	accounts.Acc.Exec("UPDATE instance_settings SET value = 'off' WHERE key = 'devices'")
	fede := s.Setup("fede", pw)
	if fede.Device != "" {
		t.Errorf("device cookie with the feature off: %s", fede.Device)
	}
	anna := s.Register(invite(t, fede), "anna", pw)
	_, tok := fede.Obj("POST", "/api/tokens", map[string]any{"name": "old script"})
	// An agent is not a person: it has no device to approve and is never in the warning.
	if st, _ := fede.Obj("POST", "/api/agents", map[string]any{"username": "scribe", "name": "Scribe"}); st != 200 {
		t.Fatalf("agent: %d", st)
	}
	if st, _ := anna.Obj("PATCH", "/api/admin/devices/settings", map[string]any{"enabled": true}); st != 403 {
		t.Errorf("a member turning it on: %d", st)
	}

	st, set := fede.Obj("PATCH", "/api/admin/devices/settings", map[string]any{"enabled": true})
	if st != 200 || set["required"] != true {
		t.Fatalf("turn on: %d %v", st, set)
	}
	// The warning: anna has no approved device yet.
	if w := set["withoutDevice"].([]any); len(w) != 1 || w[0].(map[string]any)["username"] != "anna" {
		t.Errorf("withoutDevice: %v", set["withoutDevice"])
	}
	// fede is not locked out: his browser became an approved device, his session is bound to it.
	if fede.Device == "" {
		t.Fatal("no device cookie for the owner")
	}
	if st, _ := fede.JSON("GET", "/api/sync", nil); st != 200 {
		t.Errorf("owner after turning it on: %d", st)
	}
	// The old token goes on, now listed under fede's device.
	if st, _ := s.WithToken(tok["token"].(string)).JSON("GET", "/api/sync", nil); st != 200 {
		t.Errorf("old token: %d", st)
	}
	_, list := fede.JSON("GET", "/api/devices", nil)
	if n := len(apitest.Path(list, 0, "tokens").([]any)); n != 1 {
		t.Errorf("tokens under fede's device: %d", n)
	}
	// anna is out until a device of hers is approved by an admin.
	st, v := anna.Obj("GET", "/api/sync", nil)
	denied(t, "anna without a device", st, v)
	annaDev := pair(t, s, fede, "anna")
	if _, st := annaDev.Login("anna", pw); st != 200 {
		t.Errorf("anna on her approved device: %d", st)
	}

	// Off again: needs a recent login or the password.
	accounts.Acc.Exec("UPDATE sessions SET created_at = ?", util.ISO(time.Now().Add(-time.Hour)))
	if st, v := fede.Obj("PATCH", "/api/admin/devices/settings", map[string]any{"enabled": false}); st != 403 || v["password"] != "required" {
		t.Errorf("off without password: %d %v", st, v)
	}
	if st, v := fede.Obj("PATCH", "/api/admin/devices/settings", map[string]any{"enabled": false, "password": pw}); st != 200 || v["required"] != false {
		t.Errorf("off: %d %v", st, v)
	}
	if st := status(s.Anon(), "/js/app.js"); st != 200 {
		t.Errorf("off: the app is open again: %d", st)
	}
}

func TestAdminOKOption(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	anna := register(t, s, fede, "anna")
	if st, _ := fede.Obj("PATCH", "/api/admin/devices/settings", map[string]any{"adminOk": true}); st != 200 {
		t.Fatalf("option: %d", st)
	}
	dev, state := s.NewDevice("anna's phone")
	st, v := anna.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"]})
	if st != 200 || apitest.Path(v, "device", "status") != "waiting" {
		t.Fatalf("anna pairs: %d %v", st, v)
	}
	if _, now := dev.Obj("GET", "/api/devices/state", nil); now["status"] != "waiting" {
		t.Errorf("state: %v", now)
	}
	if _, st := dev.Login("anna", pw); st != 403 {
		t.Errorf("login while waiting: %d", st)
	}
	if notes(1, "anna added a device") != 1 {
		t.Errorf("admin notified: %d", notes(1, "anna added a device"))
	}
	id := apitest.Path(v, "device", "id")
	if st, _ := anna.Obj("POST", fmt.Sprintf("/api/devices/%v/approve", id), nil); st != 404 {
		t.Errorf("anna's own OK: %d", st)
	}
	if st, v := fede.Obj("POST", fmt.Sprintf("/api/devices/%v/approve", id), nil); st != 200 || apitest.Path(v, "device", "status") != "approved" {
		t.Errorf("admin's OK: %d %v", st, v)
	}
	if _, st := dev.Login("anna", pw); st != 200 {
		t.Errorf("login after the OK: %d", st)
	}
	// An admin's own new device needs no one else's OK.
	_, state = s.NewDevice("fede's tablet")
	if st, v := fede.Obj("POST", "/api/devices/approve", map[string]any{"code": state["code"]}); st != 200 || apitest.Path(v, "device", "status") != "approved" {
		t.Errorf("admin's own device: %d %v", st, v)
	}
}

func TestRenameAndCountry(t *testing.T) {
	s := apitest.StartDevices(t)
	fede := s.Setup("fede", pw)
	_, list := fede.JSON("GET", "/api/devices", nil)
	id := apitest.Path(list, 0, "id")
	if st, v := fede.Obj("PATCH", fmt.Sprintf("/api/devices/%v", id), map[string]any{"name": "Work laptop"}); st != 200 || v["name"] != "Work laptop" {
		t.Errorf("rename: %d %v", st, v)
	}
	if st, _ := fede.Obj("PATCH", fmt.Sprintf("/api/devices/%v", id), map[string]any{"name": " "}); st != 400 {
		t.Errorf("empty name: %d", st)
	}
	_, list = fede.JSON("GET", "/api/devices", nil)
	if apitest.Path(list, 0, "name") != "Work laptop" {
		t.Errorf("renamed: %v", list)
	}
}

func TestTerminalCommand(t *testing.T) {
	s := apitest.StartDevices(t)
	s.Setup("fede", pw)
	lost, state := s.NewDevice("new laptop")
	var out, errs strings.Builder
	if code := devices.Command([]string{"approve", "AAAA-AAAA", "fede"}, &out, &errs); code != 1 {
		t.Errorf("wrong code: exit %d", code)
	}
	if code := devices.Command([]string{"approve", state["code"].(string), "nobody"}, &out, &errs); code != 1 {
		t.Errorf("unknown person: exit %d", code)
	}
	if code := devices.Command([]string{"approve", state["code"].(string), "fede"}, &out, &errs); code != 0 {
		t.Fatalf("approve: exit %d %s", code, errs.String())
	}
	if _, st := lost.Login("fede", pw); st != 200 {
		t.Errorf("login on the device approved from the terminal: %d", st)
	}
	out.Reset()
	devices.Command(nil, &out, &errs)
	if !strings.Contains(out.String(), "Approved devices: on") || !strings.Contains(out.String(), "new laptop") {
		t.Errorf("list: %s", out.String())
	}
	devices.Command([]string{"off"}, &out, &errs)
	if devices.Enabled() {
		t.Error("still on")
	}
}

func TestNames(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0":                                      "Firefox on macOS",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/604.1": "Safari on iOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0":     "Edge on Windows",
		"organizer-cli/0.35.0": "CLI",
		"":                     "Device",
	} {
		if got := devices.NameFromAgent(ua); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
	if devices.NormCode(" 4f7k-9qx2 ") != "4F7K9QX2" || devices.Display("4F7K9QX2") != "4F7K-9QX2" {
		t.Error("code formats")
	}
}
