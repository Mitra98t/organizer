package cli

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	. "organizer/contract"
)

func (x *env) links(t *testing.T) {
	cookie := x.cookieOf(t, "fede", PASSWORD)
	post := func(text string) float64 {
		return x.call(t, "POST", "/entries", map[string]any{"text": text}, Cookie(cookie)).Num("id")
	}
	todo := post("check solder joints")
	mail := post("m: send firmware >customer@company.example")
	// In the mail's text: the code without # (as autocomplete writes it) and a link to another entry.
	x.call(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"notes": fmt.Sprintf("Here is the firmware of SCH-042, after [[voce:%v]].", todo)}, Cookie(cookie))
	item := Find(x.call(t, "GET", "/sync", nil, Cookie(cookie)).Get("items"), "code", "SCH-042")
	back := func(kind string, id any) []map[string]any {
		return filter(x.call(t, "GET", fmt.Sprintf("/backlinks/%s/%v", kind, id), nil, Cookie(cookie)).Body, func(map[string]any) bool { return true })
	}
	var bl [][]any
	for _, e := range back("voce", todo) {
		bl = append(bl, []any{e["id"], e["done_at"]})
	}
	Equal(t, bl, [][]any{{mail, nil}})
	True(t, some(toList(back("articolo", item["id"])), func(e map[string]any) bool { return is(e["id"], mail) && !truthy(e["done_at"]) }), "the item's backlink")

	// Sent: it stays in the backlinks, with the date.
	x.call(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"done": true}, Cookie(cookie))
	True(t, truthy(back("voce", todo)[0]["done_at"]), "sent, with the date")

	// In the .eml the link becomes the title; the subject stays a header even without Cc.
	eml := x.call(t, "GET", fmt.Sprintf("/entries/%v/eml", mail), nil, Cookie(cookie)).Text()
	head := eml[:strings.Index(eml, "\r\n\r\n")]
	Match(t, head, `(?m)^Subject: send firmware\r?$`)
	b64 := strings.SplitN(strings.SplitN(eml, "Content-Transfer-Encoding: base64\r\n\r\n", 2)[1], "\r\n--", 2)[0]
	body, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(b64, "\r\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	Equal(t, string(body), "Here is the firmware of SCH-042, after check solder joints.")
}

// toList turns filtered rows back into a JSON list (for some/filter).
func toList(rows []map[string]any) []any {
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = r
	}
	return out
}

func (x *env) awaiting(t *testing.T) {
	x.login(t, "fede", PASSWORD) // org login …: the tokens test logged out
	cookie := x.cookieOf(t, "fede", PASSWORD)
	mail := x.call(t, "POST", "/entries", map[string]any{"text": "m: samples request >fab@company.example"}, Cookie(cookie)).Num("id")
	entry := func() map[string]any {
		return Find(x.call(t, "GET", "/sync", nil, Cookie(cookie)).Get("entries"), "id", mail)
	}
	x.call(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"done": true}, Cookie(cookie))
	Equal(t, entry()["awaiting_reply"], 1)                                                   // sent: it waits for a reply
	x.apiOK(t, "PATCH", fmt.Sprintf("/entries/%v", mail), map[string]any{"awaiting": false}) // org mail replied ID
	Equal(t, entry()["awaiting_reply"], 0)
	shown := x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", mail), nil) // org show ID --json
	True(t, some(shown.Get("logs"), func(l map[string]any) bool { return truthy(l["system"]) && l["text"] == "reply received" }), "the log line")

	// New kind: used in documents; deleting it the documents go back to "altro" (other).
	x.apiOK(t, "POST", "/doc-kinds", map[string]any{"name": "Gerber"}) // org doc kinds --add Gerber
	// org doc up SCH-042 board.zip -k gerber --json: the kind among the workspace's (from /api/sync).
	s := x.sync(t)
	True(t, containsAny(s.Get("docKinds"), "gerber"), "gerber among the kinds")
	item := Find(s.Get("items"), "code", "SCH-042")
	doc := x.apiOK(t, "POST", fmt.Sprintf("/items/%v/docs?kind=gerber&name=board.zip", item["id"]), nil, Raw("zip", "application/zip")).Num("id")
	kindOf := func() any { return Find(x.call(t, "GET", "/sync", nil, Cookie(cookie)).Get("docs"), "id", doc)["kind"] }
	Equal(t, kindOf(), "gerber")
	Equal(t, x.call(t, "POST", "/doc-kinds", map[string]any{"name": "gerber"}, Cookie(cookie)).Status, 409)
	x.apiOK(t, "DELETE", "/doc-kinds/gerber", nil) // org doc kinds --rm gerber
	Equal(t, kindOf(), "altro")
}

