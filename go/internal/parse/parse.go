// Package parse: the parser of the quick-entry line (port of public/js/parse.js). The web app keeps the JavaScript
// one, the server uses this one: both are tested against the same vectors (testdata/vectors.json, written by running
// the JavaScript parser in goja: vectors_test.go), so they must agree on every input there.
//
//	fix bootloader #SCH-042 @rover !fri +marco
//	m: quote for boards >supplier@company.example !tomorrow
//	n: rev B of SCH-042 needs fw >= 2.3 #SCH-042
//
// Recognised tokens (only at the start of a word). Dates understand English and Italian words:
//
//	t: m: n:     kind prefix (todo, mail, note)
//	!date        due date: today, tomorrow, yesterday, mon..sun, 3d, 2w, 1m, eom, 25/11, 2026-11-25, no
//	             (Italian: oggi, domani, dopodomani, ieri, lun..dom, 3g, 2s, fm)
//	!eventually  no date, but it will happen sooner or later (Italian: !primaopoi)
//	^ID          waits for entry ID
//	@tag         project (created if missing)
//	+user        shared with; ++user also assigned
//	>who         recipient (mail)
//	#CODE        inventory item (stays in the text, created if missing)
//
// Dates are computed on the calendar only (time.Date in UTC): JavaScript did it with local dates at midnight,
// which gives the same days.
package parse

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"organizer/internal/util"
)

// ALL: +all (or +tutti) means "everyone": that is why "all" cannot be a username.
const ALL = "all"

// EVENTUALLY: !eventually is not "no due date" (forgotten, to be scheduled) but "it will happen, nobody knows when".
var EVENTUALLY = []string{"eventually", "primaopoi"}

// Weekdays from Sunday, in both languages: a prefix of at least three letters is enough (fri, ven).
var weekdays = [][2]string{
	{"sunday", "domenica"}, {"monday", "lunedi"}, {"tuesday", "martedi"}, {"wednesday", "mercoledi"},
	{"thursday", "giovedi"}, {"friday", "venerdi"}, {"saturday", "sabato"},
}

var kindPrefix = map[string]string{"t": "todo", "todo": "todo", "m": "mail", "mail": "mail", "n": "note", "nota": "note", "note": "note"}

// The words of relative days. JavaScript looked them up with `in`, which also finds the names of Object's prototype
// ("!constructor" became the date NaN-NaN-NaN): here only these words are dates.
var words = map[string]int{
	"today": 0, "oggi": 0,
	"tomorrow": 1, "tmr": 1, "domani": 1, "dmn": 1,
	"dopodomani": 2,
	"yesterday":  -1, "ieri": -1,
}

const sp = util.JSSpace

var (
	ymdRe       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	spanRe      = regexp.MustCompile(`^(\d{1,3})([dgswm])$`)
	dayFirstRe  = regexp.MustCompile(`^(\d{1,2})[/.-](\d{1,2})(?:[/.-](\d{2}|\d{4}))?$`)
	isoRe       = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)
	codeRe      = regexp.MustCompile(`(^|` + strings.TrimSuffix(sp, "]") + `(\[,;:])#([A-Za-z0-9](?:[\w.\-/]*[A-Za-z0-9_])?)`)
	prefixRe    = regexp.MustCompile(`^([A-Za-z]+)` + sp + `*:` + sp + `*`)
	spacesRe    = regexp.MustCompile(sp + `+`)
	bangRe      = regexp.MustCompile(`^!([^` + strings.TrimPrefix(sp, "[") + `+)$`)
	atRe        = regexp.MustCompile(`^@([\p{L}\d_][\p{L}\d_-]*)[.,;:]?$`)
	plusRe      = regexp.MustCompile(`^(\+\+?)(\p{L}[\p{L}\d_.-]*)$`)
	contactRe   = regexp.MustCompile(`^>([\p{L}\d][^` + strings.TrimPrefix(sp, "[") + `*)$`)
	afterRe     = regexp.MustCompile(`^\^(\d+)[.,;:]?$`)
	allRe       = regexp.MustCompile(`^(?:[aA][lL][lL]|[tT][uU][tT][tT][iI])$`)
	slashRe     = regexp.MustCompile(`^/([^` + strings.TrimPrefix(sp, "[") + `+)$`)
	itemAtRe    = regexp.MustCompile(`^@([\p{L}\d_][\p{L}\d_-]*)$`)
	sharePlusRe = regexp.MustCompile(`^\+\+?(\p{L}[\p{L}\d_.-]*)$`)
	tabsRe      = regexp.MustCompile(`[ \t]{2,}`)
	tabsNlRe    = regexp.MustCompile(`[ \t]+\n`)
)

