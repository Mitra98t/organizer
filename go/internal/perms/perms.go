// Package perms: workspace members' permissions per area (port of public/js/perms.js, the rules shared with the
// app, and of server/perms.js, the checks). Each area has a level: "none" (cannot see it), "read" (sees it but
// changes nothing), "write". Workspace admins always have everything; for the others, with nothing set, "write
// everywhere". The rules must stay the same as public/js/perms.js, which the app still uses.
package perms

import (
	"bytes"
	"sort"
	"strings"

	"organizer/internal/util"
)

// AREA_KEYS are the areas in their order (the order of the JSON and of the sync ETag); AREAS their names.
var AREA_KEYS = []string{"voci", "mail", "progetti", "magazzino", "documenti", "contatti", "chat"}
var AREAS = map[string]string{
	"voci":      "Todos and journal",
	"mail":      "Mail",
	"progetti":  "Projects",
	"magazzino": "Inventory",
	"documenti": "Documents",
	"contatti":  "Contacts",
	"chat":      "Chat",
}

// Capabilities that are not an area: yes ("write") or no ("none"), no by default. They live in the same permissions.
var CAP_KEYS = []string{"canali", "agenti", "bot"}
var CAPS = map[string]string{"canali": "Manage chat channels", "agenti": "Manage the agents", "bot": "Create their own bots"}

var RANK = map[string]int{"none": 0, "read": 1, "write": 2}

// To write an area you need to read these.
var WRITE_NEEDS = map[string][]string{
	"voci":      {"progetti", "magazzino"},
	"mail":      {"contatti", "documenti", "magazzino", "progetti"},
	"progetti":  {"voci", "magazzino"},
	"magazzino": {},
	"documenti": {"magazzino"},
	"contatti":  {},
	"chat":      {"voci", "mail", "progetti", "magazzino", "documenti", "contatti"},
}

// To read an area you need to read these (documents live in inventory items).
var READ_NEEDS = map[string][]string{"documenti": {"magazzino"}}

// Perms maps an area (or a capability) to its level. nil = full access (admin, or someone without restrictions).
// Written as JSON with the areas, then the capabilities, in their order, as Node's object.
type Perms map[string]string

func order(k string) int {
	for i, a := range AREA_KEYS {
		if a == k {
			return i
		}
	}
	for i, c := range CAP_KEYS {
		if c == k {
			return len(AREA_KEYS) + i
		}
	}
	return len(AREA_KEYS) + len(CAP_KEYS)
}

// Keys in Node's order.
func (p Perms) Keys() []string {
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		oi, oj := order(keys[i]), order(keys[j])
		if oi != oj {
			return oi < oj
		}
		return keys[i] < keys[j]
	})
	return keys
}

// Joined is Object.values(perms).join(”) (part of the sync ETag).
func (p Perms) Joined() string {
	var b strings.Builder
	for _, k := range p.Keys() {
		b.WriteString(p[k])
	}
	return b.String()
}

func (p Perms) MarshalJSON() ([]byte, error) {
	if p == nil {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range p.Keys() {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(util.JSON(k) + ":" + util.JSON(p[k]))
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// FullAccess: every area at write.
func FullAccess() Perms {
	p := Perms{}
	for _, a := range AREA_KEYS {
		p[a] = "write"
	}
	return p
}

func valid(l any) string {
	if s, ok := l.(string); ok {
		if _, ok := RANK[s]; ok {
			return s
		}
	}
	return "write"
}

// Normalize completes the permissions respecting the dependencies, raising what is needed (never lowering). in is
// what was stored or sent: a decoded JSON object (map[string]any), a Perms, or nil.
func Normalize(in any) Perms {
	src := map[string]any{}
	switch x := in.(type) {
	case map[string]any:
		src = x
	case util.Obj:
		src = x
	case Perms:
		for k, v := range x {
			src[k] = v
		}
	}
	p := FullAccess()
	for a, l := range src {
		if _, ok := AREAS[a]; ok {
			p[a] = valid(l)
		}
	}
	for _, c := range CAP_KEYS {
		if v, _ := src[c].(string); v == "write" {
			p[c] = "write"
		} else {
			p[c] = "none"
		}
	}
	for changed := true; changed; {
		changed = false
		for _, a := range AREA_KEYS {
			var needs []string
			if p[a] == "write" {
				needs = append(needs, WRITE_NEEDS[a]...)
			}
			if RANK[p[a]] >= 1 {
				needs = append(needs, READ_NEEDS[a]...)
			}
			for _, n := range needs {
				if RANK[p[n]] < 1 {
					p[n] = "read"
					changed = true
				}
			}
		}
	}
	return p
}

// Allows: perms nil = full access; an area not in perms counts as write.
func Allows(p Perms, area string, level ...string) bool {
	lv := "read"
	if len(level) > 0 && level[0] != "" {
		lv = level[0]
	}
	if p == nil {
		return true
	}
	l, ok := p[area]
	if !ok {
		l = "write"
	}
	return RANK[l] >= RANK[lv]
}

// EntryArea is an entry's area: mails are "mail", todos and journal notes "voci".
func EntryArea(kind string) string {
	if kind == "mail" {
		return "mail"
	}
	return "voci"
}

// IsRestricted: some area is below write.
func IsRestricted(p Perms) bool {
	if p == nil {
		return false
	}
	for _, a := range AREA_KEYS {
		if p[a] != "write" {
			return true
		}
	}
	return false
}

var denied = map[string]string{
	"read":  "You are not allowed to see the {_area} area in this workspace",
	"write": "You are not allowed to change the {_area} area in this workspace",
}

// AssertCan stops the request (403) when perms do not allow level (default read) in area.
func AssertCan(p Perms, area string, level ...string) {
	lv := "read"
	if len(level) > 0 && level[0] != "" {
		lv = level[0]
	}
	if !Allows(p, area, lv) {
		util.Fail(403, denied[lv], map[string]any{"_area": AREAS[area]})
	}
}

// ReadableKinds are the entry kinds the user can read (to filter queries): "todo", "note", "mail".
func ReadableKinds(p Perms) []string {
	out := []string{}
	if Allows(p, "voci") {
		out = append(out, "todo", "note")
	}
	if Allows(p, "mail") {
		out = append(out, "mail")
	}
	return out
}
