package db

import (
	"strings"

	"organizer/internal/util"
)

// The state of an inventory item at one moment, as the history keeps it (port of server/itemstate.js): its fields,
// its alternative codes, its components and its documents (with the file each one had). Written for a given Q, not
// for a request: the migration that starts the history (v34) uses it too. It lives here for that reason; the
// history itself is another package's.

var ITEM_FIELDS = []string{"code", "name", "category", "firmware", "location", "qty", "url", "status", "notes"}
var DOC_FIELDS = []string{"id", "kind", "label", "version", "filename", "mime", "size", "sha256", "stored", "url", "folder_id", "folder_path"}

// ItemSnapshot is the item's state; nil when the item is not there (purged). The keys are in Node's order, so
// util.JSON gives the same text as JSON.stringify.
func ItemSnapshot(q Q, id int64) *Row {
	it := q.Get("SELECT * FROM items WHERE id = ?", id)
	if it == nil {
		return nil
	}
	s := &Row{}
	for _, k := range ITEM_FIELDS {
		v := it.Get(k)
		if v == nil && k != "qty" {
			v = ""
		}
		s.Set(k, v)
	}
	if it.Truthy("deleted_at") {
		s.Set("deleted", true)
	}
	aliases := []any{}
	for _, r := range q.All("SELECT code FROM item_aliases WHERE item_id = ? ORDER BY code COLLATE NOCASE", it.Get("id")) {
		aliases = append(aliases, r.Get("code"))
	}
	s.Set("aliases", aliases)
	// Components with their code of that moment (for reading); two states differ by which ones, not by their names.
	children := []any{}
	for _, r := range q.All(`SELECT i.id, i.code FROM item_links l JOIN items i ON i.id = l.child_id
    WHERE l.parent_id = ? ORDER BY i.code COLLATE NOCASE`, it.Get("id")) {
		children = append(children, NewRow("id", r.Get("id"), "code", r.Get("code")))
	}
	s.Set("children", children)
	docs := []any{}
	for _, d := range q.All("SELECT "+strings.Join(DOC_FIELDS, ", ")+" FROM documents WHERE item_id = ? AND deleted_at IS NULL ORDER BY id", it.Get("id")) {
		doc := &Row{}
		for _, k := range DOC_FIELDS {
			doc.Set(k, d.Get(k))
		}
		docs = append(docs, doc)
	}
	s.Set("docs", docs)
	return s
}

// StateKey is the same state for the history: component names left out (a component renamed is not a change of
// this item). s is a fresh ItemSnapshot or one read back with ParseJSON.
func StateKey(s *Row) string {
	k := s.Clone()
	ids := []any{}
	children, _ := s.Get("children").([]any)
	for _, c := range children {
		switch x := c.(type) {
		case *Row:
			ids = append(ids, x.Get("id"))
		case map[string]any:
			ids = append(ids, x["id"])
		}
	}
	k.Set("children", ids)
	return util.JSON(k)
}
