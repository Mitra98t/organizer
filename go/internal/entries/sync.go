package entries

import (
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/vis"
)

func init() {
	// The entries, projects and inventory of /api/sync (api.js). Nothing is sent for areas that cannot be read
	// (entries by kind: todo/note, mail).
	api.Sync("entries", func(s *api.SyncReq) map[string]any {
		w, where, p := s.C.WS, s.Where, s.P
		uid := db.P{"uid": s.UID}
		trash := w.Get(`SELECT COUNT(*) AS n FROM entries e WHERE e.deleted_at IS NOT NULL AND `+vis.VIS_ANY+` AND e.kind IN (`+s.Kinds+`) AND `+vis.TRASH_ALONE, uid).Int("n")
		if s.Can("progetti") {
			trash += w.Get(`SELECT COUNT(*) AS n FROM projects p WHERE p.deleted_at IS NOT NULL AND `+vis.PVIS_ANY, uid).Int("n")
		}
		if s.Can("magazzino") {
			trash += w.Get(`SELECT COUNT(*) AS n FROM items WHERE deleted_at IS NOT NULL`).Int("n")
		}
		projectItems := []*db.Row{}
		if s.Can("magazzino") {
			projectItems = s.All("progetti", `SELECT pi.project_id, pi.item_id FROM project_items pi
      JOIN projects p ON p.id = pi.project_id WHERE `+vis.PVIS, uid)
		}
		return map[string]any{
			"projects": s.All("progetti", `SELECT p.* FROM projects p WHERE `+vis.PVIS+` ORDER BY p.name COLLATE NOCASE`, uid),
			"entries":  w.All(`SELECT e.* FROM entries e WHERE `+where+` ORDER BY e.id`, p),
			"logs":     w.All(`SELECT l.* FROM entry_log l JOIN entries e ON e.id = l.entry_id WHERE `+where+` ORDER BY l.id`, p),
			// Dependencies of the entries sent (the app ignores those towards entries it does not have).
			"entryDeps":  w.All(`SELECT d.entry_id, d.after_id FROM entry_deps d JOIN entries e ON e.id = d.entry_id WHERE `+where, p),
			"entryItems": s.All("magazzino", `SELECT ei.entry_id, ei.item_id FROM entry_items ei JOIN entries e ON e.id = ei.entry_id WHERE `+where, p),
			// head: the item's last point of history (history.js), to tell whether it changed since its last version.
			"items": s.All("magazzino", `SELECT i.*, (SELECT MAX(h.id) FROM item_history h WHERE h.item_id = i.id) AS head FROM items i
      WHERE i.deleted_at IS NULL ORDER BY i.code COLLATE NOCASE`),
			"itemAliases": s.All("magazzino", `SELECT a.item_id, a.code FROM item_aliases a JOIN items i ON i.id = a.item_id
      WHERE i.deleted_at IS NULL ORDER BY a.code COLLATE NOCASE`),
			"itemLinks": s.All("magazzino", "SELECT parent_id, child_id FROM item_links"),
			"entryProjects": s.All("progetti", `SELECT ep.entry_id, ep.project_id FROM entry_projects ep
      JOIN entries e ON e.id = ep.entry_id JOIN projects p ON p.id = ep.project_id
      WHERE `+where+` AND p.deleted_at IS NULL AND `+vis.PVIS_ANY, p),
			"projectItems":   projectItems,
			"categoryColors": s.All("magazzino", "SELECT name, hue FROM category_colors"),
			"attachments": w.All(`SELECT a.id, a.entry_id, a.doc_id, a.filename, a.mime, a.size FROM mail_attachments a
      JOIN entries e ON e.id = a.entry_id WHERE `+where+` ORDER BY a.id`, p),
			// Who what you see is shared with (for "Visible to"): entries and projects here, the other areas theirs.
			"shares": w.All(`SELECT s.kind, s.obj_id, s.user_id FROM shares s WHERE
      (s.kind = 'entry' AND s.obj_id IN (SELECT e.id FROM entries e WHERE `+where+`))
      OR (s.kind = 'project' AND s.obj_id IN (SELECT p.id FROM projects p WHERE `+vis.PVIS+`))`, p),
			// In the trash only the areas one can read count.
			"trashCount": trash,
		}
	})
}
