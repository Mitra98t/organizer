package entries

// Dependencies between entries: "try the PS5 ^12" waits for entry 12 until it is done. (test/deps.test.js)

import (
	"fmt"
	"testing"

	. "organizer/contract"
)

func TestDeps(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	json := func(t *testing.T, method, p string, body any) Res {
		t.Helper()
		return srv.JSON(t, method, p, body)
	}
	add := func(t *testing.T, text string) float64 {
		t.Helper()
		return json(t, "POST", "/entries", map[string]any{"text": text}).Num("id")
	}
	depsOf := func(sync map[string]any, entry float64) []any {
		return filter(sync["entryDeps"], func(d map[string]any) bool { return d["entry_id"] == entry })
	}

	t.Run("dependencies: ^ID in the text, from the entry, loops refused, shown both ways", func(t *testing.T) {
		lands := add(t, "Mirko lands")
		ps5 := add(t, fmt.Sprintf("try the PS5 with Mirko ^%v !yesterday", lands))
		party := add(t, "party")

		sync := json(t, "GET", "/sync", nil).Obj()
		Equal(t, sync["entryDeps"], []any{map[string]any{"entry_id": ps5, "after_id": lands}})
		Equal(t, Find(sync["entries"], "id", ps5)["title"], "try the PS5 with Mirko")

		// From the entry; a third one after the second: a chain.
		Equal(t, json(t, "POST", fmt.Sprintf("/entries/%v/after", party), map[string]any{"after_id": ps5}).Status, 204)
		e := json(t, "GET", fmt.Sprintf("/entries/%v", ps5), nil).Obj()
		Equal(t, Pluck(e["after"], "title"), []any{"Mirko lands"})
		Equal(t, Pluck(e["then"], "title"), []any{"party"})

		// Refused: loops (also through others), itself, notes, entries that do not exist.
		r := json(t, "POST", fmt.Sprintf("/entries/%v/after", lands), map[string]any{"after_id": party})
		Equal(t, r.Status, 400)
		Match(t, r.Str("error"), `already waits for this entry`)
		Equal(t, json(t, "POST", fmt.Sprintf("/entries/%v/after", lands), map[string]any{"after_id": lands}).Status, 400)
		note := add(t, "n: Mirko wrote from the airport")
		Match(t, json(t, "POST", fmt.Sprintf("/entries/%v/after", note), map[string]any{"after_id": lands}).Str("error"), `Only todos and mails`)
		Equal(t, json(t, "POST", fmt.Sprintf("/entries/%v/after", party), map[string]any{"after_id": 99999}).Status, 404)
		// A failed ^ in the bar does not create the entry.
		Equal(t, json(t, "POST", "/entries", map[string]any{"text": fmt.Sprintf("waits for nothing ^%v", note)}).Status, 400)

		// ^ while editing the title adds one more.
		json(t, "PATCH", fmt.Sprintf("/entries/%v", party), map[string]any{"title": fmt.Sprintf("party ^%v", lands)})
		sync = json(t, "GET", "/sync", nil).Obj()
		Equal(t, sortedNums(pick(depsOf(sync, party), func(d map[string]any) any { return d["after_id"] })), sortedNums([]any{lands, ps5}))

		// Removed; deleting an entry takes its dependencies away.
		json(t, "DELETE", fmt.Sprintf("/entries/%v/after/%v", party, lands), nil)
		json(t, "DELETE", fmt.Sprintf("/entries/%v", ps5), nil)
		sync = json(t, "GET", "/sync", nil).Obj()
		Equal(t, depsOf(sync, party), []any{map[string]any{"entry_id": party, "after_id": ps5}}) // ps5 in the trash: still there
		Equal(t, Find(sync["entries"], "id", ps5) != nil, false)                                 // but the app does not have it: party is no longer waiting
	})

	t.Run("!eventually: set from the text, from the date menu, removed by a date", func(t *testing.T) {
		id := json(t, "POST", "/entries", map[string]any{"text": "visit the warehouse !eventually"}).Num("id")
		get := func() map[string]any { return json(t, "GET", fmt.Sprintf("/entries/%v", id), nil).Obj() }
		e := get()
		Equal(t, []any{e["eventually"], e["due"], e["title"]}, []any{1, nil, "visit the warehouse"})
		json(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"due": "fri"})
		e = get()
		Equal(t, e["eventually"], 0)
		due, _ := e["due"].(string)
		Match(t, due, `^\d{4}-`)
		json(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"eventually": true})
		e = get()
		Equal(t, []any{e["eventually"], e["due"]}, []any{1, nil})
		logs := list(e["logs"])
		last := ""
		if len(logs) > 0 {
			last, _ = obj(logs[len(logs)-1])["text"].(string)
		}
		Match(t, last, `→ eventually`)
		json(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"due": nil}) // "No due date": no longer eventually either
		Equal(t, get()["eventually"], 0)
		json(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"due": "!primaopoi"})
		Equal(t, get()["eventually"], 1)
	})

	t.Run("dependencies replaced at once: moved under another entry, or waiting for nothing", func(t *testing.T) {
		a := add(t, "first")
		b := add(t, "second")
		c := add(t, fmt.Sprintf("third ^%v", a))
		deps := func() []any {
			return pick(depsOf(json(t, "GET", "/sync", nil).Obj(), c), func(d map[string]any) any { return d["after_id"] })
		}
		Equal(t, json(t, "PUT", fmt.Sprintf("/entries/%v/after", c), map[string]any{"after_ids": []any{b}}).Status, 204)
		Equal(t, deps(), []any{b})
		Equal(t, json(t, "PUT", fmt.Sprintf("/entries/%v/after", b), map[string]any{"after_ids": []any{c}}).Status, 400) // loop: nothing changes
		Equal(t, depsOf(json(t, "GET", "/sync", nil).Obj(), b), []any{})
		json(t, "PUT", fmt.Sprintf("/entries/%v/after", c), map[string]any{"after_ids": []any{}})
		Equal(t, deps(), []any{})
	})

	t.Run("an entry can be created with its details (from a piece of a mail)", func(t *testing.T) {
		notes := "> the board arrives on Monday\n\nFrom the mail: [[mail:7]]"
		id := json(t, "POST", "/entries", map[string]any{"text": "check the board", "kind": "note", "notes": notes}).Num("id")
		e := json(t, "GET", fmt.Sprintf("/entries/%v", id), nil).Obj()
		Equal(t, e["kind"], "note")
		Equal(t, e["notes"], notes)
		links := Pluck(json(t, "GET", "/backlinks/mail/7", nil).Body, "id")
		found := false
		for _, l := range links {
			found = found || l == id
		}
		True(t, found, "the note is among the mail's backlinks")
	})

	t.Run("journal notes can be archived and brought back; only notes", func(t *testing.T) {
		note := json(t, "POST", "/entries", map[string]any{"text": "the bench needs the new fuse", "kind": "note"}).Num("id")
		todo := json(t, "POST", "/entries", map[string]any{"text": "order fuses"}).Num("id")
		Equal(t, json(t, "PATCH", fmt.Sprintf("/entries/%v", note), map[string]any{"archived": true}).Status, 204)
		e := json(t, "GET", fmt.Sprintf("/entries/%v", note), nil).Obj()
		True(t, e["archived_at"] != nil && e["archived_at"] != "", "archived_at set")
		// Still in the data (the Journal hides it), not in the trash.
		True(t, some(json(t, "GET", "/sync", nil).Get("entries"), func(x map[string]any) bool {
			s, _ := x["archived_at"].(string)
			return x["id"] == note && s != ""
		}), "still in the sync, archived")
		Equal(t, json(t, "PATCH", fmt.Sprintf("/entries/%v", todo), map[string]any{"archived": true}).Status, 400)
		Equal(t, json(t, "PATCH", fmt.Sprintf("/entries/%v", note), map[string]any{"archived": false}).Status, 204)
		e = json(t, "GET", fmt.Sprintf("/entries/%v", note), nil).Obj()
		Equal(t, e["archived_at"], nil)
		// Becoming a todo removes the archiving.
		json(t, "PATCH", fmt.Sprintf("/entries/%v", note), map[string]any{"archived": true})
		json(t, "PATCH", fmt.Sprintf("/entries/%v", note), map[string]any{"kind": "todo"})
		Equal(t, json(t, "GET", fmt.Sprintf("/entries/%v", note), nil).Get("archived_at"), nil)
	})
}
