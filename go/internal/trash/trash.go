// Package trash: everything deleted stays recoverable for TRASH_DAYS days, then it is really deleted. The
// trash empties itself at start-up and then every 6 hours.
package trash

import (
	"log"
	"os"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// kind is how to find something in the trash visible to the user and how to restore it.
type kind struct {
	find    func(w *db.WS, id float64, uid int64) *db.Row
	restore func(w *db.WS, el *db.Row)
}

var types = map[string]kind{
	"entry": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT e.* FROM entries e WHERE e.id = $id AND e.deleted_at IS NOT NULL AND "+vis.VIS_ANY, db.P{"id": id, "uid": uid})
		},
		restore: func(w *db.WS, e *db.Row) {
			w.Exec("UPDATE entries SET deleted_at = NULL, deleted_by = NULL WHERE id = $id OR (parent_id = $id AND deleted_at = $t)",
				db.P{"id": e.Get("id"), "t": e.Get("deleted_at")})
			// A mail whose thread is now in the trash goes back to a thread of its own.
			if e.Str("kind") == "mail" && w.Get("SELECT 1 FROM mail_threads WHERE id = ? AND deleted_at IS NOT NULL", e.Get("thread_id")) != nil {
				w.Exec("UPDATE entries SET thread_id = NULL WHERE id = ?", e.Get("id"))
				entries.EnsureEntryThread(w, e.Clone().Set("thread_id", nil))
			}
		},
	},
	// A mail thread (personal: its owner's, or their agent's) with the mails written in Organizer deleted together with it.
	"thread": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT t.*, t.owner_id AS created_by FROM mail_threads t WHERE t.id = $id AND t.deleted_at IS NOT NULL AND "+vis.Mine("t.owner_id"),
				db.P{"id": id, "uid": uid})
		},
		restore: func(w *db.WS, t *db.Row) {
			w.Exec("UPDATE mail_threads SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", t.Get("id"))
			w.Exec("UPDATE entries SET deleted_at = NULL, deleted_by = NULL WHERE thread_id = ? AND deleted_at = ?", t.Get("id"), t.Get("deleted_at"))
			entries.EnsureTopic(w, t.Int("id")) // its topic, if it has disappeared meanwhile, is a new one
		},
	},
	"project": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT p.* FROM projects p WHERE p.id = $id AND p.deleted_at IS NOT NULL AND "+vis.PVIS_ANY, db.P{"id": id, "uid": uid})
		},
		restore: func(w *db.WS, p *db.Row) {
			w.Exec("UPDATE projects SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", p.Get("id"))
		},
	},
	"item": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT * FROM items WHERE id = ? AND deleted_at IS NOT NULL", id)
		},
		restore: func(w *db.WS, it *db.Row) {
			w.Exec("UPDATE items SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", it.Get("id"))
		},
	},
	"doc": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT * FROM documents WHERE id = ? AND deleted_at IS NOT NULL", id)
		},
		restore: func(w *db.WS, d *db.Row) {
			w.Exec("UPDATE documents SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", d.Get("id"))
			w.Exec("UPDATE items SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", d.Get("item_id"))
		},
	},
	"docnote": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT n.* FROM doc_notes n WHERE n.id = $id AND n.deleted_at IS NOT NULL AND "+vis.NVIS_ANY, db.P{"id": id, "uid": uid})
		},
		restore: func(w *db.WS, n *db.Row) {
			w.Exec("UPDATE doc_notes SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", n.Get("id"))
		},
	},
	"contact": {
		find: func(w *db.WS, id float64, uid int64) *db.Row {
			return w.Get("SELECT c.* FROM contacts c WHERE c.id = $id AND c.deleted_at IS NOT NULL AND "+vis.CVIS_ANY, db.P{"id": id, "uid": uid})
		},
		restore: func(w *db.WS, c *db.Row) {
			w.Exec("UPDATE contacts SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", c.Get("id"))
		},
	},
}

var table = map[string]string{"entry": "entries", "project": "projects", "item": "items", "doc": "documents", "contact": "contacts",
	"docnote": "doc_notes", "thread": "mail_threads"}

func getTrashed(w *db.WS, typ, id string, user *api.User) *db.Row {
	t, ok := types[typ]
	if !ok {
		util.Fail(404, "Unknown kind")
	}
	el := t.find(w, util.Num(id), user.ID)
	if el == nil {
		util.Fail(404, "Item not found in the trash")
	}
	return el
}

// Permissions: each kind in the trash belongs to an area (entries by kind: todo/note or mail).
var areaOfType = map[string]string{"project": "progetti", "item": "magazzino", "doc": "documenti", "docnote": "documenti", "contact": "contatti", "thread": "mail"}

