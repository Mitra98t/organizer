package feedback

// Export (feedback-export.js): the feedback into a folder, one per subfolder (feedback.md + the images), to review
// it from the terminal or hand it to whoever fixes the app. `make feedback` runs the Node script for now; the
// binary's subcommands (cli.js) will call this.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"organizer/internal/accounts"
	"organizer/internal/util"
)

var unsafeName = regexp.MustCompile(`[^\w.\-]+`)

// Export writes the open feedback (all: the resolved ones too) into out, emptied first; the message Node printed.
func Export(out string, all bool) (string, error) {
	if err := os.RemoveAll(out); err != nil {
		return "", err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", err
	}
	where := "WHERE f.status = 'open'"
	if all {
		where = ""
	}
	list := accounts.Acc.All(`SELECT f.*, u.username, u.name AS user_name, w.name AS ws FROM feedback f
  LEFT JOIN users u ON u.id = f.user_id LEFT JOIN workspaces w ON w.id = f.workspace_id
  ` + where + ` ORDER BY f.created_at`)
	for _, f := range list {
		created := f.Str("created_at")
		dir := filepath.Join(out, fmt.Sprintf("%04d-%s", f.Int("id"), util.Slice16(created, 0, 10)))
		if err := os.Mkdir(dir, 0o755); err != nil {
			return "", err
		}
		var names []string
		for i, x := range accounts.Acc.All("SELECT * FROM feedback_files WHERE feedback_id = ? ORDER BY id", f.Get("id")) {
			name := fmt.Sprintf("%d-%s", i+1, unsafeName.ReplaceAllString(x.Str("name"), "_"))
			if data, err := os.ReadFile(filepath.Join(Dir(), x.Str("stored"))); err == nil {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
					return "", err
				}
			}
			names = append(names, name)
		}
		or := func(k, def string) string {
			if s := f.Str(k); s != "" {
				return s
			}
			return def
		}
		title := fmt.Sprintf("# Feedback %d", f.Int("id"))
		if f.Str("status") == "done" {
			title += " (resolved)"
		}
		from := or("user_name", or("username", "deleted user"))
		if f.Str("username") != "" {
			from += " (@" + f.Str("username") + ")"
		}
		lines := []string{
			title, "",
			"- From: " + from,
			"- When: " + created,
			"- Version: " + or("version", "?") + " · page: " + or("page", "?") + " · workspace: " + or("ws", "?"),
			"- Browser: " + or("client", "?"),
			"",
			f.Str("text"),
			"",
		}
		for _, n := range names {
			lines = append(lines, "!["+n+"]("+n+")")
		}
		lines = append(lines, "")
		if err := os.WriteFile(filepath.Join(dir, "feedback.md"), []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			return "", err
		}
	}
	open := "open "
	if all {
		open = ""
	}
	return fmt.Sprintf("%d %sfeedback exported to %s", len(list), open, out), nil
}