// CODE_OK: a valid inventory code (letters, digits and . _ - /, starting and ending with a letter or digit).
var CODE_OK = regexp.MustCompile(`^[A-Za-z0-9](?:[\w.\-/]*[A-Za-z0-9_])?$`)

// IsYmd: the text has the form YYYY-MM-DD (only the form: "2026-13-45" passes, as in JavaScript).
func IsYmd(v any) bool {
	s, ok := v.(string)
	return ok && ymdRe.MatchString(s)
}

// jsDate is new Date(y, m-1, d) on the calendar: overflowing months and days roll over, and years 0..99 are
// 1900..1999, as JavaScript's Date constructor takes them.
func jsDate(y, m, d int) time.Time {
	if y >= 0 && y <= 99 {
		y += 1900
	}
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
}

// Ymd is ymd(): the year as it is, month and day on two digits.
func Ymd(t time.Time) string { return fmt.Sprintf("%d-%02d-%02d", t.Year(), int(t.Month()), t.Day()) }

func fromYmd(s string) time.Time {
	parts := strings.Split(s, "-")
	n := make([]int, 3)
	for i := 0; i < 3 && i < len(parts); i++ {
		n[i], _ = strconv.Atoi(parts[i])
	}
	return jsDate(n[0], n[1], n[2])
}

// AddDays is addDays(): the date n days after s (YYYY-MM-DD).
func AddDays(s string, n int) string { return Ymd(fromYmd(s).AddDate(0, 0, n)) }

// Today is today(): the server's local date.
func Today() string {
	t := time.Now()
	return fmt.Sprintf("%d-%02d-%02d", t.Year(), int(t.Month()), t.Day())
}

func validDate(y, m, d int) (string, bool) {
	t := jsDate(y, m, d)
	if t.Year() == y && int(t.Month()) == m && t.Day() == d {
		return Ymd(t), true
	}
	return "", false
}

// fold is toLowerCase().normalize('NFD') without the combining accents (U+0300..U+036F): "Venerdì" → "venerdi".
func fold(s string) string {
	d := norm.NFD.String(strings.ToLower(s))
	return strings.Map(func(r rune) rune {
		if r >= 0x300 && r <= 0x36f {
			return -1
		}
		return r
	}, d)
}

// StripAccents is s.normalize('NFD') without the combining accents (U+0300..U+036F), case kept.
func StripAccents(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x300 && r <= 0x36f {
			return -1
		}
		return r
	}, norm.NFD.String(s))
}

// ParseDate is parseDate(tok, base, { past }): ok false when tok is not a date (undefined); d "" with ok true is
// null (= remove the due date); otherwise d is YYYY-MM-DD. With past (journal notes) weekdays and dates without a
// year look backwards.
func ParseDate(tok, base string, past bool) (d string, ok bool) {
	t := fold(tok)
	ref := fromYmd(base)
	if n, found := words[t]; found {
		return AddDays(base, n), true
	}
	switch t {
	case "no", "none", "x":
		return "", true
	case "eom", "fm", "finemese":
		return Ymd(time.Date(ref.Year(), ref.Month()+1, 0, 0, 0, 0, 0, time.UTC)), true
	}

	wd := -1
	if util.Len16(t) >= 3 {
		for i, names := range weekdays {
			if strings.HasPrefix(names[0], t) || strings.HasPrefix(names[1], t) {
				wd = i
				break
			}
		}
	}
	if wd >= 0 {
		day := int(ref.Weekday())
		if past {
			n := (day - wd + 7) % 7
			if n == 0 {
				n = 7
			}
			return AddDays(base, -n), true
		}
		n := (wd - day + 7) % 7
		if n == 0 {
			n = 7
		}
		return AddDays(base, n), true
	}

	// 3d / 3g days, 2w / 2s weeks, 1m months.
	if m := spanRe.FindStringSubmatch(t); m != nil {
		n, _ := strconv.Atoi(m[1])
		switch m[2] {
		case "d", "g":
			return AddDays(base, n), true
		case "w", "s":
			return AddDays(base, n*7), true
		}
		first := time.Date(ref.Year(), ref.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
		last := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		return Ymd(time.Date(first.Year(), first.Month(), min(ref.Day(), last), 0, 0, 0, 0, time.UTC)), true
	}
	// Day first: 25/11, 25.11.26, 25-11-2026.
	if m := dayFirstRe.FindStringSubmatch(t); m != nil {
		day, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if m[3] != "" {
			y, _ := strconv.Atoi(m[3])
			if len(m[3]) == 2 {
				y += 2000
			}
			return validDate(y, mo, day)
		}
		thisYear, ok := validDate(ref.Year(), mo, day)
		if !ok {
			return "", false
		}
		if past {
			if thisYear > base {
				return validDate(ref.Year()-1, mo, day)
			}
			return thisYear, true
		}
		if thisYear < base {
			return validDate(ref.Year()+1, mo, day)
		}
		return thisYear, true
	}
	if m := isoRe.FindStringSubmatch(t); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		return validDate(y, mo, day)
	}
	return "", false
}

