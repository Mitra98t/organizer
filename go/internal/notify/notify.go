// Package notify: notifications (port of server/notify.js). Whoever is mentioned (+person in entries, updates,
// notes on documents and chat), whoever gets an entry assigned or shared, whoever receives a mail (inbox from
// Thunderbird), a channel's members at every message (in muted channels only when mentioned). They stay in the app
// (the bell) and also arrive as system notifications on the devices where they were turned on (push: the push
// package sets SendPush). The routes of the bell (notifications.js) are another package's.
package notify

import (
	"log"
	"regexp"
	"strings"

	"organizer/internal/accounts"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/i18n"
	"organizer/internal/util"
)

const KEEP = 200 // per person: the oldest are deleted

func clip(s string, n int) string {
	if util.Len16(s) > n {
		return util.Slice16(s, 0, n-1) + "…"
	}
	return s
}

// Text is a title or a body: plain text, or an English template with its placeholders, translated into each
// recipient's language (Node's [template, vars]).
type Text struct {
	S     string
	Vars  map[string]any
	Trans bool
}

// T is a template translated for each recipient: T("{actor} mentioned you", map[string]any{"actor": name}).
func T(tmpl string, vars map[string]any) Text { return Text{S: tmpl, Vars: vars, Trans: true} }

// Plain is a text that is not translated.
func Plain(s string) Text { return Text{S: s} }

func (t Text) in(lang string) string {
	if t.Trans {
		return i18n.TrIn(lang, t.S, t.Vars)
	}
	return t.S
}

// Note is what notify() received: ws (0 = none) is where the url leads; actor (0 = none) who did it, who gets
// nothing; tag: notifications with the same tag replace each other on the device (e.g. a channel's messages).
type Note struct {
	WS    int64
	Kind  string
	Title Text
	Body  Text
	URL   string
	Actor int64
	Tag   string
}

// SendPush delivers a notification to a subscribed device (sub is a push_subs row): the HTTP status of the push
// service. Set by the push package; nil = no push.
var SendPush func(sub *db.Row, data *db.Row) (int, error)

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// Notify writes the notification for each of userIDs (only real accounts, never the actor) and pushes it.
func Notify(userIDs []int64, n Note) {
	seen := map[int64]bool{}
	var to []int64
	for _, id := range userIDs {
		if id == 0 || id == n.Actor || seen[id] {
			continue
		}
		seen[id] = true
		// Only real accounts (the tour's demo workspace also has fake people).
		if accounts.Acc.Get("SELECT 1 FROM users WHERE id = ?", id) != nil {
			to = append(to, id)
		}
	}
	for _, uid := range to {
		lang := accounts.LangOfUser(uid)
		title, body := n.Title.in(lang), n.Body.in(lang)
		id := accounts.Acc.Exec(`INSERT INTO notifications (user_id, workspace_id, kind, title, body, url, actor_id, created_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, uid, nullID(n.WS), n.Kind, clip(title, 200), clip(body, 400), n.URL, nullID(n.Actor), util.Now()).LastInsertID
		accounts.Acc.Exec("DELETE FROM notifications WHERE user_id = ? AND id <= ?", uid, id-KEEP)
		tag := n.Tag
		if tag == "" {
			tag = "n" + util.JSString(id)
		}
		PushTo(uid, db.NewRow("id", id, "title", clip(title, 120), "body", clip(body, 200), "url", "#/n/"+util.JSString(id), "tag", tag))
	}
	if len(to) > 0 {
		events.Bump(nil, 0)
	}
}

// PushTo sends to the subscribed devices, without waiting: expired subscriptions (404/410) are removed.
func PushTo(userID int64, data *db.Row) {
	if SendPush == nil {
		return
	}
	for _, sub := range accounts.Acc.All("SELECT * FROM push_subs WHERE user_id = ?", userID) {
		go func(sub *db.Row) {
			defer func() {
				if e := recover(); e != nil {
					log.Printf("push not sent %v", e)
				}
			}()
			status, err := SendPush(sub, data)
			switch {
			case err != nil:
				log.Printf("push not sent %v", err)
			case status == 404 || status == 410:
				accounts.Acc.Exec("DELETE FROM push_subs WHERE id = ?", sub.Get("id"))
			case status >= 400:
				log.Printf("push %d for user %d", status, userID)
			}
		}(sub)
	}
}

var mentionRe = regexp.MustCompile(`(?:^|` + strings.TrimSuffix(util.JSSpace, "]") + `(,;:])\+\+?([\p{L}][\p{L}0-9_.-]*[\p{L}0-9_]|[\p{L}])`)

// MentionedIn: +name in the text → ids of the mentioned members (username or name, as in the quick bar). members
// are rows with id, username, name.
func MentionedIn(text string, members []*db.Row) []int64 {
	var out []int64
	seen := map[int64]bool{}
	for _, m := range mentionRe.FindAllStringSubmatch(text, -1) {
		n := strings.ToLower(m[1])
		for _, u := range members {
			if strings.ToLower(u.Str("username")) == n || strings.ToLower(u.Str("name")) == n {
				if id := u.Int("id"); !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
				break
			}
		}
	}
	return out
}

// NotificationsOf for /api/sync: the person's latest notifications (of every workspace) and how many are unread.
// wsID: only those of one workspace (a token bound to it); 0 = all.
func NotificationsOf(userID, wsID int64) map[string]any {
	w := nullID(wsID)
	return map[string]any{
		"notifications": accounts.Acc.All(`SELECT id, workspace_id, kind, title, body, url, actor_id, created_at, read_at FROM notifications
      WHERE user_id = ? AND (? IS NULL OR workspace_id = ?) ORDER BY id DESC LIMIT 40`, userID, w, w),
		"notifUnread": accounts.Acc.Get("SELECT COUNT(*) AS n FROM notifications WHERE user_id = ? AND read_at IS NULL AND (? IS NULL OR workspace_id = ?)", userID, w, w).Int("n"),
		"pushDevices": accounts.Acc.Get("SELECT COUNT(*) AS n FROM push_subs WHERE user_id = ?", userID).Int("n"),
	}
}
