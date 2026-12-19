package inventory

// The inventory's history through a real server: every change kept with its author, edits of the same field
// merged, new revisions of a document, versions, releases frozen with their files, trees in projects.
// (test/history.test.js; its bots' test was Node's only: the Go server has agents, tested in go/internal/agents; its
// schedule tests are in go/internal/agents, against the app's public/js/schedule.js too.)

import (
	"fmt"
	"testing"

	. "organizer/contract"
)

func TestHistory(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	s := inv{srv}
	req, sync := s.req, s.sync
	f := fmt.Sprintf
	// Raw bodies are sent as text/plain, as the JS file did.
	text := func(body string) Opt { return Raw(body, "text/plain") }
	history := func(t *testing.T, id any) Res { t.Helper(); return req(t, "GET", f("/items/%v/history", id), nil) }
	kinds := func(point any) []any {
		out := []any{}
		for _, c := range Path(point, "changes").([]any) {
			m := c.(map[string]any)
			if m["k"] == "field" {
				out = append(out, "field:"+m["f"].(string))
			} else {
				out = append(out, m["k"])
			}
		}
		return out
	}
	file := func(t *testing.T, p string) string { t.Helper(); return req(t, "GET", p, nil).Text() }

	t.Run("history: every change with its author; edits of one field merged; revisions keep the old file", func(t *testing.T) {
		board := req(t, "POST", "/items", map[string]any{"code": "SCH-042", "name": "Motor board"}).Num("id")
		h := history(t, board)
		Equal(t, len(h.List("history")), 1)
		Equal(t, kinds(h.Get("history", 0)), []any{"start"})

		// Same field twice in a row: one change, from the first value to the last; back to how it was: gone.
		req(t, "PATCH", f("/items/%v", board), map[string]any{"name": "Motor board A"})
		req(t, "PATCH", f("/items/%v", board), map[string]any{"name": "Motor board B"})
		h = history(t, board)
		Equal(t, len(h.List("history")), 2)
		Equal(t, h.Get("history", 1, "changes"), []any{map[string]any{"k": "field", "f": "name", "from": "Motor board", "to": "Motor board B"}})
		req(t, "PATCH", f("/items/%v", board), map[string]any{"name": "Motor board"})
		Equal(t, len(history(t, board).List("history")), 1)

		// Components, alternative codes, documents: each its own point; nothing when nothing changes.
		req(t, "PATCH", f("/items/%v", board), map[string]any{"qty": 4, "location": "Shelf B2"})
		req(t, "POST", f("/items/%v/children", board), map[string]any{"code": "CAB-JTAG"})
		req(t, "POST", f("/items/%v/aliases", board), map[string]any{"code": "MB-1"})
		req(t, "PATCH", f("/items/%v", board), map[string]any{"qty": 4})
		doc := req(t, "POST", f("/items/%v/docs?name=fw_1.0.txt&kind=firmware&version=1.0", board), nil, text("firmware one")).Num("id")
		h = history(t, board)
		got := []any{}
		for _, p := range h.List("history")[1:] {
			got = append(got, kinds(p))
		}
		Equal(t, got, []any{[]any{"field:location", "field:qty"}, []any{"child+"}, []any{"alias+"}, []any{"field:firmware", "doc+"}})

		// A new revision: the same document, another file; the item's firmware follows; the old file is still there.
		Equal(t, req(t, "POST", f("/docs/%v/file?name=fw_1.1.txt&version=1.1", doc), nil, text("firmware two")).Status, 200)
		h = history(t, board)
		pts := h.List("history")
		Equal(t, kinds(pts[len(pts)-1]), []any{"field:firmware", "docfile"})
		Equal(t, file(t, f("/docs/%v/file", doc)), "firmware two")
		before := Path(pts[len(pts)-2], "id")
		Equal(t, file(t, f("/items/%v/history/%v/docs/%v/file", board, before, doc)), "firmware one")
		point := req(t, "GET", f("/items/%v/history/%v", board, before), nil)
		Equal(t, point.Get("snapshot", "firmware"), "1.0")
		Equal(t, point.Get("snapshot", "children", 0, "code"), "CAB-JTAG")

		// Who: the person of the request.
		for _, x := range pts {
			Equal(t, Path(x, "user_id"), Path(pts[0], "user_id"), "the author of every point")
		}
	})

	t.Run("versions: named points in major.minor.patch, the next one by the kind of change", func(t *testing.T) {
		board := Find(sync(t).Get("items"), "code", "SCH-042")["id"]
		v1 := req(t, "POST", f("/items/%v/versions", board), map[string]any{})
		Equal(t, v1.Get("tag"), "1.0.0")
		Equal(t, req(t, "POST", f("/items/%v/versions", board), map[string]any{"tag": "1.0.0"}).Status, 409)
		req(t, "PATCH", f("/items/%v", board), map[string]any{"location": "Shelf B1"})
		v2 := req(t, "POST", f("/items/%v/versions", board), map[string]any{"note": "moved"})
		Equal(t, v2.Get("tag"), "1.1.0") // minor by default
		True(t, v2.Num("history_id") > v1.Num("history_id"), "the second version is a later point")
		Equal(t, Find(sync(t).Get("items"), "id", board)["head"], v2.Get("history_id")) // no changes since 1.1.0
		Equal(t, req(t, "POST", f("/items/%v/versions", board), map[string]any{"tag": "bad tag!"}).Status, 400)
	})

	t.Run("notes on the changes: written afterwards, and a change with a note is not merged with the next one", func(t *testing.T) {
		id := req(t, "POST", "/items", map[string]any{"code": "SCH-079", "name": "Fan board"}).Num("id")
		req(t, "PATCH", f("/items/%v", id), map[string]any{"location": "Shelf C1"})
		pt := last(history(t, id).Get("history"))
		Equal(t, pt["note"], "")
		Equal(t, req(t, "PATCH", f("/items/%v/history/%v", id, pt["id"]), map[string]any{"note": "  moved for the EMC test "}).Get("note"), "moved for the EMC test")
		Equal(t, req(t, "PATCH", f("/items/%v/history/99999", id), map[string]any{"note": "x"}).Status, 404)
		req(t, "PATCH", f("/items/%v", id), map[string]any{"location": "Shelf C2"}) // same field, same person, within 3 minutes
		h := history(t, id).List("history")
		Equal(t, len(h), 3)
		Equal(t, Pluck(h, "note"), []any{"", "moved for the EMC test", ""})
		Equal(t, req(t, "GET", f("/items/%v/history/%v", id, pt["id"]), nil).Get("note"), "moved for the EMC test")
	})

	t.Run("new revisions: the item's firmware is the file just uploaded, also on an older document", func(t *testing.T) {
		id := req(t, "POST", "/items", map[string]any{"code": "SCH-078", "name": "Relay board"}).Num("id")
		fw := func() any { return Find(sync(t).Get("items"), "id", id)["firmware"] }
		a := req(t, "POST", f("/items/%v/docs?name=fw_1.0.txt&kind=firmware&version=1.0", id), nil, text("one")).Num("id")
		b := req(t, "POST", f("/items/%v/docs?name=fw_0.9.txt&kind=firmware&version=0.9", id), nil, text("old")).Num("id")
		req(t, "POST", f("/docs/%v/file?name=fw_1.1.txt&version=1.1", a), nil, text("two"))
		Equal(t, fw(), "1.1")
		req(t, "POST", f("/docs/%v/file?name=fw_0.9.1.txt&version=0.9.1", b), nil, text("old fix"))
		Equal(t, fw(), "0.9.1")
		docs := where(sync(t).Get("docs"), func(d map[string]any) bool { return d["item_id"] == id })
		Equal(t, len(docs), 2) // the same two documents, with their new files
	})

	t.Run("versions: the next name follows the highest one of the item", func(t *testing.T) {
		id := req(t, "POST", "/items", map[string]any{"code": "SCH-077", "name": "Probe"}).Num("id")
		tag := func(body map[string]any) any { return req(t, "POST", f("/items/%v/versions", id), body).Get("tag") }
		Equal(t, tag(map[string]any{"bump": "major"}), "1.0.0") // the first one is always 1.0.0
		Equal(t, tag(map[string]any{"bump": "patch"}), "1.0.1")
		Equal(t, tag(map[string]any{"tag": "rev-B"}), "rev-B") // a name by hand does not count
		Equal(t, tag(map[string]any{"bump": "major"}), "2.0.0")
		Equal(t, tag(map[string]any{"tag": "v3"}), "v3") // v3 = 3.0.0, its "v" stays
		Equal(t, tag(map[string]any{}), "v3.1.0")
		Equal(t, tag(map[string]any{"bump": "patch"}), "v3.1.1")
		Equal(t, tag(map[string]any{"bump": "nonsense"}), "v3.2.0")
	})

	t.Run("releases: a tree frozen at the versions chosen, its files downloadable as they were", func(t *testing.T) {
		rover := req(t, "POST", "/items", map[string]any{"code": "PRD-ROVER", "name": "Rover"}).Num("id")
		req(t, "POST", f("/items/%v/children", rover), map[string]any{"code": "SCH-042"})
		D := sync(t)
		board := Find(D.Get("items"), "code", "SCH-042")
		jtag := Find(D.Get("items"), "code", "CAB-JTAG")
		var v1 map[string]any
		for _, v := range D.List("itemVersions") {
			if m := v.(map[string]any); m["item_id"] == board["id"] && m["tag"] == "1.0.0" {
				v1 = m
			}
		}

		// The board at 1.0.0, the rest as it is now (versions made where needed).
		r1 := req(t, "POST", "/releases", map[string]any{"item_id": rover, "name": "Rover R1", "pick": map[string]any{f("%v", board["id"]): v1["id"]}}).Num("id")
		rel := req(t, "GET", f("/releases/%v", r1), nil)
		tags := []string{}
		for _, x := range rel.List("items") {
			tags = append(tags, f("%v %v", Path(x, "code"), Path(x, "tag")))
		}
		Equal(t, strs(anys(tags)), []string{"CAB-JTAG 1.0.0", "PRD-ROVER 1.0.0", "SCH-042 1.0.0"})
		sch := Find(rel.Get("items"), "code", "SCH-042")
		Equal(t, Path(sch, "snapshot", "location"), "Shelf B2") // as it was in 1.0.0
		Equal(t, sch["changed"], true)                          // it moved since
		links := []string{}
		for _, l := range rel.List("links") {
			links = append(links, f("%v>%v", Path(l, 0), Path(l, 1)))
		}
		Equal(t, strs(anys(links)), strs([]any{f("%v>%v", board["id"], jtag["id"]), f("%v>%v", rover, board["id"])}))
		Equal(t, req(t, "POST", "/releases", map[string]any{"item_id": rover, "name": "X", "pick": map[string]any{f("%v", board["id"]): 99999}}).Status, 400)

		// A release again without changes reuses the versions; the version in a release cannot go.
		r2 := req(t, "POST", "/releases", map[string]any{"item_id": rover, "name": "Rover R2"}).Num("id")
		D = sync(t)
		Equal(t, strs(Pluck(where(D.Get("releaseItems"), func(x map[string]any) bool { return x["release_id"] == r2 }), "tag")), []string{"1.0.0", "1.0.0", "1.1.0"})
		Equal(t, req(t, "DELETE", f("/item-versions/%v", v1["id"]), nil).Status, 409)

		// The .zip: release.txt and the board's file as it was released.
		zip := req(t, "GET", f("/releases/%v/files.zip", r1), nil).Text()
		Match(t, zip, `release\.txt`)
		Match(t, zip, `SCH-042 1\.0\.0/fw_1\.1\.txt|SCH-042 1\.0\.0/fw_1\.0\.txt`)

		// Deleted document, trash emptied: the file stays, because the history and the releases name it.
		doc := Find(D.Get("docs"), "item_id", board["id"])
		req(t, "DELETE", f("/docs/%v", doc["id"]), nil)
		Equal(t, req(t, "DELETE", f("/trash/doc/%v", doc["id"]), nil).Status, 204)
		var firstPoint any
		for _, x := range history(t, board["id"]).List("history") {
			if Find(Path(x, "changes"), "k", "doc+") != nil {
				firstPoint = Path(x, "id")
				break
			}
		}
		Equal(t, file(t, f("/items/%v/history/%v/docs/%v/file", board["id"], firstPoint, doc["id"])), "firmware one")
		Equal(t, file(t, f("/releases/%v/items/%v/docs/%v/file", r2, board["id"], doc["id"])), "firmware two")
	})

	t.Run("projects: whole trees, and the activity of their items", func(t *testing.T) {
		p := req(t, "POST", "/projects", map[string]any{"name": "Rover"}).Num("id")
		Equal(t, req(t, "POST", f("/projects/%v/trees", p), map[string]any{"code": "NOPE"}).Status, 404)
		req(t, "POST", f("/projects/%v/trees", p), map[string]any{"code": "PRD-ROVER"})
		Equal(t, len(sync(t).List("projectTrees")), 1)
		act := req(t, "GET", f("/projects/%v/activity", p), nil)
		set := map[any]bool{}
		for _, x := range act.List("items") {
			set[x] = true
		}
		Equal(t, len(set), 3) // rover, board, cable
		h := act.List("history")
		True(t, len(h) > 3, "more than 3 changes")
		True(t, Path(h, 0, "id").(float64) > Path(h, len(h)-1, "id").(float64), "newest first")
	})
}

// anys is a []string as []any.
func anys(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}
