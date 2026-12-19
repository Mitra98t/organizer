// Package i18n: server texts in the language of whoever asks (port of server/i18n.js). The code is written in
// English; it.json maps each English text to Italian. Placeholders in braces: TrIn("it", "Item {code} not found",
// M{"code": code}). A placeholder whose name starts with _ is itself translated: TrIn("it", "the {_area} area",
// M{"_area": "Inventory"}).
//   - errors (util.Fail) are translated when the response is sent, in the request's language;
//   - texts generated during a request (default subjects, log lines…) use the request's language (api.Ctx.Tr);
//   - notifications and other texts for someone else use that person's language (users.lang, see notify).
//
// it.json is the catalog, edited by hand (it began as the Node server's locales/it.js, merged in once).
package i18n

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"

	"organizer/internal/util"
)

var LANGS = []string{"en", "it"}

//go:embed it.json
var itJSON []byte

var catalogs = map[string]map[string]string{}

func init() {
	it := map[string]string{}
	if err := json.Unmarshal(itJSON, &it); err != nil {
		panic(err)
	}
	catalogs["it"] = it
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

func fill(lang, s string, vars map[string]any) string {
	if vars == nil {
		return s
	}
	return placeholder.ReplaceAllStringFunc(s, func(m string) string {
		k := m[1 : len(m)-1]
		v, ok := vars[k]
		// `vars[k] ?? m`: a missing (or null) placeholder stays as it is.
		if !ok || v == nil {
			return m
		}
		if k[0] == '_' {
			return TrIn(lang, util.JSString(v), nil)
		}
		return util.JSString(v)
	})
}

// plain: after "||" a context that tells apart equal English texts ("Open||project status"); English shows the
// part before it.
func plain(s string) string {
	if i := strings.Index(s, "||"); i >= 0 {
		return s[:i]
	}
	return s
}

// TrIn translates s into lang and fills its placeholders (vars may be nil).
func TrIn(lang, s string, vars map[string]any) string {
	if t, ok := catalogs[lang][s]; ok {
		return fill(lang, t, vars)
	}
	return fill(lang, plain(s), vars)
}

// LangOf is the language of a request: the app and the CLI send X-Lang; otherwise the browser's Accept-Language.
func LangOf(r *http.Request) string {
	x := strings.ToLower(r.Header.Get("X-Lang"))
	for _, l := range LANGS {
		if x == l {
			return x
		}
	}
	if itRe.MatchString(r.Header.Get("Accept-Language")) {
		return "it"
	}
	return "en"
}

var itRe = regexp.MustCompile(`(?i)^it\b`)
var sysRe = regexp.MustCompile(`(?i)^it`)

// SysLang is the language of the terminal (the server's own commands): ORG_LANG, LC_ALL, LC_MESSAGES, LANG.
func SysLang() string {
	for _, k := range []string{"ORG_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			if sysRe.MatchString(v) {
				return "it"
			}
			return "en"
		}
	}
	return "en"
}
