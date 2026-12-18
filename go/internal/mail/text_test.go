package mail

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"testing"
)

// The vectors are the answers of the Node functions themselves (testdata/vectors.mjs takes them from server/).
type vectors struct {
	Bare         [][2]string   `json:"bare"`
	Matcher      [][2]any      `json:"matcher"`
	SafeNames    [][2][]string `json:"safeNames"`
	CleanSubject [][2]string   `json:"cleanSubject"`
}

func load(t *testing.T) vectors {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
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

// The vectors are still what Node gives (the source in server/ may have changed since they were written).
func TestVectorsAreNodes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, "testdata/vectors.mjs").Output()
	if err != nil {
		t.Fatal(err)
	}
	have, _ := os.ReadFile("testdata/vectors.json")
	if !bytes.Equal(bytes.TrimSpace(out), bytes.TrimSpace(have)) {
		t.Error("testdata/vectors.json differs from what Node gives now: run `node vectors.mjs > vectors.json` in testdata and check the Go side")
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
