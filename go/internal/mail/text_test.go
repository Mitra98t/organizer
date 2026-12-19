package mail

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"reflect"
	"sync"
	"testing"

	"organizer/internal/golden"
)

// The vectors are the answers of the Node functions themselves: testdata/vectors.mjs takes them from server/ and runs
// them; NODE_GOLDEN=1 writes testdata/vectors.json again (see internal/golden; vectors.mjs goes away with Node, the
// JSON stays).
type vectors struct {
	Bare         [][2]string   `json:"bare"`
	Matcher      [][2]any      `json:"matcher"`
	SafeNames    [][2][]string `json:"safeNames"`
	CleanSubject [][2]string   `json:"cleanSubject"`
}

var record sync.Once

func load(t *testing.T) vectors {
	if golden.Update() {
		record.Do(func() {
			out, err := exec.Command(golden.Node(t), "testdata/vectors.mjs").Output()
			if err != nil {
				t.Fatal(err)
			}
			golden.Write(t, "testdata/vectors.json", out)
		})
	}
	data := golden.Read(t, "testdata/vectors.json")
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestBare(t *testing.T) {
	for _, c := range load(t).Bare {
		if got := bare(c[0]); got != c[1] {
			t.Errorf("bare(%q) = %q, Node %q", c[0], got, c[1])
		}
	}
}

// Codes in a text: whole (also with letters only) or, with digits, loosely ("sch44" is SCH-044).
func TestMatcher(t *testing.T) {
	for _, c := range load(t).Matcher {
		text := c[0].(string)
		has := matcher(text)
		for _, x := range c[1].([]any) {
			r := x.([]any)
			code := r[0].(string)
			if got := has(code, true); got != r[1].(bool) {
				t.Errorf("matcher(%q)(%q) = %v, Node %v", text, code, got, r[1])
			}
			if got := has(code, false); got != r[2].(bool) {
				t.Errorf("matcher(%q)(%q, strict) = %v, Node %v", text, code, got, r[2])
			}
		}
	}
}

func TestSafeNames(t *testing.T) {
	for _, c := range load(t).SafeNames {
		if got := SafeNames(c[0]); !reflect.DeepEqual(got, c[1]) {
			t.Errorf("SafeNames(%q) = %q, Node %q", c[0], got, c[1])
		}
	}
}

func TestCleanSubject(t *testing.T) {
	for _, c := range load(t).CleanSubject {
		if got := CleanSubject(c[0]); got != c[1] {
			t.Errorf("CleanSubject(%q) = %q, Node %q", c[0], got, c[1])
		}
	}
}

func TestMimeAndBase64(t *testing.T) {
	if MimeWord("plain ascii") != "plain ascii" || MimeWord("città") != "=?UTF-8?B?Y2l0dMOg?=" {
		t.Error("MimeWord")
	}
	long := B64Lines(bytes.Repeat([]byte("x"), 57)) // exactly 76 base64 characters: a line and its CRLF
	if len(long) != 78 || long[76:] != "\r\n" {
		t.Errorf("B64Lines: %q", long)
	}
}
