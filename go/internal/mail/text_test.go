package mail

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"organizer/internal/golden"
)

// The vectors are the answers of the Node functions themselves (maildata.js bare, shortCode, matcher, cleanSubject;
// mail.js safeNames), taken from the Node source and run on a list of inputs while Node was in the repository:
// testdata/vectors.json. A new case is added there by hand, with the answer worked out from the rules (and reviewed).
type vectors struct {
	Bare         [][2]string   `json:"bare"`
	Matcher      [][2]any      `json:"matcher"`
	SafeNames    [][2][]string `json:"safeNames"`
	CleanSubject [][2]string   `json:"cleanSubject"`
}

func load(t *testing.T) vectors {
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
