package documents_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/apitest"
	"organizer/internal/util"

	_ "organizer/internal/core"
	_ "organizer/internal/documents"
)

// An upload beyond MAX_UPLOAD_MB is refused (with or without Content-Length) and leaves no file behind; an empty
// one too.
func TestUploadLimits(t *testing.T) {
	t.Setenv("MAX_UPLOAD_MB", "0.001") // 1048 bytes
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	st, it := fede.Obj("POST", "/api/items", map[string]any{"code": "SCH-042"})
	if st != 200 {
		t.Fatalf("item: %d", st)
	}
	path := s.URL + "/api/items/" + util.NumberToString(apitest.Path(it, "id").(float64)) + "/docs?name=big.bin"
	send := func(body io.Reader, size int64) (int, string) {
		req, _ := http.NewRequest("POST", path, body)
		req.ContentLength = size
		req.Header.Set("X-Requested-With", "organizer")
		req.Header.Set("Cookie", fede.Cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	big := strings.Repeat("x", 2000)
	if st, body := send(strings.NewReader(big), int64(len(big))); st != 413 || !strings.Contains(body, "File too large (max 0 MB)") {
		t.Errorf("with Content-Length: %d %s", st, body)
	}
	if st, body := send(io.MultiReader(strings.NewReader(big)), -1); st != 413 || !strings.Contains(body, "File too large") {
		t.Errorf("chunked: %d %s", st, body)
	}
	if st, body := send(strings.NewReader(""), 0); st != 400 || !strings.Contains(body, "Empty file") {
		t.Errorf("empty: %d %s", st, body)
	}
	if files, _ := os.ReadDir(filepath.Join(s.Dir, "uploads")); len(files) != 0 {
		t.Errorf("files left in uploads/: %d", len(files))
	}
	if st, body := send(strings.NewReader("small"), 5); st != 200 {
		t.Errorf("small: %d %s", st, body)
	}
}
