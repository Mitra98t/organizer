// Package entries: the contract of entries (todos, mails, notes) from the quick-bar text, their changes, updates,
// projects, dependencies, offline creation, the archive and the links; visibility between people, sharing,
// permissions per area and the trash (test/contract-entries.test.js, test/contract-sharing.test.js,
// test/deps.test.js).
package entries

import (
	"sort"
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }

// obj is v as an object (nil when it is not one).
func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }

// list is v as a list (nil when it is not one).
func list(v any) []any { l, _ := v.([]any); return l }

// filter is list.filter(fn).
func filter(l any, fn func(m map[string]any) bool) []any {
	out := []any{}
	for _, x := range list(l) {
		if fn(obj(x)) {
			out = append(out, x)
		}
	}
	return out
}

// some is list.some(fn).
func some(l any, fn func(m map[string]any) bool) bool { return len(filter(l, fn)) > 0 }

// pick is list.map(fn).
func pick(l any, fn func(m map[string]any) any) []any {
	out := []any{}
	for _, x := range list(l) {
		out = append(out, fn(obj(x)))
	}
	return out
}

// sortedNums is a list of numbers sorted (JS .sort() on ids of the same number of digits).
func sortedNums(l []any) []any {
	out := append([]any{}, l...)
	sort.Slice(out, func(i, j int) bool { a, _ := out[i].(float64); b, _ := out[j].(float64); return a < b })
	return out
}
