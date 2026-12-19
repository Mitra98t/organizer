package cli

// test/cli.test.js: tokens, entries, documents, Thunderbird, sharing, notifications, the tour, chat, feedback,
// permissions, app icons, export and import, mail from the CLI. Each `org …` of the JS is written here as the
// requests that command sent (cli/lib/cmd-*.js), named in a comment.

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	. "organizer/contract"
)

func TestCLI(t *testing.T) {
	t.Parallel()
	x := &env{srv: Start(t, Opts{NoSetup: true})}
	if r := x.call(t, "POST", "/setup", map[string]any{"username": "fede", "password": PASSWORD}); r.Status != 200 {
		t.Fatalf("setup: %d %s", r.Status, r.Bytes)
	}
	for _, s := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"login with password: token saved, only for me", x.login1},
		{"entries: quick bar syntax, due dates, done", x.entries},
		{"documents: upload, rename, download", x.documents},
		{"thunderbird: thread, sent, reply, history, links, archive", x.thunderbird},
		{"private by default: +person, ++person, +all for entries, projects, contacts, notes", x.private},
		{"quoted links: archived, not shared, deleted", x.quotedLinks},
		{"notifications: assigned, shared, mentioned, chat (muted too)", x.notifications},
		{"Organizer tour: test workspace with fake content, then deleted", x.tour},
		{"entries created offline: no duplicates if the send is repeated, todo already done", x.offline},
		{"chat with channels: members, read only, permission to manage them", x.channels},
		{"feedback: text and screenshots, seen by whoever runs the instance, export", x.feedback},
		{"tokens: no CSRF with Bearer, workspace per request, revocation", x.tokens},
		{"chat: write, read, unread, only one's own messages", x.chat},
		{"links: mail backlinks (to send / sent) and resolved mail text", x.links},
		{"sent mails awaiting reply and added document kinds", x.awaiting},
		{"contact colour: hue 0..359 or automatic", x.contactColour},
		{"alternative codes: unique, #ALTERNATIVE leads to the item, promotion to main", x.aliases},
		{".json files: uploaded as documents and as attachments, not as links", x.jsonFiles},
		{"permissions per area: filtered data, blocked writes, dependencies respected", x.perms},
		{"app icons: SVG, PNG at the right sizes, manifest with the chosen icon", x.appIcons},
		{"export and import one's own data: inventory with files, entries, links, mail, into another workspace", x.exportImport},
		{"documents moved and copied, topic into another workspace, workspace per account, Open in Thunderbird", x.moveCopy},
		{"thunderbird: mails read in Organizer are marked read in Thunderbird (and unread again)", x.reads},
		{"thunderbird: a reply loaded afterwards (first load) closes the wait of the mails sent before it", x.lateReply},
		{"answers compressed with gzip when the client accepts it (sync, scripts), plain otherwise", x.gzip},
		{"mail from the CLI: conversations, reading one, preparing the reply with its text", x.mailCLI},
	} {
		t.Run(s.name, s.run)
	}
}

func (x *env) login1(t *testing.T) {
	// org login URL -u fede --password-stdin
	x.login(t, "fede", PASSWORD)
	// (The CLI's "fede on …" line and its Italian "fede su …" are its own texts.) ORG_LANG=it: the server's errors
	// in Italian too (X-Lang). org whoami: /api/me; org show 999: /api/entries/999.
	Equal(t, x.apiOK(t, "GET", "/me", nil, Lang("it")).Get("user", "username"), "fede", "whoami")
	IsError(t, x.api(t, "GET", "/entries/999", nil, Lang("it")), 404, regexp.MustCompile(`non trovat`))
	Match(t, x.cfg.token, `^org_`, "the saved token")
	// (cli.json readable only by its user, 0600: the CLI's own file.)
	IsError(t, x.srv.JSON(t, "POST", "/auth/token", map[string]any{"username": "fede", "password": "sbagliata", "name": "cli test"}, NoCookie, Lang("en"), ua),
		401, "Wrong credentials")
}

