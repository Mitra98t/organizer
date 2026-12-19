// Package inventory: the contract of the inventory (items, alternative codes, assemblies, categories, quantities),
// projects, the items' history, versions and releases, documents (files and links, revisions, downloads, kinds) and
// the notes on them (test/contract-inventory.test.js, test/history.test.js).
package inventory

import (
	"fmt"
	"net/url"
	"sort"
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }

// inv wraps a server with the shortcuts both files use.
type inv struct{ srv *contract.Srv }

// req is srv.JSON.
func (s inv) req(t *testing.T, method, p string, body any, opts ...contract.Opt) contract.Res {
	t.Helper()
	return s.srv.JSON(t, method, p, body, opts...)
}

// sync is the body of GET /api/sync.
func (s inv) sync(t *testing.T, opts ...contract.Opt) contract.Res {
	t.Helper()
	r := s.srv.JSON(t, "GET", "/sync", nil, opts...)
	if r.Status != 200 {
		t.Fatalf("sync: %d %s", r.Status, r.Bytes)
	}
	return r
}

// item is the item of the sync with this code (nil when none).
func (s inv) item(t *testing.T, code string) map[string]any {
	t.Helper()
	return contract.Find(s.sync(t).Get("items"), "code", code)
}

// newItem creates an item: its id.
func (s inv) newItem(t *testing.T, code string, fields map[string]any) float64 {
	t.Helper()
	b := map[string]any{"code": code}
	for k, v := range fields {
		b[k] = v
	}
	r := s.req(t, "POST", "/items", b)
	if r.Status != 200 {
		t.Fatalf("%s: %d %s", code, r.Status, r.Bytes)
	}
	contract.HasKeys(t, r.Body, []string{"id"}, "new item")
	return r.Num("id")
}

// upload sends a file as a document of an item: the body is the file, the rest in the query string. Its id.
func (s inv) upload(t *testing.T, itemID float64, data string, query map[string]string, ctype string) float64 {
	t.Helper()
	q := url.Values{}
	for k, v := range query {
		q.Set(k, v)
	}
	r := s.req(t, "POST", fmt.Sprintf("/items/%v/docs?%s", itemID, q.Encode()), nil, contract.Raw(data, ctype))
	if r.Status != 200 {
		t.Fatalf("upload: %d %s", r.Status, r.Bytes)
	}
	contract.HasKeys(t, r.Body, []string{"id"}, "new document")
	return r.Num("id")
}

// where is list.filter(x => keep(x)).
func where(list any, keep func(m map[string]any) bool) []any {
	l, _ := list.([]any)
	out := []any{}
	for _, x := range l {
		if m, _ := x.(map[string]any); m != nil && keep(m) {
			out = append(out, x)
		}
	}
	return out
}

// some is list.some(x => keep(x)).
func some(list any, keep func(m map[string]any) bool) bool { return len(where(list, keep)) > 0 }

// nums sorts a list of numbers (JSON values), to compare sets of ids.
func nums(l []any) []float64 {
	out := make([]float64, 0, len(l))
	for _, x := range l {
		n, _ := x.(float64)
		out = append(out, n)
	}
	sort.Float64s(out)
	return out
}

// strs sorts a list of strings.
func strs(l []any) []string {
	out := make([]string, 0, len(l))
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// last is list.at(-1) as an object.
func last(list any) map[string]any {
	l, _ := list.([]any)
	if len(l) == 0 {
		return nil
	}
	m, _ := l[len(l)-1].(map[string]any)
	return m
}

// obj is the object at index i of a list.
func obj(list any, i int) map[string]any { m, _ := contract.Path(list, i).(map[string]any); return m }