func containsAny(list any, v any) bool {
	l, _ := list.([]any)
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func (x *env) contactColour(t *testing.T) {
	cookie := x.cookieOf(t, "fede", PASSWORD)
	id := x.call(t, "POST", "/contacts", map[string]any{"name": "Luca", "email": "luca@company.example"}, Cookie(cookie)).Num("id")
	hueOf := func() any {
		return Find(x.call(t, "GET", "/sync", nil, Cookie(cookie)).Get("contacts"), "id", id)["hue"]
	}
	Equal(t, hueOf(), nil)
	Equal(t, x.call(t, "PATCH", fmt.Sprintf("/contacts/%v", id), map[string]any{"hue": 210}, Cookie(cookie)).Status, 204)
	Equal(t, hueOf(), 210)
	Equal(t, x.call(t, "PATCH", fmt.Sprintf("/contacts/%v", id), map[string]any{"hue": 400}, Cookie(cookie)).Status, 400)
	x.call(t, "PATCH", fmt.Sprintf("/contacts/%v", id), map[string]any{"hue": nil}, Cookie(cookie))
	Equal(t, hueOf(), nil)
}

// aliasesOf is the CLI's D.aliasesOf: the alternative codes of an item, in the order of /api/sync.
func aliasesOf(s Res, item any) []any {
	out := []any{}
	for _, a := range filter(s.Get("itemAliases"), func(a map[string]any) bool { return a["item_id"] == item }) {
		out = append(out, a["code"])
	}
	return out
}

// itemByCode is the CLI's itemRef: the main code or an alternative one, any case.
func itemByCode(s Res, code string) map[string]any {
	for _, i := range s.List("items") {
		if m := i.(map[string]any); strings.EqualFold(str(m["code"]), code) {
			return m
		}
	}
	for _, a := range s.List("itemAliases") {
		if m := a.(map[string]any); strings.EqualFold(str(m["code"]), code) {
			return Find(s.Get("items"), "id", m["item_id"])
		}
	}
	return nil
}

func (x *env) aliases(t *testing.T) {
	cookie := x.cookieOf(t, "fede", PASSWORD)
	sync := func() Res { return x.call(t, "GET", "/sync", nil, Cookie(cookie)) }
	id := x.call(t, "POST", "/items", map[string]any{"code": "LED-01", "name": "white led"}, Cookie(cookie)).Num("id")
	Equal(t, x.call(t, "POST", fmt.Sprintf("/items/%v/aliases", id), map[string]any{"code": "C503D-WAN"}, Cookie(cookie)).Status, 204)
	// Already taken (as an alternative, or as another item's main code): no.
	Equal(t, x.call(t, "POST", "/items", map[string]any{"code": "c503d-wan"}, Cookie(cookie)).Status, 409)
	Equal(t, x.call(t, "POST", fmt.Sprintf("/items/%v/aliases", id), map[string]any{"code": "SCH-042"}, Cookie(cookie)).Status, 409)

	// An entry quoting the alternative code is linked to the item (it does not create a new one).
	e := x.call(t, "POST", "/entries", map[string]any{"text": "order #C503D-WAN"}, Cookie(cookie)).Num("id")
	d := sync()
	Equal(t, Pluck(toList(filter(d.Get("entryItems"), func(r map[string]any) bool { return is(r["entry_id"], e) })), "item_id"), []any{id})
	True(t, !some(d.Get("items"), func(i map[string]any) bool { return strings.ToUpper(str(i["code"])) == "C503D-WAN" }), "no new item")

	// The alternative becomes the main one: the old main one stays among the alternatives.
	x.call(t, "PATCH", fmt.Sprintf("/items/%v", id), map[string]any{"code": "C503D-WAN"}, Cookie(cookie))
	d = sync()
	Equal(t, Find(d.Get("items"), "id", id)["code"], "C503D-WAN")
	Equal(t, aliasesOf(d, id), []any{"LED-01"})

	// From the CLI: list, add, remove.
	x.login(t, "fede", PASSWORD)
	it := itemByCode(x.sync(t), "LED-01") // org item alias LED-01 NSPW500
	x.apiOK(t, "POST", fmt.Sprintf("/items/%v/aliases", it["id"]), map[string]any{"code": "NSPW500"})
	s := x.sync(t) // org item alias C503D-WAN --json
	got := aliasesOf(s, itemByCode(s, "C503D-WAN")["id"])
	sort.Slice(got, func(i, j int) bool { return str(got[i]) < str(got[j]) })
	Equal(t, got, []any{"LED-01", "NSPW500"})
	x.apiOK(t, "DELETE", fmt.Sprintf("/items/%v/aliases/%s", it["id"], url.PathEscape("LED-01")), nil) // org item alias C503D-WAN --rm LED-01
	s = x.sync(t)                                                                                      // org item show NSPW500 --json
	Equal(t, aliasesOf(s, itemByCode(s, "NSPW500")["id"]), []any{"NSPW500"})
}

func (x *env) jsonFiles(t *testing.T) {
	x.login(t, "fede", PASSWORD)
	src := `{"led": "SCH-042", "current": 20}`
	// org doc up SCH-042 profilo.json --json: kind "altro" (not guessed from .json), type application/json.
	item := itemByCode(x.sync(t), "SCH-042")
	id := x.apiOK(t, "POST", fmt.Sprintf("/items/%v/docs?kind=altro&name=profilo.json", item["id"]), nil, Raw(src, "application/json")).Num("id")
	// org doc get ID -o DIR
	file := x.apiOK(t, "GET", fmt.Sprintf("/docs/%v/file", id), nil)
	Equal(t, safeName(file.Header.Get("Content-Disposition"), "x"), "profilo.json")
	Equal(t, file.Text(), src)

	// org add --mail 'send profile >office@company.example' --json
	mail := x.apiOK(t, "POST", "/entries", map[string]any{"text": "send profile >office@company.example", "today": today(), "kind": "mail"}).Num("id")
	// org mail attach ID profilo.json
	x.apiOK(t, "POST", fmt.Sprintf("/entries/%v/attachments?name=%s", mail, url.QueryEscape("profilo.json")), nil, Raw(src, "application/json"))
	e := x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", mail), nil) // org show ID --json
	Equal(t, Pluck(e.Get("attachments"), "filename"), []any{"profilo.json"})
	// A link is still created with the JSON body without ?name=.
	token := x.cfg.token
	it := Find(x.call(t, "GET", "/sync", nil, Token(token)).Get("items"), "code", "SCH-042")
	Equal(t, x.call(t, "POST", fmt.Sprintf("/items/%v/docs", it["id"]), map[string]any{"url": "example.com/x"}, Token(token)).Status, 400)
}

func (x *env) perms(t *testing.T) {
	admin := x.cookieOf(t, "fede", PASSWORD)
	sync := func(c string) Res { return x.call(t, "GET", "/sync", nil, Cookie(c)) }
	// A new person in the workspace (invite).
	code := x.call(t, "POST", "/admin/invites", nil, Cookie(admin)).Str("code")
	reg := x.srv.Call(t, "POST", "/register", map[string]any{"code": code, "username": "intern", "password": PASSWORD}, NoCookie, Header("Content-Type", "application/json"))
	reg.Body.Close()
	intern := CookieOf(reg)
	id := sync(intern).Num("me", "id")
	x.call(t, "POST", "/entries", map[string]any{"text": "m: reserved offer >customer@company.example"}, Cookie(admin))

	// Mail and chat hidden, inventory read only, contacts hidden.
	r := x.call(t, "PATCH", fmt.Sprintf("/admin/users/%v", id), map[string]any{"perms": map[string]any{"mail": "none", "chat": "none", "magazzino": "read", "contatti": "none"}}, Cookie(admin))
	// Dependencies complete themselves: writing todos needs reading projects and inventory (already fine).
	Equal(t, r.Get("perms", "voci"), "write")
	d := sync(intern)
	Equal(t, d.Get("perms", "mail"), "none")
	True(t, !some(d.Get("entries"), func(e map[string]any) bool { return e["kind"] == "mail" }), "no mail")
	Equal(t, []any{len(d.List("chat")), len(d.List("contacts"))}, []any{0, 0})
	True(t, len(d.List("items")) > 0, "the inventory is read")

	// Writes outside the permissions: 403. A new #CODE in a todo stays text (no item created).
	Equal(t, x.call(t, "POST", "/entries", map[string]any{"text": "m: trying to write"}, Cookie(intern)).Status, 403)
	Equal(t, x.call(t, "POST", "/chat", map[string]any{"text": "ciao"}, Cookie(intern)).Status, 403)
	item := d.Obj("items", 0)
	Equal(t, x.call(t, "PATCH", fmt.Sprintf("/items/%v", item["id"]), map[string]any{"name": "x"}, Cookie(intern)).Status, 403)
	Equal(t, x.call(t, "POST", "/entries", map[string]any{"text": "check #NEW-999"}, Cookie(intern)).Status, 200)
	True(t, Find(sync(admin).Get("items"), "code", "NEW-999") == nil, "no item created")

	// Giving write access to mail raises to read what is needed (contacts, documents, inventory, projects).
	p := r.Obj("perms")
	p2 := map[string]any{}
	for k, v := range p {
		p2[k] = v
	}
	p2["mail"] = "write"
	r2 := x.call(t, "PATCH", fmt.Sprintf("/admin/users/%v", id), map[string]any{"perms": p2}, Cookie(admin))
	Equal(t, r2.Get("perms", "contatti"), "read")
	Equal(t, x.call(t, "POST", "/entries", map[string]any{"text": "m: now I can"}, Cookie(intern)).Status, 200)

	// Permissions are not taken from admins; null brings them all back.
	Equal(t, x.call(t, "PATCH", fmt.Sprintf("/admin/users/%v", sync(admin).Get("me", "id")), map[string]any{"perms": map[string]any{"mail": "none"}}, Cookie(admin)).Status, 400)
	x.call(t, "PATCH", fmt.Sprintf("/admin/users/%v", id), map[string]any{"perms": nil}, Cookie(admin))
	Equal(t, sync(intern).Get("perms"), nil)
}

func (x *env) appIcons(t *testing.T) {
	get := func(p string) rawRes { return must(t, x.do("GET", x.srv.URL+p, nil, nil)) }
	svg := get("/icons/app/min-dot.svg")
	Equal(t, []any{svg.status, svg.header.Get("Content-Type")}, []any{200, "image/svg+xml"})
	Match(t, string(svg.body), `<circle`)
	for _, p := range []string{"/icons/app/t-nord-180.png", "/icons/app/t-synthwave-512-maskable.png"} {
		r := get(p)
		Equal(t, []any{r.status, string(r.body[1:4])}, []any{200, "PNG"}, p)
	}
	Equal(t, get("/icons/app/t-nord-64.png").status, 404) // size not provided
	Equal(t, get("/icons/app/does-not-exist-192.png").status, 404)
	m := get("/manifest.webmanifest?icon=min-ring").json()
	True(t, some(Path(m, "icons"), func(i map[string]any) bool {
		return i["src"] == "icons/app/min-ring-512-maskable.png" && i["purpose"] == "maskable"
	}), "the maskable icon")
	Equal(t, Path(m, "start_url"), "./#/agenda")
}

func (x *env) exportImport(t *testing.T) {
	cookie := x.cookieOf(t, "fede", PASSWORD)
	me := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Cookie(cookie)) }
	item := me("POST", "/items", map[string]any{"code": "EXP-1", "name": "Board to export", "category": "test"}).Num("id")
	q := url.Values{"name": {"exp1.txt"}, "kind": {"altro"}}
	up := x.srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?%s", item, q.Encode()), nil, Cookie(cookie), Raw("test content", "text/plain")).Num("id")
	me("POST", "/projects", map[string]any{"name": "Export", "tag": "export-test"})
	todo := me("POST", "/entries", map[string]any{"text": "check the file #EXP-1 @export-test"}).Num("id")
	dn := me("POST", fmt.Sprintf("/docs/%v/notes", up), map[string]any{"text": "line 3 to review", "page": 1, "x": 0.1, "y": 0.2}).Num("id")
	me("PATCH", fmt.Sprintf("/entries/%v", todo), map[string]any{"notes": fmt.Sprintf("see [[doc:%v]] and [[nota:%v]]", up, dn)})
	// The quoted note: the entry shows among its links, and the status can be read even without the data.
	Equal(t, Pluck(me("GET", fmt.Sprintf("/backlinks/nota/%v", dn), nil).Body, "id"), []any{todo})
	Equal(t, me("POST", "/refs", map[string]any{"refs": []any{[]any{"nota", dn}}}).Get(fmt.Sprintf("nota:%v", dn), "status"), "ok")
	me("POST", "/mail/incoming", map[string]any{"message_id": "<exp1@supplier.example>", "from": "x@supplier.example", "subject": "Export", "body": "EXP-1 needed", "inbox": true})

	zipFile := must(t, x.do("GET", "/export", map[string]string{"Cookie": cookie, "X-Requested-With": "organizer"}, nil)).body
	Equal(t, string(zipFile[:2]), "PK")

	// In a new (empty) workspace: everything arrives, with new ids and updated links.
	me("POST", "/workspaces", map[string]any{"name": "Elsewhere"})
	imp := func(body []byte) any {
		return must(t, x.do("POST", "/import", map[string]string{"Cookie": cookie, "X-Requested-With": "organizer", "Content-Type": "application/zip"}, body)).json()
	}
	r1 := imp(zipFile)
	n := func(v any, k string) float64 { return num(Path(v, k)) }
	True(t, n(r1, "articoli") >= 1 && n(r1, "documenti") >= 1 && n(r1, "voci") >= 1 && n(r1, "progetti") >= 1 && n(r1, "conversazioni") >= 1, r1)
	d := me("GET", "/sync", nil)
	it := Find(d.Get("items"), "code", "EXP-1")
	doc := filter(d.Get("docs"), func(x map[string]any) bool { return x["item_id"] == it["id"] && x["filename"] == "exp1.txt" })[0]
	Equal(t, string(must(t, x.do("GET", fmt.Sprintf("/docs/%v/file", doc["id"]), map[string]string{"Cookie": cookie}, nil)).body), "test content")
	e := filter(d.Get("entries"), func(x map[string]any) bool { return strings.HasPrefix(str(x["title"]), "check the file") })[0]
	note := filter(d.Get("docNotes"), func(x map[string]any) bool { return x["doc_id"] == doc["id"] && x["text"] == "line 3 to review" })[0]
	Equal(t, e["notes"], fmt.Sprintf("see [[doc:%v]] and [[nota:%v]]", doc["id"], note["id"]))
	Equal(t, e["project_id"], Find(d.Get("projects"), "tag", "export-test")["id"])
	True(t, Find(d.Get("mailThreads"), "subject", "Export") != nil, "the mail arrived")
	// A second time: the items and documents already there are not duplicated.
	r2 := imp(zipFile)
	Equal(t, []any{Path(r2, "articoli"), Path(r2, "documenti"), Path(r2, "progetti")}, []any{0, 0, 0})
	True(t, n(r2, "articoliUniti") >= 1 && n(r2, "progettiUniti") >= 1, r2)
	// A file that is not an export: refused.
	Match(t, str(Path(imp([]byte("ciao")), "error")), `not an Organizer export`)
}

