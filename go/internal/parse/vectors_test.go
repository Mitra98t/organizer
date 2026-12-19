package parse

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"organizer/internal/jsmod"
)

// testdata/vectors.json: inputs and what the JavaScript parser (public/js/parse.js, the web app's) answers to them.
// TestJSParserAnswersTheVectors runs that parser (in goja, no Node) and checks it still answers that; TestVectors
// checks that the port answers the same. After a change to the parser, or new inputs (add them with any "out"):
//
//	UPDATE_PARSE_VECTORS=1 go test -run TestJSParserAnswersTheVectors ./internal/parse
//
// writes the JavaScript parser's answers, then TestVectors says what the port must change. Inputs on which
// JavaScript answers NaN-NaN-NaN ("!constructor": the names of Object's prototype found among the date words) are
// left out: the port does not reproduce that.
const vectorsFile = "testdata/vectors.json"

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
	data, err := os.ReadFile(vectorsFile)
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

// The vectors are what the browser's parser answers: public/js/parse.js run in goja on every input.
func TestJSParserAnswersTheVectors(t *testing.T) {
	vm := jsmod.New()
	js, err := vm.Require(filepath.Join("..", "..", "..", "public", "js", "parse.js"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(vectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string][]map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	// Each function as the JS test called it (test/parse-vectors.test.js, compute()), in the file's order.
	funcs := []struct{ name, call string }{
		{"parseQuick", `p.parseQuick(c.text, { today: c.today, kind: c.kind })`},
		{"parseDate", `p.parseDate(c.tok, c.base, { past: c.past })`},
		{"extractCodes", `p.extractCodes(c.text)`},
		{"parseShares", `p.parseShares(c.text)`},
		{"parseItemLine", `p.parseItemLine(c.text)`},
		{"parseProjectLine", `p.parseProjectLine(c.text)`},
	}
	if len(v) != len(funcs) {
		t.Fatalf("functions in the vectors: %d, here %d", len(v), len(funcs))
	}
	update := os.Getenv("UPDATE_PARSE_VECTORS") != ""
	// The file written again as JSON.stringify(vectors, null, 1) wrote it: the inputs' keys in this order, the
	// answers as the parser gave them (its keys in its order).
	var out bytes.Buffer
	str := func(x any) string {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.Encode(x)
		return strings.TrimSuffix(b.String(), "\n")
	}
	out.WriteString("{")
	n := 0
	for fi, f := range funcs {
		if fi > 0 {
			out.WriteString(",")
		}
		out.WriteString(str(f.name) + ":[")
		for ci, c := range v[f.name] {
			in := map[string]any{}
			if ci > 0 {
				out.WriteString(",")
			}
			out.WriteString("{")
			first := true
			for _, k := range []string{"text", "tok", "today", "base", "kind", "past"} {
				if x, ok := c[k]; ok {
					in[k] = x
					if !first {
						out.WriteString(",")
					}
					first = false
					out.WriteString(str(k) + ":" + str(x))
				}
			}
			got, err := vm.Eval(f.call, map[string]any{"p": js, "c": in})
			if err != nil {
				t.Fatalf("%s %v: %v", f.name, in, err)
			}
			if got != nil { // undefined: JSON.stringify leaves the key out
				out.WriteString(`,"out":` + string(got))
			}
			out.WriteString("}")
			var g any
			if got != nil {
				json.Unmarshal(got, &g)
			}
			if !update && !reflect.DeepEqual(g, c["out"]) {
				t.Errorf("%s %v:\n js   %s\n file %v", f.name, in, got, c["out"])
			}
			n++
		}
		out.WriteString("]")
	}
	out.WriteString("}")
	if n < 100 {
		t.Fatalf("only %d vectors", n)
	}
	if update {
		var b bytes.Buffer
		if err := json.Indent(&b, out.Bytes(), "", " "); err != nil {
			t.Fatal(err)
		}
		b.WriteString("\n")
		os.WriteFile(vectorsFile, b.Bytes(), 0o644)
	}
	// While the Node suite exists its copy (test/parse-vectors.json, written by test/parse-vectors.test.js) must be
	// this one: the two parsers are checked against the same answers. It goes away with test/.
	if old, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "parse-vectors.json")); err == nil {
		var a, b any
		json.Unmarshal(old, &a)
		json.Unmarshal(data, &b)
		if !reflect.DeepEqual(a, b) {
			t.Error("test/parse-vectors.json differs from testdata/vectors.json: copy the new one over the old")
		}
	}
}
