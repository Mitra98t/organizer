package vis

import (
	"path/filepath"
	"testing"

	"organizer/internal/golden"
)

// The visibility conditions, character by character (testdata/vis.json). A change of the visibility rules changes
// the file too, by hand: its diff is reviewed like code.
func TestVisibilitySQL(t *testing.T) {
	var want map[string]string
	golden.ReadJSON(t, filepath.Join("testdata", "vis.json"), &want)
	got := map[string]string{"VIS_ANY": VIS_ANY, "PVIS_ANY": PVIS_ANY, "CVIS_ANY": CVIS_ANY, "NVIS_ANY": NVIS_ANY,
		"VIS": VIS, "TVIS_ANY": TVIS_ANY, "TRASH_ALONE": TRASH_ALONE, "FVIS": FVIS}
	if VIS != "e.deleted_at IS NULL AND "+VIS_ANY {
		t.Error("VIS is not VIS_ANY outside the trash")
	}
	if len(got) != len(want) {
		t.Errorf("%d conditions, %d in the file", len(got), len(want))
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s\n got %s\nwant %s", k, got[k], w)
		}
	}
}
