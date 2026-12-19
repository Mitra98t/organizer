// Package backup: restoring a workspace's database backup (the download is the core's GET /api/admin/backup) and the
// consistent copy of the whole data folder (the subcommand `organizer snapshot`).
//
// A backup is the workspace's SQLite file as VACUUM INTO writes it. A backup older than the app is brought to the
// latest schema (db.Migrate) before its rows are copied; one from before 1.0 (older than the baseline) is refused.
package backup

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/util"
)

// keepSafetyCopies: how many pre-restore copies of a workspace stay in DATA_DIR.
const keepSafetyCopies = 3

// skip: accounts, sessions and invites are no longer in the workspace's data (see accounts.js): they are not
// restored.
var skip = map[string]bool{"sessions": true, "mail_tokens": true, "invites": true}

// saveUpload writes the request's body in UPLOAD_DIR under a random name (api.js saveUpload, the part restore uses).
// TODO(documents): use documents.SaveUpload once that package is merged.
func saveUpload(c *api.Ctx) string {
	max := int64(config.MaxUploadMB * 1048576)
	mb := map[string]any{"mb": max >> 20}
	if util.Num(c.R.Header.Get("Content-Length")) > float64(max) {
		util.Fail(413, "File too large (max {mb} MB)", mb)
	}
	name := make([]byte, 16)
	rand.Read(name)
	stored := hex.EncodeToString(name)
	dest := filepath.Join(config.UploadDir, stored)
	db.EnsureDirs()
	f, err := os.Create(dest)
	if err != nil {
		panic(err)
	}
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(dest)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(c.R.Body, max+1))
	if n > max {
		util.Fail(413, "File too large (max {mb} MB)", mb)
	}
	if err != nil {
		panic(err)
	}
	if n == 0 {
		util.Fail(400, "Empty file")
	}
	if err := f.Close(); err != nil {
		panic(err)
	}
	ok = true
	return stored
}

// checkBackup: the file is an SQLite database, intact, of Organizer, not newer than the app; brought to the latest
// schema.
func checkBackup(file string) {
	var src *db.DB
	func() {
		defer func() {
			if e := recover(); e != nil {
				if src != nil {
					src.Close()
				}
				if he, ok := e.(*util.HttpError); ok {
					panic(he)
				}
				util.Fail(400, "The file is not an SQLite database")
			}
		}()
		src = db.OpenSqlite(file)
		var ok string
		if err := src.SQL().QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil {
			panic(err)
		}
		if ok != "ok" {
			util.Fail(400, "The backup's database is damaged")
		}
	}()
	defer src.Close()
	v := db.UserVersion(src)
	hasUsers := src.Get("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'users'") != nil
	if v == 0 || !hasUsers {
		util.Fail(400, "The file is not an Organizer backup")
	}
	if v > db.SchemaVersion {
		util.Fail(400, "The backup comes from a newer version of the app: update the app first")
	}
	if db.TooOld(&db.WorkspaceSchema, v) {
		util.Fail(400, "The backup comes from a version before 1.0: restore it with 0.36 first, then make a new one")
	}
	db.Migrate(src)
}

// safetyCopy saves the workspace's database as it is now in DATA_DIR (pre-restore-ws<id>-<time>.db), keeping the
// most recent copies of that workspace.
func safetyCopy(c *api.Ctx) string {
	stamp := strings.NewReplacer(":", "-", "T", "-").Replace(util.Now()[:19])
	prefix := "pre-restore-ws" + util.JSString(c.WS.ID) + "-" // separate copies per workspace
	file := filepath.Join(config.DataDir, prefix+stamp+".db")
	c.WS.Exec("VACUUM INTO '" + strings.ReplaceAll(file, "'", "''") + "'")
	entries, _ := os.ReadDir(config.DataDir)
	var mine []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".db") {
			mine = append(mine, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(mine)))
	if len(mine) > keepSafetyCopies {
		for _, f := range mine[keepSafetyCopies:] {
			os.Remove(filepath.Join(config.DataDir, f))
		}
	}
	return filepath.Base(file)
}

func cols(q db.Q, schema, table string) []string {
	return db.Strs(q.All("SELECT name FROM pragma_table_info(?, ?)", table, schema), "name")
}

