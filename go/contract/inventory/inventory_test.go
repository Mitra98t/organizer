package inventory

// Contract: inventory (items, alternative codes, assemblies, categories, quantities), projects, the items' history,
// versions and releases, documents (files and links, revisions, downloads, kinds) and the notes on them.
// (test/contract-inventory.test.js)

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	. "organizer/contract"
)

var (
	ITEM = []string{"category", "code", "created_at", "created_by", "deleted_at", "deleted_by", "firmware", "head", "id", "location", "name",
		"notes", "qty", "status", "updated_at", "url"}
	PROJECT = []string{"created_at", "created_by", "deleted_at", "deleted_by", "hue", "id", "name", "notes", "parent_id", "private", "shared_all",
		"status", "tag", "updated_at"}
	SNAPSHOT = []string{"aliases", "category", "children", "code", "docs", "firmware", "location", "name", "notes", "qty", "status", "url"}
	SNAP_DOC = []string{"filename", "folder_id", "folder_path", "id", "kind", "label", "mime", "sha256", "size", "stored", "url", "version"}
	VERSION  = []string{"created_at", "created_by", "history_id", "id", "item_id", "note", "tag"}
	NOTE     = []string{"created_at", "created_by", "deleted_at", "deleted_by", "doc_id", "id", "marks", "page", "quote", "resolved_at", "shared_all",
		"text", "updated_at", "x", "y", "z"}
	HISTORY_POINT = []string{"at", "changes", "id", "item_id", "note", "user_id"}
)

