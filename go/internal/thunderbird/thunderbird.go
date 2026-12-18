// Package thunderbird: the bridge with the Thunderbird extension (thunderbird/ folder) and the routes of the mail
// conversations and topics (port of server/thunderbird.js). Organizer does not know the mail passwords:
// Thunderbird opens, sends and receives the mails. The extension authenticates with an API token and
//   - keeps /api/mail/stream open: the server knows it is there and tells it when there is a mail to open;
//   - takes from the queue (mail_outbox) the mails to open, attachments included, also as a reply to a message;
//   - reports sent mails (they become "sent", with their Message-ID) and the replies arriving to a followed
//     conversation (the mail is no longer "awaiting reply").
//
// Mails live in personal conversations (package mail): received, sent and written in Organizer. When a reply
// arrives or leaves for mails Organizer does not have, the server asks the extension for them (missing) to
// complete the conversation. The extension's calls apply to all the user's workspaces: the server looks in each.
package thunderbird

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/perms"
	"organizer/internal/util"
)

const (
	outboxHours = 2   // a request not taken within this time is dropped
	watchDays   = 365 // followed conversations: the messages of the last year
)

// cleanId: a Message-ID without angle brackets (Thunderbird gives them that way).
func cleanId(v any) string {
	s := util.Str(v, 500)
	s = strings.TrimPrefix(s, "<")
	return strings.TrimSuffix(s, ">")
}

// jsText is String(v || ”): the text of a value from a JSON body (” when falsy).
func jsText(v any) string {
	if !util.Truthy(v) {
		return ""
	}
	return util.JSString(v)
}

var angleRe = regexp.MustCompile(`<([^>]+)>`)

func emailOf(v any) string {
	s := jsText(v)
	if m := angleRe.FindStringSubmatch(s); m != nil {
		return util.Trim(m[1])
	}
	return util.Trim(s)
}

func emailsOf(v any) []string {
	out := []string{}
	for _, p := range strings.Split(jsText(v), ",") {
		if a := emailOf(p); strings.Contains(a, "@") {
			out = append(out, a)
		}
	}
	return out
}

func re(s string) string {
	if len(s) >= 3 && strings.EqualFold(s[:3], "re:") {
		return s
	}
	return "Re: " + s
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// cleanAttachments: the attachments of a received mail: name, message part (to get the file from Thunderbird),
// size and type. The first versions of the extension sent only the name.
func cleanAttachments(v any) string {
	list, _ := v.([]any)
	if len(list) > 50 {
		list = list[:50]
	}
	out := []any{}
	for _, a := range list {
		if s, ok := a.(string); ok {
			out = append(out, db.NewRow("name", util.Str(s, 255)))
			continue
		}
		o, _ := a.(map[string]any)
		get := func(k string) any {
			if o == nil {
				return nil
			}
			return o[k]
		}
		orNull := func(s string) any {
			if s == "" {
				return nil
			}
			return s
		}
		var size any
		if n := util.JSNumber(get("size")); n != 0 && !math.IsNaN(n) {
			size = n
		}
		out = append(out, db.NewRow("name", orStr(util.Str(get("name"), 255), "allegato"), "part", orNull(util.Str(get("part"), 50)),
			"size", size, "type", orNull(util.Str(get("type"), 100))))
	}
	return util.JSON(out)
}

// A member's view of a workspace: the user as a request from the app in that workspace would see them (role and
// permissions there) and the workspace.
type member struct {
	ws *db.Row
	u  *api.User
}

func (m member) id() int64 { return m.ws.Int("id") }

// scope opens the workspace's database (withWorkspace).
func (m member) scope() *db.WS { return accounts.Scope(m.ws) }

func asMember(user *api.User, ws *db.Row, role string) *api.User {
	u := *user
	u.WorkspaceID = ws.Int("id")
	u.IsAdmin = role == "admin"
	u.Perms = accounts.PermsIn(ws.Get("id"), user.ID)
	return &u
}

// mailWorkspaces: the workspaces where the user can use mail at the requested level.
func mailWorkspaces(user *api.User, level string) []member {
	out := []member{}
	for _, w := range accounts.WorkspacesOf(user.ID) {
		ws := accounts.WorkspaceByID(w.Get("id"))
		if ws == nil {
			continue
		}
		u := asMember(user, ws, w.Str("role"))
		if perms.Allows(u.Perms, "mail", level) {
			out = append(out, member{ws, u})
		}
	}
	return out
}

func findMember(list []member, id any) (member, bool) {
	n := util.JSNumber(id)
	for _, m := range list {
		if float64(m.id()) == n {
			return m, true
		}
	}
	return member{}, false
}

func inWorkspace(user *api.User, wsID any, level string) (member, *db.WS) {
	m, ok := findMember(mailWorkspaces(user, level), wsID)
	if !ok {
		util.Fail(404, "Workspace not found")
	}
	return m, m.scope()
}

// versionAtLeast is (v || '0').localeCompare(min, undefined, { numeric: true }) >= 0 for the extension's version
// (v: events.MailExtVersion, nil when not connected).
func versionAtLeast(v any, min string) bool {
	s, _ := v.(string)
	if s == "" {
		s = "0"
	}
	return compareNumeric(s, min) >= 0
}

var chunkRe = regexp.MustCompile(`\d+|\D+`)

// compareNumeric is a.localeCompare(b, undefined, { numeric: true }) for version strings: runs of digits compare
// as numbers, the rest as text (events has the same for the connected extensions, unexported).
func compareNumeric(a, b string) int {
	pa, pb := chunkRe.FindAllString(a, -1), chunkRe.FindAllString(b, -1)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, y := pa[i], pb[i]
		nx, ex := strconv.ParseUint(x, 10, 64)
		ny, ey := strconv.ParseUint(y, 10, 64)
		if ex == nil && ey == nil {
			if nx != ny {
				if nx < ny {
					return -1
				}
				return 1
			}
			continue
		}
		if c := strings.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
			return c
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	return len(pa) - len(pb)
}

// hueOf: a colour, 0..359 (null or ” = automatic).
func hueOf(v any) any {
	if v == nil || v == "" {
		return nil
	}
	n := math.Floor(util.JSNumber(v) + 0.5) // Math.round
	if math.IsNaN(n) {
		n = 0
	}
	return math.Max(0, math.Min(359, n))
}

// nullable: 0 as SQL NULL.
func nullable(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}