// restoreFrom replaces the rows of every table of the workspace's database with the backup's, on one connection:
// foreign_keys can only change outside a transaction, so the tables are emptied and copied back in one go with the
// checks off, then the references are verified before committing.
func restoreFrom(d *db.DB, file string) {
	conn := d.Conn()
	defer conn.Close()
	// The connection goes back to the pool with the checks on and nothing attached, whatever happens.
	conn.Exec("PRAGMA foreign_keys = OFF")
	defer conn.Exec("PRAGMA foreign_keys = ON")
	conn.Exec("ATTACH DATABASE ? AS src", file)
	defer conn.Exec("DETACH DATABASE src")
	conn.Exec("BEGIN IMMEDIATE")
	done := false
	defer func() {
		if !done {
			conn.Exec("ROLLBACK")
		}
	}()
	tables := db.Strs(conn.All("SELECT name FROM main.sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'"), "name")
	for _, t := range tables {
		conn.Exec(`DELETE FROM main."` + t + `"`)
	}
	for _, t := range tables {
		if skip[t] {
			continue
		}
		theirs := map[string]bool{}
		for _, c := range cols(conn, "src", t) {
			theirs[c] = true
		}
		var shared []string
		for _, c := range cols(conn, "main", t) {
			if theirs[c] {
				shared = append(shared, `"`+c+`"`)
			}
		}
		if len(shared) > 0 {
			list := strings.Join(shared, ", ")
			conn.Exec(`INSERT INTO main."` + t + `" (` + list + `) SELECT ` + list + ` FROM src."` + t + `"`)
		}
	}
	if len(conn.All("PRAGMA foreign_key_check")) > 0 {
		util.Fail(400, "The backup has inconsistent references: restore cancelled")
	}
	// The backup's users stay as names (former members); current members come from the accounts.
	conn.Exec("UPDATE users SET pass = '', member = 0")
	conn.Exec("COMMIT")
	done = true
}

func init() {
	api.Route("POST", "/api/admin/restore", func(c *api.Ctx) any {
		stored := saveUpload(c)
		file := filepath.Join(config.UploadDir, stored)
		defer func() {
			for _, f := range []string{file, file + "-wal", file + "-shm"} {
				os.Remove(f)
			}
		}()
		checkBackup(file)
		copy := safetyCopy(c)
		restoreFrom(c.WS.DB(), file)
		ws := accounts.WorkspaceByID(c.WS.ID)
		for _, m := range accounts.Acc.All("SELECT user_id FROM memberships WHERE workspace_id = ?", ws.Get("id")) {
			accounts.SyncMirror(ws, m.Int("user_id"))
		}
		users := accounts.Acc.Get("SELECT COUNT(*) AS n FROM memberships WHERE workspace_id = ?", ws.Get("id")).Int("n")
		// Uploaded files are not in the .db: report how many documents and attachments have no file on the server.
		missing := 0
		for _, r := range c.WS.All(`SELECT stored FROM documents WHERE stored IS NOT NULL
      UNION ALL SELECT stored FROM mail_attachments WHERE stored IS NOT NULL`) {
			if _, err := os.Stat(filepath.Join(config.UploadDir, r.Str("stored"))); err != nil {
				missing++
			}
		}
		return db.NewRow("users", users, "missing", missing, "safetyCopy", copy)
	}, api.AuthAdmin)
}

// Snapshot is snapshot.js: a consistent copy of the data while the app keeps running (scripts/backup.sh, the
// automatic backups): each SQLite database is copied with VACUUM INTO into out, the other files (uploads, keys,
// feedback) are linked there; then `tar -h` archives the folder with the same layout as `make backup`, so `make
// restore` takes it as it is.
func Snapshot(dataDir, out string) error {
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".db-wal") || strings.HasSuffix(name, ".db-shm") || strings.HasSuffix(name, ".db-journal") {
			continue // part of the database, already in its copy
		}
		if !strings.HasSuffix(name, ".db") {
			if err := os.Symlink(filepath.Join(dataDir, name), filepath.Join(out, name)); err != nil {
				return err
			}
			continue
		}
		// Opened as it is (no WAL switched on, no migration): only read, while the server may be writing.
		conn, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, name)+"?_pragma=busy_timeout(10000)")
		if err != nil {
			return err
		}
		dest := filepath.Join(out, name)
		_, err = conn.Exec("VACUUM INTO '" + strings.ReplaceAll(dest, "'", "''") + "'")
		conn.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
