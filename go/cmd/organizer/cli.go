package main

// Maintenance commands (port of server/cli.js, plus server/snapshot.js): `organizer <command> …` runs one and exits,
// `organizer` alone starts the server. The make targets use them with GO=1, e.g.
//
//	docker compose exec app /app/organizer reset-password marco
//
// Messages follow the terminal's language (LANG, or ORG_LANG=it / en).

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/auth"
	"organizer/internal/backup"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/feedback"
	"organizer/internal/i18n"
	"organizer/internal/util"
)

// commands are the subcommands that other files of this package register from their init (e.g. the demo data:
// commands["demo"]), so that modules ported at the same time do not all edit the switch below. They run with
// accounts.db open; args are those after the command's name.
var commands = map[string]func(args []string, stdout, stderr io.Writer) int{}

// runCommand runs a command and gives the exit code.
func runCommand(args []string, stdout, stderr io.Writer) int {
	say := func(s string, vars map[string]any) string { return i18n.TrIn(i18n.SysLang(), s, vars) }
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	cmd, a1, a2 := arg(0), arg(1), arg(2)

	if cmd == "snapshot" {
		if a1 == "" {
			fmt.Fprintln(stderr, "Usage: organizer snapshot OUTPUT_DIR")
			return 1
		}
		if err := backup.Snapshot(config.DataDir, a1); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	accounts.Open()
	defer accounts.Close()
	if run, ok := commands[cmd]; ok {
		return run(args[1:], stdout, stderr)
	}
	acc := accounts.Acc
	account := func(name string) *db.Row {
		u := acc.Get("SELECT id FROM users WHERE username = ?", name)
		if u == nil {
			fmt.Fprintln(stderr, say(`User "{name}" does not exist`, map[string]any{"name": name}))
		}
		return u
	}
	firstWorkspace := func() any {
		if w := acc.Get("SELECT id FROM workspaces WHERE deleted_at IS NULL ORDER BY id LIMIT 1"); w != nil {
			return w.Get("id")
		}
		return nil
	}
	// arg || firstWorkspace()
	wsArg := func(a string) *db.Row {
		var id any = a
		if a == "" {
			id = firstWorkspace()
		}
		if id == nil {
			return nil
		}
		return accounts.WorkspaceByID(id)
	}
	// Number(arg) || 50, at most 5000.
	count := func(a string) int64 {
		n := util.Num(a)
		if n != n || n == 0 {
			n = 50
		}
		return int64(min(n, 5000))
	}

	switch {
	case cmd == "feedback-export":
		// feedback-export [folder] [--all] (feedback-export.js, make feedback): the open feedback, or all of it, one
		// folder each with feedback.md and the images.
		out := a1
		if out == "" {
			out = "feedback-export"
		}
		msg, err := feedback.Export(out, a2 == "--all")
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, msg)

	case cmd == "demo":
		// Registered in commands by the port of demo.js; until then make seed needs the Node image.
		fmt.Fprintln(stderr, say("The demo data cannot be loaded by the Go server yet: use the Node image (make up, then make seed)", nil))
		return 1

	case cmd == "reset-password" && a1 != "":
		u := account(a1)
		if u == nil {
			return 1
		}
		pw := auth.RandomCode(12)
		acc.Exec("UPDATE users SET pass = ? WHERE id = ?", auth.HashPassword(pw), u.Get("id"))
		acc.Exec("DELETE FROM sessions WHERE user_id = ?", u.Get("id"))
		acc.Exec("DELETE FROM api_tokens WHERE user_id = ?", u.Get("id"))
		access.Log(nil, "password_reset", access.Who{UserID: u.Int("id"), Username: a1})
		fmt.Fprintln(stdout, say("New password for {name}: {password}", map[string]any{"name": a1, "password": pw}))

	case cmd == "make-admin" && a1 != "":
		// make-admin <user> [workspace]: admin in the given workspace (default: the first one).
		u := account(a1)
		if u == nil {
			return 1
		}
		ws := wsArg(a2)
		if ws == nil {
			fmt.Fprintln(stderr, say("No such workspace", nil))
			return 1
		}
		if accounts.RoleIn(ws.Get("id"), u.Get("id")) != "" {
			acc.Exec("UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", ws.Get("id"), u.Get("id"))
		} else {
			acc.Exec("INSERT INTO memberships (workspace_id, user_id, role, created_at) VALUES (?, ?, 'admin', ?)", ws.Get("id"), u.Get("id"), util.Now())
		}
		accounts.SyncMirror(ws, u.Int("id"))
		fmt.Fprintln(stdout, say(`{name} is now admin of "{ws}"`, map[string]any{"name": a1, "ws": ws.Str("name")}))

	case cmd == "invite":
		// invite [workspace]: code to join the given workspace (default: the first one).
		ws := wsArg(a1)
		if ws == nil {
			fmt.Fprintln(stderr, say("No such workspace: create it from the app", nil))
			return 1
		}
		code := auth.RandomCode(10)
		acc.Exec("INSERT INTO invites (code, workspace_id, created_at, expires_at) VALUES (?, ?, ?, ?)",
			code, ws.Get("id"), util.Now(), util.ISO(time.Now().Add(7*24*time.Hour)))
		fmt.Fprintln(stdout, say(`Invite code for "{ws}" (valid for 7 days): {code}`, map[string]any{"ws": ws.Str("name"), "code": code}))

	case cmd == "users":
		consoleTable(stdout, acc.All(`SELECT u.id, u.username, u.name,
    (SELECT group_concat(w.name || ' (' || m.role || ')', ', ') FROM memberships m JOIN workspaces w ON w.id = m.workspace_id
      WHERE m.user_id = u.id AND w.deleted_at IS NULL) AS workspace
    FROM users u ORDER BY u.id`))

	case cmd == "workspaces":
		consoleTable(stdout, acc.All(`SELECT w.id, w.name, w.file, (SELECT COUNT(*) FROM memberships m WHERE m.workspace_id = w.id) AS members
    FROM workspaces w WHERE w.deleted_at IS NULL ORDER BY w.id`))

	case cmd == "access":
		// access [N] [failed]: the last N entries of the access log (default 50); "failed" only the failed attempts.
		where := ""
		if a1 == "failed" || a2 == "failed" {
			where = "WHERE l.event IN (" + access.FailedIn + ")"
		}
		rows := acc.All(`SELECT l.at, l.event, COALESCE(u.username, l.username) AS user, l.ip, l.country, substr(l.agent, 1, 60) AS agent
    FROM access_log l LEFT JOIN users u ON u.id = l.user_id
    `+where+` ORDER BY l.id DESC LIMIT ?`, count(a1))
		consoleTable(stdout, reversed(rows))

	case cmd == "requests":
		// requests [N] [anon|token|errors]: the last N API requests written (with a token or without login).
		where := ""
		for _, x := range []string{a1, a2} {
			if w, ok := map[string]string{"anon": "WHERE l.user_id IS NULL", "token": "WHERE l.token_id IS NOT NULL", "errors": "WHERE l.status >= 400"}[x]; ok {
				where = w
				break
			}
		}
		rows := acc.All(`SELECT l.at, l.method, l.path, l.status, l.ms, COALESCE(u.username, '') AS user, l.token_name AS token, l.ip,
    substr(l.agent, 1, 40) AS agent FROM api_log l LEFT JOIN users u ON u.id = l.user_id `+where+` ORDER BY l.id DESC LIMIT ?`, count(a1))
		consoleTable(stdout, reversed(rows))

	default:
		fmt.Fprintln(stdout, say("Commands: reset-password <user> | make-admin <user> [workspace] | invite [workspace] | users | workspaces | access [N] [failed] | requests [N] [anon|token|errors]", nil))
		fmt.Fprintln(stdout, say("Also: snapshot <folder> (a consistent copy of the data folder, for the backups); without a command the server starts", nil))
		fmt.Fprintln(stdout, say("feedback-export [folder] [--all] (the feedback in a folder, for make feedback); demo [--force] (the demo data, for make seed)", nil))
	}
	return 0
}

