package history

import (
	"reflect"
	"testing"

	"organizer/internal/db"
	"organizer/internal/util"
)

func TestBumpTag(t *testing.T) {
	for _, c := range []struct {
		tags []string
		bump string
		want string
	}{
		{nil, "major", "1.0.0"}, // the first one is always 1.0.0
		{[]string{"1.0.0"}, "patch", "1.0.1"},
		{[]string{"1.0.0", "1.0.1", "rev-B"}, "major", "2.0.0"}, // a name by hand does not count
		{[]string{"2.0.0", "v3"}, "minor", "v3.1.0"},              // v3 = 3.0.0, its "v" stays
		{[]string{"V3.1"}, "patch", "V3.1.1"},
		{[]string{"v3.1.1", "3.1.1"}, "nonsense", "v3.2.0"}, // equal ones: the first wins
		{[]string{"1.2.3.4", "x1"}, "minor", "1.0.0"},
	} {
		if got := BumpTag(c.tags, c.bump); got != c.want {
			t.Errorf("BumpTag(%v, %q) = %q, want %q", c.tags, c.bump, got, c.want)
		}
	}
}

func TestTagOK(t *testing.T) {
	for tag, ok := range map[string]bool{"1.2.0": true, "rev-B": true, "Größe_2": true, "bad tag!": false, "-x": false, "": false,
		"a123456789012345678901234567890123456789": true, "a1234567890123456789012345678901234567890": false} {
		if tagOK.MatchString(tag) != ok {
			t.Errorf("%q: want %v", tag, ok)
		}
	}
}

// A state read back from the database (numbers as float64) and a fresh one (int64) compare as in JavaScript.
func TestDiffStatesAcrossTypes(t *testing.T) {
	stored := `{"code":"SCH-042","name":"Board","category":"","firmware":"1.0","location":"","qty":4,"url":"","status":"","notes":"x",` +
		`"aliases":["MB-1"],"children":[{"id":7,"code":"CAB-JTAG"}],"docs":[{"id":3,"kind":"firmware","label":"","version":"1.0","filename":"fw.bin",` +
		`"mime":null,"size":3,"sha256":"aa","stored":"s1","url":null,"folder_id":null,"folder_path":null}]}`
	v, _ := db.ParseJSON([]byte(stored))
	a := v.(*db.Row)
	b := a.Clone()
	b.Set("qty", int64(4)).Set("notes", "y").Set("aliases", []any{"mb-1"})
	b.Set("children", []any{db.NewRow("id", int64(7), "code", "CAB-JTAG-2"), db.NewRow("id", int64(8), "code", "PSU-12")})
	b.Set("docs", []any{db.NewRow("id", int64(3), "kind", "firmware", "label", "", "version", "1.1", "filename", "fw2.bin", "sha256", "bb", "stored", "s2", "url", nil)})
	got := util.JSON(brief(DiffStates(a, b)))
	want := `[{"k":"field","f":"notes"},{"k":"child+","id":8,"code":"PSU-12"},{"k":"docfile","id":3,"name":"fw2.bin","version":"1.1","from":"1.0"}]`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if d := DiffStates(nil, b); !reflect.DeepEqual(util.JSON(d), `[{"k":"start"}]`) {
		t.Errorf("first state: %s", util.JSON(d))
	}
}