func areaOf(typ string, el *db.Row) string {
	if typ == "entry" {
		return perms.EntryArea(el.Str("kind"))
	}
	return areaOfType[typ]
}

// Days is TRASH_DAYS: how long what is deleted stays in the trash.
func Days() float64 { return config.TrashDays }

func init() {
	api.Route("GET", "/api/trash", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		uid := db.P{"uid": user.ID}
		all := func(area, q string, args ...any) []*db.Row {
			if !perms.Allows(user.Perms, area) {
				return []*db.Row{}
			}
			return w.All(q, args...)
		}
		return db.NewRow(
			"days", Days(),
			// Subtasks deleted together with their parent come back with it, mails with their thread: only the
			// others are listed.
			"entries", w.All(`SELECT e.* FROM entries e WHERE e.deleted_at IS NOT NULL AND `+vis.VIS_ANY+`
      AND e.kind IN (SELECT value FROM json_each($kinds)) AND `+vis.TRASH_ALONE+`
      ORDER BY e.deleted_at DESC`, db.P{"uid": user.ID, "kinds": util.JSON(perms.ReadableKinds(user.Perms))}),
			"threads", all("mail", `SELECT t.id, t.subject, t.owner_id AS created_by, t.deleted_at, t.deleted_by,
      (SELECT COUNT(*) FROM mail_messages m WHERE m.thread_id = t.id) AS messages
      FROM mail_threads t WHERE `+vis.Mine("t.owner_id")+` AND t.deleted_at IS NOT NULL ORDER BY t.deleted_at DESC`, uid),
			"projects", all("progetti", `SELECT p.* FROM projects p WHERE p.deleted_at IS NOT NULL AND `+vis.PVIS_ANY+` ORDER BY p.deleted_at DESC`, uid),
			"items", all("magazzino", "SELECT * FROM items WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC"),
			"docs", all("documenti", `SELECT d.id, d.item_id, d.kind, d.label, d.version, d.filename, d.url, d.size, d.created_by, d.deleted_at, d.deleted_by,
      i.code AS item_code FROM documents d JOIN items i ON i.id = d.item_id
      WHERE d.deleted_at IS NOT NULL AND i.deleted_at IS NULL ORDER BY d.deleted_at DESC`),
			"contacts", all("contatti", `SELECT c.* FROM contacts c WHERE c.deleted_at IS NOT NULL AND `+vis.CVIS_ANY+` ORDER BY c.deleted_at DESC`, uid),
			"docNotes", all("documenti", `SELECT n.*, d.filename, d.label, d.url FROM doc_notes n JOIN documents d ON d.id = n.doc_id
      WHERE n.deleted_at IS NOT NULL AND d.deleted_at IS NULL AND `+vis.NVIS_ANY+` ORDER BY n.deleted_at DESC`, uid),
		)
	})

	api.Route("POST", "/api/trash/:type/:id/restore", func(c *api.Ctx) any {
		typ := c.Params["type"]
		el := getTrashed(c.WS, typ, c.Params["id"], c.User)
		perms.AssertCan(c.User.Perms, areaOf(typ, el), "write")
		c.WS.Tx(func() { types[typ].restore(c.WS, el) })
		return nil
	})

	api.Route("DELETE", "/api/trash/:type/:id", func(c *api.Ctx) any {
		typ, user := c.Params["type"], c.User
		el := getTrashed(c.WS, typ, c.Params["id"], user)
		perms.AssertCan(user.Perms, areaOf(typ, el), "write")
		// Whoever created it: also the person whose agent created it.
		if !user.IsAdmin && (el.IsNull("created_by") || !vis.Owns(c.WS, user.ID, el.Int("created_by"))) && (el.IsNull("deleted_by") || el.Int("deleted_by") != user.ID) {
			util.Fail(403, "Only whoever created or deleted it (or an admin) can delete it for good")
		}
		Purge(c.WS, "id = "+el.Str("id"), table[typ])
		return nil
	})

	api.Route("DELETE", "/api/trash", func(c *api.Ctx) any {
		Purge(c.WS, "deleted_at IS NOT NULL", "")
		return nil
	}, api.AuthAdmin)

	// The trash empties itself of what is older than TRASH_DAYS: at start-up and then every 6 hours.
	api.Startup("trash", func() {
		cleanTrash()
		go func() {
			for range time.Tick(6 * time.Hour) {
				cleanTrash()
			}
		}()
	})
}

