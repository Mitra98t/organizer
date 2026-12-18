package history

import (
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/vis"
)

func init() {
	// Versions and releases of the inventory, without the states (read on demand), and the trees of the projects
	// (api.js sync). The items' head (their last point of history) is in entries' items.
	api.Sync("history", func(s *api.SyncReq) map[string]any {
		trees := []*db.Row{}
		if s.Can("magazzino") {
			trees = s.All("progetti", `SELECT pt.project_id, pt.item_id FROM project_trees pt
      JOIN projects p ON p.id = pt.project_id WHERE `+vis.PVIS, db.P{"uid": s.UID})
		}
		return map[string]any{
			"itemVersions": s.All("magazzino", "SELECT id, item_id, history_id, tag, note, created_by, created_at FROM item_versions ORDER BY id"),
			"releases":     s.All("magazzino", "SELECT id, item_id, name, notes, created_by, created_at FROM releases ORDER BY id"),
			"releaseItems": s.All("magazzino", "SELECT release_id, item_id, version_id, tag, code FROM release_items"),
			"projectTrees": trees,
		}
	})
}