func (x *env) moveCopy(t *testing.T) {
	token := x.cfg.token
	as := func(ws any) func(method, p string, body any) rawRes {
		return func(method, p string, body any) rawRes {
			return must(t, x.do(method, p, map[string]string{"Authorization": "Bearer " + token, "X-Workspace": fmt.Sprint(ws), "Content-Type": "application/json"}, body))
		}
	}
	workspaces := x.call(t, "GET", "/sync", nil, Token(token)).Get("workspaces")
	home := filter(workspaces, func(w map[string]any) bool { return w["name"] != "Elsewhere" && !truthy(w["tour"]) })[0]["id"]
	other := Find(workspaces, "name", "Elsewhere")["id"]
	H, O := as(home), as(other)

	// Documents: copy (its own file, the item's firmware too) and move to another item.
	a := num(Path(H("POST", "/items", map[string]any{"code": "MV-1", "name": "sorgente"}).json(), "id"))
	b := num(Path(H("POST", "/items", map[string]any{"code": "MV-2", "name": "destinazione"}).json(), "id"))
	q := url.Values{"name": {"fw.bin"}, "kind": {"firmware"}, "version": {"2.0"}}
	up := x.srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?%s", a, q.Encode()), nil, Token(token), WS(home), Raw("firmware 2.0", "application/octet-stream")).Num("id")
	cp := num(Path(H("POST", fmt.Sprintf("/docs/%v/copy", up), map[string]any{"item_id": b}).json(), "id"))
	True(t, cp != 0 && cp != up, "a new document")
	Equal(t, string(H("GET", fmt.Sprintf("/docs/%v/file", cp), nil).body), "firmware 2.0")
	Equal(t, H("PATCH", fmt.Sprintf("/docs/%v", up), map[string]any{"item_id": b}).status, 204)
	s := H("GET", "/sync", nil).json()
	Equal(t, Pluck(toList(filter(Path(s, "docs"), func(d map[string]any) bool { return is(d["item_id"], b) })), "filename"), []any{"fw.bin", "fw.bin"})
	Equal(t, Find(Path(s, "items"), "id", b)["firmware"], "2.0")
	Equal(t, H("PATCH", fmt.Sprintf("/docs/%v", up), map[string]any{"item_id": 999999}).status, 404)

	// Workspace per account: the extension lists where mail can go and a new conversation goes there.
	ws := []float64{}
	for _, w := range H("GET", "/mail/workspaces", nil).json().([]any) {
		ws = append(ws, num(w.(map[string]any)["id"]))
	}
	sort.Float64s(ws)
	want := []float64{num(home), num(other)}
	sort.Float64s(want)
	Equal(t, ws, want)
	r1 := H("POST", "/mail/incoming", map[string]any{"message_id": "<ws1@customer.example>", "from": "anna@customer.example", "subject": "For Elsewhere", "body": "hello", "inbox": true, "ws": other}).json()
	True(t, some(Path(O("GET", "/sync", nil).json(), "mailThreads"), func(th map[string]any) bool {
		return th["id"] == Path(r1, "thread") && th["subject"] == "For Elsewhere"
	}), "the conversation in Elsewhere")
	True(t, Find(Path(H("GET", "/sync", nil).json(), "mailThreads"), "subject", "For Elsewhere") == nil, "not at home")

	// A topic into another workspace: conversations, messages and the draft written here; replies then arrive there.
	r2 := H("POST", "/mail/incoming", map[string]any{"message_id": "<sp1@supplier.example>", "from": "mario@supplier.example", "subject": "Move me", "body": "about MV-1", "inbox": true, "ws": home}).json()
	s = H("GET", "/sync", nil).json()
	topic := Find(Path(s, "mailThreads"), "id", Path(r2, "thread"))["topic_id"]
	draft := Path(H("POST", fmt.Sprintf("/mail/topics/%v/draft", topic), nil).json(), "id")
	H("PATCH", fmt.Sprintf("/entries/%v", draft), map[string]any{"notes": "reply to finish"})
	Equal(t, H("POST", fmt.Sprintf("/mail/topics/%v/move", topic), map[string]any{"ws": home}).status, 400)
	mv := H("POST", fmt.Sprintf("/mail/topics/%v/move", topic), map[string]any{"ws": other}).json()
	Equal(t, Path(mv, "ws"), other)
	s = H("GET", "/sync", nil).json()
	True(t, !some(Path(s, "mailTopics"), func(tp map[string]any) bool { return tp["id"] == topic && tp["title"] == "Move me" }) &&
		Find(Path(s, "entries"), "id", draft) == nil, "gone from home")
	o := O("GET", "/sync", nil).json()
	moved := filter(Path(o, "mailThreads"), func(th map[string]any) bool { return th["topic_id"] == Path(mv, "topic") })
	var subjects []string
	for _, th := range moved {
		subjects = append(subjects, str(th["subject"]))
	}
	sort.Strings(subjects)
	Equal(t, subjects, []string{"Move me", "New mail"})
	True(t, some(Path(o, "entries"), func(e map[string]any) bool {
		if e["kind"] != "mail" || e["notes"] != "reply to finish" {
			return false
		}
		for _, th := range moved {
			if th["id"] == e["thread_id"] {
				return true
			}
		}
		return false
	}), "the draft moved too")
	var spost map[string]any
	for _, th := range moved {
		if th["subject"] == "Move me" {
			spost = th
		}
	}
	reply := H("POST", "/mail/incoming", map[string]any{"message_id": "<sp2@supplier.example>", "in_reply_to": "<sp1@supplier.example>", "from": "mario@supplier.example", "subject": "Re: Move me", "body": "again"}).json()
	Equal(t, Path(reply, "thread"), spost["id"])

	// Open in Thunderbird: needs extension 1.7; the Message-ID reaches the extension once.
	msg := Path(O("GET", fmt.Sprintf("/mail/threads/%v", spost["id"]), nil).json(), "messages", 0, "id")
	Equal(t, O("POST", fmt.Sprintf("/mail/messages/%v/open", msg), nil).status, 409)
	st := x.open(t, "/api/mail/stream", map[string]string{"Authorization": "Bearer " + token, "X-Organizer-Ext": "1.7"})
	st.next(t, "")
	Equal(t, O("POST", fmt.Sprintf("/mail/messages/%v/open", msg), nil).status, 204)
	st.next(t, `event: open`)
	Equal(t, x.call(t, "GET", "/mail/opens", nil, Token(token)).Body, []any{"sp1@supplier.example"})
	Equal(t, x.call(t, "GET", "/mail/opens", nil, Token(token)).Body, []any{})
	st.close()
}

