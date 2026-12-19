package entries

// Contract: entries (todos, mails, notes). Created from the quick-bar text, which the server interprets (#CODE @project
// !date +person ++person +all >contact ^ID t: m: n:), changed, done, with updates, projects, dependencies, offline
// creation (client_id), the archive, the links between things ([[kind:ID]], /api/refs, backlinks).
// (test/contract-entries.test.js)

import (
	"fmt"
	"testing"

	. "organizer/contract"
)

const today = "2026-10-27" // a Tuesday: the relative dates below count from it

var (
	entryKeys = []string{"archived_at", "assignee_id", "awaiting_reply", "client_id", "contact", "created_at", "created_by", "deleted_at", "deleted_by",
		"done_at", "due", "eventually", "id", "kind", "mail_cc", "mail_subject", "mail_thread", "notes", "parent_id", "pinned", "private",
		"project_id", "reply_to", "shared_all", "thread_id", "title", "updated_at"}
	linkedKeys   = []string{"done_at", "due", "id", "kind", "title"} // after / then of GET /api/entries/:id
	backlinkKeys = []string{"awaiting_reply", "contact", "done_at", "due", "id", "kind", "mail_subject", "parent_id", "project_id", "title", "updated_at"}
)

func TestEntries(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")
	marco := srv.AddUser(t, "marco")
	srv.JSON(t, "POST", "/contacts", map[string]any{"name": "Paolo Buyer", "email": "paolo@example.com"})
	me := srv.User["id"].(float64)

	add := func(t *testing.T, text string, extra map[string]any, opts ...Opt) float64 {
		t.Helper()
		b := map[string]any{"text": text, "today": today}
		for k, v := range extra {
			b[k] = v
		}
		r := srv.JSON(t, "POST", "/entries", b, opts...)
		if r.Status != 200 {
			t.Fatalf("%s: %d %s", text, r.Status, r.Bytes)
		}
		HasKeys(t, r.Body, []string{"id"}, "created entry")
		return r.Num("id")
	}
	get := func(t *testing.T, id any, opts ...Opt) map[string]any {
		t.Helper()
		return srv.JSON(t, "GET", fmt.Sprintf("/entries/%v", id), nil, opts...).Obj()
	}
	sync := func(t *testing.T, opts ...Opt) map[string]any {
		t.Helper()
		return srv.JSON(t, "GET", "/sync", nil, opts...).Obj()
	}
	ids := func(l any) []any { return Pluck(l, "id") }

	t.Run("quick bar: #CODE, @project, !date, +person, ++person, all out of the title but #CODE", func(t *testing.T) {
		id := add(t, "flash fw 2.3.1 #SCH-042 @rover !2026-11-25 +anna ++marco", nil)
		e := get(t, id)
		HasKeys(t, e, append(append([]string{}, entryKeys...), "after", "attachments", "items", "logs", "projects", "subtasks", "then"), "GET /entries/:id")
		Equal(t, e["title"], "flash fw 2.3.1 #SCH-042")
		Equal(t, e["kind"], "todo")
		Equal(t, e["due"], "2026-11-25")
		Equal(t, e["assignee_id"], marco.ID) // ++marco: shared and assigned
		Equal(t, e["created_by"], me)
		Equal(t, []any{e["done_at"], e["pinned"], e["eventually"], e["shared_all"], e["notes"]}, []any{nil, 0, 0, 0, ""})
		True(t, IsISO(e["created_at"]) && IsISO(e["updated_at"]), "created_at and updated_at are instants")
		// @rover did not exist: created, private to fede, main project of the entry.
		Equal(t, pick(e["projects"], func(p map[string]any) any { return []any{p["tag"], p["name"]} }), []any{[]any{"rover", "rover"}})
		for _, p := range list(e["projects"]) {
			HasKeys(t, p, []string{"id", "name", "tag"}, "projects[]")
		}
		Equal(t, e["project_id"], Path(e, "projects", 0, "id"))
		// #SCH-042 did not exist: created in the inventory, linked.
		Equal(t, Pluck(e["items"], "code"), []any{"SCH-042"})
		for _, i := range list(e["items"]) {
			HasKeys(t, i, []string{"code", "id", "name"}, "items[]")
		}
		Equal(t, []any{e["logs"], e["subtasks"], e["after"], e["then"], e["attachments"]}, []any{[]any{}, []any{}, []any{}, []any{}, []any{}})
		// Shared with anna (+) and marco (++): both see it, with the shares listed.
		s := sync(t)
		shared := pick(filter(s["shares"], func(x map[string]any) bool { return x["kind"] == "entry" && x["obj_id"] == id }),
			func(x map[string]any) any { return x["user_id"] })
		Equal(t, sortedNums(shared), sortedNums([]any{anna.ID, marco.ID}))
		True(t, Find(sync(t, Cookie(anna.Cookie))["entries"], "id", id) != nil, "anna sees it")
		Equal(t, get(t, id, Cookie(marco.Cookie))["id"], id)
		// They are told: shared with anna, assigned to marco.
		told := func(who Person) map[string]any {
			return Find(srv.JSON(t, "GET", "/notifications", nil, Cookie(who.Cookie)).Body, "url", fmt.Sprintf("#/v/%v", id))
		}
		Equal(t, told(anna)["title"], "fede shared a todo with you")
		Equal(t, told(marco)["title"], "fede assigned you a todo")
	})

	t.Run("quick bar: relative dates, kinds, recipients, everyone, eventually, unknown names, subtasks", func(t *testing.T) {
		Equal(t, get(t, add(t, "call the supplier !fri", nil))["due"], "2026-10-30")
		Equal(t, get(t, add(t, "order parts !tomorrow", nil))["due"], "2026-10-28")
		Equal(t, get(t, add(t, "review !3d", nil))["due"], "2026-10-30")
		Equal(t, get(t, add(t, "stock check !25/11", nil))["due"], "2026-11-25")
		// n: a journal note, its dates look back; m: a mail, >name becomes the contact's email.
		note := get(t, add(t, "n: met the supplier !mon", nil))
		Equal(t, []any{note["kind"], note["due"], note["title"]}, []any{"note", "2026-10-26", "met the supplier"})
		mail := get(t, add(t, "m: offer for the boards >Paolo", nil))
		Equal(t, []any{mail["kind"], mail["contact"], mail["title"]}, []any{"mail", "paolo@example.com", "offer for the boards"})
		_, isNum := mail["thread_id"].(float64)
		True(t, isNum, "every mail is in a conversation")
		Equal(t, get(t, add(t, "m: direct >someone@example.com", nil))["contact"], "someone@example.com")
		// The request's kind when the text has no prefix.
		Equal(t, get(t, add(t, "just a thought", map[string]any{"kind": "note"}))["kind"], "note")

		all := get(t, add(t, "team meeting +all", nil))
		Equal(t, all["shared_all"], 1)
		True(t, Find(sync(t, Cookie(anna.Cookie))["entries"], "id", all["id"]) != nil, "anna sees +all")
		later := get(t, add(t, "repaint the lab !eventually", nil))
		Equal(t, []any{later["eventually"], later["due"]}, []any{1, nil})
		// Names that are nobody stay in the title.
		Equal(t, get(t, add(t, "ask +nobody about it", nil))["title"], "ask about it +nobody")

		// Subtasks: one level only (a subtask of a subtask goes under the top entry), a todo, the parent's project.
		parent := add(t, "assemble rover @rover", nil)
		sub := get(t, add(t, "mount wheels", map[string]any{"parent_id": parent}))
		Equal(t, []any{sub["parent_id"], sub["kind"], sub["project_id"]}, []any{parent, "todo", get(t, parent)["project_id"]})
		Equal(t, get(t, add(t, "tighten screws", map[string]any{"parent_id": sub["id"]}))["parent_id"], parent)
		Equal(t, Pluck(get(t, parent)["subtasks"], "title"), []any{"mount wheels", "tighten screws"})

		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "   "}), 400, "Write at least a few words")
		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "@rover !fri +anna"}), 400, "Write at least a few words")
		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "under nothing", "parent_id": 999999}), 404, "Entry not found")
	})

	t.Run("patch: title tokens, due words, done, pinned, notes, kinds, archived notes only", func(t *testing.T) {
		id := add(t, "flash the bootloader !2026-11-02", nil)
		patch := func(b map[string]any) Res {
			t.Helper()
			body := map[string]any{"today": today}
			for k, v := range b {
				body[k] = v
			}
			return srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", id), body)
		}
		logs := func(e map[string]any) []any {
			return pick(e["logs"], func(l map[string]any) any { return []any{l["text"], l["system"]} })
		}

		// The title takes the quick-bar tokens: !fri moves the due date, and a postponement leaves a line in the history.
		Equal(t, patch(map[string]any{"title": "flash the bootloader v2 !fri"}).Status, 204)
		e := get(t, id)
		Equal(t, []any{e["title"], e["due"]}, []any{"flash the bootloader v2", "2026-10-30"})
		Equal(t, logs(e), []any{[]any{"due date 02/11 → 30/10", 1}})
		for _, l := range list(e["logs"]) {
			HasKeys(t, l, []string{"created_at", "entry_id", "id", "system", "text", "user_id"}, "logs[]")
		}

		// due: a date, a quick-bar word, "no" or null, "eventually".
		patch(map[string]any{"due": "tomorrow"})
		Equal(t, get(t, id)["due"], "2026-10-28")
		patch(map[string]any{"due": "2026-12-01"})
		Equal(t, get(t, id)["due"], "2026-12-01")
		patch(map[string]any{"due": "eventually"})
		e = get(t, id)
		Equal(t, []any{e["due"], e["eventually"]}, []any{nil, 1})
		patch(map[string]any{"due": nil})
		e = get(t, id)
		Equal(t, []any{e["due"], e["eventually"]}, []any{nil, 0})
		IsError(t, patch(map[string]any{"due": "banana"}), 400, "Invalid date")

		patch(map[string]any{"notes": "use the [[voce:1]] procedure", "pinned": true})
		e = get(t, id)
		Equal(t, []any{e["notes"], e["pinned"]}, []any{"use the [[voce:1]] procedure", 1})
		patch(map[string]any{"done": true})
		e = get(t, id)
		True(t, IsISO(e["done_at"]), "done_at is an instant")
		patch(map[string]any{"done": false})
		Equal(t, get(t, id)["done_at"], nil)

		IsError(t, patch(map[string]any{"title": "!fri"}), 400, "The title cannot be empty")
		IsError(t, patch(map[string]any{"kind": "task"}), 400, "Invalid kind")
		IsError(t, patch(map[string]any{"archived": true}), 400, "Only notes can be archived")
		// A note is archived and brought back.
		note := add(t, "n: lab notes", nil)
		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", note), map[string]any{"archived": true}).Status, 204)
		True(t, IsISO(get(t, note)["archived_at"]), "archived_at is an instant")
		srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", note), map[string]any{"archived": false})
		Equal(t, get(t, note)["archived_at"], nil)

		// A mail marked done is sent: it awaits a reply until said otherwise ("reply received" in its history).
		mail := add(t, "m: ask for the quote >paolo@example.com", nil)
		srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"done": true})
		Equal(t, get(t, mail)["awaiting_reply"], 1)
		srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"awaiting": false})
		e = get(t, mail)
		Equal(t, e["awaiting_reply"], 0)
		Equal(t, logs(e), []any{[]any{"reply received", 1}})
		// Mail fields.
		srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"contact": "a@example.com, b@example.com", "mail_cc": "c@example.com", "mail_subject": "Quote request"})
		e = get(t, mail)
		Equal(t, []any{e["contact"], e["mail_cc"], e["mail_subject"]}, []any{"a@example.com, b@example.com", "c@example.com", "Quote request"})

		IsError(t, srv.JSON(t, "PATCH", "/entries/999999", map[string]any{"title": "x"}), 404, "Entry not found")
		// Someone who does not see it: not found.
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"title": "x"}, Cookie(anna.Cookie)), 404, "Entry not found")
	})

	t.Run("updates: a line in the history; !date and ++person in it change the entry; deleted by the author or an admin", func(t *testing.T) {
		id := add(t, "find the reset loop +anna", nil)
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/log", id), map[string]any{"text": "it is the watchdog !tomorrow ++marco", "today": today}).Status, 204)
		e := get(t, id)
		Equal(t, e["due"], "2026-10-28")
		Equal(t, e["assignee_id"], marco.ID)
		Equal(t, pick(e["logs"], func(l map[string]any) any { return []any{l["text"], l["system"], l["user_id"]} }), []any{[]any{"it is the watchdog", 0, me}})
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/log", id), map[string]any{"text": "  "}), 400, "Write something")

		// anna sees the entry and writes an update: fede (admin) can delete it, she cannot delete fede's.
		srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/log", id), map[string]any{"text": "confirmed on the bench"}, Cookie(anna.Cookie))
		logs := get(t, id)["logs"]
		mine := Find(logs, "user_id", me)["id"]
		hers := Find(logs, "user_id", anna.ID)["id"]
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/logs/%v", mine), nil, Cookie(anna.Cookie)), 403, "You can only delete your own updates")
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/logs/%v", hers), nil).Status, 204)
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/logs/%v", mine), nil).Status, 204)
		Equal(t, get(t, id)["logs"], []any{})
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/logs/%v", mine), nil), 404, "Update not found")
	})

	t.Run("projects of an entry: the first is the main one; removing it promotes the next", func(t *testing.T) {
		p := func(tag string) float64 {
			return srv.JSON(t, "POST", "/projects", map[string]any{"name": tag, "tag": tag}).Num("id")
		}
		a, b, c := p("alpha"), p("beta"), p("gamma")
		id := add(t, "shared work", nil)
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/projects", id), map[string]any{"project_id": a}).Status, 204)
		srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/projects", id), map[string]any{"project_id": b})
		srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/projects", id), map[string]any{"project_id": c})
		Equal(t, get(t, id)["project_id"], a)
		others := func() []any {
			return pick(filter(sync(t)["entryProjects"], func(x map[string]any) bool { return x["entry_id"] == id }),
				func(x map[string]any) any { return x["project_id"] })
		}
		Equal(t, others(), []any{b, c})
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v/projects/%v", id, a), nil).Status, 204)
		Equal(t, get(t, id)["project_id"], b)
		Equal(t, others(), []any{c})
		srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v/projects/%v", id, c), nil)
		Equal(t, filter(sync(t)["entryProjects"], func(x map[string]any) bool { return x["entry_id"] == id }), []any{})
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/projects", id), map[string]any{"project_id": 999999}), 404, "Project not found")
	})

	t.Run("dependencies: waits for, waited by, no loops, not notes", func(t *testing.T) {
		lands := add(t, "parts arrive", nil)
		build := add(t, fmt.Sprintf("build the bench ^%v", lands), nil)
		test2 := add(t, "test on the bench", nil)
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/after", test2), map[string]any{"after_id": build}).Status, 204)
		b := get(t, build)
		Equal(t, ids(b["after"]), []any{lands})
		Equal(t, ids(b["then"]), []any{test2})
		for _, x := range append(append([]any{}, list(b["after"])...), list(b["then"])...) {
			HasKeys(t, x, linkedKeys, "after/then")
		}
		True(t, some(sync(t)["entryDeps"], func(d map[string]any) bool { return d["entry_id"] == build && d["after_id"] == lands }), "the dependency is in the sync")

		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/after", lands), map[string]any{"after_id": test2}), 400, `"test on the bench" already waits for this entry: they would wait for each other`)
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/after", lands), map[string]any{"after_id": lands}), 400, "An entry cannot wait for itself")
		note := add(t, "n: a note", nil)
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/after", note), map[string]any{"after_id": lands}), 400, "Only todos and mails can wait for each other")

		Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/entries/%v/after", test2), map[string]any{"after_ids": []any{lands}}).Status, 204)
		Equal(t, ids(get(t, test2)["after"]), []any{lands})
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v/after/%v", test2, lands), nil).Status, 204)
		Equal(t, get(t, test2)["after"], []any{})
		// Done: who waited only for it is told (here fede himself, so the assignee marco).
		wait := add(t, fmt.Sprintf("calibrate ++marco ^%v", lands), nil)
		srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", lands), map[string]any{"done": true})
		n := Find(srv.JSON(t, "GET", "/notifications", nil, Cookie(marco.Cookie)).Body, "url", fmt.Sprintf("#/v/%v", wait))
		Equal(t, n["title"], `fede completed "parts arrive": you can go on`)
	})

	t.Run("client_id: an entry sent twice (offline) is created once; a todo can arrive already done", func(t *testing.T) {
		first := srv.JSON(t, "POST", "/entries", map[string]any{"text": "written on the train", "client_id": "c-0001"})
		again := srv.JSON(t, "POST", "/entries", map[string]any{"text": "written on the train", "client_id": "c-0001"})
		Equal(t, again.Get("id"), first.Get("id"))
		Equal(t, len(filter(sync(t)["entries"], func(e map[string]any) bool { return e["title"] == "written on the train" })), 1)
		Equal(t, get(t, first.Get("id"))["client_id"], "c-0001")
		// The same client_id of another person is another entry.
		hers := srv.JSON(t, "POST", "/entries", map[string]any{"text": "written on the train", "client_id": "c-0001"}, Cookie(anna.Cookie))
		True(t, hers.Num("id") != first.Num("id"), "another person's entry is another entry")
		// Done while offline, at its time.
		done := get(t, add(t, "fixed the cable", map[string]any{"done": "2026-10-27T08:30:00.000Z"}))
		Equal(t, done["done_at"], "2026-10-27T08:30:00.000Z")
		True(t, IsISO(get(t, add(t, "fixed the plug", map[string]any{"done": true}))["done_at"]), "done now")
	})

	t.Run("archive: done more than 30 days ago, out of /api/sync, searched by text", func(t *testing.T) {
		old := add(t, "replaced the old fan", map[string]any{"done": "2025-01-10T10:00:00.000Z"})
		True(t, Find(sync(t)["entries"], "id", old) == nil, "not in the sync")
		r := srv.JSON(t, "GET", "/archive?q=old%20fan", nil)
		Equal(t, r.Status, 200)
		Equal(t, ids(r.Body), []any{old})
		for _, e := range r.List() {
			HasKeys(t, e, entryKeys, "archive[]")
		}
		Equal(t, srv.JSON(t, "GET", "/archive?q=nothing-like-this", nil).Body, []any{})
		// Still readable on its own.
		Equal(t, get(t, old)["title"], "replaced the old fan")
		// Not someone else's.
		Equal(t, srv.JSON(t, "GET", "/archive?q=old%20fan", nil, Cookie(anna.Cookie)).Body, []any{})
	})

	t.Run("links: [[kind:ID]] resolved by /api/refs (ok, hidden, gone) and backlinks", func(t *testing.T) {
		proj := srv.JSON(t, "POST", "/projects", map[string]any{"name": "Links", "tag": "links"}).Num("id")
		target := add(t, "the target entry #LNK-001", nil)
		item := Find(sync(t)["items"], "code", "LNK-001")["id"]
		gone := add(t, "to be deleted", nil)
		srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v", gone), nil)
		quoting := add(t, fmt.Sprintf("see [[voce:%v]] and [[progetto:%v]] for #LNK-001", target, proj), nil)

		refs := srv.JSON(t, "POST", "/refs", map[string]any{"refs": []any{[]any{"voce", target}, []any{"progetto", proj}, []any{"voce", gone}, []any{"voce", 999999}, []any{"progetto", 999999}}})
		Equal(t, refs.Status, 200)
		Equal(t, refs.Body, map[string]any{
			fmt.Sprintf("voce:%v", target):   map[string]any{"status": "ok", "kind": "todo", "title": "the target entry #LNK-001", "done": false},
			fmt.Sprintf("progetto:%v", proj): map[string]any{"status": "ok"},
			fmt.Sprintf("voce:%v", gone):     map[string]any{"status": "gone"},
			"voce:999999":                    map[string]any{"status": "gone"},
			"progetto:999999":                map[string]any{"status": "gone"},
		})
		// To anna (not shared with her) they exist, nothing more.
		Equal(t, srv.JSON(t, "POST", "/refs", map[string]any{"refs": []any{[]any{"voce", target}, []any{"progetto", proj}}}, Cookie(anna.Cookie)).Body,
			map[string]any{fmt.Sprintf("voce:%v", target): map[string]any{"status": "hidden"}, fmt.Sprintf("progetto:%v", proj): map[string]any{"status": "hidden"}})

		back := srv.JSON(t, "GET", fmt.Sprintf("/backlinks/voce/%v", target), nil)
		Equal(t, ids(back.Body), []any{quoting})
		for _, e := range back.List() {
			HasKeys(t, e, backlinkKeys, "backlinks[]")
		}
		Equal(t, ids(srv.JSON(t, "GET", fmt.Sprintf("/backlinks/progetto/%v", proj), nil).Body), []any{quoting})
		// An item: the entries with #CODE.
		Equal(t, sortedNums(ids(srv.JSON(t, "GET", fmt.Sprintf("/backlinks/articolo/%v", item), nil).Body)), sortedNums([]any{target, quoting}))
		Equal(t, srv.JSON(t, "GET", fmt.Sprintf("/backlinks/voce/%v", target), nil, Cookie(anna.Cookie)).Body, []any{})
		IsError(t, srv.JSON(t, "GET", fmt.Sprintf("/backlinks/nothing/%v", target), nil), 404, "Unknown kind")
	})

	t.Run("delete: to the trash with the subtasks; restored together", func(t *testing.T) {
		id := add(t, "prepare the demo", nil)
		sub := add(t, "charge the batteries", map[string]any{"parent_id": id})
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v", id), nil).Status, 204)
		s := sync(t)
		True(t, !some(s["entries"], func(e map[string]any) bool { return e["id"] == id || e["id"] == sub }), "neither in the sync")
		IsError(t, srv.JSON(t, "GET", fmt.Sprintf("/entries/%v", id), nil), 404, "Entry not found")
		trash := srv.JSON(t, "GET", "/trash", nil).Obj()
		True(t, Find(trash["entries"], "id", id) != nil, "in the trash")
		True(t, Find(trash["entries"], "id", sub) == nil, "a subtask deleted with its parent is not listed alone")
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/trash/entry/%v/restore", id), nil).Status, 204)
		Equal(t, ids(get(t, id)["subtasks"]), []any{sub})
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v", id), nil, Cookie(anna.Cookie)), 404, "Entry not found")
	})
}
