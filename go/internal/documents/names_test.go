package documents

import (
	"testing"

	"organizer/internal/db"
)

// Names of downloaded documents: the name given in the app, always with the right extension. The cases of
// test/names.test.js (the Node unit test of api.js downloadName), which goes away with Node.
func TestRenamedDocumentsKeepTheExtension(t *testing.T) {
	name := func(label, filename, mime string) string {
		return DownloadName(db.NewRow("id", int64(7), "label", label, "filename", filename, "mime", mime))
	}
	const bin = "application/octet-stream"
	for _, c := range []struct{ label, filename, mime, want string }{
		{"Datasheet STM32", "stm32f103.pdf", "application/pdf", "Datasheet STM32.pdf"},
		{"datasheet.pdf", "stm32f103.pdf", bin, "datasheet.pdf"}, // not doubled
		{"Datasheet.PDF", "stm32f103.pdf", bin, "Datasheet.PDF"}, // upper case is the same extension
		{"datasheet.", "stm32f103.pdf", bin, "datasheet.pdf"},    // no "datasheet..pdf"
		{"datasheet .pdf", "stm32f103.pdf", bin, "datasheet.pdf"},
		{"fw v1.2", "relay_fw.bin", bin, "fw v1.2.bin"},
		{"backup", "site.tar.gz", bin, "backup.tar.gz"},      // double extension
		{"notes.txt", "stm32f103.pdf", bin, "notes.txt.pdf"}, // the file is a PDF
		{"a/b: c?", "x.png", bin, "a b c.png"},               // characters not allowed in file names
		// A file uploaded without an extension: it comes from the type.
		{"Scan", "scan", "application/pdf", "Scan.pdf"},
		{"", "photo", "image/jpeg", "photo.jpg"},
		{"Firmware", "firmware", bin, "Firmware"}, // unknown type: nothing to add
		// Without a name.
		{"", "board.step", bin, "board.step"},
	} {
		if got := name(c.label, c.filename, c.mime); got != c.want {
			t.Errorf("label %q, file %q, %s: %q, want %q", c.label, c.filename, c.mime, got, c.want)
		}
	}
	if got := DownloadName(db.NewRow("id", int64(7), "label", "", "filename", nil, "mime", "application/pdf")); got != "document-7.pdf" {
		t.Errorf("without a file name: %q", got)
	}
}
