package zip

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestZipRoundTrip(t *testing.T) {
	files := []File{
		{"organizer-export.json", []byte(strings.Repeat(`{"code":"SCH-042"}`, 100))},
		{"files/scheda è.bin", []byte{0, 1, 2, 3}},
	}
	data := Zip(files)
	// The standard library reads it (as the common tools do).
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range zr.File {
		rc, _ := f.Open()
		got, _ := io.ReadAll(rc)
		if f.Name != files[i].Name || !bytes.Equal(got, files[i].Data) {
			t.Errorf("%s: %d bytes", f.Name, len(got))
		}
	}
	// And Unzip reads it back.
	m, names, err := Unzip(data)
	if err != nil || len(names) != 2 {
		t.Fatal(err, names)
	}
	for _, f := range files {
		got, err := m[f.Name]()
		if err != nil || !bytes.Equal(got, f.Data) {
			t.Errorf("%s: %v", f.Name, err)
		}
	}
	if _, _, err := Unzip([]byte("not a zip at all, not at all, not at all")); err == nil || err.Error() != "The file is not a zip archive" {
		t.Errorf("not a zip: %v", err)
	}
	if _, _, err := Unzip(data[len(data)/2:]); err == nil {
		t.Error("half an archive read")
	}
}