func (x *env) entries(t *testing.T) {
	// org add 'flash fw #SCH-042 @rover' -d tomorrow --json
	id := x.apiOK(t, "POST", "/entries", map[string]any{"text": "flash fw #SCH-042 @rover !tomorrow", "today": today()}).Num("id")
	// org show ID --json
	e := x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", id), nil)
	Equal(t, e.Get("title"), "flash fw #SCH-042")
	Equal(t, Pluck(e.Get("projects"), "tag"), []any{"rover"})
	Equal(t, Pluck(e.Get("items"), "code"), []any{"SCH-042"})
	True(t, e.Str("due") != "", "a due date")

	// org due ID no
	x.apiOK(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"due": "no", "today": today()})
	// mv does not create projects (a typo must not invent one): org mv ID greenhouse finds no @greenhouse in /api/sync.
	True(t, Find(x.sync(t).Get("projects"), "tag", "greenhouse") == nil, "@greenhouse not found")
	// org proj add 'Greenhouse IoT' --tag greenhouse
	x.apiOK(t, "POST", "/projects", map[string]any{"name": "Greenhouse IoT", "tag": "greenhouse"})
	// org mv ID greenhouse: the other projects removed, the chosen one added.
	pid := num(Find(x.sync(t).Get("projects"), "tag", "greenhouse")["id"])
	for _, p := range x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", id), nil).List("projects") {
		if pp := num(p.(map[string]any)["id"]); pp != pid {
			x.apiOK(t, "DELETE", fmt.Sprintf("/entries/%v/projects/%v", id, pp), nil)
		}
	}
	x.apiOK(t, "POST", fmt.Sprintf("/entries/%v/projects", id), map[string]any{"project_id": pid})
	// org done ID
	x.apiOK(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"done": true})
	after := x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", id), nil)
	Equal(t, after.Get("due"), nil)
	Equal(t, Pluck(after.Get("projects"), "tag"), []any{"greenhouse"})
	True(t, after.Str("done_at") != "", "done")
	// org ls (open todos and mails) and org ls --done, from /api/sync.
	entries := x.sync(t).Get("entries")
	listed := func(done bool) bool {
		return some(entries, func(e map[string]any) bool {
			k := str(e["kind"])
			return (k == "todo" || k == "mail") && (e["done_at"] != nil) == done && e["archived_at"] == nil && strings.Contains(str(e["title"]), "flash fw")
		})
	}
	True(t, !listed(false), "not among the open ones")
	True(t, listed(true), "among the done ones")
}

