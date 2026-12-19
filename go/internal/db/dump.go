package db

import (
	"fmt"
	"regexp"
	"strings"

	"organizer/internal/util"
)

var (
	dumpSpace = regexp.MustCompile(`\s+`)
	dumpPunct = regexp.MustCompile(` ?([(),]) ?`)
	dumpTime  = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)
)

// SchemaDump is the schema of a database as text, to compare two of them: user_version, every object of
// sqlite_master (its SQL with the whitespace normalised) and the rows of every table (times as <time>).
func SchemaDump(q Q) string {
	var b strings.Builder
	fmt.Fprintf(&b, "user_version %d\n", UserVersion(q))
	norm := func(s string) string {
		return dumpPunct.ReplaceAllString(dumpSpace.ReplaceAllString(strings.TrimSpace(s), " "), "$1")
	}
	for _, r := range q.All("SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name") {
		fmt.Fprintf(&b, "%s %s on %s: %s\n", r.Str("type"), r.Str("name"), r.Str("tbl_name"), norm(r.Str("sql")))
	}
	for _, t := range q.All("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name") {
		for _, r := range q.All(fmt.Sprintf(`SELECT * FROM "%s" ORDER BY 1`, t.Str("name"))) {
			fmt.Fprintf(&b, "row %s: %s\n", t.Str("name"), dumpTime.ReplaceAllString(util.JSON(r), "<time>"))
		}
	}
	return b.String()
}
