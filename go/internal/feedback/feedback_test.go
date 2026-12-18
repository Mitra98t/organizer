package feedback

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/apitest"
	_ "organizer/internal/core"
)

// A feedback with a screenshot, exported as feedback-export.js did: one folder per feedback, feedback.md + images.
func TestExport(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, sent := fede.Obj("POST", "/api/feedback", map[string]any{"text": "the bell does not ring", "page": "#/agenda", "version": "0.0.0-test"})
	if sent["id"] != 1.0 {
		t.Fatalf("feedback %v", sent)
	}
	png := []byte("\x89PNG\r\n\x1a\n fake")
	st, _ := fede.JSON("POST", "/api/feedback/1/files?name=my%20bell!.png", png, map[string]string{"Content-Type": "image/png"})
	if st != 200 {
		t.Fatalf("upload %d", st)
	}
	st, big := fede.Obj("POST", "/api/feedback/1/files?name=big.png", make([]byte, MAX_FILE+1), map[string]string{"Content-Type": "image/png"})
	if st != 413 || big["error"] != "Image too large (max 15 MB)" {
		t.Fatalf("too large: %d %v", st, big)
	}
	if entries, _ := os.ReadDir(Dir()); len(entries) != 1 {
		t.Fatalf("the refused image stayed on disk: %d files", len(entries))
	}

	out := filepath.Join(t.TempDir(), "export")
	msg, err := Export(out, false)
	if err != nil || msg != "1 open feedback exported to "+out {
		t.Fatalf("%q, %v", msg, err)
	}
	dirs, _ := os.ReadDir(out)
	if len(dirs) != 1 || !strings.HasPrefix(dirs[0].Name(), "0001-") {
		t.Fatalf("folders %v", dirs)
	}
	dir := filepath.Join(out, dirs[0].Name())
	md, _ := os.ReadFile(filepath.Join(dir, "feedback.md"))
	for _, want := range []string{"# Feedback 1\n", "- From: fede (@fede)", "- Version: 0.0.0-test · page: #/agenda · workspace: Main", "- Browser: ?",
		"the bell does not ring", "![1-my_bell_.png](1-my_bell_.png)"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("feedback.md lacks %q:\n%s", want, md)
		}
	}
	if img, _ := os.ReadFile(filepath.Join(dir, "1-my_bell_.png")); string(img) != string(png) {
		t.Error("image not copied")
	}
}