func cleanTrash() {
	// Every workspace has its own trash.
	defer func() {
		if e := recover(); e != nil {
			log.Printf("Emptying the trash failed %v", e)
		}
	}()
	n := 0
	for _, ws := range accounts.Acc.All("SELECT id, file FROM workspaces WHERE deleted_at IS NULL") {
		n += PurgeExpired(accounts.Scope(ws))
	}
	if n > 0 {
		log.Printf("Trash: deleted %d expired files", n)
	}
}

// FileKept: a stored file still used somewhere (a document, the history or a release of an item, a mail
// attachment) is not deleted.
func FileKept(w *db.WS, stored string) bool {
	return w.Get(`SELECT 1 FROM documents WHERE stored = $s
  UNION ALL SELECT 1 FROM item_history WHERE instr(snapshot, $s) > 0
  UNION ALL SELECT 1 FROM release_items WHERE instr(snapshot, $s) > 0
  UNION ALL SELECT 1 FROM mail_attachments WHERE stored = $s LIMIT 1`, db.P{"s": stored}) != nil
}

// Purge really deletes the rows matching cond (in one table, or in all when only is "") and the linked files.
// Returns how many files went.
func Purge(w *db.WS, cond, only string) int {
	want := func(t string) bool { return only == "" || only == t }
	var files []string
	collect := func(q string) {
		for _, r := range w.All(q) {
			files = append(files, r.Str("stored"))
		}
	}
	w.Tx(func() {
		// A thread goes with its mails deleted together with it (messages and links fall with the thread).
		if want("mail_threads") {
			threads := "SELECT id FROM mail_threads WHERE " + cond
			ents := "SELECT e.id FROM entries e JOIN mail_threads t ON t.id = e.thread_id WHERE t.id IN (" + threads + ") AND e.deleted_at = t.deleted_at"
			collect("SELECT stored FROM mail_attachments WHERE stored IS NOT NULL AND entry_id IN (" + ents + ")")
			w.Exec("DELETE FROM entries WHERE id IN (" + ents + ")")
			w.Exec("DELETE FROM mail_threads WHERE " + cond)
		}
		if want("entries") {
			collect(`SELECT stored FROM mail_attachments WHERE stored IS NOT NULL
        AND entry_id IN (SELECT id FROM entries WHERE ` + cond + ` OR parent_id IN (SELECT id FROM entries WHERE ` + cond + `))`)
			w.Exec("DELETE FROM entries WHERE " + cond)
		}
		if want("documents") || want("items") {
			docCond, itemCond := "0", "0"
			if want("documents") {
				docCond = "(" + cond + ")"
			}
			if want("items") {
				itemCond = "item_id IN (SELECT id FROM items WHERE " + cond + ")"
			}
			collect("SELECT stored FROM documents WHERE stored IS NOT NULL AND (" + docCond + " OR " + itemCond + ")")
			// The files an item had before (new revisions, documents deleted): in its history, which goes with it.
			if want("items") {
				collect(`SELECT DISTINCT json_extract(d.value, '$.stored') AS stored FROM item_history h, json_each(h.snapshot, '$.docs') d
        WHERE h.item_id IN (SELECT id FROM items WHERE ` + cond + `) AND json_extract(d.value, '$.stored') IS NOT NULL`)
			}
			if want("documents") {
				w.Exec("DELETE FROM documents WHERE " + cond)
			}
			if want("items") {
				w.Exec("DELETE FROM items WHERE " + cond)
			}
		}
		if want("projects") {
			w.Exec("DELETE FROM projects WHERE " + cond)
		}
		if want("contacts") {
			w.Exec("DELETE FROM contacts WHERE " + cond)
		}
		if want("doc_notes") {
			w.Exec("DELETE FROM doc_notes WHERE " + cond)
		}
	})
	// Attachments pointing to a document (doc_id) have no files of their own and go with it (ON DELETE CASCADE).
	// A file still in some item's history or in a release stays.
	seen := map[string]bool{}
	gone := 0
	for _, f := range files {
		if seen[f] {
			continue
		}
		seen[f] = true
		if FileKept(w, f) {
			continue
		}
		os.Remove(documents.FileOf(f))
		gone++
	}
	return gone
}

// PurgeExpired empties the workspace's trash of what is older than TRASH_DAYS. Returns how many files went.
func PurgeExpired(w *db.WS) int {
	limit := strings.ReplaceAll(util.ISO(time.Now().Add(-time.Duration(Days()*24*float64(time.Hour)))), "'", "")
	return Purge(w, "deleted_at IS NOT NULL AND deleted_at <= '"+limit+"'", "")
}