func (x *env) documents(t *testing.T) {
	src := []byte{0, 1, 2, 3, 255}
	itemOf := func(code string) map[string]any { return Find(x.sync(t).Get("items"), "code", code) }
	// org doc up SCH-042 fw_1.1.bin -V 1.1 --json: the kind from the extension (.bin: firmware).
	up := func(itemID any, kind, name string, data []byte, ctype, version string) float64 {
		q := "kind=" + url.QueryEscape(kind) + "&name=" + url.QueryEscape(name)
		if version != "" {
			q += "&version=" + url.QueryEscape(version)
		}
		return x.apiOK(t, "POST", fmt.Sprintf("/items/%v/docs?%s", itemID, q), nil, Raw(data, ctype)).Num("id")
	}
	item := itemOf("SCH-042")
	id := up(item["id"], "firmware", "fw_1.1.bin", src, "application/octet-stream", "1.1")
	// org item show SCH-042 --json: the item and its documents from /api/sync.
	s := x.sync(t)
	item = Find(s.Get("items"), "code", "SCH-042")
	Equal(t, item["firmware"], "1.1")
	itemDocs := filter(s.Get("docs"), func(d map[string]any) bool { return d["item_id"] == item["id"] })
	// Status "being evaluated" (from the CLI as "evaluation"); an unknown status is refused.
	x.apiOK(t, "PATCH", fmt.Sprintf("/items/%v", item["id"]), map[string]any{"status": "evaluation"}) // org item set SCH-042 -s evaluation
	Equal(t, itemOf("SCH-042")["status"], "evaluation")
	// (org item show prints it as "being evaluated": the CLI's label.)
	Equal(t, x.call(t, "PATCH", fmt.Sprintf("/items/%v", item["id"]), map[string]any{"status": "whatever"}, Token(x.cfg.token)).Status, 400)
	x.apiOK(t, "PATCH", fmt.Sprintf("/items/%v", item["id"]), map[string]any{"status": ""}) // org item set SCH-042 -s ok
	Equal(t, itemDocs[0]["kind"], "firmware")

	// Notes on the document: general ones first, then by page with the pin numbers; resolved ones only with --all.
	note := func(body map[string]any) Res {
		return x.call(t, "POST", fmt.Sprintf("/docs/%v/notes", id), body, Token(x.cfg.token))
	}
	note(map[string]any{"text": "at the bottom", "page": 2, "x": 0.5, "y": 0.9})
	note(map[string]any{"text": "at the top", "page": 1, "x": 0.5, "y": 0.1})
	note(map[string]any{"text": "general note"})
	done := note(map[string]any{"text": "old one", "page": 1, "x": 0.1, "y": 0.05})
	x.call(t, "PATCH", fmt.Sprintf("/doc-notes/%v", done.Num("id")), map[string]any{"resolved": true}, Token(x.cfg.token))
	notes := x.docNotes(t, id, false)
	Equal(t, Pluck(toList(notes.general), "text"), []any{"general note"})
	pins := [][2]any{}
	for _, n := range notes.pinned {
		pins = append(pins, [2]any{n["num"], n["text"]})
	}
	Equal(t, pins, [][2]any{{1, "at the top"}, {2, "at the bottom"}})
	Equal(t, x.docNotes(t, id, true).pinned[0]["text"], "old one")

	// Note on a piece of text: the selected text and the highlighted boxes (on two pages too).
	marks := [][]any{{1, 0.1, 0.3, 0.5, 0.02}, {2, 0.1, 0.05, 0.2, 0.02}}
	note(map[string]any{"text": "check the value", "page": 1, "x": 0.1, "y": 0.3, "quote": "  output   voltage\n12 V ", "marks": marks})
	var q map[string]any
	for _, n := range x.docNotes(t, id, false).pinned {
		if n["text"] == "check the value" {
			q = n
		}
	}
	Equal(t, q["quote"], "output voltage 12 V") // (org doc notes prints it as «output voltage 12 V»)
	Equal(t, decodeJSON(t, str(q["marks"])), marks)
	bad := note(map[string]any{"text": "x", "page": 1, "x": 0.1, "y": 0.1, "quote": "x", "marks": [][]any{{0, 0.1, 0.1, 2, 0.1}}})
	Equal(t, bad.Status, 400)

	// 3D models: the point also has z (0..1 in the model's box). org doc up SCH-042 bracket.stl -k altro --json
	stl := []byte("solid bracket\nendsolid bracket\n")
	mid := up(item["id"], "altro", "bracket.stl", stl, "application/octet-stream", "")
	n3 := x.call(t, "POST", fmt.Sprintf("/docs/%v/notes", mid), map[string]any{"text": "M3 hole", "page": 1, "x": 0.2, "y": 0.4, "z": 1}, Token(x.cfg.token))
	Equal(t, x.call(t, "POST", fmt.Sprintf("/docs/%v/notes", mid), map[string]any{"text": "outside", "page": 1, "x": 0.2, "y": 0.4, "z": 1.5}, Token(x.cfg.token)).Status, 400)
	x.call(t, "PATCH", fmt.Sprintf("/doc-notes/%v", n3.Num("id")), map[string]any{"page": 1, "x": 0.3, "y": 0.4, "z": 0.7}, Token(x.cfg.token))
	var got [][]any
	for _, n := range x.docNotes(t, mid, false).pinned {
		got = append(got, []any{n["text"], n["x"], n["z"]})
	}
	Equal(t, got, [][]any{{"M3 hole", 0.3, 0.7}}) // (the CLI titles them "On the model" because z is set)

	// org doc rename ID 'relay firmware'; org doc get ID -o DIR: the name from Content-Disposition.
	x.apiOK(t, "PATCH", fmt.Sprintf("/docs/%v", id), map[string]any{"label": "relay firmware"})
	file := x.apiOK(t, "GET", fmt.Sprintf("/docs/%v/file", id), nil)
	Equal(t, safeName(file.Header.Get("Content-Disposition"), "x"), "relay firmware.bin")
	True(t, bytes.Equal(file.Bytes, src), "the file as uploaded")

	// Download all: the item's files in a .zip, with the app's names; two equal names do not overwrite each other.
	up(item["id"], "altro", "bracket.stl", stl, "application/octet-stream", "") // org doc up SCH-042 bracket.stl -k altro
	zr := x.call(t, "GET", fmt.Sprintf("/items/%v/docs.zip", item["id"]), nil, Token(x.cfg.token))
	Equal(t, zr.Status, 200)
	Match(t, zr.Header.Get("Content-Disposition"), `SCH-042-documents\.zip`)
	files := unzip(t, zr.Bytes)
	Equal(t, sortedKeys(files), []string{"bracket (2).stl", "bracket.stl", "relay firmware.bin"})
	True(t, bytes.Equal(files["relay firmware.bin"], src), "relay firmware.bin")
	Equal(t, string(files["bracket (2).stl"]), string(stl))
	Equal(t, x.call(t, "GET", "/items/999999/docs.zip", nil, Token(x.cfg.token)).Status, 404)
}

