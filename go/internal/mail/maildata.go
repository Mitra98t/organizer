// Package mail: mails written in the app and the mail conversations' data (port of server/mail.js and
// server/maildata.js). Mails live in topics (mail_topics) that gather conversations (mail_threads); everything is
// personal (owner_id): nobody else sees a person's mail, except the conversations they share (+person, "Visible
// to": shares kind 'mail' and 'mailtopic'), which the others read and answer with drafts that the owner sends.
//   - a topic gathers one or more conversations; by default each conversation has its own;
//   - a conversation is the tree of its messages (in_reply_to, refs) plus the mails written in Organizer;
//   - archiving applies to the conversation; a topic is archived when all of its conversations are.
//
// The Thunderbird bridge (thunderbird.js) is package thunderbird, which calls the exported functions here.
//
// Texts written in the data (a topic's "(no subject)") are in a language passed by the caller: the request's
// (user.Lang) when there is one. The hooks set for the entries package have no request: they use the owner's
// interface language (users.lang, which the router keeps up to date from X-Lang), which is the request's
// language whenever the owner is the one asking.
package mail

import (
	"regexp"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/i18n"
	"organizer/internal/tour"
	"organizer/internal/util"
	"organizer/internal/vis"
)

func init() {
	// What the entries package calls when a mail is created, changed, restored, or an item's codes change: it
	// cannot import this package (this one imports it).
	entries.EnsureEntryThread = func(w *db.WS, e *db.Row) int64 { return EnsureEntryThread(w, e, "") }
	entries.AutoLink = AutoLink
	entries.RelinkItem = RelinkItem
	entries.EnsureTopic = func(w *db.WS, threadID int64) { EnsureTopic(w, threadID, "") }
	// The tour's mail conversations (tour.js calls newThread with the time each one last moved).
	tour.NewThread = func(w *db.WS, ownerID int64, subject, at string) int64 {
		return NewThread(w, ownerID, subject, at, 0, "")
	}
}

// CleanSubject is maildata.js cleanSubject ("Re: R: Fwd: I: subject" → "subject"): the entries package has it.
func CleanSubject(s string) string { return entries.CleanSubject(s) }

// langFor is the language for texts written for ownerID when no request language was given.
func langFor(lang string, ownerID int64) string {
	if lang != "" {
		return lang
	}
	return accounts.LangOfUser(ownerID)
}

// subjectOr: the cleaned subject, at most 300 characters, or "(no subject)".
func subjectOr(s, lang string) string {
	if c := util.Slice16(CleanSubject(s), 0, 300); c != "" {
		return c
	}
	return i18n.TrIn(lang, "(no subject)", nil)
}

// NewTopic is a new topic of the owner's, with a number never used before (db.js freshId).
func NewTopic(w *db.WS, ownerID int64, title, at, lang string) int64 {
	if at == "" {
		at = util.Now()
	}
	id := w.FreshID("mail_topics")
	w.Exec("INSERT INTO mail_topics (id, owner_id, title, created_at) VALUES (?, ?, ?, ?)", id, ownerID, subjectOr(title, langFor(lang, ownerID)), at)
	return id
}