// ExtractCodes: the #CODEs of a text, once each (compared in upper case: the first one's place, the last one's
// spelling, as a JavaScript Map does).
func ExtractCodes(text string) []string {
	out := []string{}
	at := map[string]int{}
	for _, m := range codeRe.FindAllStringSubmatch(text, -1) {
		k := strings.ToUpper(m[2])
		if i, ok := at[k]; ok {
			out[i] = m[2]
			continue
		}
		at[k] = len(out)
		out = append(out, m[2])
	}
	return out
}

// ShareToken: +all and +tutti are everyone (ALL), any other name stays itself.
func ShareToken(name string) string {
	if allRe.MatchString(name) {
		return ALL
	}
	return name
}

// Quick is what parseQuick returns. Due: HasDue false = no date written (undefined); Due "" = remove it (null).
// Eventually: nil = not written; true with !eventually, false with any other date (the last one written wins).
// Shares: +person (they see it too); ShareAll: +all (everyone sees it); Assignee: ++person (they see it and it is
// assigned to them). Without any of the three the entry is private to whoever writes it. After: ^12 = the entry
// waits for entry 12. Project, Assignee, Contact: "" = none (null).
type Quick struct {
	Kind         string
	KindExplicit bool
	Title        string
	Due          string
	HasDue       bool
	Eventually   *bool
	Project      string
	Projects     []string
	Assignee     string
	Shares       []string
	ShareAll     bool
	Contact      string
	Codes        []string
	After        []float64
}

// Map is the object JavaScript's parseQuick returns, as JSON.stringify writes it (undefined keys left out).
func (q *Quick) Map() map[string]any {
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	m := map[string]any{
		"kind": q.Kind, "kindExplicit": q.KindExplicit, "title": q.Title, "project": null(q.Project),
		"projects": q.Projects, "assignee": null(q.Assignee), "shares": q.Shares, "shareAll": q.ShareAll,
		"contact": null(q.Contact), "codes": q.Codes, "after": q.After,
	}
	if q.HasDue {
		m["due"] = null(q.Due)
	}
	if q.Eventually != nil {
		m["eventually"] = *q.Eventually
	}
	return m
}

func hasFold(list []string, s string) bool {
	for _, x := range list {
		if strings.ToLower(x) == strings.ToLower(s) {
			return true
		}
	}
	return false
}

// SplitSpace is s.split(/\s+/) with JavaScript's spaces.
func SplitSpace(s string) []string { return spacesRe.Split(s, -1) }