type docNotes struct{ general, pinned []map[string]any }

// docNotes is `org doc notes ID [--all] --json` (cmd-docs.js): the document's notes from /api/sync, the general ones by
// time, the pinned ones by page, top to bottom, numbered as in the app.
func (x *env) docNotes(t *testing.T, doc float64, all bool) docNotes {
	t.Helper()
	shown := filter(x.sync(t).Get("docNotes"), func(n map[string]any) bool {
		return is(n["doc_id"], doc) && (all || n["resolved_at"] == nil)
	})
	var out docNotes
	for _, n := range shown {
		if n["page"] == nil {
			out.general = append(out.general, n)
		} else {
			out.pinned = append(out.pinned, n)
		}
	}
	sort.SliceStable(out.general, func(i, j int) bool { return str(out.general[i]["created_at"]) < str(out.general[j]["created_at"]) })
	sort.SliceStable(out.pinned, func(i, j int) bool {
		a, b := out.pinned[i], out.pinned[j]
		if num(a["page"]) != num(b["page"]) {
			return num(a["page"]) < num(b["page"])
		}
		if num(a["y"]) != num(b["y"]) {
			return num(a["y"]) < num(b["y"])
		}
		return num(a["x"]) < num(b["x"])
	})
	for i, n := range out.pinned {
		n["num"] = float64(i + 1)
	}
	return out
}

func decodeJSON(t testing.TB, s string) any {
	t.Helper()
	return Norm(jsonRaw(s))
}

type jsonRaw string

func (j jsonRaw) MarshalJSON() ([]byte, error) { return []byte(j), nil }

// feedbackExport runs `organizer feedback-export DIR` on the server's data folder (the Go counterpart of
// server/feedback-export.js, which the JS ran only with the Node server).
func (x *env) feedbackExport(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "fb")
	cmd := exec.Command(Bin, "feedback-export", out)
	cmd.Dir = Root
	cmd.Env = append(os.Environ(), "DATA_DIR="+x.srv.DataDir)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("feedback-export: %v %s", err, b)
	}
	return out
}
