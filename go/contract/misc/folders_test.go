package misc

// Connected folders: a folder of a computer (here a temporary one) served by the computer's program, browsed and
// copied through a real server, also by another person. (test/folders.test.js: there the computer was the Node CLI,
// `org files run`, and the requests went through its commands; here the computer is the fake of computer_test.go and
// the requests are the HTTP calls those commands made. The checks the CLI made by itself before calling the server
// (connecting the whole computer or the home, a folder that does not exist, a name already connected from another
// path) belong to the computer's program, not to the server: see the report of the port. The bots' part was Node's
// only.)

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	. "organizer/contract"
)

func TestFolders(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nas := filepath.Join(dir, "nas")
	srv := Start(t, Opts{DataDir: filepath.Join(dir, "data"), Env: map[string]string{"FOLDER_WAIT_MS": "5000"}, NoSetup: true})
	Equal(t, srv.JSON(t, "POST", "/setup", map[string]any{"username": "fede", "password": PASSWORD}, NoCookie).Status, 200)
	token := srv.JSON(t, "POST", "/auth/token", map[string]any{"username": "fede", "password": PASSWORD, "name": "t"}, NoCookie).Str("token")
	if token == "" {
		t.Fatal("no token")
	}
	pc := newComputer(srv, token, "test-pc", t.Logf)
	t.Cleanup(pc.kill)

	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(nas, "Boards", "Relè; rev B"), 0o755))
	must(os.WriteFile(filepath.Join(nas, "Boards", "note one.txt"), []byte("hello"), 0o644))
	must(os.WriteFile(filepath.Join(nas, "Boards", "Relè; rev B", "relay-datasheet.pdf"), []byte("%PDF-1.4 fake"), 0o644))
	must(os.WriteFile(filepath.Join(nas, "empty.txt"), nil, 0o644))
	must(os.WriteFile(filepath.Join(nas, ".secret"), []byte("no"), 0o644))
	big := make([]byte, 9*1048576+123) // more than two pieces
	rand.Read(big)
	must(os.WriteFile(filepath.Join(nas, "big.bin"), big, 0o644))
	must(os.WriteFile(filepath.Join(dir, "outside.txt"), []byte("outside"), 0o644))
	must(os.Symlink(filepath.Join(dir, "outside.txt"), filepath.Join(nas, "escape.txt")))
	must(os.Symlink(dir, filepath.Join(nas, "up")))
	srv.JSON(t, "POST", "/items", map[string]any{"code": "SCH-042", "name": "Relay board"}, Token(token))

	// As fede with the token (as the CLI), or as someone else's token.
	as := func(t *testing.T, method, p string, body any, opts ...Opt) Res {
		t.Helper()
		return srv.JSON(t, method, p, body, append([]Opt{Token(token)}, opts...)...)
	}
	session := "" // fede in the app
	app := func(t *testing.T, method, p string, body any) Res {
		t.Helper()
		if session == "" {
			session = srv.Login(t, "fede", PASSWORD)
		}
		return srv.JSON(t, method, p, body, Cookie(session))
	}
	folderNamed := func(t *testing.T, name string) map[string]any {
		return Find(as(t, "GET", "/folders", nil).Body, "name", name)
	}
	online := func(t *testing.T, name string) func() bool {
		return func() bool { return folderNamed(t, name)["online"] == true }
	}
	until := func(t *testing.T, fn func() bool, what string) { t.Helper(); Until(t, fn, what, 12000) }
	q := func(v ...string) string {
		u := url.Values{}
		for i := 0; i+1 < len(v); i += 2 {
			u.Set(v[i], v[i+1])
		}
		return u.Encode()
	}
	names := func(entries any) []any {
		var out []any
		for _, x := range entries.([]any) {
			e := x.(map[string]any)
			out = append(out, []any{e["name"], e["dir"]})
		}
		return out
	}
	var marco string

	t.Run("a folder of this computer, connected and browsed", func(t *testing.T) {
		r, err := pc.connect(nas, "Archive", true)
		if err != nil {
			t.Fatal(err)
		}
		Equal(t, r["name"], "Archive")
		Equal(t, folderNamed(t, "Archive")["online"], false, "Archive not connected")
		IsError(t, as(t, "GET", "/folders/1/ls?path=", nil), 409, regexp.MustCompile(`not connected now`))
		pc.run()
		until(t, online(t, "Archive"), "connected")

		body := as(t, "GET", "/folders/1/ls", nil)
		Equal(t, names(body.Get("entries")), []any{[]any{"Boards", true}, []any{"big.bin", false}, []any{"empty.txt", false}},
			"folders first; no hidden files, no links that lead out")
		Equal(t, names(as(t, "GET", "/folders/1/ls?"+q("path", "Boards"), nil).Get("entries")), []any{[]any{"Relè; rev B", true}, []any{"note one.txt", false}})
		found := as(t, "GET", "/folders/1/find?"+q("path", "", "q", "RELAY data"), nil)
		Equal(t, Pluck(found.Get("entries"), "path"), []any{"Boards/Relè; rev B/relay-datasheet.pdf"})
		IsError(t, as(t, "GET", "/folders/1/ls?"+q("path", "Nothing"), nil), 404, regexp.MustCompile(`no such file or folder`))
	})

	t.Run("nothing outside the folder, whatever is asked", func(t *testing.T) {
		for _, p := range []string{"../outside.txt", "Boards/../../outside.txt", `..\outside.txt`} {
			Equal(t, as(t, "GET", "/folders/1/file?path="+url.QueryEscape(p), nil).Status, 400, p)
		}
		for _, p := range []string{"escape.txt", "up/outside.txt", ".secret"} {
			Equal(t, as(t, "GET", "/folders/1/file?path="+url.QueryEscape(p), nil).Status, 404, p)
		}
		Equal(t, as(t, "GET", "/folders/1/ls?path=up", nil).Status, 404)
		Equal(t, as(t, "POST", "/folders/1/file?path=up&name=x.txt", nil, Raw("x", "text/plain")).Status, 404)
		_, err := os.Stat(filepath.Join(dir, "x.txt"))
		True(t, os.IsNotExist(err), "nothing written outside")
	})

	t.Run("files read in pieces, whole", func(t *testing.T) {
		// Three at once, with plain requests (no t in the goroutines).
		got := make(chan []byte, 3)
		for range 3 {
			go func() {
				req, _ := http.NewRequest("GET", srv.URL+"/api/folders/1/file?path=big.bin", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					got <- nil
					return
				}
				defer res.Body.Close()
				b, _ := io.ReadAll(res.Body)
				got <- b
			}()
		}
		for range 3 {
			True(t, bytes.Equal(<-got, big), "the whole file")
		}
		empty := as(t, "GET", "/folders/1/file?path=empty.txt", nil)
		Equal(t, []any{empty.Status, len(empty.Bytes)}, []any{200, 0})
		// org files get Archive/Boards/note one.txt
		Equal(t, as(t, "GET", "/folders/1/file?"+q("path", "Boards/note one.txt"), nil).Text(), "hello")
	})

	t.Run("writing adds and never overwrites", func(t *testing.T) {
		// org files put note one.txt Archive/Boards
		r := as(t, "POST", "/folders/1/file?"+q("path", "Boards", "name", "note one.txt"), nil, Raw("another", "text/plain"))
		Equal(t, r.Get("path"), "Boards/note one (2).txt")
		var texts []any
		for _, n := range []string{"note one.txt", "note one (2).txt"} {
			b, _ := os.ReadFile(filepath.Join(nas, "Boards", n))
			texts = append(texts, string(b))
		}
		Equal(t, texts, []any{"hello", "another"})
		up := make([]byte, 6*1048576)
		rand.Read(up)
		Equal(t, as(t, "POST", "/folders/1/file?path=Boards&name=up.bin", nil, Raw(up, "application/octet-stream")).Status, 200)
		onDisk, _ := os.ReadFile(filepath.Join(nas, "Boards", "up.bin"))
		True(t, bytes.Equal(up, onDisk), "the upload on the disk")
		// org files mkdir Archive/Boards/New
		Match(t, as(t, "POST", "/folders/1/dir", map[string]any{"path": "Boards", "name": "New"}).Str("path"), `Boards/New`)
		fi, err := os.Stat(filepath.Join(nas, "Boards", "New"))
		True(t, err == nil && fi.IsDir(), "the new folder")
		for _, m := range []string{"DELETE", "PATCH"} {
			Equal(t, as(t, m, "/folders/1/file?path=big.bin", nil).Status, 404, m)
		}
	})

	t.Run("to and from the items: copy and link", func(t *testing.T) {
		item := Find(as(t, "GET", "/sync", nil).Get("items"), "code", "SCH-042")["id"]
		// org files to-item Archive/big.bin SCH-042 -k firmware -V 2.0; then --link (the kind guessed from .txt: altro).
		Equal(t, as(t, "POST", "/folders/1/to-item", map[string]any{"path": "big.bin", "item_id": item, "link": false, "version": "2.0", "kind": "firmware"}).Status, 200)
		Equal(t, as(t, "POST", "/folders/1/to-item", map[string]any{"path": "Boards/note one.txt", "item_id": item, "link": true, "kind": "altro"}).Status, 200)
		D := as(t, "GET", "/sync", nil)
		cp := Find(D.Get("docs"), "filename", "big.bin")
		link := Find(D.Get("docs"), "filename", "note one.txt")
		Equal(t, []any{cp["kind"], cp["size"], cp["folder_id"], D.Get("items", 0, "firmware")}, []any{"firmware", 9*1048576 + 123, nil, "2.0"})
		sum := sha256.Sum256(big)
		Equal(t, cp["sha256"], hex.EncodeToString(sum[:]))
		Equal(t, []any{link["folder_id"], link["folder_path"], link["sha256"]}, []any{1, "Boards/note one.txt", nil})
		// The link follows the file; the copy does not.
		must(os.WriteFile(filepath.Join(nas, "Boards", "note one.txt"), []byte("hello again"), 0o644))
		Equal(t, as(t, "GET", fmt.Sprintf("/docs/%v/file", link["id"]), nil).Text(), "hello again")
		// org files from-item ID Archive/Boards/New
		Equal(t, as(t, "POST", "/folders/1/from-doc", map[string]any{"doc_id": cp["id"], "path": "Boards/New"}).Status, 200)
		fi, err := os.Stat(filepath.Join(nas, "Boards", "New", "big.bin"))
		True(t, err == nil && fi.Size() == 9*1048576+123, "copied to the folder")
		IsError(t, as(t, "POST", "/folders/1/from-doc", map[string]any{"doc_id": link["id"], "path": ""}), 400, regexp.MustCompile(`is a link`))
	})

	t.Run("only whom it is shared with, bots included", func(t *testing.T) {
		code := as(t, "POST", "/admin/invites", map[string]any{}).Str("code")
		srv.JSON(t, "POST", "/register", map[string]any{"code": code, "username": "marco", "password": PASSWORD}, NoCookie)
		marco = srv.JSON(t, "POST", "/auth/token", map[string]any{"username": "marco", "password": PASSWORD, "name": "t"}, NoCookie).Str("token")
		True(t, marco != "", "marco's token")
		asMarco := Token(marco)
		var link map[string]any
		for _, x := range as(t, "GET", "/sync", nil).List("docs") {
			if d := x.(map[string]any); d["folder_id"] != nil {
				link = d
				break
			}
		}
		Equal(t, srv.JSON(t, "GET", "/folders", nil, asMarco).Body, []any{})
		for _, p := range []string{"/folders/1/ls", "/folders/1/file?path=big.bin"} {
			Equal(t, srv.JSON(t, "GET", p, nil, asMarco).Status, 404, p)
		}
		Equal(t, srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/file", link["id"]), nil, asMarco).Status, 403, "nor through the document that links it")

		me := srv.JSON(t, "GET", "/me", nil, asMarco).Get("user", "id")
		Equal(t, srv.JSON(t, "PUT", "/shares/folder/1", map[string]any{"users": []any{me}}, asMarco).Status, 403)
		Equal(t, as(t, "PUT", "/shares/folder/1", map[string]any{"users": []any{me}}).Status, 204)
		Equal(t, srv.JSON(t, "GET", "/folders", nil, asMarco).Get(0, "online"), true)
		Equal(t, srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/file", link["id"]), nil, asMarco).Text(), "hello again")
		Equal(t, srv.JSON(t, "DELETE", "/folders/1", nil, asMarco).Status, 403, "seen, not managed")
		Equal(t, srv.JSON(t, "GET", "/folders/link?ids=1", nil, asMarco).Status, 404, "nor served by someone else")
		// The bots' part was Node's only (the Go server has agents: go/internal/agents).
	})

	other := filepath.Join(dir, "elsewhere", "Archive")

	t.Run("several folders of the same computer, any folder", func(t *testing.T) {
		must(os.MkdirAll(other, 0o755))
		must(os.WriteFile(filepath.Join(other, "second.txt"), []byte("two"), 0o644))
		r, err := pc.connect(other, "Second", true)
		if err != nil {
			t.Fatal(err)
		}
		Equal(t, r["name"], "Second")
		until(t, online(t, "Second"), "the running client takes it by itself")
		until(t, online(t, "Archive"), "and keeps the first")
		second := folderNamed(t, "Second")["id"]
		Equal(t, names(as(t, "GET", fmt.Sprintf("/folders/%v/ls", second), nil).Get("entries")), []any{[]any{"second.txt", false}})
		True(t, slices.ContainsFunc(names(as(t, "GET", "/folders/1/ls", nil).Get("entries")), func(x any) bool { return x.([]any)[0] == "big.bin" }), "big.bin in Archive")
		must(pc.disconnect("Second"))
		until(t, online(t, "Archive"), "the first stays")
	})

	t.Run("connected from the app: chosen on the computer", func(t *testing.T) {
		host, _ := app(t, "GET", "/folders/computers", nil).Get(0, "host").(string)
		True(t, host != "", "this computer is there")
		Equal(t, srv.JSON(t, "GET", "/folders/computers", nil, Token(marco)).Body, []any{}, "only one's own computers")
		Equal(t, as(t, "POST", "/folders/pick", map[string]any{"host": host}).Status, 403, "not with a token")
		pick := func(t *testing.T, chosen *string, opts map[string]any) map[string]any {
			t.Helper()
			select { // a choice left from before
			case <-pc.choice:
			default:
			}
			body := map[string]any{"host": host}
			for k, v := range opts {
				body[k] = v
			}
			p := app(t, "POST", "/folders/pick", body)
			if p.Status != 200 {
				t.Fatalf("pick: %d %s", p.Status, p.Bytes)
			}
			id := p.Str("id")
			Equal(t, app(t, "GET", "/folders/pick/"+id, nil).Get("status"), "waiting")
			Equal(t, app(t, "POST", "/folders/pick", map[string]any{"host": host}).Status, 409, "one window at a time")
			Equal(t, srv.JSON(t, "GET", "/folders/pick/"+id, nil, Token(marco)).Status, 404)
			if chosen == nil {
				app(t, "DELETE", "/folders/pick/"+id, nil)
			} else {
				pc.choice <- *chosen
			}
			var r map[string]any
			until(t, func() bool { r = app(t, "GET", "/folders/pick/"+id, nil).Obj(); return r["status"] != "waiting" }, "answer")
			return r
		}
		s := func(v string) *string { return &v }
		Match(t, fmt.Sprint(pick(t, s(""), nil)["message"]), `No folder chosen`)
		Match(t, fmt.Sprint(pick(t, nil, nil)["message"]), `No folder chosen`)
		Match(t, fmt.Sprint(pick(t, s(home()), nil)["message"]), `Not the whole computer`)
		// A name already taken: the second gets a number; the folder connected before keeps its own.
		r := pick(t, s(other), map[string]any{"read_only": true})
		Equal(t, []any{r["status"], r["name"]}, []any{"done", "Archive (2)"})
		until(t, online(t, "Archive (2)"), "connected")
		f := folderNamed(t, "Archive (2)")
		Equal(t, f["can_write"], 0)
		Equal(t, pick(t, s(other), nil)["name"], "Archive (2)", "the same one again")
		Equal(t, Find(as(t, "GET", "/folders", nil).Body, "id", f["id"])["can_write"], 1)
		// Disconnected from the app: this computer forgets it too.
		until(t, online(t, "Archive (2)"), "connected")
		app(t, "DELETE", fmt.Sprintf("/folders/%v", f["id"]), nil)
		until(t, func() bool { return !slices.Contains(pc.names(), "Archive (2)") }, "forgotten")
		until(t, online(t, "Archive"), "the first stays")
	})

	t.Run("read only, disconnected, connected again", func(t *testing.T) {
		_, err := pc.connect(nas, "Archive", false)
		if err != nil {
			t.Fatal(err)
		}
		until(t, func() bool { return as(t, "GET", "/folders", nil).Get(0, "can_write") == 0.0 && online(t, "Archive")() }, "read only")
		Equal(t, as(t, "POST", "/folders/1/dir", map[string]any{"path": "", "name": "no"}).Status, 403)
		Equal(t, as(t, "GET", "/folders/1/ls", nil).Status, 200)
		pc.kill()
		until(t, func() bool { return !online(t, "Archive")() }, "gone")
		Equal(t, as(t, "GET", "/folders/1/ls", nil).Status, 409)

		must(pc.disconnect("Archive"))
		Equal(t, as(t, "GET", "/folders", nil).Body, []any{})
		_, err = os.Stat(filepath.Join(nas, "big.bin"))
		True(t, err == nil, "the files stay where they are")
		r, err := pc.connect(nas, "Archive", true)
		if err != nil {
			t.Fatal(err)
		}
		Equal(t, r["name"], "Archive")
		back := as(t, "GET", "/folders", nil)
		Equal(t, []any{back.Get(0, "id"), srv.JSON(t, "GET", "/folders", nil, Token(marco)).Body}, []any{1, []any{}},
			"the same folder (its links work again), shared with nobody")
	})
}