func reversed(rows []*db.Row) []*db.Row {
	out := make([]*db.Row, len(rows))
	for i, r := range rows {
		out[len(rows)-1-i] = r
	}
	return out
}

// ---------- console.table ----------
// The tables as Node's console.table prints them (Node 22: box drawing, values left-aligned, strings in quotes),
// so the make targets show the same thing with either server.

func consoleTable(w io.Writer, rows []*db.Row) {
	header := []string{"(index)"}
	var keys []string
	if len(rows) > 0 {
		keys = rows[0].Keys()
		header = append(header, keys...)
	}
	cells := make([][]string, len(rows))
	for i, r := range rows {
		line := []string{strconv.Itoa(i)}
		for _, k := range keys {
			line = append(line, inspect(r.Get(k)))
		}
		cells[i] = line
	}
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = textWidth(h) + 2
	}
	for _, line := range cells {
		for i, c := range line {
			widths[i] = max(widths[i], textWidth(c)+2)
		}
	}
	rule := func(l, m, r string) string {
		parts := make([]string, len(widths))
		for i, n := range widths {
			parts[i] = strings.Repeat("─", n)
		}
		return l + strings.Join(parts, m) + r
	}
	row := func(line []string) string {
		parts := make([]string, len(line))
		for i, c := range line {
			parts[i] = " " + c + strings.Repeat(" ", widths[i]-textWidth(c)-1)
		}
		return "│" + strings.Join(parts, "│") + "│"
	}
	fmt.Fprintln(w, rule("┌", "┬", "┐"))
	fmt.Fprintln(w, row(header))
	fmt.Fprintln(w, rule("├", "┼", "┤"))
	for _, line := range cells {
		fmt.Fprintln(w, row(line))
	}
	fmt.Fprintln(w, rule("└", "┴", "┘"))
}