// ParseQuick is parseQuick(text, { today, kind }): base is the day dates are counted from ("" = today), kind the
// kind without a prefix ("" = todo).
func ParseQuick(text, base, kind string) *Quick {
	if base == "" {
		base = Today()
	}
	if kind == "" {
		kind = "todo"
	}
	s := util.Trim(text)
	out := &Quick{Kind: kind, Projects: []string{}, Shares: []string{}, Codes: []string{}, After: []float64{}}

	if pm := prefixRe.FindStringSubmatch(s); pm != nil {
		if k, ok := kindPrefix[strings.ToLower(pm[1])]; ok {
			out.Kind = k
			out.KindExplicit = true
			s = s[len(pm[0]):]
		}
	}

	var keep []string
	for _, w := range SplitSpace(s) {
		if m := bangRe.FindStringSubmatch(w); m != nil {
			if out.Kind != "note" && contains(EVENTUALLY, strings.ToLower(m[1])) {
				out.Due, out.HasDue = "", true
				t := true
				out.Eventually = &t
				continue
			}
			if d, ok := ParseDate(m[1], base, out.Kind == "note"); ok {
				out.Due, out.HasDue = d, true
				f := false
				out.Eventually = &f
				continue
			}
		} else if m := atRe.FindStringSubmatch(w); m != nil {
			// Several @projects: the first is the main one (Project), all of them are in Projects.
			if !hasFold(out.Projects, m[1]) {
				out.Projects = append(out.Projects, m[1])
			}
			if out.Project == "" {
				out.Project = m[1]
			}
			continue
		} else if m := plusRe.FindStringSubmatch(w); m != nil {
			share := ShareToken(m[2])
			if share == ALL {
				out.ShareAll = true
			} else {
				if m[1] == "++" {
					out.Assignee = share
				}
				if !hasFold(out.Shares, share) {
					out.Shares = append(out.Shares, share)
				}
			}
			continue
		} else if m := contactRe.FindStringSubmatch(w); m != nil {
			out.Contact = m[1]
			continue
		} else if m := afterRe.FindStringSubmatch(w); m != nil {
			n, _ := strconv.ParseFloat(m[1], 64)
			if !containsF(out.After, n) {
				out.After = append(out.After, n)
			}
			continue
		}
		if w != "" {
			keep = append(keep, w)
		}
	}
	out.Title = strings.Join(keep, " ")
	out.Codes = ExtractCodes(out.Title)
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func containsF(list []float64, n float64) bool {
	for _, x := range list {
		if x == n {
			return true
		}
	}
	return false
}

// Item is what parseItemLine returns (Category, Project: "" = null).
type Item struct {
	Code, Name, Category, Project string
	Valid                         bool
}

// Map is the object JavaScript returns.
func (it *Item) Map() map[string]any {
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	return map[string]any{"code": it.Code, "name": it.Name, "category": null(it.Category), "project": null(it.Project), "valid": it.Valid}
}

func fields(text string) []string {
	var out []string
	for _, w := range SplitSpace(util.Trim(text)) {
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// ParseItemLine is the top bar of the Inventory page:  SCH-060 relay board /board @rover  (first word = code,
// /category, @project to link it to, the rest is the description).
func ParseItemLine(text string) *Item {
	ws := fields(text)
	out := &Item{}
	if len(ws) > 0 {
		out.Code = strings.TrimPrefix(ws[0], "#")
		ws = ws[1:]
	}
	var rest []string
	for _, w := range ws {
		if m := slashRe.FindStringSubmatch(w); m != nil {
			out.Category = strings.ReplaceAll(m[1], "_", " ")
		} else if m := itemAtRe.FindStringSubmatch(w); m != nil {
			out.Project = m[1]
		} else {
			rest = append(rest, w)
		}
	}
	out.Name = strings.Join(rest, " ")
	out.Valid = CODE_OK.MatchString(out.Code)
	return out
}

// Project is what parseProjectLine returns (Parent: "" = null).
type Project struct {
	Name, Parent string
	Share        []string
}

// Map is the object JavaScript returns.
func (p *Project) Map() map[string]any {
	var parent any
	if p.Parent != "" {
		parent = p.Parent
	}
	return map[string]any{"name": p.Name, "parent": parent, "share": p.Share}
}

// ParseProjectLine is the top bar of the Projects page:  Motor firmware @rover +marco  (→ subproject of @rover,
// shared).
func ParseProjectLine(text string) *Project {
	out := &Project{Share: []string{}}
	var rest []string
	for _, w := range fields(text) {
		m := itemAtRe.FindStringSubmatch(w)
		s := sharePlusRe.FindStringSubmatch(w)
		if m != nil {
			out.Parent = m[1]
		} else if s != nil {
			out.Share = append(out.Share, ShareToken(s[1]))
		} else {
			rest = append(rest, w)
		}
	}
	out.Name = strings.Join(rest, " ")
	return out
}

// Shares is what parseShares returns: the names written with +person, +all, and the text without them.
type Shares struct {
	Text  string
	Names []string
	All   bool
}

// Map is the object JavaScript returns.
func (s *Shares) Map() map[string]any {
	return map[string]any{"text": s.Text, "names": s.Names, "all": s.All}
}

// ParseShares: +person and +all in free text (notes on documents).
func ParseShares(text string) *Shares {
	out := &Shares{Names: []string{}}
	var b strings.Builder
	// text.split(/(\s+)/): the words and the spaces between them, both kept.
	last := 0
	piece := func(w string) {
		m := sharePlusRe.FindStringSubmatch(w)
		if m == nil {
			b.WriteString(w)
			return
		}
		s := ShareToken(m[1])
		if s == ALL {
			out.All = true
		} else {
			out.Names = append(out.Names, s)
		}
	}
	for _, loc := range spacesRe.FindAllStringIndex(text, -1) {
		piece(text[last:loc[0]])
		b.WriteString(text[loc[0]:loc[1]])
		last = loc[1]
	}
	piece(text[last:])
	t := tabsRe.ReplaceAllString(b.String(), " ")
	t = tabsNlRe.ReplaceAllString(t, "\n")
	out.Text = util.Trim(t)
	return out
}
