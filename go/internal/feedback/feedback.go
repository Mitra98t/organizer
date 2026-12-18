// Package feedback: feedback about the app (port of server/feedback.js and server/feedback-export.js). Anyone
// reports a bug or an idea, with text and screenshots; page, version and browser are added automatically. Whoever
// runs the instance (admin of the first workspace, see accounts.IsOwner) reviews them on the app's Feedback page,
// or from the terminal (Export, `make feedback`).
// The files live in DATA_DIR/feedback: they end up in backups with everything else.
package feedback

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/util"
)

const MAX_FILE = 15 * 1048576
const MAX_FILES = 6

var imageRe = regexp.MustCompile(`^image/(png|jpeg|gif|webp)$`)

// Dir is DATA_DIR/feedback (FEEDBACK_DIR).
func Dir() string { return filepath.Join(config.DataDir, "feedback") }

func getFeedback(id string) *db.Row {
	f := accounts.Acc.Get("SELECT * FROM feedback WHERE id = ?", util.Num(id))
	if f == nil {
		util.Fail(404, "Feedback not found")
	}
	return f
}

func filesOf(id any) []*db.Row {
	return accounts.Acc.All("SELECT id, name, mime, size FROM feedback_files WHERE feedback_id = ? ORDER BY id", id)
}

func assertOwner(u *api.User) {
	if !accounts.IsOwner(u.ID) {
		util.Fail(403, "Only whoever runs the instance sees feedback")
	}
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func init() {
	// As Node when feedback.js was loaded: the folder is there from the start.
	api.Startup("feedback", func() { os.MkdirAll(Dir(), 0o755) })

	api.Route("POST", "/api/feedback", func(c *api.Ctx) any {
		b := c.Body()
		text := b.Str("text", 10000)
		if text == "" {
			util.Fail(400, "Write what happened")
		}
		id := accounts.Acc.Exec(`INSERT INTO feedback (user_id, workspace_id, text, page, version, client, created_at)
    VALUES (?, ?, ?, ?, ?, ?, ?)`, c.User.ID, nullID(c.User.WorkspaceID), text, b.Str("page", 300), b.Str("version", 30), b.Str("client", 500), util.Now()).LastInsertID
		// Whoever runs the instance sees the count of open feedback grow (feedbackOpen in /api/sync).
		events.Bump(c.User.ID, 0)
		return map[string]any{"id": id}
	}, api.NoWS, api.Quiet)

	// Screenshots: the body is the image (like documents), ?name= the name. Only its author, within an hour.
	api.Route("POST", "/api/feedback/:id/files", func(c *api.Ctx) any {
		f := getFeedback(c.Params["id"])
		created, ok := util.ParseISO(f.Str("created_at"))
		// An unreadable date is NaN in Node: the hour is then never over.
		if f.Int("user_id") != c.User.ID || (ok && time.Since(created) > time.Hour) {
			util.Fail(403, "You cannot add files to this feedback")
		}
		mime := util.Str(c.Header("Content-Type"), 100)
		if !imageRe.MatchString(mime) {
			util.Fail(400, "Images only (PNG, JPEG, GIF, WebP)")
		}
		if accounts.Acc.Get("SELECT COUNT(*) AS n FROM feedback_files WHERE feedback_id = ?", f.Get("id")).Int("n") >= MAX_FILES {
			util.Fail(400, "At most {n} images", map[string]any{"n": MAX_FILES})
		}
		stored := randomHex(16)
		os.MkdirAll(Dir(), 0o755)
		dest := filepath.Join(Dir(), stored)
		size, err := save(c.R.Body, dest)
		if err != nil {
			os.Remove(dest)
			if errors.Is(err, errTooLarge) {
				util.Fail(413, "Image too large (max {mb} MB)", map[string]any{"mb": MAX_FILE >> 20})
			}
			panic(err)
		}
		name := util.Str(c.Query["name"], 200)
		if name == "" {
			name = "screenshot.png"
		}
		id := accounts.Acc.Exec("INSERT INTO feedback_files (feedback_id, stored, name, mime, size, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			f.Get("id"), stored, name, mime, size, util.Now()).LastInsertID
		return map[string]any{"id": id}
	}, api.NoWS, api.Quiet)

	api.Route("GET", "/api/feedback", func(c *api.Ctx) any {
		assertOwner(c.User)
		status := c.Query["status"]
		if status == "" {
			status = "open"
		}
		rows := accounts.Acc.All(`SELECT f.*, u.username, u.name AS user_name FROM feedback f LEFT JOIN users u ON u.id = f.user_id
    WHERE ? = 'all' OR f.status = ? ORDER BY f.created_at DESC LIMIT 500`, status, status)
		for _, f := range rows {
			f.Set("files", filesOf(f.Get("id")))
		}
		return rows
	}, api.NoWS)

	api.Route("PATCH", "/api/feedback/:id", func(c *api.Ctx) any {
		assertOwner(c.User)
		f := getFeedback(c.Params["id"])
		status, resolved := "open", any(nil)
		if c.Body().Get("status") == "done" {
			status, resolved = "done", util.Now()
		}
		accounts.Acc.Exec("UPDATE feedback SET status = ?, resolved_at = ? WHERE id = ?", status, resolved, f.Get("id"))
		return nil
	}, api.NoWS)

	// The image: seen by whoever runs the instance and by whoever sent it.
	api.Route("GET", "/api/feedback/files/:id", func(c *api.Ctx) any {
		file := accounts.Acc.Get("SELECT ff.*, f.user_id FROM feedback_files ff JOIN feedback f ON f.id = ff.feedback_id WHERE ff.id = ?", util.Num(c.Params["id"]))
		if file == nil {
			util.Fail(404, "File not found")
		}
		if file.Int("user_id") != c.User.ID {
			assertOwner(c.User)
		}
		fh, err := os.Open(filepath.Join(Dir(), file.Str("stored")))
		if err != nil {
			util.Fail(404, "File missing")
		}
		defer fh.Close()
		st, err := fh.Stat()
		if err != nil {
			util.Fail(404, "File missing")
		}
		h := c.W.Header()
		h.Set("Content-Type", file.Str("mime"))
		h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
		h.Set("Cache-Control", "private, max-age=86400")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		c.W.WriteHeader(200)
		io.Copy(c.W, fh)
		return nil
	}, api.NoWS)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var errTooLarge = errors.New("too large")

// save writes the body to dest, stopping beyond MAX_FILE: the bytes written.
func save(r io.Reader, dest string) (int64, error) {
	out, err := os.Create(dest)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(r, MAX_FILE+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > MAX_FILE {
		err = errTooLarge
	}
	return n, err
}