// NewThread is a new conversation, in the given topic (0 = one of its own).
func NewThread(w *db.WS, ownerID int64, subject, at string, topicID int64, lang string) int64 {
	if at == "" {
		at = util.Now()
	}
	topic := topicID
	if topic == 0 {
		topic = NewTopic(w, ownerID, subject, at, lang)
	}
	id := w.FreshID("mail_threads")
	w.Exec("INSERT INTO mail_threads (id, owner_id, topic_id, subject, last_at, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		id, ownerID, topic, subjectOr(subject, langFor(lang, ownerID)), at, util.Now())
	return id
}

// orStr is JavaScript's a || b for two texts.
func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// EnsureEntryThread: every mail written in Organizer is in a conversation; if it does not have one yet (just
// created) it gets one. Returns the conversation's id (0 = none: not a mail).
func EnsureEntryThread(w *db.WS, e *db.Row, lang string) int64 {
	if e.Str("kind") != "mail" || e.Truthy("thread_id") {
		return e.Int("thread_id")
	}
	id := NewThread(w, e.Int("created_by"), orStr(e.Str("mail_subject"), e.Str("title")), "", 0, lang)
	w.Exec("UPDATE entries SET thread_id = ? WHERE id = ?", id, e.Get("id"))
	return id
}

// ThreadHasMail: a mail went out or came in in the conversation (otherwise it is only drafts written in Organizer).
func ThreadHasMail(w *db.WS, id any) bool {
	return w.Get("SELECT 1 FROM mail_messages WHERE thread_id = ?", id) != nil
}

// HandOverThread: a new mail sent by someone other than its conversation's owner (a draft handed over: by a bot to
// its person, by a colleague to whoever sends it): the conversation becomes the sender's, since the replies arrive
// in their mailbox and their Thunderbird follows it. Its topic goes with it when it holds only this conversation.
// Whoever had it keeps seeing it, shared.
func HandOverThread(w *db.WS, threadID, toID int64, lang string) {
	t := w.Get("SELECT owner_id, topic_id, subject FROM mail_threads WHERE id = ?", threadID)
	if t == nil || t.Int("owner_id") == toID || ThreadHasMail(w, threadID) {
		return
	}
	alone := t.Truthy("topic_id") &&
		w.Get("SELECT 1 FROM mail_threads WHERE topic_id = ? AND id != ? AND deleted_at IS NULL", t.Get("topic_id"), threadID) == nil
	topic := t.Get("topic_id")
	if alone {
		w.Exec("UPDATE mail_topics SET owner_id = ? WHERE id = ?", toID, t.Get("topic_id"))
		w.Exec("DELETE FROM shares WHERE kind = 'mailtopic' AND obj_id = ? AND user_id = ?", t.Get("topic_id"), toID)
	} else {
		topic = NewTopic(w, toID, t.Str("subject"), "", lang)
	}
	w.Exec("UPDATE mail_threads SET owner_id = ?, topic_id = ? WHERE id = ?", toID, topic, threadID)
	w.Exec("DELETE FROM shares WHERE kind = 'mail' AND obj_id = ? AND user_id = ?", threadID, toID)
	w.Exec("INSERT OR IGNORE INTO shares (kind, obj_id, user_id) VALUES ('mail', ?, ?)", threadID, t.Get("owner_id"))
}

// EnsureTopic: a conversation without a topic (its own disappeared while it was in the trash) gets a new one.
func EnsureTopic(w *db.WS, threadID int64, lang string) {
	t := w.Get("SELECT id, owner_id, subject, topic_id FROM mail_threads WHERE id = ?", threadID)
	if t != nil && !t.Truthy("topic_id") {
		w.Exec("UPDATE mail_threads SET topic_id = ? WHERE id = ?", NewTopic(w, t.Int("owner_id"), t.Str("subject"), "", lang), t.Get("id"))
	}
}

// TouchThread: the conversation moves: back among the active ones (unless reactivate is false: old history) and
// its last date updated.
func TouchThread(w *db.WS, threadID int64, date string, reactivate bool, lang string) {
	was := w.Get("SELECT archived_at FROM mail_threads WHERE id = ?", threadID)
	set := ""
	if reactivate {
		set = ", archived_at = NULL"
	}
	w.Exec("UPDATE mail_threads SET last_at = MAX(last_at, ?)"+set+" WHERE id = ?", orStr(date, util.Now()), threadID)
	EnsureTopic(w, threadID, lang)
	if reactivate && was != nil && was.Truthy("archived_at") {
		RelinkThread(w, threadID) // active again: checked again entirely
	}
}

// DropEmptyTopics: the owner's topics left without conversations (moved elsewhere or deleted) disappear.
func DropEmptyTopics(w *db.WS, ownerID int64) {
	w.Exec(`DELETE FROM mail_topics WHERE owner_id = ? AND id NOT IN
    (SELECT topic_id FROM mail_threads WHERE topic_id IS NOT NULL AND deleted_at IS NULL)`, ownerID)
}

// ---------- automatic links ----------
// Inventory codes (main and alternative, also without #) and projects (the tag, with or without @) written in
// subject and text become automatic links. Those removed by hand stay hidden: they do not come back.
// Codes with digits are also recognised when written loosely: without dashes, dots or slashes and without leading
// zeros in numbers ("sch44", "SCH.044" → SCH-44); letter-only codes only as they are.

var separatorsRe = regexp.MustCompile(`[-_./]+`)

// bare is the loose form of a code: upper case, no - _ . /, no leading zeros in its numbers. The zeros are
// String.replace(/(^|\D)0+(?=\d)/g, '$1'), written by hand because Go's regexps have no lookahead: a run of zeros
// at the start or after a non-digit goes, except the last one when no other digit follows it.
func bare(s string) string {
	s = separatorsRe.ReplaceAllString(JSUpper(s), "")
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '0' && (i == 0 || !isDigit(s[i-1])) {
			j := i
			for j < len(s) && s[j] == '0' {
				j++
			}
			if j == len(s) || !isDigit(s[j]) {
				b.WriteByte('0') // no other digit follows: the last zero is the number
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

func hasUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

// shortCode: two-character codes count only as a letter and a digit (Q5, R1); acronyms of only letters or digits
// (OK, 12) do not.
func shortCode(w string) bool { return util.Len16(w) == 2 && hasUpper(w) && hasDigit(w) }

var wordRe = regexp.MustCompile(`[A-Za-z0-9]+(?:[-_./][A-Za-z0-9]+)*`)

func alnum(c byte) bool { return c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }

// Matcher: given a text, tells whether a code (or a tag) appears in it: whole, or loosely (loose) for codes with
// digits.
type Matcher func(code string, loose bool) bool

func matcher(text string) Matcher {
	t := JSUpper(" " + text + " ")
	// The text's "words" (letters and digits, also joined by - _ . /), in their loose form.
	words := map[string]bool{}
	for _, w := range wordRe.FindAllString(text, -1) {
		words[bare(w)] = true
	}
	return func(code string, loose bool) bool {
		word := JSUpper(code)
		if util.Len16(word) < 3 && !shortCode(word) {
			return false
		}
		if word != "" {
			// Byte offsets: the characters around are checked against ASCII letters and digits, which a byte of a
			// longer UTF-8 character never is (as a UTF-16 unit never is in JavaScript).
			for at := strings.Index(t, word); at >= 0; {
				end := at + len(word)
				if (at == 0 || !alnum(t[at-1])) && (end >= len(t) || !alnum(t[end])) {
					return true // not inside a longer word
				}
				next := strings.Index(t[at+1:], word)
				if next < 0 {
					break
				}
				at += 1 + next
			}
		}
		b := bare(word)
		return loose && hasDigit(word) && (util.Len16(b) >= 3 || shortCode(b)) && words[b]
	}
}

// TopicFollows: a topic with only one conversation follows it into the projects: a project the conversation is
// linked to (by hand or found in its mails) links the whole topic. Only when the link is new (one taken away from
// the topic by hand does not come back by itself); with more conversations each keeps its own projects.
// projectID 0 = all of them.
func TopicFollows(w *db.WS, threadID int64, projectID int64) {
	t := w.Get("SELECT topic_id FROM mail_threads WHERE id = ? AND deleted_at IS NULL", threadID)
	if t == nil || !t.Truthy("topic_id") {
		return
	}
	if w.Get("SELECT COUNT(*) AS n FROM mail_threads WHERE topic_id = ? AND deleted_at IS NULL", t.Get("topic_id")).Int("n") != 1 {
		return
	}
	var pid any
	if projectID != 0 {
		pid = projectID
	}
	w.Exec(`INSERT OR IGNORE INTO mail_topic_links (topic_id, kind, target_id)
    SELECT ?, 'progetto', target_id FROM mail_thread_links WHERE thread_id = ? AND kind = 'progetto' AND hidden = 0 AND (? IS NULL OR target_id = ?)
      AND target_id IN (SELECT id FROM projects WHERE deleted_at IS NULL)`, t.Get("topic_id"), threadID, pid, pid)
}

func linkAuto(w *db.WS, threadID int64, kind string, id int64) {
	r := w.Exec("INSERT OR IGNORE INTO mail_thread_links (thread_id, kind, target_id, auto) VALUES (?, ?, ?, 1)", threadID, kind, id)
	if r.Changes > 0 && kind == "progetto" {
		TopicFollows(w, threadID, id)
	}
}

// AutoLink: the codes and projects written in text become the conversation's automatic links (projects: those uid
// sees).
func AutoLink(w *db.WS, threadID, uid int64, text string) {
	has := matcher(text)
	for _, r := range w.All(`SELECT id, code FROM items WHERE deleted_at IS NULL
    UNION SELECT a.item_id, a.code FROM item_aliases a JOIN items i ON i.id = a.item_id WHERE i.deleted_at IS NULL`) {
		if has(r.Str("code"), true) {
			linkAuto(w, threadID, "articolo", r.Int("id"))
		}
	}
	for _, r := range w.All("SELECT p.id, p.tag FROM projects p WHERE p.deleted_at IS NULL AND "+vis.PVIS_ANY, db.P{"uid": uid}) {
		if has(r.Str("tag"), false) {
			linkAuto(w, threadID, "progetto", r.Int("id"))
		}
	}
}

// threadText: all the text of a conversation: subjects and texts of the messages, mails written in Organizer.
func threadText(w *db.WS, threadID int64) string {
	var parts []string
	for _, m := range w.All("SELECT subject, body FROM mail_messages WHERE thread_id = ?", threadID) {
		parts = append(parts, m.Str("subject"), m.Str("body"))
	}
	for _, e := range w.All("SELECT title, mail_subject, notes FROM entries WHERE thread_id = ? AND deleted_at IS NULL", threadID) {
		parts = append(parts, e.Str("title"), e.Str("mail_subject"), e.Str("notes"))
	}
	return strings.Join(parts, "\n")
}

// unlinkAuto: an automatic link to an item the text no longer mentions (code changed or removed) goes. Those
// picked by hand (auto = 0) and those removed by hand (hidden, they must stay hidden) are not touched.
func unlinkAuto(w *db.WS, threadID, itemID int64) {
	w.Exec(`DELETE FROM mail_thread_links
  WHERE thread_id = ? AND kind = 'articolo' AND target_id = ? AND auto = 1 AND hidden = 0`, threadID, itemID)
}

func codesOf(w *db.WS, itemID int64) []string {
	return db.Strs(w.All(`SELECT code FROM items WHERE id = $id AND deleted_at IS NULL
  UNION SELECT code FROM item_aliases WHERE item_id = $id`, db.P{"id": itemID}), "code")
}

func anyCode(has Matcher, codes []string) bool {
	for _, c := range codes {
		if has(c, true) {
			return true
		}
	}
	return false
}

// RelinkThread: a conversation checked again entirely (e.g. active again after the archive): new links are added,
// automatic ones to codes it no longer mentions are removed.
func RelinkThread(w *db.WS, threadID int64) {
	t := w.Get("SELECT owner_id FROM mail_threads WHERE id = ? AND deleted_at IS NULL", threadID)
	if t == nil {
		return
	}
	text := threadText(w, threadID)
	AutoLink(w, threadID, t.Int("owner_id"), text)
	has := matcher(text)
	for _, l := range w.All(`SELECT target_id FROM mail_thread_links
    WHERE thread_id = ? AND kind = 'articolo' AND auto = 1 AND hidden = 0`, threadID) {
		if id := l.Int("target_id"); !anyCode(has, codesOf(w, id)) {
			unlinkAuto(w, threadID, id)
		}
	}
}

// RelinkItem: an item whose codes changed (new, code changed, alternative added or removed): in the active
// conversations it is linked where it is mentioned and unlinked (if the link was automatic) where it no longer is.
// Archived ones are checked again when they become active.
func RelinkItem(w *db.WS, itemID int64) {
	codes := codesOf(w, itemID)
	for _, t := range w.All("SELECT id FROM mail_threads WHERE archived_at IS NULL AND deleted_at IS NULL") {
		id := t.Int("id")
		if anyCode(matcher(threadText(w, id)), codes) {
			linkAuto(w, id, "articolo", itemID)
		} else {
			unlinkAuto(w, id, itemID)
		}
	}
}

// ---------- the conversation of a message ----------

const day = 24 * time.Hour

// Find: what is known of a message Organizer does not have yet.
type Find struct {
	Refs    []string
	Subject string
	People  []string // the message's addresses, without ours, in lower case
	Date    string
}

// FindThread is the conversation of a message Organizer does not have yet (0 = none):
//  1. that of a quoted message (References, In-Reply-To), the most recent one;
//  2. otherwise same subject (without Re:, R:, Fwd:…) and at least one person in common, within 60 days: many
//     clients do not send the references.
func FindThread(w *db.WS, uid int64, f Find) int64 {
	if len(f.Refs) > 0 {
		args := []any{}
		for _, r := range f.Refs {
			args = append(args, r)
		}
		args = append(args, uid)
		r := w.Get(`SELECT m.thread_id FROM mail_messages m JOIN mail_threads t ON t.id = m.thread_id
      WHERE m.message_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(f.Refs)), ",")+`) AND t.owner_id = ? AND t.deleted_at IS NULL ORDER BY m.date DESC LIMIT 1`, args...)
		if r != nil {
			return r.Int("thread_id")
		}
	}
	subj := JSLower(CleanSubject(f.Subject))
	if util.Len16(subj) < 4 || len(f.People) == 0 {
		return 0
	}
	when, ok := util.ParseISO(f.Date)
	if !ok || when.UnixMilli() == 0 {
		when = time.Now() // Date.parse(date) || Date.now()
	}
	when = time.UnixMilli(when.UnixMilli())
	candidates := w.All(`SELECT id, subject FROM mail_threads WHERE owner_id = ? AND deleted_at IS NULL
    AND last_at BETWEEN ? AND ? ORDER BY last_at DESC LIMIT 200`, uid, util.ISO(when.Add(-60*day)), util.ISO(when.Add(60*day)))
	for _, c := range candidates {
		msgs := w.All("SELECT subject, from_addr, to_addr, cc FROM mail_messages WHERE thread_id = ?", c.Get("id"))
		ents := w.All("SELECT mail_subject, title, contact, mail_cc FROM entries WHERE thread_id = ? AND deleted_at IS NULL", c.Get("id"))
		subjects := map[string]bool{JSLower(CleanSubject(c.Str("subject"))): true}
		var addrs []string
		for _, m := range msgs {
			subjects[JSLower(CleanSubject(m.Str("subject")))] = true
			addrs = append(addrs, m.Str("from_addr"), m.Str("to_addr"), m.Str("cc"))
		}
		for _, e := range ents {
			subjects[JSLower(CleanSubject(orStr(e.Str("mail_subject"), e.Str("title"))))] = true
			addrs = append(addrs, e.Str("contact"), e.Str("mail_cc"))
		}
		if !subjects[subj] {
			continue
		}
		all := JSLower(strings.Join(addrs, ","))
		for _, a := range f.People {
			if strings.Contains(all, a) {
				return c.Int("id")
			}
		}
	}
	return 0
}

// ThreadsSync: for /api/sync, the person's topics, conversations, messages (without the full text) and links, and
// those of the conversations shared with them (with the topic they are in, to show them under its title).
// created_by = the owner, as for the rest that is shared. Read or not is the owner's (it follows their
// Thunderbird): for the others every message is read. The links: picked by hand, found in the messages, mentioned
// in the mails written in Organizer (entry_links, items, projects); minus those removed by hand.
func ThreadsSync(w *db.WS, uid int64) map[string]any {
	own := "SELECT t.id FROM mail_threads t WHERE t.deleted_at IS NULL AND " + vis.TVIS_ANY
	topics := "SELECT id FROM mail_topics WHERE owner_id = $uid UNION SELECT topic_id FROM mail_threads WHERE id IN (" + own + ")"
	p := db.P{"uid": uid}
	return map[string]any{
		"mailTopics": w.All("SELECT id, owner_id AS created_by, shared_all, title, hue, starred, created_at FROM mail_topics WHERE id IN ("+topics+")", p),
		"topicLinks": w.All("SELECT l.topic_id, l.kind, l.target_id FROM mail_topic_links l WHERE l.topic_id IN ("+topics+")", p),
		"mailThreads": w.All(`SELECT id, owner_id AS created_by, shared_all, topic_id, subject, hue, starred, archived_at, last_at, created_at FROM mail_threads
      WHERE id IN (`+own+`) ORDER BY last_at DESC`, p),
		"mailMsgs": w.All(`SELECT m.id, m.thread_id, m.entry_id, m.direction, m.message_id, m.in_reply_to, m.refs, m.from_addr, m.to_addr, m.cc, m.subject,
      substr(m.body, 1, 240) AS snippet, m.attachments != '[]' AS has_att, m.date,
      CASE WHEN t.owner_id = $uid THEN m.read_at ELSE COALESCE(m.read_at, m.date) END AS read_at
      FROM mail_messages m JOIN mail_threads t ON t.id = m.thread_id WHERE m.thread_id IN (`+own+`) ORDER BY m.date, m.id`, p),
		"threadLinks": w.All(`SELECT * FROM (
      SELECT thread_id, kind, target_id, auto, 1 AS manual FROM mail_thread_links WHERE thread_id IN (`+own+`) AND hidden = 0
      UNION SELECT e.thread_id, l.kind, l.target_id, 1, 0 FROM entry_links l JOIN entries e ON e.id = l.entry_id
        WHERE e.thread_id IN (`+own+`) AND e.deleted_at IS NULL
      UNION SELECT e.thread_id, 'articolo', i.item_id, 1, 0 FROM entry_items i JOIN entries e ON e.id = i.entry_id
        WHERE e.thread_id IN (`+own+`) AND e.deleted_at IS NULL
      UNION SELECT e.thread_id, 'progetto', e.project_id, 1, 0 FROM entries e
        WHERE e.thread_id IN (`+own+`) AND e.deleted_at IS NULL AND e.project_id IS NOT NULL
    ) x WHERE NOT EXISTS (SELECT 1 FROM mail_thread_links h WHERE h.thread_id = x.thread_id AND h.kind = x.kind
      AND h.target_id = x.target_id AND h.hidden = 1)`, p),
	}
}