func TestInventory(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")
	s := inv{srv}
	req, sync, item, newItem, upload := s.req, s.sync, s.item, s.newItem, s.upload
	me := srv.User["id"]
	f := fmt.Sprintf

	t.Run("items: created, changed, codes checked, quantity and status, deleted and restored", func(t *testing.T) {
		id := newItem(t, "SCH-042", map[string]any{"name": "Motor board", "category": "boards", "location": "drawer 3", "qty": 12, "url": "example.com/sch042", "notes": "rev B"})
		it := item(t, "SCH-042")
		HasKeys(t, it, ITEM, "items[]")
		Equal(t, []any{it["id"], it["name"], it["category"], it["location"], it["qty"], it["url"], it["notes"], it["status"], it["firmware"]},
			[]any{id, "Motor board", "boards", "drawer 3", 12, "https://example.com/sch042", "rev B", "", ""})
		Equal(t, it["created_by"], me)

		IsError(t, req(t, "POST", "/items", map[string]any{"code": "SCH-042"}), 409, "Code SCH-042 already exists")
		IsError(t, req(t, "POST", "/items", map[string]any{"code": "-bad code"}), 400, "Code: letters, digits and . _ - / (must start and end with a letter or digit)")
		IsError(t, req(t, "PATCH", f("/items/%v", id), map[string]any{"qty": "many"}), 400, "Invalid quantity")
		IsError(t, req(t, "PATCH", f("/items/%v", id), map[string]any{"status": "broken"}), 400, "Invalid status")
		IsError(t, req(t, "PATCH", "/items/999999", map[string]any{"name": "x"}), 404, "Item not found")

		Equal(t, req(t, "PATCH", f("/items/%v", id), map[string]any{"qty": nil, "status": "evaluation"}).Status, 204)
		Equal(t, []any{item(t, "SCH-042")["qty"], item(t, "SCH-042")["status"]}, []any{nil, "evaluation"})
		req(t, "PATCH", f("/items/%v", id), map[string]any{"qty": "7", "status": ""})
		Equal(t, item(t, "SCH-042")["qty"], 7)

		// A new code: the #references in the entries follow.
		e := req(t, "POST", "/entries", map[string]any{"text": "solder #SCH-042 today"}).Num("id")
		req(t, "PATCH", f("/items/%v", id), map[string]any{"code": "SCH-043"})
		Equal(t, req(t, "GET", f("/entries/%v", e), nil).Get("title"), "solder #SCH-043 today")
		req(t, "PATCH", f("/items/%v", id), map[string]any{"code": "SCH-042"})

		// Deleted: to the trash (its code too), restored.
		tmp := newItem(t, "TMP-001", nil)
		Equal(t, req(t, "DELETE", f("/items/%v", tmp), nil).Status, 204)
		True(t, item(t, "TMP-001") == nil, "TMP-001 is out of the sync")
		IsError(t, req(t, "POST", "/items", map[string]any{"code": "TMP-001"}), 409, "TMP-001 is in the trash: restore it from there")
		True(t, Find(req(t, "GET", "/trash", nil).Get("items"), "id", tmp) != nil, "TMP-001 in the trash")
		Equal(t, req(t, "POST", f("/trash/item/%v/restore", tmp), nil).Status, 204)
		True(t, item(t, "TMP-001") != nil, "TMP-001 restored")
		IsError(t, req(t, "DELETE", "/items/999999", nil), 404, "Item not found")
	})

	t.Run("alternative codes: unique, lead to the item, removed", func(t *testing.T) {
		id := item(t, "SCH-042")["id"]
		Equal(t, req(t, "POST", f("/items/%v/aliases", id), map[string]any{"code": "#SCH-042-ALT"}).Status, 204)
		Equal(t, where(sync(t).Get("itemAliases"), func(a map[string]any) bool { return a["item_id"] == id }),
			[]any{map[string]any{"item_id": id, "code": "SCH-042-ALT"}})
		IsError(t, req(t, "POST", f("/items/%v/aliases", id), map[string]any{"code": "SCH-042"}), 400, "It is already the main code")
		other := newItem(t, "SCH-050", nil)
		IsError(t, req(t, "POST", f("/items/%v/aliases", other), map[string]any{"code": "SCH-042-ALT"}), 409, "SCH-042-ALT is an alternative code of SCH-042")
		IsError(t, req(t, "POST", "/items", map[string]any{"code": "SCH-042-ALT"}), 409, "SCH-042-ALT is an alternative code of SCH-042")
		// #ALTERNATIVE in an entry is the item.
		e := req(t, "POST", "/entries", map[string]any{"text": "check #SCH-042-ALT"}).Num("id")
		Equal(t, Pluck(req(t, "GET", f("/entries/%v", e), nil).Get("items"), "code"), []any{"SCH-042"})
		Equal(t, req(t, "DELETE", f("/items/%v/aliases/SCH-042-ALT", id), nil).Status, 204)
		IsError(t, req(t, "DELETE", f("/items/%v/aliases/SCH-042-ALT", id), nil), 404, "Alternative code not found")
	})

	t.Run("assemblies: an item contains others (created when missing), removed", func(t *testing.T) {
		rover := newItem(t, "ROV-001", map[string]any{"name": "Rover"})
		Equal(t, req(t, "POST", f("/items/%v/children", rover), map[string]any{"code": "SCH-042"}).Status, 204)
		req(t, "POST", f("/items/%v/children", rover), map[string]any{"code": "#MOT-007"})
		mot := item(t, "MOT-007")["id"]
		sch := item(t, "SCH-042")["id"]
		children := func() []any {
			return Pluck(where(sync(t).Get("itemLinks"), func(l map[string]any) bool { return l["parent_id"] == rover }), "child_id")
		}
		Equal(t, nums(children()), nums([]any{sch, mot}))
		IsError(t, req(t, "POST", f("/items/%v/children", rover), map[string]any{"code": "ROV-001"}), 400, "An item cannot contain itself")
		Equal(t, req(t, "DELETE", f("/items/%v/children/%v", rover, mot), nil).Status, 204)
		Equal(t, children(), []any{sch})
	})

	t.Run("categories: a colour picked by hand, or automatic", func(t *testing.T) {
		Equal(t, req(t, "PUT", "/categories/color", map[string]any{"name": "boards", "hue": 200}).Status, 204)
		req(t, "PUT", "/categories/color", map[string]any{"name": "boards", "hue": 210})
		Equal(t, sync(t).Get("categoryColors"), []any{map[string]any{"name": "boards", "hue": 210}})
		IsError(t, req(t, "PUT", "/categories/color", map[string]any{"name": "boards", "hue": 360}), 400, "Invalid colour")
		IsError(t, req(t, "PUT", "/categories/color", map[string]any{"hue": 3}), 400, "Missing category")
		req(t, "PUT", "/categories/color", map[string]any{"name": "boards", "hue": nil})
		Equal(t, sync(t).Get("categoryColors"), []any{})
	})

	t.Run("projects: created private, changed, items and trees linked, activity, deleted", func(t *testing.T) {
		made := req(t, "POST", "/projects", map[string]any{"name": "Mars Rover"})
		HasKeys(t, made.Body, []string{"id", "tag"})
		Equal(t, made.Get("tag"), "mars-rover") // derived from the name
		id := made.Num("id")
		IsError(t, req(t, "POST", "/projects", map[string]any{"name": "Again", "tag": "mars-rover"}), 409, "A project @mars-rover already exists")
		IsError(t, req(t, "POST", "/projects", map[string]any{"name": ""}), 400, "The name is required")
		IsError(t, req(t, "POST", "/projects", map[string]any{"name": "Shared", "share": []any{"ghost"}}), 400, "There is nobody called +ghost in this workspace")
		sub := req(t, "POST", "/projects", map[string]any{"name": "Wheels", "parent_id": id, "share": []any{"anna"}}).Num("id")

		p := Find(sync(t).Get("projects"), "id", id)
		HasKeys(t, p, PROJECT, "projects[]")
		Equal(t, []any{p["name"], p["status"], p["hue"], p["parent_id"], p["notes"]}, []any{"Mars Rover", "open", nil, nil, ""})
		// Private: anna sees only the subproject shared with her.
		Equal(t, Pluck(sync(t, Cookie(anna.Cookie)).Get("projects"), "id"), []any{sub})

		Equal(t, req(t, "PATCH", f("/projects/%v", id), map[string]any{"name": "Mars Rover II", "tag": "rover2", "status": "paused", "notes": "phase 2", "hue": 40}).Status, 204)
		p = Find(sync(t).Get("projects"), "id", id)
		Equal(t, []any{p["name"], p["tag"], p["status"], p["notes"], p["hue"]}, []any{"Mars Rover II", "rover2", "paused", "phase 2", 40})
		IsError(t, req(t, "PATCH", f("/projects/%v", id), map[string]any{"status": "done"}), 400, "Invalid status")
		IsError(t, req(t, "PATCH", f("/projects/%v", id), map[string]any{"hue": 400}), 400, "Invalid colour")
		IsError(t, req(t, "PATCH", f("/projects/%v", id), map[string]any{"parent_id": sub}), 400, "A project cannot be inside itself or one of its subprojects")
		IsError(t, req(t, "PATCH", f("/projects/%v", id), map[string]any{"tag": "wheels"}), 409, "A project @wheels already exists")
		IsError(t, req(t, "PATCH", f("/projects/%v", id), map[string]any{"name": "x"}, Cookie(anna.Cookie)), 404, "Project not found")

		// Items by hand (created when missing) and whole trees.
		linked := req(t, "POST", f("/projects/%v/items", id), map[string]any{"code": "PRJ-100"})
		HasKeys(t, linked.Body, []string{"item_id"})
		prj := linked.Num("item_id")
		True(t, some(sync(t).Get("projectItems"), func(x map[string]any) bool { return x["project_id"] == id && x["item_id"] == prj }), "PRJ-100 in the project")
		rover := item(t, "ROV-001")["id"]
		tree := req(t, "POST", f("/projects/%v/trees", id), map[string]any{"code": "ROV-001"})
		Equal(t, tree.Body, map[string]any{"item_id": rover})
		IsError(t, req(t, "POST", f("/projects/%v/trees", id), map[string]any{"code": "NOPE-1"}), 404, "Item NOPE-1 not found")
		True(t, some(sync(t).Get("projectTrees"), func(x map[string]any) bool { return x["project_id"] == id && x["item_id"] == rover }), "the tree in the project")
		// The activity: the items followed (by hand and in the trees) and their latest changes, newest first.
		req(t, "PATCH", f("/items/%v", prj), map[string]any{"name": "Bracket"})
		act := req(t, "GET", f("/projects/%v/activity", id), nil)
		HasKeys(t, act.Body, []string{"history", "items"}, "activity")
		sch := item(t, "SCH-042")["id"]
		Equal(t, nums(act.List("items")), nums([]any{prj, rover, sch}))
		for _, h := range act.List("history") {
			HasKeys(t, h, HISTORY_POINT, "activity.history[]")
		}
		Equal(t, act.Get("history", 0, "item_id"), prj)
		Equal(t, act.Get("history", 0, "changes"), []any{map[string]any{"k": "field", "f": "name", "from": "", "to": "Bracket"}})

		Equal(t, req(t, "DELETE", f("/projects/%v/items/%v", id, prj), nil).Status, 204)
		Equal(t, req(t, "DELETE", f("/projects/%v/trees/%v", id, rover), nil).Status, 204)
		sy := sync(t)
		ofID := func(x map[string]any) bool { return x["project_id"] == id }
		True(t, !some(sy.Get("projectItems"), ofID) && !some(sy.Get("projectTrees"), ofID), "nothing linked to the project")

		// Deleting: only its creator (or an admin); to the trash.
		hers := req(t, "POST", "/projects", map[string]any{"name": "Hers", "share": []any{"fede"}}, Cookie(anna.Cookie)).Num("id")
		Equal(t, req(t, "DELETE", f("/projects/%v", hers), nil).Status, 204) // fede is admin
		mine := req(t, "POST", "/projects", map[string]any{"name": "Mine", "share": []any{"anna"}}).Num("id")
		IsError(t, req(t, "DELETE", f("/projects/%v", mine), nil, Cookie(anna.Cookie)), 403, "Only the project's creator (or an admin) can delete it")
		Equal(t, req(t, "DELETE", f("/projects/%v", id), nil).Status, 204)
		True(t, Find(sync(t).Get("projects"), "id", id) == nil, "the project is out of the sync")
		IsError(t, req(t, "POST", "/projects", map[string]any{"name": "Back", "tag": "rover2"}), 409, "@rover2 is in the trash: restore it from there")
	})

	t.Run("history: the changes of an item, one point with its state, notes on changes", func(t *testing.T) {
		id := newItem(t, "HIS-001", map[string]any{"name": "Sensor"})
		req(t, "PATCH", f("/items/%v", id), map[string]any{"location": "shelf A"})
		h := req(t, "GET", f("/items/%v/history", id), nil)
		HasKeys(t, h.Body, []string{"history", "versions"}, "history")
		kinds := []any{}
		for _, x := range h.List("history") {
			HasKeys(t, x, HISTORY_POINT, "history[]")
			kinds = append(kinds, Pluck(Path(x, "changes"), "k"))
		}
		Equal(t, kinds, []any{[]any{"start"}, []any{"field"}})
		lst := last(h.Get("history"))
		Equal(t, lst["changes"], []any{map[string]any{"k": "field", "f": "location", "from": "", "to": "shelf A"}})
		Equal(t, lst["user_id"], me)
		True(t, IsISO(lst["at"]), "at is an instant")

		point := req(t, "GET", f("/items/%v/history/%v", id, lst["id"]), nil)
		HasKeys(t, point.Body, []string{"at", "changes", "id", "item_id", "note", "prev", "snapshot", "user_id"}, "history point")
		HasKeys(t, point.Get("snapshot"), SNAPSHOT, "snapshot")
		Equal(t, []any{point.Get("snapshot", "location"), point.Get("prev", "location")}, []any{"shelf A", ""})
		IsError(t, req(t, "GET", f("/items/%v/history/999999", id), nil), 404, "Point of the history not found")

		noted := req(t, "PATCH", f("/items/%v/history/%v", id, lst["id"]), map[string]any{"note": "moved for the audit"})
		Equal(t, noted.Body, map[string]any{"id": lst["id"], "note": "moved for the audit"})
		Equal(t, last(req(t, "GET", f("/items/%v/history", id), nil).Get("history"))["note"], "moved for the audit")
	})

	t.Run("versions and releases: named, renamed, used by a release, released tree downloadable, deleted", func(t *testing.T) {
		root := newItem(t, "REL-001", map[string]any{"name": "Rover kit"})
		req(t, "POST", f("/items/%v/children", root), map[string]any{"code": "REL-002"})
		child := item(t, "REL-002")["id"].(float64)
		upload(t, child, "firmware 1.0", map[string]string{"name": "fw.bin", "kind": "firmware", "version": "1.0"}, "")

		v := req(t, "POST", f("/items/%v/versions", root), map[string]any{})
		HasKeys(t, v.Body, []string{"history_id", "id", "tag"}, "new version")
		Equal(t, v.Get("tag"), "1.0.0")
		vid := v.Num("id")
		req(t, "PATCH", f("/items/%v", root), map[string]any{"name": "Rover kit B"})
		Equal(t, req(t, "POST", f("/items/%v/versions", root), map[string]any{"bump": "patch"}).Get("tag"), "1.0.1")
		IsError(t, req(t, "POST", f("/items/%v/versions", root), map[string]any{"tag": "bad tag!"}), 400, "Version: up to 40 letters, digits and . _ + - (e.g. 1.2.0, rev-B)")

		Equal(t, req(t, "PATCH", f("/item-versions/%v", vid), map[string]any{"tag": "rev-A", "note": "first build"}).Status, 204)
		versions := req(t, "GET", f("/items/%v/history", root), nil).List("versions")
		pairs := []any{}
		for _, x := range versions {
			HasKeys(t, x, VERSION, "versions[]")
			pairs = append(pairs, []any{Path(x, "tag"), Path(x, "note")})
		}
		Equal(t, pairs, []any{[]any{"rev-A", "first build"}, []any{"1.0.1", ""}})
		IsError(t, req(t, "PATCH", f("/item-versions/%v", vid), map[string]any{"tag": "1.0.1"}), 409, "Version 1.0.1 already exists")
		IsError(t, req(t, "PATCH", "/item-versions/999999", map[string]any{"note": "x"}), 404, "Version not found")

		// A release of the tree: the root at rev-A, the child as it is now (a version is made for it).
		rel := req(t, "POST", "/releases", map[string]any{"item_id": root, "name": "Kit R1", "notes": "for the fair", "pick": map[string]any{f("%v", root): vid}})
		HasKeys(t, rel.Body, []string{"id"})
		relID := rel.Num("id")
		r := req(t, "GET", f("/releases/%v", relID), nil)
		HasKeys(t, r.Body, []string{"created_at", "created_by", "id", "item_id", "items", "links", "name", "notes"}, "release")
		Equal(t, []any{r.Get("name"), r.Get("notes"), r.Get("item_id"), r.Get("links")}, []any{"Kit R1", "for the fair", root, []any{[]any{root, child}}})
		byCode := map[string]map[string]any{}
		for _, x := range r.List("items") {
			HasKeys(t, x, []string{"changed", "code", "exists", "item_id", "snapshot", "tag", "version_id"}, "release.items[]")
			HasKeys(t, Path(x, "snapshot"), SNAPSHOT, "release item snapshot")
			m := x.(map[string]any)
			byCode[m["code"].(string)] = m
		}
		Equal(t, []any{byCode["REL-001"]["tag"], byCode["REL-001"]["changed"], Path(byCode["REL-001"], "snapshot", "name")}, []any{"rev-A", true, "Rover kit"})
		Equal(t, []any{byCode["REL-002"]["tag"], byCode["REL-002"]["changed"], byCode["REL-002"]["exists"]}, []any{"1.0.0", false, true})
		doc, _ := Path(byCode["REL-002"], "snapshot", "docs", 0).(map[string]any)
		HasKeys(t, doc, SNAP_DOC, "snapshot.docs[]")
		file := req(t, "GET", f("/releases/%v/items/%v/docs/%v/file", relID, child, doc["id"]), nil)
		Equal(t, file.Text(), "firmware 1.0")
		zip := req(t, "GET", f("/releases/%v/files.zip", relID), nil)
		Equal(t, zip.Header.Get("Content-Type"), "application/zip")
		Match(t, zip.Header.Get("Content-Disposition"), `filename="Kit R1\.zip"`)
		True(t, strings.HasPrefix(zip.Text(), "PK"), "a zip")

		sy := sync(t)
		True(t, some(sy.Get("releases"), func(x map[string]any) bool { return x["id"] == relID && x["name"] == "Kit R1" }), "the release in the sync")
		True(t, some(sy.Get("releaseItems"), func(x map[string]any) bool {
			return x["release_id"] == relID && x["item_id"] == root && x["version_id"] == vid && x["tag"] == "rev-A"
		}), "the release's root in the sync")

		// A version used by a release stays.
		IsError(t, req(t, "DELETE", f("/item-versions/%v", vid), nil), 409, `Version rev-A is part of the release "Kit R1": delete the release first`)
		Equal(t, req(t, "PATCH", f("/releases/%v", relID), map[string]any{"name": "Kit R1 final", "notes": ""}).Status, 204)
		Equal(t, []any{req(t, "GET", f("/releases/%v", relID), nil).Get("name"), req(t, "GET", f("/releases/%v", relID), nil).Get("notes")}, []any{"Kit R1 final", ""})
		IsError(t, req(t, "POST", "/releases", map[string]any{"item_id": root, "name": " "}), 400, "The release needs a name")
		Equal(t, req(t, "DELETE", f("/releases/%v", relID), nil).Status, 204)
		IsError(t, req(t, "GET", f("/releases/%v", relID), nil), 404, "Release not found")
		Equal(t, req(t, "DELETE", f("/item-versions/%v", vid), nil).Status, 204)
		True(t, Find(sync(t).Get("itemVersions"), "id", vid) == nil, "the version is gone")
	})

	t.Run("documents: upload, download with its name, links, revisions, move and copy, zip, delete", func(t *testing.T) {
		id := newItem(t, "DOC-001", map[string]any{"name": "Driver board"})
		fw := upload(t, id, "fw 2.3.1", map[string]string{"name": "driver_fw.bin", "kind": "firmware", "version": "2.3.1", "label": "Driver firmware"}, "")
		docOf := func(id float64) map[string]any { return Find(sync(t).Get("docs"), "id", id) }
		d := docOf(fw)
		Equal(t, []any{d["item_id"], d["kind"], d["label"], d["version"], d["filename"], d["mime"], d["size"], d["url"], d["created_by"]},
			[]any{id, "firmware", "Driver firmware", "2.3.1", "driver_fw.bin", "application/octet-stream", 8, nil, me})
		s, _ := d["sha256"].(string)
		Match(t, s, `^[0-9a-f]{64}$`, "sha256")
		Equal(t, item(t, "DOC-001")["firmware"], "2.3.1") // a firmware with a version gives the item its version

		// Download: the label with the original extension; not shown inline unless safe.
		r := req(t, "GET", f("/docs/%v/file", fw), nil)
		Equal(t, r.Status, 200)
		Equal(t, r.Header.Get("Content-Type"), "application/octet-stream")
		Equal(t, r.Header.Get("Content-Disposition"), `attachment; filename="Driver firmware.bin"; filename*=UTF-8''Driver%20firmware.bin`)
		Equal(t, r.Text(), "fw 2.3.1")
		pdf := upload(t, id, "%PDF-1.4 fake", map[string]string{"name": "datasheet.pdf", "kind": "datasheet"}, "application/pdf")
		r = req(t, "GET", f("/docs/%v/file?inline=1", pdf), nil)
		Equal(t, r.Header.Get("Content-Type"), "application/pdf")
		Match(t, r.Header.Get("Content-Disposition"), `^inline; filename="datasheet\.pdf"`)
		// An unknown kind is "altro" (other).
		other := upload(t, id, "x", map[string]string{"name": "notes.txt", "kind": "nonsense"}, "text/plain")
		Equal(t, docOf(other)["kind"], "altro")
		IsError(t, req(t, "POST", f("/items/%v/docs?name=empty.bin", id), nil, Raw([]byte{}, "")), 400, "Empty file")
		IsError(t, req(t, "POST", "/items/999999/docs?name=x.bin", nil, Raw("x", "")), 404, "Item not found")
		IsError(t, req(t, "GET", "/docs/999999/file", nil), 404, "Document not found")

		// A link (no name in the query string, a JSON body).
		link := req(t, "POST", f("/items/%v/docs", id), map[string]any{"url": "https://example.com/wiki/driver", "kind": "manuale", "label": "Wiki"}).Num("id")
		d = docOf(link)
		Equal(t, []any{d["url"], d["kind"], d["label"], d["filename"], d["size"]}, []any{"https://example.com/wiki/driver", "manuale", "Wiki", nil, nil})
		IsError(t, req(t, "POST", f("/items/%v/docs", id), map[string]any{"url": "ftp://example.com/x"}), 400, "The link must start with http:// or https://")

		// A new revision: same document, another file; the firmware of the item follows.
		rev := req(t, "POST", f("/docs/%v/file?name=driver_fw_240.bin&version=2.4.0", fw), nil, Raw("fw 2.4.0", ""))
		Equal(t, rev.Body, map[string]any{"id": fw})
		d = docOf(fw)
		Equal(t, []any{d["filename"], d["version"], d["label"], d["size"]}, []any{"driver_fw_240.bin", "2.4.0", "Driver firmware", 8})
		Equal(t, item(t, "DOC-001")["firmware"], "2.4.0")
		Equal(t, req(t, "GET", f("/docs/%v/file", fw), nil).Text(), "fw 2.4.0")
		IsError(t, req(t, "POST", f("/docs/%v/file?name=x.bin", link), nil, Raw("x", "")), 400, "A link has no file to replace")
		// The old file stays in the history.
		h := req(t, "GET", f("/items/%v/history", id), nil).List("history")
		at := -1
		for i, x := range h {
			if Find(Path(x, "changes"), "k", "docfile") != nil {
				at = i
				break
			}
		}
		if !True(t, at > 0, "a point with the new file") {
			return
		}
		Equal(t, Find(Path(h[at], "changes"), "k", "docfile"), map[string]any{"k": "docfile", "id": fw, "name": "Driver firmware", "version": "2.4.0", "from": "2.3.1"})
		prevPoint := Path(h[at-1], "id")
		Equal(t, req(t, "GET", f("/items/%v/history/%v/docs/%v/file", id, prevPoint, fw), nil).Text(), "fw 2.3.1")

		// Renamed, another kind, moved; copied to another item.
		Equal(t, req(t, "PATCH", f("/docs/%v", pdf), map[string]any{"label": "Datasheet rev B", "kind": "schema", "version": "B"}).Status, 204)
		d = docOf(pdf)
		Equal(t, []any{d["label"], d["kind"], d["version"]}, []any{"Datasheet rev B", "schema", "B"})
		target := newItem(t, "DOC-002", nil)
		req(t, "PATCH", f("/docs/%v", pdf), map[string]any{"item_id": target})
		Equal(t, docOf(pdf)["item_id"], target)
		IsError(t, req(t, "PATCH", f("/docs/%v", pdf), map[string]any{"item_id": 999999}), 404, "Item not found")
		cp := req(t, "POST", f("/docs/%v/copy", fw), map[string]any{"item_id": target})
		HasKeys(t, cp.Body, []string{"id"})
		True(t, cp.Num("id") != fw, "the copy is another document")
		Equal(t, req(t, "GET", f("/docs/%v/file", cp.Num("id")), nil).Text(), "fw 2.4.0")
		Equal(t, item(t, "DOC-002")["firmware"], "2.4.0")

		// All the files of an item in a .zip; none: 404.
		r = req(t, "GET", f("/items/%v/docs.zip", id), nil)
		Equal(t, r.Header.Get("Content-Type"), "application/zip")
		Match(t, r.Header.Get("Content-Disposition"), `filename="DOC-001-documents\.zip"`)
		True(t, strings.HasPrefix(r.Text(), "PK"), "a zip")
		IsError(t, req(t, "GET", f("/items/%v/docs.zip", newItem(t, "DOC-003", nil)), nil), 404, "The item has no files to download")

		// Deleted: to the trash, restored.
		Equal(t, req(t, "DELETE", f("/docs/%v", other), nil).Status, 204)
		True(t, docOf(other) == nil, "the document is out of the sync")
		// In the trash it is out of reach, its file too (0.35.0-rc.4).
		IsError(t, req(t, "GET", f("/docs/%v/file", other), nil), 404, "Document not found")
		IsError(t, req(t, "PATCH", f("/docs/%v", other), map[string]any{"label": "x"}), 404, "Document not found")
		tr := Find(req(t, "GET", "/trash", nil).Get("docs"), "id", other)
		Equal(t, tr["item_code"], "DOC-001")
		Equal(t, req(t, "POST", f("/trash/doc/%v/restore", other), nil).Status, 204)
		True(t, docOf(other) != nil, "the document is back")
		IsError(t, req(t, "DELETE", "/docs/999999", nil), 404, "Document not found")
	})

	t.Run(`document kinds: added by the workspace, deleted (their documents become "altro")`, func(t *testing.T) {
		added := req(t, "POST", "/doc-kinds", map[string]any{"name": "Gerber Files"})
		Equal(t, added.Body, map[string]any{"name": "gerber-files"})
		IsError(t, req(t, "POST", "/doc-kinds", map[string]any{"name": "gerber-files"}), 409, `The kind "gerber-files" already exists`)
		IsError(t, req(t, "POST", "/doc-kinds", map[string]any{"name": "firmware"}), 409, `The kind "firmware" already exists`)
		IsError(t, req(t, "POST", "/doc-kinds", map[string]any{"name": "a/b"}), 400, "Kind: one word, with letters, digits, - and _")
		id := newItem(t, "KND-001", nil)
		doc := upload(t, id, "gerbers", map[string]string{"name": "board.zip", "kind": "gerber-files"}, "application/zip")
		Equal(t, Find(sync(t).Get("docs"), "id", doc)["kind"], "gerber-files")
		has := func(l []any, s string) bool {
			for _, x := range l {
				if x == s {
					return true
				}
			}
			return false
		}
		True(t, has(sync(t).List("docKinds"), "gerber-files"), "the kind in the sync")
		Equal(t, req(t, "DELETE", "/doc-kinds/gerber-files", nil).Status, 204)
		sy := sync(t)
		Equal(t, Find(sy.Get("docs"), "id", doc)["kind"], "altro")
		True(t, !has(sy.List("docKinds"), "gerber-files"), "the kind is gone")
		IsError(t, req(t, "DELETE", "/doc-kinds/firmware", nil), 404, "Only added kinds can be deleted")
	})

	t.Run("notes on documents: general, pinned to a point, highlighted text; private until shared; resolved, deleted", func(t *testing.T) {
		id := newItem(t, "NOT-001", nil)
		doc := upload(t, id, "%PDF-1.4 fake", map[string]string{"name": "manual.pdf", "kind": "manuale"}, "application/pdf")
		general := req(t, "POST", f("/docs/%v/notes", doc), map[string]any{"text": "the whole manual is for rev A"})
		HasKeys(t, general.Body, []string{"id"})
		gid := general.Num("id")
		pin := req(t, "POST", f("/docs/%v/notes", doc), map[string]any{"text": "wrong pinout here +anna", "page": 2, "x": 0.25, "y": 0.75,
			"quote": "Pin  3 is   GND", "marks": []any{[]any{2, 0.1, 0.2, 0.3, 0.05}}}).Num("id")

		notes := sync(t).Get("docNotes")
		for _, n := range notes.([]any) {
			HasKeys(t, n, NOTE, "docNotes[]")
		}
		g := Find(notes, "id", gid)
		Equal(t, []any{g["page"], g["x"], g["y"], g["z"], g["quote"], g["marks"], g["resolved_at"]}, []any{nil, nil, nil, nil, nil, nil, nil})
		p := Find(notes, "id", pin)
		// +anna shares it and does not stay in the text; the quote is one line; marks are a JSON text.
		var marks any
		ms, _ := p["marks"].(string)
		json.Unmarshal([]byte(ms), &marks)
		Equal(t, []any{p["text"], p["page"], p["x"], p["y"], p["quote"], marks},
			[]any{"wrong pinout here", 2, 0.25, 0.75, "Pin 3 is GND", []any{[]any{2, 0.1, 0.2, 0.3, 0.05}}})
		Equal(t, Pluck(sync(t, Cookie(anna.Cookie)).Get("docNotes"), "id"), []any{pin})
		told := Find(req(t, "GET", "/notifications", nil, Cookie(anna.Cookie)).Body, "url", f("#/d/%v?n=%v", doc, pin))
		Equal(t, told["title"], "fede mentioned you in a note on manual.pdf")

		IsError(t, req(t, "POST", f("/docs/%v/notes", doc), map[string]any{"text": ""}), 400, "Write the note")
		IsError(t, req(t, "POST", f("/docs/%v/notes", doc), map[string]any{"text": "x", "page": 1, "x": 2, "y": 0}), 400, "Invalid position")
		IsError(t, req(t, "POST", f("/docs/%v/notes", doc), map[string]any{"text": "x", "page": 1, "x": 0.1, "y": 0.1, "marks": []any{[]any{1, 0.1}}}), 400, "Invalid highlight")
		IsError(t, req(t, "POST", "/docs/999999/notes", map[string]any{"text": "x"}), 404, "Document not found")

		// Changed, moved, resolved; anna (shared with) can resolve, not share it further.
		Equal(t, req(t, "PATCH", f("/doc-notes/%v", pin), map[string]any{"text": "pinout fixed in rev B", "page": 3, "x": 0.5, "y": 0.5}).Status, 204)
		req(t, "PATCH", f("/doc-notes/%v", pin), map[string]any{"resolved": true}, Cookie(anna.Cookie))
		q := Find(sync(t).Get("docNotes"), "id", pin)
		Equal(t, []any{q["text"], q["page"], q["x"]}, []any{"pinout fixed in rev B", 3, 0.5})
		True(t, IsISO(q["resolved_at"]), "resolved_at is an instant")
		IsError(t, req(t, "PATCH", f("/doc-notes/%v", pin), map[string]any{"text": "for +fede too"}, Cookie(anna.Cookie)), 403, "Only the note's author decides who to share it with")
		IsError(t, req(t, "PATCH", f("/doc-notes/%v", pin), map[string]any{"text": ""}), 400, "The note cannot be empty")
		IsError(t, req(t, "PATCH", f("/doc-notes/%v", gid), map[string]any{"resolved": true}, Cookie(anna.Cookie)), 404, "Note not found")

		Equal(t, req(t, "DELETE", f("/doc-notes/%v", pin), nil).Status, 204)
		True(t, Find(sync(t).Get("docNotes"), "id", pin) == nil, "the note is out of the sync")
		True(t, Find(req(t, "GET", "/trash", nil).Get("docNotes"), "id", pin) != nil, "the note is in the trash")
		IsError(t, req(t, "DELETE", f("/doc-notes/%v", pin), nil), 404, "Note not found")
		Equal(t, req(t, "POST", f("/trash/docnote/%v/restore", pin), nil).Status, 204)
		True(t, Find(sync(t).Get("docNotes"), "id", pin) != nil, "the note is back")
	})
}