// inspect is util.inspect of a database value: numbers as they are, null, strings quoted ('…', or "…" / `…` when
// the text has single quotes) with control characters escaped.
func inspect(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return util.NumberToString(x)
	case []byte:
		return inspect(string(x))
	case string:
		q := byte('\'')
		if strings.Contains(x, "'") {
			if !strings.Contains(x, `"`) {
				q = '"'
			} else if !strings.Contains(x, "`") && !strings.Contains(x, "${") {
				q = '`'
			}
		}
		var b strings.Builder
		b.WriteByte(q)
		for _, r := range x {
			switch {
			case r == rune(q) || r == '\\':
				b.WriteByte('\\')
				b.WriteRune(r)
			case r == '\n':
				b.WriteString(`\n`)
			case r == '\t':
				b.WriteString(`\t`)
			case r == '\r':
				b.WriteString(`\r`)
			case r == '\b':
				b.WriteString(`\b`)
			case r == '\f':
				b.WriteString(`\f`)
			case r == '\v':
				b.WriteString(`\v`)
			case r < 0x20 || r == 0x7f:
				fmt.Fprintf(&b, `\x%02X`, r)
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte(q)
		return b.String()
	}
	return util.JSString(v)
}

// textWidth is the columns a text takes in a terminal (getStringWidth): wide East Asian characters and emoji take
// two, combining marks none.
func textWidth(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) || r == 0x200b:
		case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0x303e, r >= 0x3041 && r <= 0x33ff, r >= 0x3400 && r <= 0x4dbf,
			r >= 0x4e00 && r <= 0x9fff, r >= 0xa000 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff,
			r >= 0xfe30 && r <= 0xfe4f, r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1f64f,
			r >= 0x1f900 && r <= 0x1f9ff, r >= 0x1f680 && r <= 0x1f6ff, r >= 0x20000 && r <= 0x3fffd:
			n += 2
		default:
			n++
		}
	}
	return n
}
