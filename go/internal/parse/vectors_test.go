package parse

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// test/parse-vectors.json: inputs and what the JavaScript parser (public/js/parse.js) answers to them, written by
// test/parse-vectors.test.js. The port must answer the same.
type vector struct {
	Text  string          `json:"text"`
	Tok   string          `json:"tok"`
	Today string          `json:"today"`
	Base  string          `json:"base"`
	Kind  string          `json:"kind"`
	Past  bool            `json:"past"`
	Out   json.RawMessage `json:"out"`
}

func loadVectors(t *testing.T) map[string][]vector {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "parse-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string][]vector
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// same compares a Go value with the expected JSON, both as decoded JSON.
func same(t *testing.T, what string, got any, want json.RawMessage) {
	t.Helper()
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var g, w any
	json.Unmarshal(data, &g)
	json.Unmarshal(want, &w)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s:\n got  %s\n want %s", what, data, want)
	}
}

func TestVectors(t *testing.T) {
	v := loadVectors(t)
	n := 0
	for _, c := range v["parseQuick"] {
		same(t, "parseQuick "+c.Text, ParseQuick(c.Text, c.Today, c.Kind).Map(), c.Out)
		n++
	}
	for _, c := range v["parseDate"] {
		d, ok := ParseDate(c.Tok, c.Base, c.Past)
		switch {
		case c.Out == nil && ok:
			t.Errorf("parseDate %q %s past=%v: got %q, want undefined", c.Tok, c.Base, c.Past, d)
		case c.Out != nil && !ok:
			t.Errorf("parseDate %q %s past=%v: got undefined, want %s", c.Tok, c.Base, c.Past, c.Out)
		case ok && d == "":
			same(t, "parseDate "+c.Tok, nil, c.Out)
		case ok:
			same(t, "parseDate "+c.Tok+" "+c.Base, d, c.Out)
		}
		n++
	}
	for _, c := range v["extractCodes"] {
		same(t, "extractCodes "+c.Text, ExtractCodes(c.Text), c.Out)
		n++
	}
	for _, c := range v["parseShares"] {
		same(t, "parseShares "+c.Text, ParseShares(c.Text).Map(), c.Out)
		n++
	}
	for _, c := range v["parseItemLine"] {
		same(t, "parseItemLine "+c.Text, ParseItemLine(c.Text).Map(), c.Out)
		n++
	}
	for _, c := range v["parseProjectLine"] {
		same(t, "parseProjectLine "+c.Text, ParseProjectLine(c.Text).Map(), c.Out)
		n++
	}
	if n < 100 {
		t.Fatalf("only %d vectors", n)
	}
}

// What JavaScript got wrong on purpose is not reproduced: the names of Object's prototype are not date words.
func TestPrototypeNamesAreNotDates(t *testing.T) {
	for _, w := range []string{"constructor", "toString", "__proto__", "hasOwnProperty"} {
		if d, ok := ParseDate(w, "2026-10-27", false); ok {
			t.Errorf("%s: %q", w, d)
		}
	}
	if q := ParseQuick("constructor: x", "2026-10-27", ""); q.KindExplicit || q.Title != "constructor: x" {
		t.Errorf("constructor: prefix: %+v", q)
	}
}
