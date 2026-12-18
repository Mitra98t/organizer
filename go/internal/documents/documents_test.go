package documents

import (
	"testing"

	"organizer/internal/db"
)

// Expected names computed with api.js downloadName.
func TestDownloadName(t *testing.T) {
	for _, c := range []struct {
		d    *db.Row
		want string
	}{
		{db.NewRow("label", "datasheet", "filename", "datasheet.pdf"), "datasheet.pdf"},
		{db.NewRow("label", "datasheet.", "filename", "x.PDF"), "datasheet.PDF"},
		{db.NewRow("label", "", "filename", "a.TAR.GZ"), "a.TAR.GZ"},
		{db.NewRow("label", "a: b/c?", "filename", "f.txt"), "a b c.txt"},
		{db.NewRow("label", nil, "filename", nil, "id", int64(7), "mime", "application/pdf; q=1"), "document-7.pdf"},
		{db.NewRow("label", "x .pdf", "filename", "y.pdf"), "x.pdf"},
		{db.NewRow("label", "v1.2", "filename", "fw"), "v1.2"},
		{db.NewRow("label", "..", "filename", ".bashrc", "id", int64(3), "mime", "text/plain"), ".bashrc.txt"},
		{db.NewRow("label", "Ünï ", "filename", "a.b c"), "Ünï"},
	} {
		if got := DownloadName(c.d); got != c.want {
			t.Errorf("%v: %q, want %q", c.d.Map(), got, c.want)
		}
	}
}

// Node's path.extname.
func TestExtname(t *testing.T) {
	for in, want := range map[string]string{"a.pdf": ".pdf", "a.tar.gz": ".gz", ".bashrc": "", "a.": ".", "..a": ".a", "..": "", "a": "", "x/.y": "", "x.y/z": ""} {
		if got := Extname(in); got != want {
			t.Errorf("Extname(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDisposition(t *testing.T) {
	got := Disposition(`Front "view" ✓😀.png`, true)
	want := `inline; filename="Front _view_ ___.png"; filename*=UTF-8''Front%20%22view%22%20%E2%9C%93%F0%9F%98%80.png`
	if got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
}
