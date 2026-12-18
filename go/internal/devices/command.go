package devices

import (
	"fmt"
	"io"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/config"
	"organizer/internal/i18n"
	"organizer/internal/util"
)

// Command is `organizer devices [on | off | approve CODE USER]`, from the server's terminal: the way back in for
// whoever lost every device (no admin left to approve a code for them), without restarting with DEVICES=off.
// Without arguments: the switch and every device.
func Command(args []string, stdout, stderr io.Writer) int {
	say := func(s string, vars map[string]any) string { return i18n.TrIn(i18n.SysLang(), s, vars) }
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch arg(0) {
	case "":
		state := onOff(Enabled())
		if config.DevicesOff {
			state += " (DEVICES=off)"
		}
		fmt.Fprintln(stdout, say("Approved devices: {state}", map[string]any{"state": state}))
		for _, d := range accounts.Acc.All(`SELECT d.id, IFNULL(u.username, '-') AS username, d.name, d.status, d.user_id, IFNULL(d.last_seen, '') AS last_seen, d.last_country
      FROM devices d LEFT JOIN users u ON u.id = d.user_id WHERE d.status != 'revoked' AND d.user_id IS NOT NULL ORDER BY u.username, d.id`) {
			status := d.Str("status")
			if status == "pending" {
				status = "waiting"
			}
			fmt.Fprintf(stdout, "%4d  %-16s %-28s %-9s %s %s\n", d.Int("id"), d.Str("username"), d.Str("name"), status, d.Str("last_seen"), d.Str("last_country"))
		}
		return 0
	case "on", "off":
		setSetting("devices", arg(0))
		if arg(0) == "on" {
			attachTokens(0)
			for _, u := range withoutDevice(0) {
				fmt.Fprintln(stdout, say("{name} has no approved device: approve a code for them (organizer devices approve CODE {name})", map[string]any{"name": u.Str("username")}))
			}
		}
		fmt.Fprintln(stdout, say("Approved devices: {state}", map[string]any{"state": arg(0)}))
		return 0
	case "approve":
		code, name := NormCode(arg(1)), arg(2)
		u := accounts.Acc.Get("SELECT id, username FROM users WHERE username = ? AND kind NOT IN ('bot', 'agent')", name)
		if u == nil {
			fmt.Fprintln(stderr, say(`User "{name}" does not exist`, map[string]any{"name": name}))
			return 1
		}
		d := accounts.Acc.Get("SELECT id, name FROM devices WHERE code_hash = ? AND status = 'pending' AND user_id IS NULL AND code_expires > ?",
			accounts.Sha(code), util.Now())
		if len(code) != 8 || d == nil {
			fmt.Fprintln(stderr, say("Wrong or expired code", nil))
			return 1
		}
		approve(d.Int("id"), u.Int("id"), 0)
		access.Log(nil, "device_paired", access.Who{UserID: u.Int("id"), Username: u.Get("username")})
		fmt.Fprintln(stdout, say(`"{device}" approved for {name}`, map[string]any{"device": d.Str("name"), "name": name}))
		return 0
	}
	fmt.Fprintln(stderr, "Usage: organizer devices [on | off | approve CODE USER]")
	return 1
}