func (x *env) reads(t *testing.T) {
	token := x.cfg.token
	tb := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	r := tb("POST", "/mail/incoming", map[string]any{"message_id": "<read1@supplier.example>", "from": "Anna <anna@supplier.example>", "subject": "Board B", "body": "hi", "inbox": true})
	th := tb("GET", fmt.Sprintf("/mail/threads/%v", r.Get("thread")), nil)
	msg := Find(th.Get("messages"), "message_id", "read1@supplier.example")
	tb("GET", "/mail/reads", nil) // what the previous tests read

	st := x.open(t, "/api/mail/stream", map[string]string{"Authorization": "Bearer " + token, "X-Organizer-Ext": "1.9"})
	st.next(t, `event: hello`)

	tb("PATCH", fmt.Sprintf("/mail/messages/%v", msg["id"]), map[string]any{"read": true})
	st.next(t, `event: read`)
	Equal(t, tb("GET", "/mail/reads", nil).Body, []any{[]any{"read1@supplier.example", true}})
	Equal(t, tb("GET", "/mail/reads", nil).Body, []any{}) // taken once

	tb("PATCH", fmt.Sprintf("/mail/threads/%v", r.Get("thread")), map[string]any{"read": false})
	st.next(t, `event: read`)
	Equal(t, tb("GET", "/mail/reads", nil).Body, []any{[]any{"read1@supplier.example", false}})
	st.close()
}

