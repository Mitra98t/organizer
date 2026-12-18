package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/auth"
	"organizer/internal/db"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runCommand(args, &out, &errOut)
	accounts.Open() // a command closes accounts.db when it is done: open again for the test server
	return code, out.String(), errOut.String()
}

func TestCommands(t *testing.T) {
	t.Setenv("ORG_LANG", "en")
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	s.Register(inv["code"].(string), "marco", "marco-password")

	code, out, _ := run(t, "users")
	if code != 0 || !strings.Contains(out, "│ (index) │ id │ username │ name") || !strings.Contains(out, "'Main (admin)'") || !strings.Contains(out, "'marco'") {
		t.Errorf("users: %d\n%s", code, out)
	}
	if _, out, _ = run(t, "workspaces"); !strings.Contains(out, "'organizer.db'") {
		t.Errorf("workspaces:\n%s", out)
	}

	code, out, _ = run(t, "reset-password", "marco")
	m := regexp.MustCompile(`^New password for marco: (\S+)\n$`).FindStringSubmatch(out)
	if code != 0 || m == nil {
		t.Fatalf("reset-password: %d %q", code, out)
	}
	if !auth.VerifyPassword(m[1], accounts.Acc.Get("SELECT pass FROM users WHERE username = 'marco'").Str("pass")) {
		t.Error("the new password does not work")
	}
	if accounts.Acc.Get("SELECT 1 FROM sessions WHERE user_id = 2") != nil {
		t.Error("marco's sessions are still there")
	}
	if accounts.Acc.Get("SELECT 1 FROM access_log WHERE event = 'password_reset' AND agent = 'server terminal'") == nil {
		t.Error("not in the access log")
	}
	if code, _, errOut := run(t, "reset-password", "nobody"); code != 1 || errOut != "User \"nobody\" does not exist\n" {
		t.Errorf("unknown user: %d %q", code, errOut)
	}

	if code, out, _ = run(t, "make-admin", "marco"); code != 0 || out != "marco is now admin of \"Main\"\n" {
		t.Errorf("make-admin: %d %q", code, out)
	}
	if accounts.RoleIn(1, 2) != "admin" {
		t.Error("marco is not admin")
	}
	if accounts.Scope(accounts.WorkspaceByID(1)).Get("SELECT is_admin FROM users WHERE id = 2").Int("is_admin") != 1 {
		t.Error("the workspace's mirror row is not updated")
	}
	if code, _, errOut := run(t, "make-admin", "marco", "99"); code != 1 || errOut != "No such workspace\n" {
		t.Errorf("make-admin ws 99: %d %q", code, errOut)
	}

	code, out, _ = run(t, "invite")
	m = regexp.MustCompile(`^Invite code for "Main" \(valid for 7 days\): (\S+)\n$`).FindStringSubmatch(out)
	if code != 0 || m == nil {
		t.Fatalf("invite: %d %q", code, out)
	}
	s.Register(m[1], "anna", "anna-password")

	if _, out, _ = run(t, "access", "5", "failed"); strings.Contains(out, "password_reset") {
		t.Errorf("access failed:\n%s", out)
	}
	if _, out, _ = run(t, "access"); !strings.Contains(out, "'password_reset'") {
		t.Errorf("access:\n%s", out)
	}
	if code, _, _ = run(t, "requests", "10", "errors"); code != 0 {
		t.Errorf("requests: %d", code)
	}
	t.Setenv("ORG_LANG", "it")
	if _, out, _ = run(t, "help"); !strings.HasPrefix(out, "Comandi: ") {
		t.Errorf("help in Italian: %q", out)
	}

	// make feedback: the open feedback into a folder (--all: the resolved ones too).
	t.Setenv("ORG_LANG", "en")
	fede.Obj("POST", "/api/feedback", map[string]any{"text": "the bell does not ring", "page": "#/agenda"})
	export := filepath.Join(t.TempDir(), "export")
	if code, out, errOut := run(t, "feedback-export", export, "--all"); code != 0 || out != "1 feedback exported to "+export+"\n" {
		t.Errorf("feedback-export: %d %q %q", code, out, errOut)
	}
	if dirs, _ := os.ReadDir(export); len(dirs) != 1 || !strings.HasPrefix(dirs[0].Name(), "0001-") {
		t.Errorf("feedback-export: %v", dirs)
	}
	if _, ok := commands["demo"]; !ok {
		if code, _, errOut := run(t, "demo"); code != 1 || !strings.Contains(errOut, "Node image") {
			t.Errorf("demo before its port: %d %q", code, errOut)
		}
	}

	snap := filepath.Join(t.TempDir(), "snap")
	if code, _, errOut := run(t, "snapshot", snap); code != 0 {
		t.Fatalf("snapshot: %s", errOut)
	}
	if _, err := os.Stat(filepath.Join(snap, "accounts.db")); err != nil {
		t.Error("no accounts.db in the snapshot")
	}
	if code, _, _ := run(t, "snapshot"); code != 1 {
		t.Error("snapshot without a folder")
	}
}

// The tables are printed as Node's console.table prints them.
func TestConsoleTableAsNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	rows := []*db.Row{
		db.NewRow("id", int64(1), "username", "fede", "name", nil, "workspace", "Main (admin), Lab (member)"),
		db.NewRow("id", int64(12), "username", "anna", "name", "Anna O'Neil", "workspace", nil),
		db.NewRow("id", int64(3), "username", "日本", "name", "say \"hi\" it's\tme", "workspace", "x`y"),
		db.NewRow("id", int64(4), "username", "ms", "name", 2.5, "workspace", "line\nbreak"),
	}
	for _, set := range [][]*db.Row{rows, {}} {
		data, _ := json.Marshal(set)
		cmd := exec.Command(node, "-e", "console.table(JSON.parse(process.argv[1]))", string(data))
		want, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		consoleTable(&got, set)
		if got.String() != string(want) {
			t.Errorf("go:\n%s\nnode:\n%s", got.String(), want)
		}
	}
}
