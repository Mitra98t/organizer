package entries

// Contract: visibility between people (everything private to whoever creates it, admins included, except inventory
// and documents), sharing (+person, +all, PUT /api/shares), permissions per area (the 403 answers and their texts),
// the trash. (test/contract-sharing.test.js)

import (
	"fmt"
	"testing"

	. "organizer/contract"
)

func TestSharing(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")   // member
	marco := srv.AddUser(t, "marco") // member, restricted in the permissions test
	me := srv.User["id"].(float64)

	// sync is what who sees (default fede).
	sync := func(t *testing.T, who ...Person) map[string]any {
		t.Helper()
		cookie := srv.Cookie
		if len(who) > 0 {
			cookie = who[0].Cookie
		}
		return srv.JSON(t, "GET", "/sync", nil, Cookie(cookie)).Obj()
	}
	// ok asserts a success and gives the body as an object.
	ok := func(t *testing.T, r Res, what ...string) map[string]any {
		t.Helper()
		name := "request"
		if len(what) > 0 {
			name = what[0]
		}
		if r.Status >= 300 {
			t.Errorf("%s: %d %s", name, r.Status, r.Bytes)
		}
		return r.Obj()
	}
	has := func(l any, key string, v any) bool { return Find(l, key, v) != nil }

	t.Run("private by default: what anna creates is not seen by the admin; inventory and documents are everyone's", func(t *testing.T) {
		as := Cookie(anna.Cookie)
		entry := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "my own todo @secret #PRV-001"}, as))["id"]
		note := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "n: my diary"}, as))["id"]
		mail := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "m: to my supplier >sup@example.com"}, as))["id"]
		contact := ok(t, srv.JSON(t, "POST", "/contacts", map[string]any{"name": "My supplier", "email": "sup@example.com"}, as))["id"]
		item := Find(sync(t, anna)["items"], "code", "PRV-001")["id"]
		doc := ok(t, srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?name=a.txt", item), nil, as, Raw("hello", "text/plain")))["id"]
		dnote := ok(t, srv.JSON(t, "POST", fmt.Sprintf("/docs/%v/notes", doc), map[string]any{"text": "my remark"}, as))["id"]

		s := sync(t) // fede, admin of the workspace
		True(t, !some(s["entries"], func(e map[string]any) bool { return e["id"] == entry || e["id"] == note || e["id"] == mail }), "anna's entries are hers")
		True(t, !has(s["projects"], "tag", "secret"), "anna's project is hers")
		True(t, !has(s["contacts"], "id", contact), "anna's contact is hers")
		True(t, !has(s["docNotes"], "id", dnote), "anna's note is hers")
		True(t, !has(s["mailThreads"], "created_by", anna.ID), "anna's conversations are hers")
		True(t, has(s["items"], "id", item) && has(s["docs"], "id", doc), "the inventory and the documents are everyone's")
		// Asked directly: not found (it is not said that it exists).
		IsError(t, srv.JSON(t, "GET", fmt.Sprintf("/entries/%v", entry), nil), 404, "Entry not found")
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/contacts/%v", contact), map[string]any{"name": "x"}), 404, "Contact not found")
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/doc-notes/%v", dnote), map[string]any{"text": "x"}), 404, "Note not found")
		proj := Find(sync(t, anna)["projects"], "tag", "secret")["id"]
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/projects/%v", proj), map[string]any{"name": "x"}), 404, "Project not found")
		// Using her project's @tag: refused, with the reason.
		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "mine too @secret"}), 403, "@secret is another user's project, not shared with you")
		// The admin cannot share it either.
		IsError(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/entry/%v", entry), map[string]any{"users": []any{me}}), 403, "Only its creator decides who to share it with")
	})

	t.Run(`sharing: +person and +all in the text, the "Visible to" list replaced by its creator, notifications`, func(t *testing.T) {
		as := Cookie(anna.Cookie)
		entry := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "shared todo +fede"}, as))["id"]
		True(t, has(sync(t)["entries"], "id", entry), "fede sees it")
		all := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "for everyone +all"}, as))["id"]
		True(t, some(sync(t, marco)["entries"], func(e map[string]any) bool { return e["id"] == all && e["shared_all"] == 1.0 }), "marco sees +all")

		// PUT /api/shares/:kind/:id: the whole list, by the creator; 204.
		contact := ok(t, srv.JSON(t, "POST", "/contacts", map[string]any{"name": "Lab supplier"}, as))["id"]
		project := ok(t, srv.JSON(t, "POST", "/projects", map[string]any{"name": "Lab move"}, as))["id"]
		item := ok(t, srv.JSON(t, "POST", "/items", map[string]any{"code": "SHR-001"}, as))["id"]
		doc := ok(t, srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?name=a.txt", item), nil, as, Raw("x", "text/plain")))["id"]
		dnote := ok(t, srv.JSON(t, "POST", fmt.Sprintf("/docs/%v/notes", doc), map[string]any{"text": "remark"}, as))["id"]
		for _, kv := range [][2]any{{"contact", contact}, {"project", project}, {"docnote", dnote}, {"entry", entry}} {
			Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/%v/%v", kv[0], kv[1]), map[string]any{"users": []any{marco.ID}}, as).Status, 204, kv[0])
		}
		s := sync(t, marco)
		True(t, has(s["contacts"], "id", contact) && has(s["projects"], "id", project) && has(s["docNotes"], "id", dnote), "marco sees the contact, the project, the note")
		True(t, has(s["entries"], "id", entry), "marco sees the entry")
		True(t, some(s["shares"], func(x map[string]any) bool {
			return x["kind"] == "project" && x["obj_id"] == project && x["user_id"] == marco.ID
		}), "the project's share is listed")
		// Replaced: fede is no longer in the entry's list, marco is.
		True(t, !has(sync(t)["entries"], "id", entry), "fede no longer sees it")
		// Who is added is told (not who already was).
		n := srv.JSON(t, "GET", "/notifications", nil, Cookie(marco.Cookie)).Body
		True(t, some(n, func(x map[string]any) bool {
			return x["title"] == "anna shared a project with you" && x["url"] == fmt.Sprintf("#/p/%v", project)
		}), "told of the project")
		True(t, some(n, func(x map[string]any) bool {
			return x["title"] == "anna shared a contact with you" && x["url"] == fmt.Sprintf("#/contatti/%v", contact)
		}), "told of the contact")
		// "all": everyone; then nobody again.
		srv.JSON(t, "PUT", fmt.Sprintf("/shares/contact/%v", contact), map[string]any{"users": []any{}, "all": true}, as)
		Equal(t, Find(sync(t)["contacts"], "id", contact)["shared_all"], 1)
		srv.JSON(t, "PUT", fmt.Sprintf("/shares/contact/%v", contact), map[string]any{"users": []any{}, "all": false}, as)
		True(t, !has(sync(t)["contacts"], "id", contact), "fede no longer sees the contact")
		True(t, !has(sync(t, marco)["contacts"], "id", contact), "marco no longer sees the contact")

		IsError(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/project/%v", project), map[string]any{"users": []any{me}}, Cookie(marco.Cookie)), 403, "Only its creator decides who to share it with")
		IsError(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/widget/%v", project), map[string]any{"users": []any{}}, as), 404, "Unknown kind")
		IsError(t, srv.JSON(t, "PUT", "/shares/project/999999", map[string]any{"users": []any{}}, as), 404, "Not found")
		// Adding with +person in the title of someone else's entry: only its creator shares.
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", entry), map[string]any{"title": "shared todo +fede"}, Cookie(marco.Cookie)), 403, "Only the entry's creator decides who to share it with")
	})

	t.Run("who else sees an entry: its assignee, and whoever sees the entry above a subtask", func(t *testing.T) {
		parent := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "prepare the fair ++anna"}))["id"]
		sub := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "print the posters", "parent_id": parent}))["id"]
		s := sync(t, anna)
		True(t, some(s["entries"], func(e map[string]any) bool { return e["id"] == parent && e["assignee_id"] == anna.ID }), "anna sees what is assigned to her")
		True(t, has(s["entries"], "id", sub), "anna sees the subtask")
		True(t, !some(sync(t, marco)["entries"], func(e map[string]any) bool { return e["id"] == parent || e["id"] == sub }), "marco sees neither")
		// Assigned from the menu (assignee_id): the new assignee sees it.
		solo := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "water the plants"}))["id"]
		srv.JSON(t, "PATCH", fmt.Sprintf("/entries/%v", solo), map[string]any{"assignee_id": marco.ID})
		True(t, has(sync(t, marco)["entries"], "id", solo), "marco sees what is assigned to him")
	})

	t.Run("permissions per area: reading and writing refused with the reason, dependencies raised, quiet text for #CODE", func(t *testing.T) {
		as := Cookie(marco.Cookie)
		// marco: no mail, no chat, contacts read only, projects and inventory read only.
		set := ok(t, srv.JSON(t, "PATCH", fmt.Sprintf("/admin/users/%v", marco.ID), map[string]any{"perms": map[string]any{"mail": "none", "chat": "none", "contatti": "read", "progetti": "read", "magazzino": "read", "documenti": "none"}}))
		Equal(t, set["perms"], map[string]any{"voci": "write", "mail": "none", "progetti": "read", "magazzino": "read", "documenti": "none", "contatti": "read", "chat": "none", "canali": "none", "agenti": "none", "bot": "none"})
		// A dependency is raised: writing todos needs reading projects and inventory.
		raised := ok(t, srv.JSON(t, "PATCH", fmt.Sprintf("/admin/users/%v", anna.ID), map[string]any{"perms": map[string]any{"progetti": "none", "magazzino": "none"}}))
		Equal(t, []any{Path(raised, "perms", "voci"), Path(raised, "perms", "progetti"), Path(raised, "perms", "magazzino")}, []any{"write", "read", "read"})
		srv.JSON(t, "PATCH", fmt.Sprintf("/admin/users/%v", anna.ID), map[string]any{"perms": nil})

		IsError(t, srv.JSON(t, "POST", "/contacts", map[string]any{"name": "x"}, as), 403, "You are not allowed to change the Contacts area in this workspace")
		IsError(t, srv.JSON(t, "POST", "/contacts", map[string]any{"name": "x"}, as, Lang("it")), 403, "Non hai il permesso di modificare l'area Contatti in questo workspace")
		IsError(t, srv.JSON(t, "GET", "/chat", nil, as), 403, "You are not allowed to see the Chat area in this workspace")
		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "m: offer >a@example.com"}, as), 403, "You are not allowed to change the Mail area in this workspace")
		IsError(t, srv.JSON(t, "POST", "/items", map[string]any{"code": "PRM-001"}, as), 403, "You are not allowed to change the Inventory area in this workspace")
		IsError(t, srv.JSON(t, "POST", "/projects", map[string]any{"name": "Mine"}, as), 403, "You are not allowed to change the Projects area in this workspace")
		IsError(t, srv.JSON(t, "GET", "/folders", nil, as), 403, "You are not allowed to see the Documents area in this workspace")
		// The trash: the areas he cannot read come empty.
		trash := srv.JSON(t, "GET", "/trash", nil, as).Obj()
		Equal(t, []any{trash["threads"], trash["docs"], trash["docNotes"]}, []any{[]any{}, []any{}, []any{}})
		// @new needs to write projects; #NEW without inventory writes stays text (the entry is made).
		IsError(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "plan @newplan"}, as), 403, "Project @newplan does not exist and you are not allowed to create projects")
		e := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "order #PRM-999 soon"}, as))["id"]
		got := srv.JSON(t, "GET", fmt.Sprintf("/entries/%v", e), nil, as).Obj()
		Equal(t, []any{got["title"], got["items"]}, []any{"order #PRM-999 soon", []any{}})
		True(t, !has(sync(t)["items"], "code", "PRM-999"), "no item made")
		// Admin routes.
		IsError(t, srv.JSON(t, "GET", "/admin/invites", nil, as), 403, "Workspace admins only")
		IsError(t, srv.JSON(t, "DELETE", "/trash", nil, as), 403, "Workspace admins only")
		IsError(t, srv.JSON(t, "GET", "/admin/backup", nil, as), 403, "Workspace admins only")
		srv.JSON(t, "PATCH", fmt.Sprintf("/admin/users/%v", marco.ID), map[string]any{"perms": nil})
	})

	t.Run("trash: listed per person, restored, deleted for good by creator/deleter/admin, emptied by an admin", func(t *testing.T) {
		as := Cookie(anna.Cookie)
		tr := srv.JSON(t, "GET", "/trash", nil, as)
		HasKeys(t, tr.Body, []string{"contacts", "days", "docNotes", "docs", "entries", "items", "projects", "threads"}, "trash")
		Equal(t, tr.Get("days"), 30)

		entry := ok(t, srv.JSON(t, "POST", "/entries", map[string]any{"text": "to throw away +marco"}, as))["id"]
		contact := ok(t, srv.JSON(t, "POST", "/contacts", map[string]any{"name": "Old supplier"}, as))["id"]
		project := ok(t, srv.JSON(t, "POST", "/projects", map[string]any{"name": "Old project"}, as))["id"]
		srv.JSON(t, "DELETE", fmt.Sprintf("/entries/%v", entry), nil, as)
		srv.JSON(t, "DELETE", fmt.Sprintf("/contacts/%v", contact), nil, as)
		srv.JSON(t, "DELETE", fmt.Sprintf("/projects/%v", project), nil, as)
		mine := srv.JSON(t, "GET", "/trash", nil, as).Obj()
		e := Find(mine["entries"], "id", entry)
		True(t, IsISO(e["deleted_at"]), "deleted_at is an instant")
		Equal(t, e["deleted_by"], anna.ID)
		True(t, has(mine["contacts"], "id", contact) && has(mine["projects"], "id", project), "the contact and the project are in her trash")
		n, _ := sync(t, anna)["trashCount"].(float64)
		True(t, n >= 3, "trashCount >= 3")
		// Private in the trash too.
		theirs := srv.JSON(t, "GET", "/trash", nil).Obj()
		True(t, !has(theirs["entries"], "id", entry) && !has(theirs["contacts"], "id", contact), "not in fede's trash")

		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/trash/contact/%v/restore", contact), nil, as).Status, 204)
		True(t, has(sync(t, anna)["contacts"], "id", contact), "restored")
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/trash/contact/%v/restore", contact), nil, as), 404, "Item not found in the trash")
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/trash/widget/%v/restore", contact), nil, as), 404, "Unknown kind")

		// marco sees the entry (shared) but neither created nor deleted it: he cannot delete it for good.
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/trash/entry/%v", entry), nil, Cookie(marco.Cookie)), 403, "Only whoever created or deleted it (or an admin) can delete it for good")
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/trash/entry/%v", entry), nil, as).Status, 204)
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/trash/entry/%v/restore", entry), nil, as), 404, "Item not found in the trash")

		// Emptied by an admin: everyone's trash.
		Equal(t, srv.JSON(t, "DELETE", "/trash", nil).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/trash", nil, as).Get("projects"), []any{})
		Equal(t, sync(t, anna)["trashCount"], 0)
	})
}