func (x *env) lateReply(t *testing.T) {
	token := x.cfg.token
	tb := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	id := tb("POST", "/entries", map[string]any{"text": "fuse order", "kind": "mail"}).Num("id")
	tb("PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"done": true})
	e := tb("GET", fmt.Sprintf("/entries/%v", id), nil)
	Equal(t, e.Get("awaiting_reply"), 1)
	base := func(extra map[string]any) map[string]any {
		m := map[string]any{"from": "Luca <luca@supplier.example>", "subject": "Re: fuse order", "thread": e.Get("thread_id"), "backfill": true}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// Older than the mail sent: it is not its reply.
	tb("POST", "/mail/incoming", base(map[string]any{"message_id": "<old-fuse@supplier.example>", "date": "2026-01-01T10:00:00.000Z"}))
	Equal(t, tb("GET", fmt.Sprintf("/entries/%v", id), nil).Get("awaiting_reply"), 1)
	reply := base(map[string]any{"message_id": "<fuse-reply@supplier.example>", "date": isoAfter(t, e.Str("done_at"), time.Minute)})
	tb("POST", "/mail/incoming", reply)
	Equal(t, tb("GET", fmt.Sprintf("/entries/%v", id), nil).Get("awaiting_reply"), 0)
	// Reopened by hand: the same reply passed again (reconnecting) does not close it.
	tb("PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"awaiting": true})
	tb("POST", "/mail/incoming", reply)
	Equal(t, tb("GET", fmt.Sprintf("/entries/%v", id), nil).Get("awaiting_reply"), 1)
}

// gunzip decodes an answer that says Content-Encoding: gzip (set by hand, Go's client does not unzip it).
func gunzip(t *testing.T, r rawRes) []byte {
	t.Helper()
	if r.header.Get("Content-Encoding") != "gzip" {
		return r.body
	}
	zr, err := gzip.NewReader(bytes.NewReader(r.body))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (x *env) gzip(t *testing.T) {
	token := x.cfg.token
	zipped := must(t, x.do("GET", "/sync", map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json", "Accept-Encoding": "gzip"}, nil))
	Equal(t, zipped.header.Get("Content-Encoding"), "gzip")
	var s map[string]any
	True(t, json.Unmarshal(gunzip(t, zipped), &s) == nil && s["entries"] != nil, "the sync, unzipped") // fetch unzips it
	plain := must(t, x.do("GET", "/sync", map[string]string{"Authorization": "Bearer " + token, "Accept-Encoding": "identity"}, nil))
	Equal(t, plain.header.Get("Content-Encoding"), "")
	True(t, Path(plain.json(), "entries") != nil, "the sync, plain")
	js := must(t, x.do("GET", x.srv.URL+"/js/core.js", map[string]string{"Accept-Encoding": "gzip"}, nil))
	Equal(t, js.header.Get("Content-Encoding"), "gzip")
	Match(t, string(gunzip(t, js)), `export function`)
}

func (x *env) mailCLI(t *testing.T) {
	ws := x.cfg.workspace
	tb := func(method, p string, body any) Res {
		t.Helper()
		return x.call(t, method, p, body, Token(x.cfg.token), WS(ws))
	} // the CLI's workspace
	id := tb("POST", "/entries", map[string]any{"text": "quote for 50 brackets >anna@workshop.example", "kind": "mail"}).Num("id")
	tb("PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"done": true})
	th := tb("GET", fmt.Sprintf("/entries/%v", id), nil).Num("thread_id")
	tb("POST", "/mail/incoming", map[string]any{
		"from": "Anna <anna@workshop.example>", "to": "fede@lab.example", "subject": "Re: quote for 50 brackets",
		"message_id": "<brackets-reply@workshop.example>", "date": time.Now().Add(time.Second).UTC().Format("2006-01-02T15:04:05.000Z"),
		"body": "Price is 4 euro each, delivery in two weeks.", "backfill": true,
	})
	// org mail threads brackets: the active conversations from /api/sync, with who wrote the received messages.
	s := x.sync(t)
	people := func(msgs []map[string]any) string {
		var names []string
		seen := map[string]bool{}
		for _, m := range msgs {
			if n := firstName(str(m["from_addr"])); m["direction"] == "in" && !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
		return strings.Join(names, ", ")
	}
	row := Find(s.Get("mailThreads"), "id", th)
	threadPeople := people(filter(s.Get("mailMsgs"), func(m map[string]any) bool { return is(m["thread_id"], th) }))
	True(t, row != nil && row["archived_at"] == nil && strings.Contains(strings.ToLower(str(row["subject"])+" "+threadPeople), "brackets"), "listed by org mail threads")
	Match(t, str(row["subject"])+" "+threadPeople, `quote for 50 brackets.*Anna`)
	// org mail thread tN
	read := x.apiOK(t, "GET", fmt.Sprintf("/mail/threads/%v", th), nil)
	msgs := filter(read.Get("messages"), func(map[string]any) bool { return true })
	True(t, some(read.Get("messages"), func(m map[string]any) bool { return strings.Contains(str(m["body"]), "Price is 4 euro each") }), "the reply's text")
	var msg float64
	for _, m := range msgs {
		if m["direction"] == "in" && firstName(str(m["from_addr"])) == "Anna" {
			msg = num(m["id"])
			break
		}
	}
	True(t, msg != 0, "Anna's message")
	// The reply to its last received message, with the text: like Reply in the app.
	// org mail reply tN --body … --json: the thread, its last received message, a reply to it, the text.
	lastIn := func(tid float64) float64 {
		ms := x.apiOK(t, "GET", fmt.Sprintf("/mail/threads/%v", tid), nil).List("messages")
		for i := len(ms) - 1; i >= 0; i-- {
			if m := ms[i].(map[string]any); m["direction"] == "in" {
				return num(m["id"])
			}
		}
		return 0
	}
	made := x.apiOK(t, "POST", fmt.Sprintf("/mail/messages/%v/reply", lastIn(th)), map[string]any{"all": false}).Num("id")
	x.apiOK(t, "PATCH", fmt.Sprintf("/entries/%v", made), map[string]any{"notes": "Confirmed, go ahead."})
	e := tb("GET", fmt.Sprintf("/entries/%v", made), nil)
	Equal(t, []any{e.Get("kind"), e.Get("thread_id"), e.Get("reply_to"), e.Get("notes"), e.Get("contact")}, []any{"mail", th, msg, "Confirmed, go ahead.", "anna@workshop.example"})
	// Also from a mail's number or a message's m-number; --new is a new mail in the conversation.
	// org mail reply ID: the mail's conversation, then as above.
	tid := x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", id), nil).Num("thread_id")
	r := x.apiOK(t, "POST", fmt.Sprintf("/mail/messages/%v/reply", lastIn(tid)), map[string]any{"all": false}).Num("id")
	Match(t, x.apiOK(t, "GET", fmt.Sprintf("/entries/%v", r), nil).Str("title"), `Re: quote for 50 brackets|quote for 50 brackets`)
	// org mail reply mN --json
	rm := x.apiOK(t, "POST", fmt.Sprintf("/mail/messages/%v/reply", msg), map[string]any{"all": false}).Num("id")
	Equal(t, tb("GET", fmt.Sprintf("/entries/%v", rm), nil).Get("reply_to"), msg)
	// org mail reply tN --new --json: a draft in the conversation.
	x.apiOK(t, "GET", fmt.Sprintf("/mail/threads/%v", th), nil)
	nw := x.apiOK(t, "POST", fmt.Sprintf("/mail/threads/%v/draft", th), nil).Num("id")
	Equal(t, tb("GET", fmt.Sprintf("/entries/%v", nw), nil).Get("reply_to"), nil)
	// A conversation that does not exist or is not shared: it says so (the CLI's text on the 404).
	Equal(t, x.api(t, "GET", "/mail/threads/99999", nil).Status, 404)
	// Links from the CLI: an item to the conversation, shown by org mail thread; taken away again.
	tb("POST", "/items", map[string]any{"code": "BRK-50", "name": "Bracket"})
	brk := itemByCode(x.sync(t), "BRK-50")["id"]
	x.apiOK(t, "POST", fmt.Sprintf("/mail/threads/%v/links", th), map[string]any{"kind": "articolo", "id": brk}) // org mail link tN BRK-50
	linked := func() bool {
		return some(x.sync(t).Get("threadLinks"), func(l map[string]any) bool {
			return is(l["thread_id"], th) && l["kind"] == "articolo" && l["target_id"] == brk
		})
	}
	True(t, linked(), "Linked to: BRK-50")
	x.apiOK(t, "DELETE", fmt.Sprintf("/mail/threads/%v/links/articolo/%v", th, brk), nil) // org mail unlink tN '#BRK-50'
	True(t, !linked(), "no longer linked")
	// Attachments: listed under their message with a reference; a received one comes from the Thunderbird of whoever
	// received the mail (not connected here: it says so); one of a mail written here downloads at once.
	tb("POST", "/mail/incoming", map[string]any{
		"from": "Anna <anna@workshop.example>", "to": "fede@lab.example", "subject": "Re: quote for 50 brackets", "message_id": "<bracket-model@workshop.example>",
		"in_reply_to": "<brackets-reply@workshop.example>", "date": time.Now().Add(2 * time.Second).UTC().Format("2006-01-02T15:04:05.000Z"),
		"body": "The model is attached.", "attachments": []any{map[string]any{"name": "BRK-50.step", "part": "1.2", "size": 1300000, "type": "model/step"}}, "backfill": true,
	})
	model := Find(tb("GET", fmt.Sprintf("/mail/threads/%v", th), nil).Get("messages"), "message_id", "bracket-model@workshop.example")
	mid := model["id"]
	Equal(t, Path(model, "attachments", 0, "name"), "BRK-50.step")                                                                // org mail thread shows it as m<id>/1
	IsError(t, x.api(t, "GET", fmt.Sprintf("/mail/messages/%v/attachments/0", mid), nil), 409, regexp.MustCompile(`Thunderbird`)) // org mail attachment mN/1
	// org mail save mN/1 BRK-50: kind "altro" by default.
	IsError(t, x.api(t, "POST", "/mail/attachments/save", map[string]any{"id": mid, "n": 0, "item_id": brk, "kind": "altro"}), 409, regexp.MustCompile(`Thunderbird`))
	// (org mail attachment nonsense: the CLI's own usage error, no request.)
	att := x.srv.JSON(t, "POST", fmt.Sprintf("/entries/%v/attachments?name=quote.txt", id), nil, Token(x.cfg.token), WS(ws), Raw("Price is 4 euro each.", "text/plain")).Num("id")
	file := x.apiOK(t, "GET", fmt.Sprintf("/attachments/%v/file", att), nil) // org mail attachment aN -o DIR
	Equal(t, safeName(file.Header.Get("Content-Disposition"), "x"), "quote.txt")
	Equal(t, file.Text(), "Price is 4 euro each.")
	// The whole topic ([[topic:N]] in the texts): its conversations, and with --full all their messages.
	topic := tb("GET", fmt.Sprintf("/mail/threads/%v", th), nil).Get("topic_id")
	tp := x.apiOK(t, "GET", fmt.Sprintf("/mail/topics/%v", topic), nil) // org mail topic N (and --full)
	tt := Find(tp.Get("threads"), "id", th)
	True(t, tt != nil, "the conversation in its topic")
	Match(t, str(tt["subject"])+" "+people(filter(tt["messages"], func(map[string]any) bool { return true })), `quote for 50 brackets.*Anna`)
	True(t, some(tt["messages"], func(m map[string]any) bool { return strings.Contains(str(m["body"]), "Price is 4 euro each") }), "--full: the messages")
	Equal(t, x.api(t, "GET", "/mail/topics/99999", nil).Status, 404)
}
