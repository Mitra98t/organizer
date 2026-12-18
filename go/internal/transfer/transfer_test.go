package transfer_test

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"organizer/internal/apitest"
	"organizer/internal/zip"

	_ "organizer/internal/core"
	_ "organizer/internal/documents"
	_ "organizer/internal/entries"
	_ "organizer/internal/history"
	_ "organizer/internal/transfer"
	_ "organizer/internal/workspaces"
)

// One's data exported and imported into another workspace: the inventory with its files, projects, entries with
// their links (to the new ids, or as plain names), notes on documents; a second import duplicates nothing.
func TestExportImport(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, it := fede.Obj("POST", "/api/items", map[string]any{"code": "EXP-1", "name": "Board to export", "notes": "see [[voce:999]]"})
	item := it["id"]
	_, up := fede.Obj("POST", fmt.Sprintf("/api/items/%v/docs?name=exp1.txt&kind=altro", item), "test content", map[string]string{"Content-Type": "text/plain"})
	fede.Obj("POST", "/api/projects", map[string]any{"name": "Export", "tag": "export-test"})
	_, todo := fede.Obj("POST", "/api/entries", map[string]any{"text": "check the file #EXP-1 @export-test"})
	_, dn := fede.Obj("POST", fmt.Sprintf("/api/docs/%v/notes", up["id"]), map[string]any{"text": "line 3 to review", "page": 1, "x": 0.1, "y": 0.2})
	_, gone := fede.Obj("POST", "/api/entries", map[string]any{"text": "a todo of another #TAG-1"})
	fede.JSON("PATCH", fmt.Sprintf("/api/entries/%v", todo["id"]), map[string]any{"notes": fmt.Sprintf("see [[doc:%v]], [[nota:%v]] and [[voce:%v]]", up["id"], dn["id"], gone["id"])})
	fede.JSON("DELETE", fmt.Sprintf("/api/entries/%v", gone["id"]), nil)

	res := fede.Do("GET", "/api/export", nil)
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("export: %d %s", res.StatusCode, data)
	}
	files, _, err := zip.Unzip(data)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := files["organizer-export.json"]()
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil || meta["format"] != "organizer-export" || raw[1] != '\n' || raw[2] != ' ' || raw[3] == ' ' {
		t.Fatalf("organizer-export.json (indented by one space): %v %.40q", err, raw)
	}
	if names := meta["names"].(map[string]any); names[fmt.Sprintf("[[voce:%v]]", gone["id"])] != "a todo of another #TAG-1" || names["[[voce:999]]"] != nil {
		t.Errorf("names: %v", names)
	}

	fede.Obj("POST", "/api/workspaces", map[string]any{"name": "Elsewhere"})
	imp := func() map[string]any {
		_, v := fede.Obj("POST", "/api/import", data, map[string]string{"Content-Type": "application/zip"})
		return v
	}
	r1 := imp()
	if got := fmt.Sprint(r1["articoli"], r1["documenti"], r1["voci"], r1["progetti"], r1["note"], r1["saltati"]); got != "2 1 1 1 1 []" {
		t.Errorf("first import: %v", r1)
	}
	_, d := fede.Obj("GET", "/api/sync", nil)
	find := func(list string, ok func(m map[string]any) bool) map[string]any {
		for _, x := range d[list].([]any) {
			if m := x.(map[string]any); ok(m) {
				return m
			}
		}
		t.Fatalf("not in %s", list)
		return nil
	}
	newItem := find("items", func(m map[string]any) bool { return m["code"] == "EXP-1" })
	doc := find("docs", func(m map[string]any) bool { return m["item_id"] == newItem["id"] })
	note := find("docNotes", func(m map[string]any) bool { return m["doc_id"] == doc["id"] })
	e := find("entries", func(m map[string]any) bool { return strings.HasPrefix(m["title"].(string), "check the file") })
	if want := fmt.Sprintf("see [[doc:%v]], [[nota:%v]] and a todo of another TAG-1", doc["id"], note["id"]); e["notes"] != want {
		t.Errorf("links: %q, want %q", e["notes"], want)
	}
	if newItem["notes"] != "see voce:999" {
		t.Errorf("item notes: %q", newItem["notes"])
	}
	res = fede.Do("GET", fmt.Sprintf("/api/docs/%v/file", doc["id"]), nil)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "test content" {
		t.Errorf("file: %q", body)
	}

	r2 := imp()
	if got := fmt.Sprint(r2["articoli"], r2["documenti"], r2["progetti"], r2["articoliUniti"], r2["progettiUniti"]); got != "0 0 0 2 1" {
		t.Errorf("second import: %v", r2)
	}
	if st, v := fede.Obj("POST", "/api/import", "ciao", map[string]string{"Content-Type": "application/zip"}); st != 400 || v["error"] != `The file is not an Organizer export (it needs the .zip downloaded from "Export my data")` {
		t.Errorf("not a zip: %d %v", st, v)
	}
}
