package tokens

import (
	"os"
	"path/filepath"
	"testing"
)

// The version is the VERSION file next to the app; a binary without it (copied alone somewhere) says the version it
// was built from.
func TestVersionOf(t *testing.T) {
	dir := t.TempDir()
	if v := versionOf(dir, "0.36.0"); v != "0.36.0" {
		t.Errorf("without VERSION: %q, want the stamped one", v)
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("  \n"), 0o644)
	if v := versionOf(dir, "0.36.0"); v != "0.36.0" {
		t.Errorf("an empty VERSION: %q", v)
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.37.0-rc.1\n"), 0o644)
	if v := versionOf(dir, "0.36.0"); v != "0.37.0-rc.1" {
		t.Errorf("VERSION first: %q", v)
	}
	if v := versionOf(dir, ""); v != "0.37.0-rc.1" {
		t.Errorf("not stamped: %q", v)
	}
}
