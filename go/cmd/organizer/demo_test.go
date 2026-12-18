package main

import (
	"fmt"
	"strings"
	"testing"

	"organizer/internal/apitest"
)

// organizer demo: the accounts and the workspace made, the data loaded with its history and a release; a second
// time refused unless --force.
func TestDemoCommand(t *testing.T) {
	s := apitest.Start(t)
	code, out, errOut := run(t, "demo")
	if code != 0 || out != "Demo data loaded into \"Demo\": 16 entries, 3 projects, 6 items.\nLogin: demo / demo1234  (or marco / demo1234)\n" {
		t.Fatalf("demo: %d %q %q", code, out, errOut)
	}
	demo, st := s.Login("demo", "demo1234")
	if st != 200 {
		t.Fatalf("login demo: %d", st)
	}
	_, d := demo.Obj("GET", "/api/sync", nil)
	if rel, _ := d["releases"].([]any); len(rel) != 1 || rel[0].(map[string]any)["name"] != "Rover R1" {
		t.Errorf("releases: %v", d["releases"])
	}
	if ri, _ := d["releaseItems"].([]any); len(ri) != 4 {
		t.Errorf("release items: %v", d["releaseItems"])
	}
	if pt, _ := d["projectTrees"].([]any); len(pt) != 1 {
		t.Errorf("project trees: %v", d["projectTrees"])
	}
	var board map[string]any
	for _, it := range d["items"].([]any) {
		if m := it.(map[string]any); m["code"] == "SCH-042" {
			board = m
		}
	}
	_, h := demo.Obj("GET", "/api/items/"+fmt.Sprint(board["id"])+"/history", nil)
	hist, _ := h["history"].([]any)
	if len(hist) != 2 || apitest.Path(hist[1], "changes", 0, "f") != "location" {
		t.Errorf("SCH-042 history: %v", h)
	}
	if code, _, errOut := run(t, "demo"); code != 1 || !strings.Contains(errOut, `already has 16 entries and 6 items`) {
		t.Errorf("a second time: %d %q", code, errOut)
	}
	if code, out, _ := run(t, "demo", "--force"); code != 0 || !strings.Contains(out, "32 entries") {
		t.Errorf("--force: %d %q", code, out)
	}
}
