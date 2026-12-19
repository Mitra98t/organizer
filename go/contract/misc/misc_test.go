package misc

// Contract: contacts, feedback, the tour, usage, backup and restore, connected folders (the server's side: the
// computer's side is in folders_test.go), PDFs of link documents downloaded by the server. (test/contract-misc.test.js;
// its last test, the bots' approvals and scheduled tasks, was Node's only: the Go server has personal agents instead,
// tested in go/internal/agents.)

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	. "organizer/contract"
)

var contactKeys = []string{"company", "created_at", "created_by", "deleted_at", "deleted_by", "email", "hue", "id", "name", "notes", "phone", "role",
	"shared_all", "timeslot", "updated_at"}

func TestMisc(t *testing.T) {
	t.Parallel()
	// A small local site for the PDFs of link documents.
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sheet.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF-1.4 the datasheet"))
		case "/login":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html>please log in</html>"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer site.Close()
	// REMOTE_ALLOW_LAN: the local site is on 127.0.0.1, refused otherwise.
	srv := Start(t, Opts{Env: map[string]string{"REMOTE_ALLOW_LAN": "1"}})
	anna := srv.AddUser(t, "anna")
	me := srv.User["id"].(float64)
	sync := func(t *testing.T, cookie string) Res {
		t.Helper()
		if cookie == "" {
			cookie = srv.Cookie
		}
		return srv.JSON(t, "GET", "/sync", nil, Cookie(cookie))
	}
	asAnna := Cookie(anna.Cookie)

	t.Run("contacts: created, changed, coloured, deleted; email checked; private to who creates them", func(t *testing.T) {
		made := srv.JSON(t, "POST", "/contacts", map[string]any{"name": "Paolo Rossi", "email": "paolo@example.com", "phone": "+39 000 000",
			"company": "Example Srl", "role": "buyer", "timeslot": "mornings", "notes": "prefers mail"})
		HasKeys(t, made.Body, []string{"id"})
		id := made.Num("id")
		c := Find(sync(t, "").Get("contacts"), "id", id)
		HasKeys(t, c, contactKeys, "contacts[]")
		Equal(t, []any{c["name"], c["email"], c["phone"], c["company"], c["role"], c["timeslot"], c["notes"], c["hue"], c["shared_all"], c["created_by"]},
			[]any{"Paolo Rossi", "paolo@example.com", "+39 000 000", "Example Srl", "buyer", "mornings", "prefers mail", nil, 0, me})
		True(t, IsISO(c["created_at"]), "created_at")
		True(t, Find(sync(t, anna.Cookie).Get("contacts"), "id", id) == nil, "anna does not see it")

		IsError(t, srv.JSON(t, "POST", "/contacts", map[string]any{"phone": "123"}), 400, "A name or an email is needed")
		IsError(t, srv.JSON(t, "POST", "/contacts", map[string]any{"email": "not an email"}), 400, "Invalid email")
		True(t, srv.JSON(t, "POST", "/contacts", map[string]any{"email": "only@example.com"}).Num("id") > 0, "only an email")

		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/contacts/%v", id), map[string]any{"role": "head of purchasing", "hue": 120}).Status, 204)
		c = Find(sync(t, "").Get("contacts"), "id", id)
		Equal(t, []any{c["role"], c["hue"], c["name"]}, []any{"head of purchasing", 120, "Paolo Rossi"})
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/contacts/%v", id), map[string]any{"hue": 360}), 400, "Invalid colour")
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/contacts/%v", id), map[string]any{"name": "x"}, asAnna), 404, "Contact not found")

		// >name in a mail becomes the contact's email.
		mail := srv.JSON(t, "POST", "/entries", map[string]any{"text": "m: about the order >Paolo"}).Num("id")
		Equal(t, srv.JSON(t, "GET", fmt.Sprintf("/entries/%v", mail), nil).Get("contact"), "paolo@example.com")
		// The contact's backlinks: the mails to their address.
		Equal(t, Pluck(srv.JSON(t, "GET", fmt.Sprintf("/backlinks/contatto/%v", id), nil).Body, "id"), []any{mail})

		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/contacts/%v", id), nil).Status, 204)
		True(t, Find(sync(t, "").Get("contacts"), "id", id) == nil, "deleted")
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/contacts/%v", id), nil), 404, "Contact not found")
		True(t, Find(srv.JSON(t, "GET", "/trash", nil).Get("contacts"), "id", id) != nil, "in the trash")
	})

	t.Run("feedback: sent by anyone with screenshots, seen by whoever runs the instance", func(t *testing.T) {
		sent := srv.JSON(t, "POST", "/feedback", map[string]any{"text": "the bell does not ring", "page": "#/agenda", "version": "0.0.0-test",
			"client": "test-browser"}, asAnna)
		HasKeys(t, sent.Body, []string{"id"})
		sid := sent.Num("id")
		IsError(t, srv.JSON(t, "POST", "/feedback", map[string]any{"text": " "}, asAnna), 400, "Write what happened")
		png, _ := hex.DecodeString("89504e470d0a1a0a0000000d49484452")
		file := srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=bell.png", sid), nil, asAnna, Raw(png, "image/png"))
		HasKeys(t, file.Body, []string{"id"})
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=x.txt", sid), nil, asAnna, Raw("x", "text/plain")), 400,
			"Images only (PNG, JPEG, GIF, WebP)")
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=y.png", sid), nil, Raw(png, "image/png")), 403,
			"You cannot add files to this feedback")
		// At most 6 images per feedback.
		for i := 2; i <= 6; i++ {
			srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=more-%d.png", sid, i), nil, asAnna, Raw(png, "image/png"))
		}
		IsError(t, srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=seventh.png", sid), nil, asAnna, Raw(png, "image/png")), 400, "At most 6 images")

		Equal(t, sync(t, "").Get("feedbackOpen"), 1)
		f := Find(srv.JSON(t, "GET", "/feedback", nil).Body, "id", sid)
		HasKeys(t, f, []string{"client", "created_at", "files", "id", "page", "resolved_at", "status", "text", "user_id", "user_name", "username",
			"version", "workspace_id"}, "feedback[]")
		Equal(t, []any{f["text"], f["page"], f["version"], f["client"], f["status"], f["username"], f["user_id"]},
			[]any{"the bell does not ring", "#/agenda", "0.0.0-test", "test-browser", "open", "anna", anna.ID})
		files, _ := f["files"].([]any)
		Equal(t, len(files), 6)
		if len(files) > 0 {
			f0 := files[0].(map[string]any)
			Equal(t, []any{f0["id"], f0["name"], f0["mime"], f0["size"]}, []any{file.Num("id"), "bell.png", "image/png", len(png)})
		}
		for _, x := range files {
			HasKeys(t, x, []string{"id", "mime", "name", "size"}, "feedback files[]")
		}
		img := srv.JSON(t, "GET", fmt.Sprintf("/feedback/files/%v", file.Num("id")), nil, asAnna) // its author sees it too
		Equal(t, img.Header.Get("Content-Type"), "image/png")
		True(t, bytes.Equal(img.Bytes, png), "the image's bytes")
		IsError(t, srv.JSON(t, "GET", "/feedback", nil, asAnna), 403, "Only whoever runs the instance sees feedback")

		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/feedback/%v", sid), map[string]any{"status": "done"}).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/feedback", nil).Body, []any{})
		done := Find(srv.JSON(t, "GET", "/feedback?status=all", nil).Body, "id", sid)
		Equal(t, done["status"], "done")
		True(t, IsISO(done["resolved_at"]), "resolved_at")
		IsError(t, srv.JSON(t, "PATCH", "/feedback/999999", map[string]any{"status": "done"}), 404, "Feedback not found")
	})

	t.Run(`tour: "later" is remembered; the demo workspace made, then deleted`, func(t *testing.T) {
		Equal(t, sync(t, anna.Cookie).Get("onboarded"), false)
		Equal(t, srv.JSON(t, "POST", "/tour/seen", nil, asAnna).Status, 204)
		Equal(t, sync(t, anna.Cookie).Get("onboarded"), true)

		start := srv.JSON(t, "POST", "/tour/start", nil)
		HasKeys(t, start.Body, []string{"ids", "workspace_id"}, "tour start")
		HasKeys(t, start.Get("ids"), []string{"entry", "model", "pdf", "thread"}, "tour ids")
		for k, v := range start.Obj("ids") {
			_, isNum := v.(float64)
			True(t, isNum, "ids.", k, " is a number")
		}
		wsID := start.Num("workspace_id")
		s := sync(t, "")
		Equal(t, s.Get("tourWs"), wsID)
		w := Find(s.Get("workspaces"), "id", wsID)
		True(t, w != nil && w["tour"] == 1.0, "the tour's workspace is listed as such")
		// Again: the same workspace.
		Equal(t, srv.JSON(t, "POST", "/tour/start", nil).Get("workspace_id"), wsID)
		Equal(t, srv.JSON(t, "POST", "/tour/end", map[string]any{"delete": true}).Status, 204)
		after := sync(t, "")
		Equal(t, after.Get("tourWs"), nil)
		True(t, Find(after.Get("workspaces"), "id", wsID) == nil, "the tour's workspace is gone")
	})

	t.Run("usage: the app says which section was opened", func(t *testing.T) {
		Equal(t, srv.JSON(t, "POST", "/usage", map[string]any{"page": "magazzino"}).Status, 204)
		IsError(t, srv.JSON(t, "POST", "/usage", map[string]any{"page": "Not/A/Page"}), 400, "Invalid page")
		mine := Find(srv.JSON(t, "GET", "/admin/usage?days=1", nil).Get("users"), "id", me)
		ok := false
		for _, a := range Path(mine, "areas").([]any) {
			m := a.(map[string]any)
			ok = ok || (m["area"] == "magazzino" && m["views"].(float64) >= 1)
		}
		True(t, ok, "magazzino viewed")
	})

	t.Run("backup and restore: the workspace's database downloaded, and put back", func(t *testing.T) {
		keep := srv.JSON(t, "POST", "/entries", map[string]any{"text": "in the backup"}).Num("id")
		r := srv.JSON(t, "GET", "/admin/backup", nil)
		Equal(t, r.Status, 200)
		Equal(t, r.Header.Get("Content-Type"), "application/octet-stream")
		Match(t, r.Header.Get("Content-Disposition"), `^attachment; filename="organizer-\d{4}-\d{2}-\d{2}-\d{2}-\d{2}\.db"$`)
		db := r.Bytes
		True(t, len(db) >= 16 && string(db[:16]) == "SQLite format 3\x00", "an SQLite database")

		lost := srv.JSON(t, "POST", "/entries", map[string]any{"text": "after the backup"}).Num("id")
		IsError(t, srv.JSON(t, "POST", "/admin/restore", nil, Raw("not a database at all, really", "application/octet-stream")), 400,
			"The file is not an SQLite database")
		IsError(t, srv.JSON(t, "POST", "/admin/restore", nil, asAnna, Raw(db, "")), 403, "Workspace admins only")
		restored := srv.JSON(t, "POST", "/admin/restore", nil, Raw(db, ""))
		Equal(t, restored.Status, 200)
		HasKeys(t, restored.Body, []string{"missing", "safetyCopy", "users"}, "restore")
		Equal(t, restored.Get("users"), 2)   // the workspace's members
		Equal(t, restored.Get("missing"), 0) // no document without its file
		Match(t, restored.Str("safetyCopy"), `^pre-restore-ws\d+-.+\.db$`)
		ids := Pluck(sync(t, "").Get("entries"), "id")
		has := func(id float64) bool {
			for _, x := range ids {
				if x == id {
					return true
				}
			}
			return false
		}
		True(t, has(keep) && !has(lost), "the entries of the backup, not those after it")
		// The sessions are not in the backup: still logged in, both.
		Equal(t, srv.JSON(t, "GET", "/sync", nil, asAnna).Status, 200)
	})

	t.Run("connected folders, the server's side: registered by the computer, renamed, shared, offline, disconnected", func(t *testing.T) {
		token := srv.Token(t, "lab-pc", "", nil)
		made := srv.JSON(t, "POST", "/folders", map[string]any{"name": "Archive", "host": "lab-pc", "write": true}, Token(token))
		Equal(t, Keys(made.Body), []string{"id", "name"})
		id := made.Num("id")
		// The same name again from the same computer: the same folder (it comes back with its links); from another: 409.
		Equal(t, srv.JSON(t, "POST", "/folders", map[string]any{"name": "archive", "host": "lab-pc", "write": false}, Token(token)).Get("id"), id)
		IsError(t, srv.JSON(t, "POST", "/folders", map[string]any{"name": "Archive", "host": "other-pc"}, Token(token)), 409,
			"You already have a folder with this name, on lab-pc: choose another name")

		list := srv.JSON(t, "GET", "/folders", nil).List()
		var rows []any
		for _, x := range list {
			f := x.(map[string]any)
			rows = append(rows, []any{f["id"], f["name"], f["host"], f["can_write"], f["online"], f["created_by"]})
			HasKeys(t, f, []string{"can_write", "created_at", "created_by", "host", "id", "name", "online", "shared_all"}, "folders[]")
		}
		Equal(t, rows, []any{[]any{id, "archive", "lab-pc", 0, false, me}})
		// Not connected now: 409 with the reason.
		IsError(t, srv.JSON(t, "GET", fmt.Sprintf("/folders/%v/ls?path=", id), nil), 409, "The folder is not connected now: lab-pc must be on, with the Organizer desktop app or org running")

		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/folders/%v", id), map[string]any{"name": "Lab archive"}).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/folders", nil).Get(0, "name"), "Lab archive")
		other := srv.JSON(t, "POST", "/folders", map[string]any{"name": "Scans", "host": "lab-pc"}, Token(token)).Num("id")
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/folders/%v", other), map[string]any{"name": "lab ARCHIVE"}), 409, "You already have a folder with this name")

		// Private until shared; only whoever connected it renames, shares, disconnects.
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/folders/%v", id), map[string]any{"name": "x"}, asAnna), 404, "Folder not found")
		Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/folder/%v", id), map[string]any{"users": []any{anna.ID}}).Status, 204)
		Equal(t, Pluck(srv.JSON(t, "GET", "/folders", nil, asAnna).Body, "id"), []any{id})
		IsError(t, srv.JSON(t, "PATCH", fmt.Sprintf("/folders/%v", id), map[string]any{"name": "x"}, asAnna), 403, "Only whoever connected the folder can do this")
		Equal(t, srv.JSON(t, "DELETE", fmt.Sprintf("/folders/%v", id), nil).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/folders", nil, asAnna).Body, []any{})
		IsError(t, srv.JSON(t, "DELETE", fmt.Sprintf("/folders/%v", id), nil), 404, "Folder not found")
	})

	t.Run("link documents: the PDF downloaded by the server; a page instead of a PDF refused", func(t *testing.T) {
		item := srv.JSON(t, "POST", "/items", map[string]any{"code": "RMT-001"}).Num("id")
		pdf := srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs", item), map[string]any{"url": site.URL + "/sheet.pdf", "kind": "datasheet"}).Num("id")
		r := srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/remote", pdf), nil)
		Equal(t, r.Status, 200)
		Equal(t, r.Header.Get("Content-Type"), "application/pdf")
		Equal(t, r.Text(), "%PDF-1.4 the datasheet")
		page := srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs", item), map[string]any{"url": site.URL + "/login", "kind": "datasheet"}).Num("id")
		IsError(t, srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/remote", page), nil), 415,
			"The link does not return a PDF (the site may show a page or an anti-bot protection)")
		file := srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?name=a.bin", item), nil, Raw("x", "")).Num("id")
		IsError(t, srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/remote", file), nil), 404, "Document not found") // not a link
	})
}
