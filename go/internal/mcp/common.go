package mcp

import (
	"fmt"
	"sort"
	"strings"

	"organizer/internal/db"
	"organizer/internal/util"
)

// sortBy sorts maps by a string key, the largest first (newest first for ISO dates).
func sortBy(list []any, key string) {
	sort.SliceStable(list, func(i, j int) bool {
		a, _ := list[i].(map[string]any)[key].(string)
		b, _ := list[j].(map[string]any)[key].(string)
		return a > b
	})
}

var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// likeOf is a LIKE pattern for a word anywhere (ESCAPE '\').
func likeOf(word string) string { return "%" + likeEscape.Replace(word) + "%" }

// words are the words of a search (at most 8), lowercase.
func words(q string) []string {
	var out []string
	for _, w := range strings.Fields(strings.ToLower(q)) {
		if len(out) == 8 {
			break
		}
		out = append(out, w)
	}
	return out
}

// wordsWhere: every word in at least one of the fields (SQL expressions), as the ⌘K search wants them; p gets the
// parameters ($w0, $w1…).
func wordsWhere(ws []string, fields []string, p db.P) string {
	if len(ws) == 0 {
		return "1"
	}
	var all []string
	for i, w := range ws {
		name := fmt.Sprintf("w%d", i)
		p[name] = likeOf(w)
		var any []string
		for _, f := range fields {
			any = append(any, "lower("+f+") LIKE $"+name+` ESCAPE '\'`)
		}
		all = append(all, "("+strings.Join(any, " OR ")+")")
	}
	return strings.Join(all, " AND ")
}

// snippet is the beginning of a long text, on one line.
func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if util.Len16(s) <= n {
		return s
	}
	return util.Slice16(s, 0, n) + "…"
}

// pick copies the keys of a row that say something.
func pick(r *db.Row, keys ...string) map[string]any {
	out := map[string]any{}
	if r == nil {
		return out
	}
	for _, k := range keys {
		if r.Has(k) && !r.IsNull(k) && r.Get(k) != "" {
			out[k] = r.Get(k)
		}
	}
	return out
}

// pickMap is pick for a decoded JSON object.
func pickMap(m map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil && v != "" {
			out[k] = v
		}
	}
	return out
}

func entryLink(id any) string   { return "[[voce:" + util.JSString(id) + "]]" }
func docLink(id any) string     { return "[[doc:" + util.JSString(id) + "]]" }
func projectLink(id any) string { return "[[progetto:" + util.JSString(id) + "]]" }
func contactLink(id any) string { return "[[contatto:" + util.JSString(id) + "]]" }
func threadLink(id any) string  { return "[[mail:" + util.JSString(id) + "]]" }
