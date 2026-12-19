package entries_test

// The same requests the Node server answered, sent to the Go one on a fresh data folder: the answers (status, JSON
// with timestamps blanked, file headers), the notifications written and the rows left in the workspace's tables must
// be Node's. It covers notifications, mail, the history, versions and releases of the inventory, the export and
// import of one's data and the tour.
//
// Node's side is in testdata/node-answers.json (blanked as compared), so the test runs without Node. While Node is in
// the repository, NODE_GOLDEN=1 runs both servers as before, compares them live and records Node's side again
// (internal/golden); that switch goes away with Node.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"organizer/internal/apitest"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/golden"
	"organizer/internal/zip"

	_ "organizer/internal/chat"
	_ "organizer/internal/contacts"
	_ "organizer/internal/core"
	_ "organizer/internal/documents"
	_ "organizer/internal/entries"
	_ "organizer/internal/history"
	_ "organizer/internal/mail"
	_ "organizer/internal/thunderbird"
	_ "organizer/internal/tour"
	_ "organizer/internal/transfer"
	_ "organizer/internal/trash"
	_ "organizer/internal/workspaces"
)

type side struct {
	name    string
	url     string
	dir     string
	cookies map[string]string
}

type answer struct {
	status  int
	body    any
	headers map[string]string
}

var (
	isoRe    = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)
	isoInRe  = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)
	randInRe = regexp.MustCompile(`[0-9a-f]{32}`)
)

// todayIn replaces today's date (the computer's and UTC's: they differ around midnight) inside texts, such as the
// date line of a release's release.txt, with "<today>", so that the recorded answers hold on another day.
func todayIn(s string) string {
	now := time.Now()
	for _, d := range []string{now.Format("2006-01-02"), now.UTC().Format("2006-01-02")} {
		s = strings.ReplaceAll(s, d, "<today>")
	}
	return s
}

// dateRe is a date alone (a due date).
var dateRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)

// blankDates replaces every date alone with "<date>": the tour's due dates come from the real day (!today, !fri…),
// so only whether there is one is compared with the recorded answer.
func blankDates(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = blankDates(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = blankDates(e)
		}
		return out
	case string:
		if dateRe.MatchString(x) {
			return "<date>"
		}
	}
	return v
}

// blank replaces what differs between two runs: instants, random file names (also inside JSON kept as text, like
// the states of the history), today's date in texts.
func blank(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			switch k {
			case "stored":
				out[k] = "<blank>"
			default:
				out[k] = blank(e)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = blank(e)
		}
		return out
	case string:
		if isoRe.MatchString(x) {
			return "<ts>"
		}
		if strings.HasPrefix(x, "{") || strings.HasPrefix(x, "[") {
			return todayIn(randInRe.ReplaceAllString(isoInRe.ReplaceAllString(x, "<ts>"), "<rand>"))
		}
		return todayIn(x)
	}
	return v
}

// unzipped is a .zip answer as its files: name → text (organizer-export.json decoded); the files of an export
// (files/<random name>) as the sorted list of their contents.
func unzipped(t *testing.T, data []byte) any {
	files, names, err := zip.Unzip(data)
	if err != nil {
		return fmt.Sprintf("not a zip: %v", err)
	}
	out := map[string]any{}
	stored := []string{}
	for _, name := range names {
		b, err := files[name]()
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case name == "organizer-export.json":
			var v any
			json.Unmarshal(b, &v)
			out[name] = v
		case strings.HasPrefix(name, "files/"):
			stored = append(stored, string(b))
		default:
			out[name] = string(b)
		}
	}
	sort.Strings(stored)
	out["files/"] = stored
	return out
}

func (s *side) call(t *testing.T, as, method, path string, body any, raw []byte, ctype string) answer {
	t.Helper()
	var rd io.Reader
	if raw != nil {
		rd = bytes.NewReader(raw)
	} else if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, s.url+path, rd)
	req.Header.Set("X-Requested-With", "organizer")
	switch {
	case ctype != "":
		req.Header.Set("Content-Type", ctype)
	case raw == nil:
		req.Header.Set("Content-Type", "application/json")
	}
	if c := s.cookies[as]; c != "" {
		req.Header.Set("Cookie", c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	a := answer{status: res.StatusCode, headers: map[string]string{}}
	for _, h := range []string{"Content-Type", "Content-Disposition", "Content-Security-Policy", "X-Content-Type-Options", "Cache-Control"} {
		a.headers[h] = res.Header.Get(h)
	}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		json.Unmarshal(data, &a.body)
	} else if !strings.HasPrefix(res.Header.Get("Content-Type"), "application/zip") {
		a.body = string(data)
	} else {
		a.body = unzipped(t, data) // the bytes differ (zlib and Go compress differently): the files must not
	}
	for _, c := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "sid=") {
			s.cookies[as] = strings.SplitN(c, ";", 2)[0]
		}
	}
	return a
}

// startNodeOn runs the Node server on dir: only to record the goldens (NODE_GOLDEN=1).
func startNodeOn(t *testing.T, dir string) *side {
	t.Helper()
	node := golden.Node(t)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cmd := exec.Command(node, "--disable-warning=ExperimentalWarning", "server/index.js")
	cmd.Dir = config.AppRoot
	cmd.Env = append(os.Environ(), "DATA_DIR="+dir, fmt.Sprintf("PORT=%d", port), "HOST=127.0.0.1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		cmd.Wait()
	})
	s := &side{name: "node", url: fmt.Sprintf("http://127.0.0.1:%d", port), dir: dir, cookies: map[string]string{}}
	for i := 0; i < 100; i++ {
		if res, err := http.Get(s.url + "/healthz"); err == nil {
			res.Body.Close()
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("node server did not start: %s", out.String())
	return nil
}

// ref is an id saved from an earlier answer, put in a path ({name}) or a body (ref("name")).
type ref string

type step struct {
	as     string
	method string
	path   string
	body   any
	raw    string
	ctype  string
	save   string            // the answer's id is saved under this name
	key    string            // the answer's field to save under save instead of id
	saves  map[string]string // other keys of the answer saved: name → key
	only   []string
}

func fill(v any, ids map[string]float64) any {
	switch x := v.(type) {
	case ref:
		return ids[string(x)]
	case string:
		return placeholder.ReplaceAllStringFunc(x, func(m string) string { return fmt.Sprint(ids[m[1:len(m)-1]]) })
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[fill(k, ids).(string)] = fill(e, ids)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = fill(e, ids)
		}
		return out
	}
	return v
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// goldenFile has Node's side of every comparison, by key ("step 012 fede POST /api/entries", "answer: export",
// "table: SELECT …"), as decoded JSON after blanking.
const goldenFile = "testdata/node-answers.json"

// norm is v as decoded JSON (int64 and float64 alike, typed maps as generic ones): how both sides are compared.
func norm(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	json.Unmarshal(data, &out)
	return out
}

func TestSameAnswersAsNode(t *testing.T) {
	// sides: the Go server alone; with NODE_GOLDEN=1 the Node server first, then Go (the ids saved from the answers
	// are those of the first side: Node's when recording, as before).
	var sides []*side
	if golden.Update() {
		sides = append(sides, startNodeOn(t, filepath.Join(t.TempDir(), "node")))
	}
	gs := apitest.Start(t)
	g := &side{name: "go", url: gs.URL, dir: gs.Dir, cookies: map[string]string{}}
	sides = append(sides, g)
	first, gi := sides[0], len(sides)-1
	ids := map[string]float64{}
	const today = "2026-10-27"

	// check compares Go's value with Node's: the one just answered (recorded when NODE_GOLDEN=1) or the golden's.
	stored, recorded := map[string]any{}, map[string]any{}
	if golden.Update() {
		defer func() { golden.WriteJSON(t, goldenFile, recorded) }()
	} else {
		golden.ReadJSON(t, goldenFile, &stored)
	}
	check := func(key string, nodeV, goV any) (nv, gv any, ok bool) {
		t.Helper()
		gv = norm(goV)
		if golden.Update() {
			if _, dup := recorded[key]; dup {
				t.Fatalf("two comparisons named %q", key)
			}
			nv = norm(nodeV)
			recorded[key] = nv
		} else if nv, ok = stored[key]; !ok {
			t.Errorf("%s: not in %s (NODE_GOLDEN=1 records it, while Node is in the repository)", key, goldenFile)
			return nil, gv, false
		}
		return nv, gv, reflect.DeepEqual(nv, gv)
	}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }

	run := func(i int, st step) {
		t.Helper()
		path := placeholder.ReplaceAllStringFunc(st.path, func(m string) string {
			return fmt.Sprint(ids[m[1:len(m)-1]])
		})
		var raw []byte
		if st.raw != "" {
			raw = []byte(st.raw)
		}
		var answers []answer
		for _, s := range sides {
			answers = append(answers, s.call(t, st.as, st.method, path, fill(st.body, ids), raw, st.ctype))
		}
		a, b := answers[0], answers[gi]
		if m, ok := a.body.(map[string]any); ok {
			if st.save != "" {
				k := st.key
				if k == "" {
					k = "id"
				}
				ids[st.save], _ = m[k].(float64)
			}
			for name, k := range st.saves {
				ids[name], _ = m[k].(float64)
			}
		}
		pick := func(v any) any {
			m, ok := v.(map[string]any)
			if !ok || st.only == nil {
				return v
			}
			out := map[string]any{}
			for _, k := range st.only {
				if k == "shares" {
					// Node lists all the shares in one query, Go per area: the same rows in another order.
					l, _ := m[k].([]any)
					s := make([]string, len(l))
					for i, x := range l {
						s[i] = fmt.Sprint(x)
					}
					sort.Strings(s)
					out[k] = s
					continue
				}
				if k == "docs" || k == "mailThreads" {
					// Documents and conversations come newest first: two added in the same millisecond may come in
					// either order (with Node live the two servers rarely hit it; against the recording it shows).
					l, _ := m[k].([]any)
					l = append([]any{}, l...)
					sort.SliceStable(l, func(i, j int) bool {
						return l[i].(map[string]any)["id"].(float64) < l[j].(map[string]any)["id"].(float64)
					})
					out[k] = l
					continue
				}
				out[k] = m[k]
			}
			return out
		}
		if os.Getenv("DIFF_LOG") != "" { // DIFF_LOG=1 go test -v: every answer, to see what a step really did
			na, _ := json.Marshal(blank(pick(a.body)))
			t.Logf("step %d %s %s %s: %d %.300s", i, st.as, st.method, path, a.status, na)
		}
		rec := func(x answer) any {
			return map[string]any{"status": x.status, "body": blank(pick(x.body)), "headers": x.headers}
		}
		// The key has the path as written in the step (ids as {names}): the same whatever ids the run gave.
		if nv, gv, ok := check(fmt.Sprintf("step %03d %s %s %s", i, st.as, st.method, st.path), rec(a), rec(b)); !ok {
			t.Errorf("step %d %s %s %s:\n node %s\n go   %s", i, st.as, st.method, path, js(nv), js(gv))
		}
	}

	// The same people on both: fede (admin), anna and marco (members).
	for _, s := range sides {
		s.call(t, "fede", "POST", "/api/setup", map[string]any{"username": "fede", "password": "test-password"}, nil, "")
		for _, who := range []string{"anna", "marco"} {
			inv := s.call(t, "fede", "POST", "/api/admin/invites", nil, nil, "")
			code := inv.body.(map[string]any)["code"]
			s.call(t, who, "POST", "/api/register", map[string]any{"code": code, "username": who, "password": "test-password"}, nil, "")
		}
	}

	e := func(text string, extra ...any) map[string]any {
		b := map[string]any{"text": text, "today": today}
		for i := 0; i+1 < len(extra); i += 2 {
			b[extra[i].(string)] = extra[i+1]
		}
		return b
	}
	sync := []string{"projects", "entries", "logs", "entryDeps", "entryItems", "items", "itemAliases", "itemLinks", "entryProjects",
		"projectItems", "categoryColors", "attachments", "docs", "docKinds", "customDocKinds", "docNotes", "contacts", "shares",
		"itemVersions", "releases", "releaseItems", "projectTrees"}

	steps := []step{
		{as: "fede", method: "POST", path: "/api/contacts", body: map[string]any{"name": "Paolo Buyer", "email": "paolo@example.com"}, save: "paolo"},
		{as: "fede", method: "POST", path: "/api/contacts", body: map[string]any{"name": "Paola Other", "email": "paola@example.com", "hue": 12}},
		{as: "fede", method: "POST", path: "/api/contacts", body: map[string]any{"email": "bad email"}},
		{as: "fede", method: "POST", path: "/api/contacts", body: map[string]any{"phone": "123"}},
		{as: "fede", method: "POST", path: "/api/contacts", body: map[string]any{"name": "x", "hue": 360}},
		{as: "fede", method: "PATCH", path: "/api/contacts/{paolo}", body: map[string]any{"company": "ACME", "hue": nil}},
		{as: "anna", method: "PATCH", path: "/api/contacts/{paolo}", body: map[string]any{"company": "x"}},
		{as: "fede", method: "POST", path: "/api/entries", body: e("flash fw 2.3.1 #SCH-042 @rover !2026-11-25 +anna ++marco"), save: "e1"},
		{as: "fede", method: "GET", path: "/api/entries/{e1}"},
		{as: "anna", method: "GET", path: "/api/entries/{e1}"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("call the supplier !fri #sch-042, #PSU-12V/B (#R1) @Rover @mars +nobody ^{e1}"), save: "e2"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("wait ^1"), save: "e3"},
		{as: "fede", method: "PUT", path: "/api/entries/{e3}/after", body: map[string]any{"after_ids": []any{ref("e2"), ref("e2"), "x", nil}}},
		{as: "fede", method: "PUT", path: "/api/entries/{e3}/after", body: map[string]any{"after_ids": []any{ref("e2")}}},
		{as: "fede", method: "POST", path: "/api/entries/{e2}/after", body: map[string]any{"after_id": ref("e3")}},
		{as: "fede", method: "POST", path: "/api/entries/{e1}/after", body: map[string]any{"after_id": ref("e1")}},
		{as: "fede", method: "GET", path: "/api/entries/{e2}"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("n: met the supplier !mon"), save: "n1"},
		{as: "fede", method: "POST", path: "/api/entries/{n1}/after", body: map[string]any{"after_id": ref("e1")}},
		{as: "fede", method: "POST", path: "/api/entries", body: e("m: offer for the boards >Paolo"), save: "m1"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("m: offer >paol"), save: "m2"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("m: offer >paolo_buyer about SCH-042 sch42")},
		{as: "fede", method: "POST", path: "/api/entries", body: e("team meeting +all", "kind", "note")},
		{as: "fede", method: "POST", path: "/api/entries", body: e("repaint !eventually", "client_id", "c-1", "done", "2026-10-20T10:00:00.000Z"), save: "cl"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("repaint again", "client_id", "c-1")},
		{as: "fede", method: "POST", path: "/api/entries", body: e("mount wheels", "parent_id", ref("e1")), save: "sub"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("tighten", "parent_id", ref("sub"), "project_id", ref("e1"))},
		{as: "fede", method: "POST", path: "/api/entries", body: e("   ")},
		{as: "fede", method: "POST", path: "/api/entries", body: e("@rover !fri")},
		{as: "fede", method: "POST", path: "/api/entries", body: e("x", "parent_id", 999999)},
		{as: "anna", method: "POST", path: "/api/entries", body: e("mine too @rover")},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"title": "call them v2 !2026-11-02 @lab +marco", "today": today}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"due": "tomorrow", "today": today}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"due": "eventually", "today": today}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"due": "2026-12-01", "today": today}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"due": "!no", "today": today}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"due": "someday"}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"title": "   "}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"kind": "bogus"}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e2}", body: map[string]any{"archived": true}},
		{as: "fede", method: "PATCH", path: "/api/entries/{n1}", body: map[string]any{"archived": true, "pinned": true, "notes": "see [[voce:t{e1}]] #NEW-1"}},
		{as: "fede", method: "PATCH", path: "/api/entries/{n1}", body: map[string]any{"title": "t: now a todo"}},
		{as: "fede", method: "PATCH", path: "/api/entries/{e1}", body: map[string]any{"done": true}},
		{as: "fede", method: "PATCH", path: "/api/entries/{m1}", body: map[string]any{"done": true}},
		{as: "fede", method: "PATCH", path: "/api/entries/{m1}", body: map[string]any{"awaiting": false, "mail_subject": "Re: offer", "mail_cc": " ", "contact": "x@example.com"}},
		{as: "fede", method: "PATCH", path: "/api/entries/{m1}", body: map[string]any{"assignee_id": ref("anna_id")}},
		{as: "fede", method: "POST", path: "/api/entries/{e2}/log", body: map[string]any{"text": "found it +anna ++marco !fri #SCH-042", "today": today}},
		{as: "fede", method: "POST", path: "/api/entries/{e2}/log", body: map[string]any{"text": "   "}},
		{as: "fede", method: "POST", path: "/api/entries/{e2}/log", body: map[string]any{"text": "!no"}},
		{as: "fede", method: "GET", path: "/api/entries/{e2}"},
		{as: "fede", method: "POST", path: "/api/entries/{e2}/projects", body: map[string]any{"project_id": 1}},
		{as: "fede", method: "DELETE", path: "/api/entries/{e2}/projects/1"},
		{as: "fede", method: "DELETE", path: "/api/entries/{e2}/projects/2"},
		{as: "fede", method: "DELETE", path: "/api/entries/{e3}/after/{e2}"},
		{as: "fede", method: "POST", path: "/api/refs", body: map[string]any{"refs": []any{[]any{"voce", ref("e1")}, []any{"voce", 999}, []any{"progetto", 1}, []any{"contatto", ref("paolo")},
			[]any{"doc", 1}, []any{"nota", 1}, []any{"voce"}, "vx", []any{"x", 1}}}},
		{as: "anna", method: "POST", path: "/api/refs", body: map[string]any{"refs": []any{[]any{"voce", ref("e1")}, []any{"voce", ref("e2")}, []any{"contatto", ref("paolo")}}}},
		{as: "fede", method: "GET", path: "/api/backlinks/voce/{e1}"},
		{as: "fede", method: "GET", path: "/api/backlinks/articolo/1"},
		{as: "fede", method: "GET", path: "/api/backlinks/contatto/{paolo}"},
		{as: "fede", method: "GET", path: "/api/backlinks/bogus/1"},
		{as: "fede", method: "GET", path: "/api/archive?q=flash"},
		// projects
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "Città nuova! Ünïcode", "share": []any{"anna", "all"}}, save: "p1"},
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "Città nuova! Ünïcode"}},
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "x", "tag": "rover"}},
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "x", "tag": "!!"}},
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "x", "share": []any{"nobody", "ghost"}}},
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "Sub", "parent_id": ref("p1")}, save: "p2"},
		{as: "fede", method: "PATCH", path: "/api/projects/{p1}", body: map[string]any{"parent_id": ref("p2")}},
		{as: "fede", method: "PATCH", path: "/api/projects/{p1}", body: map[string]any{"status": "paused", "hue": "200", "notes": " n ", "tag": "Ünï Tag"}},
		{as: "fede", method: "PATCH", path: "/api/projects/{p1}", body: map[string]any{"status": "nope"}},
		{as: "fede", method: "PATCH", path: "/api/projects/{p1}", body: map[string]any{"hue": 1.5}},
		{as: "fede", method: "PATCH", path: "/api/projects/{p1}", body: map[string]any{"tag": "rover"}},
		{as: "fede", method: "POST", path: "/api/projects/{p1}/items", body: map[string]any{"code": "#PRJ-100"}},
		{as: "fede", method: "POST", path: "/api/projects/{p1}/items", body: map[string]any{"code": "-bad"}},
		{as: "fede", method: "DELETE", path: "/api/projects/{p1}/items/1"},
		{as: "anna", method: "DELETE", path: "/api/projects/{p1}"},
		{as: "fede", method: "PUT", path: "/api/categories/color", body: map[string]any{"name": "boards", "hue": 30}},
		{as: "fede", method: "PUT", path: "/api/categories/color", body: map[string]any{"name": "cables", "hue": 40}},
		{as: "fede", method: "PUT", path: "/api/categories/color", body: map[string]any{"name": "cables", "hue": ""}},
		{as: "fede", method: "PUT", path: "/api/categories/color", body: map[string]any{"name": "boards"}},
		{as: "fede", method: "PUT", path: "/api/categories/color", body: map[string]any{"hue": 3}},
		// items
		{as: "fede", method: "POST", path: "/api/items", body: map[string]any{"code": "BRD-001", "name": "board", "url": "example.com/x", "qty": "4", "status": "evaluation", "project_id": ref("p1")}, save: "i1"},
		{as: "fede", method: "POST", path: "/api/items", body: map[string]any{"code": "BRD-001"}},
		{as: "fede", method: "POST", path: "/api/items", body: map[string]any{"code": "BRD-002", "qty": 1.5}},
		{as: "fede", method: "POST", path: "/api/items", body: map[string]any{"code": "BRD-002", "status": "gone"}},
		{as: "fede", method: "POST", path: "/api/items", body: map[string]any{"code": "bad code"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/aliases", body: map[string]any{"code": "#BRD-1"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/aliases", body: map[string]any{"code": "brd-001"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/aliases", body: map[string]any{"code": "SCH-042"}},
		{as: "fede", method: "POST", path: "/api/entries", body: e("solder #BRD-1 and #BRD-001; (#brd-001.)")},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"code": "BRD-1"}},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"code": "BRD-100", "qty": nil, "notes": "n"}},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"code": "SCH-042"}},
		{as: "fede", method: "DELETE", path: "/api/items/{i1}/aliases/BRD-001"},
		{as: "fede", method: "DELETE", path: "/api/items/{i1}/aliases/NOPE"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/children", body: map[string]any{"code": "CHD-1"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/children", body: map[string]any{"code": "BRD-100"}},
		{as: "fede", method: "DELETE", path: "/api/items/{i1}/children/999"},
		// documents
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs?name=Data%20sheet.pdf&kind=datasheet&label=DS", raw: "%PDF-1", ctype: "application/pdf", save: "d1"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs?name=fw.bin&kind=firmware&version=2.3.1", raw: "fw 2.3.1", save: "fw"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs?name=fw.bin&kind=firmware", raw: "", ctype: "application/octet-stream"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs", body: map[string]any{"url": "https://example.com/repo", "label": "Repo", "kind": "nope"}, save: "link"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs", body: map[string]any{"url": "ftp://x"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs?name=data.json", raw: `{"a":1}`, ctype: "application/json", save: "dj"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/docs?name=photo&label=Front%20%22view%22%20%E2%9C%93%F0%9F%98%80", raw: "img", ctype: "image/png", save: "ph"},
		{as: "fede", method: "GET", path: "/api/docs/{d1}/file"},
		{as: "fede", method: "GET", path: "/api/docs/{d1}/file?inline=1"},
		{as: "fede", method: "GET", path: "/api/docs/{ph}/file?inline=1"},
		{as: "fede", method: "GET", path: "/api/docs/{dj}/file?inline=1"},
		{as: "fede", method: "GET", path: "/api/docs/{link}/file"},
		{as: "fede", method: "POST", path: "/api/docs/{fw}/file?name=fw2.bin&version=2.4.0", raw: "fw 2.4.0"},
		{as: "fede", method: "POST", path: "/api/docs/{link}/file?name=x.bin", raw: "x"},
		{as: "fede", method: "PATCH", path: "/api/docs/{d1}", body: map[string]any{"label": "Data sheet.", "kind": "manuale", "version": "B"}},
		{as: "fede", method: "PATCH", path: "/api/docs/{fw}", body: map[string]any{"kind": "altro"}},
		{as: "fede", method: "PATCH", path: "/api/docs/{fw}", body: map[string]any{"item_id": 999}},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/copy", body: map[string]any{"item_id": ref("i1")}},
		{as: "fede", method: "POST", path: "/api/docs/{link}/copy", body: map[string]any{"item_id": ref("i1")}},
		{as: "fede", method: "GET", path: "/api/items/{i1}/docs.zip"},
		{as: "fede", method: "GET", path: "/api/items/999/docs.zip"},
		{as: "fede", method: "POST", path: "/api/doc-kinds", body: map[string]any{"name": " Gerber Files "}},
		{as: "fede", method: "POST", path: "/api/doc-kinds", body: map[string]any{"name": "gerber-files"}},
		{as: "fede", method: "POST", path: "/api/doc-kinds", body: map[string]any{"name": "a/b"}},
		{as: "fede", method: "PATCH", path: "/api/docs/{d1}", body: map[string]any{"kind": "gerber-files"}},
		{as: "fede", method: "DELETE", path: "/api/doc-kinds/firmware"},
		{as: "fede", method: "DELETE", path: "/api/doc-kinds/gerber-files"},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/notes", body: map[string]any{"text": "wrong pinout +anna  here", "page": 2, "x": 0.25, "y": 0.75,
			"quote": " Pin 3\n is  GND ", "marks": []any{[]any{2, 0.1, 0.2, 0.30004, -0.005}}}, save: "dn"},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/notes", body: map[string]any{"text": "general +nobody"}},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/notes", body: map[string]any{"text": "3d", "page": 1, "x": 0.5, "y": 0.5, "z": 0.5, "marks": []any{[]any{1, 0, 0, 0, 0}}}},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/notes", body: map[string]any{"text": "bad", "page": 0, "x": 0, "y": 0}},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/notes", body: map[string]any{"text": "bad", "page": 1, "x": 0, "y": 0, "marks": []any{[]any{1, 2, 0, 0, 0}}}},
		{as: "fede", method: "POST", path: "/api/docs/{d1}/notes", body: map[string]any{"text": "+anna"}},
		{as: "fede", method: "PATCH", path: "/api/doc-notes/{dn}", body: map[string]any{"text": "fixed +marco", "resolved": true, "page": nil}},
		{as: "anna", method: "PATCH", path: "/api/doc-notes/{dn}", body: map[string]any{"text": "mine +all"}},
		{as: "anna", method: "DELETE", path: "/api/doc-notes/{dn}"},
		// history, versions, releases (history.js)
		{as: "fede", method: "GET", path: "/api/items/{i1}/history"},
		{as: "fede", method: "GET", path: "/api/items/999/history"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{}, save: "v1", saves: map[string]string{"h1": "history_id"}},
		{as: "fede", method: "GET", path: "/api/items/{i1}/history/{h1}"},
		{as: "fede", method: "GET", path: "/api/items/{i1}/history/99999"},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}/history/{h1}", body: map[string]any{"note": "  checked on the bench "}},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}/history/{h1}", body: map[string]any{}},
		{as: "fede", method: "GET", path: "/api/items/{i1}/history/{h1}/docs/{fw}/file"},
		{as: "fede", method: "GET", path: "/api/items/{i1}/history/{h1}/docs/{d1}/file?inline=1"},
		{as: "fede", method: "GET", path: "/api/items/{i1}/history/{h1}/docs/99999/file"},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"location": "Shelf B2"}},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"location": "Shelf B3"}},
		{as: "anna", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"location": "Shelf B4", "notes": "moved"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/aliases", body: map[string]any{"code": "BRD-1B"}},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"qty": 7}},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"qty": nil}},
		{as: "fede", method: "GET", path: "/api/items/{i1}/history"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{"tag": "1.0.0"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{"tag": "bad tag!"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{"bump": "major", "note": "big one"}, save: "v2"},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{"tag": "rev-B"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{"history_id": ref("h1"), "bump": "patch"}},
		{as: "fede", method: "POST", path: "/api/items/{i1}/versions", body: map[string]any{"history_id": 99999}},
		{as: "fede", method: "PATCH", path: "/api/item-versions/{v1}", body: map[string]any{"tag": " rev-A ", "note": "first build"}},
		{as: "fede", method: "PATCH", path: "/api/item-versions/{v1}", body: map[string]any{"tag": "rev-B"}},
		{as: "fede", method: "PATCH", path: "/api/item-versions/99999", body: map[string]any{"note": "x"}},
		{as: "fede", method: "POST", path: "/api/releases", body: map[string]any{"item_id": ref("i1"), "name": "Board R1", "notes": "for the fair", "pick": map[string]any{"{i1}": ref("v1")}}, save: "r1"},
		{as: "fede", method: "POST", path: "/api/releases", body: map[string]any{"item_id": ref("i1"), "name": " "}},
		{as: "fede", method: "POST", path: "/api/releases", body: map[string]any{"item_id": ref("i1"), "name": "X", "pick": map[string]any{"{i1}": 99999}}},
		{as: "fede", method: "POST", path: "/api/releases", body: map[string]any{"item_id": 99999, "name": "X"}},
		{as: "fede", method: "POST", path: "/api/releases", body: map[string]any{"item_id": ref("i1"), "name": "Board R2", "pick": []any{"x"}}, save: "r2"},
		{as: "fede", method: "GET", path: "/api/releases/{r1}"},
		{as: "fede", method: "GET", path: "/api/releases/{r2}"},
		{as: "fede", method: "GET", path: "/api/releases/99999"},
		{as: "fede", method: "GET", path: "/api/releases/{r1}/items/{i1}/docs/{fw}/file"},
		{as: "fede", method: "GET", path: "/api/releases/{r1}/items/999/docs/{fw}/file"},
		{as: "fede", method: "GET", path: "/api/releases/{r1}/files.zip"},
		{as: "fede", method: "PATCH", path: "/api/releases/{r1}", body: map[string]any{"name": "", "notes": "  n2 "}},
		{as: "fede", method: "PATCH", path: "/api/releases/{r2}", body: map[string]any{"name": "Board: R2 / final?"}},
		{as: "fede", method: "GET", path: "/api/releases/{r2}/files.zip"},
		{as: "fede", method: "DELETE", path: "/api/item-versions/{v1}"},
		{as: "fede", method: "POST", path: "/api/projects/{p1}/trees", body: map[string]any{"code": "#BRD-100"}},
		{as: "fede", method: "POST", path: "/api/projects/{p1}/trees", body: map[string]any{"code": "BRD-1B"}},
		{as: "fede", method: "POST", path: "/api/projects/{p1}/trees", body: map[string]any{"code": "NOPE-1"}},
		{as: "anna", method: "POST", path: "/api/projects/{p1}/trees", body: map[string]any{"code": "BRD-100"}},
		{as: "fede", method: "GET", path: "/api/projects/{p1}/activity"},
		{as: "fede", method: "GET", path: "/api/projects/{p1}/activity?deep=1&limit=2"},
		{as: "fede", method: "GET", path: "/api/projects/999/activity"},
		{as: "fede", method: "GET", path: "/api/sync", only: sync},
		{as: "fede", method: "DELETE", path: "/api/projects/{p1}/trees/{i1}"},
		{as: "fede", method: "DELETE", path: "/api/releases/{r2}"},
		{as: "fede", method: "DELETE", path: "/api/releases/{r2}"},
		{as: "fede", method: "PATCH", path: "/api/items/{i1}", body: map[string]any{"name": "board v2"}},
		// sharing
		{as: "fede", method: "PUT", path: "/api/shares/project/{p1}", body: map[string]any{"users": []any{ref("marco_id"), "x", ref("fede_id")}, "all": false}},
		{as: "fede", method: "PUT", path: "/api/shares/contact/{paolo}", body: map[string]any{"users": []any{ref("anna_id")}, "all": 1}},
		{as: "fede", method: "PUT", path: "/api/shares/docnote/{dn}", body: map[string]any{"users": []any{ref("anna_id"), ref("marco_id")}}},
		{as: "fede", method: "PUT", path: "/api/shares/entry/{e2}", body: map[string]any{"users": []any{ref("anna_id")}}},
		{as: "anna", method: "PUT", path: "/api/shares/entry/{e2}", body: map[string]any{"users": []any{}}},
		{as: "fede", method: "PUT", path: "/api/shares/bogus/1", body: map[string]any{}},
		{as: "fede", method: "PUT", path: "/api/shares/entry/99999", body: map[string]any{}},
		{as: "fede", method: "GET", path: "/api/sync", only: sync},
		{as: "anna", method: "GET", path: "/api/sync", only: sync},
		// a member with restricted permissions
		{as: "fede", method: "PATCH", path: "/api/admin/users/{anna_id}", body: map[string]any{"perms": map[string]any{"magazzino": "read", "mail": "none", "progetti": "read", "contatti": "none"}}},
		{as: "anna", method: "POST", path: "/api/entries", body: e("check #NEW-9 and #BRD-100", "today", today), save: "a1"},
		{as: "anna", method: "POST", path: "/api/entries", body: e("plan @newplan")},
		{as: "anna", method: "POST", path: "/api/entries", body: e("m: offer >a@example.com")},
		{as: "anna", method: "PATCH", path: "/api/entries/{a1}", body: map[string]any{"kind": "mail"}},
		{as: "anna", method: "POST", path: "/api/items", body: map[string]any{"code": "PRM-001"}},
		{as: "anna", method: "POST", path: "/api/projects", body: map[string]any{"name": "Mine"}},
		{as: "anna", method: "POST", path: "/api/contacts", body: map[string]any{"name": "x"}},
		{as: "anna", method: "GET", path: "/api/entries/{m1}"},
		{as: "anna", method: "POST", path: "/api/refs", body: map[string]any{"refs": []any{[]any{"voce", ref("m1")}, []any{"progetto", ref("p1")}, []any{"contatto", ref("paolo")}}}},
		{as: "anna", method: "GET", path: "/api/backlinks/articolo/{i1}"},
		{as: "anna", method: "GET", path: "/api/sync", only: append(sync, "trashCount")},
		{as: "fede", method: "POST", path: "/api/entries", body: e("old one", "done", "2020-01-02T03:04:05.678Z")},
		{as: "fede", method: "GET", path: "/api/archive"},
		{as: "fede", method: "GET", path: "/api/archive?q=old"},
		// deletions and the trash
		{as: "fede", method: "DELETE", path: "/api/entries/{e1}"},
		{as: "fede", method: "DELETE", path: "/api/logs/1"},
		{as: "anna", method: "DELETE", path: "/api/logs/2"},
		{as: "fede", method: "DELETE", path: "/api/docs/{ph}"},
		{as: "fede", method: "DELETE", path: "/api/contacts/{paolo}"},
		{as: "fede", method: "DELETE", path: "/api/projects/{p2}"},
		{as: "fede", method: "DELETE", path: "/api/items/{i1}"},
		{as: "fede", method: "POST", path: "/api/entries", body: e("bring back @sub #BRD-100")},
		{as: "fede", method: "GET", path: "/api/trash"},
		{as: "anna", method: "GET", path: "/api/trash"},
		{as: "fede", method: "POST", path: "/api/trash/entry/{e1}/restore"},
		{as: "fede", method: "POST", path: "/api/trash/bogus/1/restore"},
		{as: "fede", method: "POST", path: "/api/trash/doc/{ph}/restore"},
		{as: "anna", method: "DELETE", path: "/api/trash/contact/{paolo}"},
		{as: "fede", method: "DELETE", path: "/api/trash/doc/{ph}"},
		{as: "fede", method: "DELETE", path: "/api/entries/{e3}"},
		{as: "anna", method: "DELETE", path: "/api/trash"},
		{as: "fede", method: "DELETE", path: "/api/trash"},
		{as: "fede", method: "GET", path: "/api/trash"},
		{as: "fede", method: "GET", path: "/api/sync", only: append(sync, "trashCount")},
		// mail: conversations and topics (thunderbird.js), mails written in the app (mail.js), automatic links
		{as: "fede", method: "POST", path: "/api/items", body: map[string]any{"code": "SCH-044", "name": "board"}, save: "sch"},
		{as: "fede", method: "POST", path: "/api/projects", body: map[string]any{"name": "Mail rover", "tag": "mailrover"}, save: "pm"},
		{as: "fede", method: "POST", path: "/api/mail/identities", body: map[string]any{"addresses": []any{"Fede <fede@lab.example>", "bad", "fede@lab.example", 3}}},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": "<q1@supplier.example>", "from": "Ada \"Bianchi\" <ada@supplier.example>",
			"to": "fede@lab.example, anna@lab.example", "cc": "bob@supplier.example", "subject": "Quote for sch44", "body": "Please confirm SCH.044 for @mailrover and R1",
			"inbox": true, "references": []any{"<older@supplier.example>", 5}, "attachments": []any{map[string]any{"name": "q.pdf", "part": "1.2", "size": 10, "type": "application/pdf"}, "old.txt", nil}},
			save: "th", key: "thread"},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": "<older@supplier.example>", "from": "fede@lab.example", "to": "ada@supplier.example",
			"subject": "Quote", "body": "a quote please", "direction": "out", "history": true, "thread": ref("th"), "date": "2026-10-01T10:00:00.000Z"}},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": "<spam@x.example>", "from": "x@x.example", "subject": "Offer"}},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": " "}},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": "<q2@supplier.example>", "from": "Bob <bob@supplier.example>",
			"subject": "Re: Fwd: Quote for SCH-44", "body": "and for the bench", "inbox": true}, save: "th2", key: "thread"},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": "<q3@other.example>", "from": "carl@other.example",
			"subject": "Something else", "body": "", "inbox": true}, save: "th3", key: "thread"},
		{as: "fede", method: "GET", path: "/api/mail/threads/{th}"},
		{as: "anna", method: "GET", path: "/api/mail/threads/{th}"},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th}", body: map[string]any{"read": true, "starred": true, "hue": 200.6, "subject": "Quote SCH-044"}, save: "tp", key: "topic"},
		{as: "fede", method: "GET", path: "/api/mail/topics/{tp}"},
		{as: "fede", method: "GET", path: "/api/mail/reads"},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th}", body: map[string]any{"archived": true}},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th}", body: map[string]any{"archived": false, "hue": nil}},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th}", body: map[string]any{"read": false, "hue": -4}},
		{as: "fede", method: "PATCH", path: "/api/mail/topics/{tp}", body: map[string]any{"title": "Quotes", "hue": "", "starred": 1}},
		{as: "fede", method: "PATCH", path: "/api/mail/topics/{tp}", body: map[string]any{"title": " ", "hue": "400"}},
		{as: "fede", method: "GET", path: "/api/mail/messages/1"},
		{as: "fede", method: "PATCH", path: "/api/mail/messages/1", body: map[string]any{"read": true}},
		{as: "fede", method: "GET", path: "/api/mail/reads"},
		{as: "fede", method: "POST", path: "/api/mail/threads/{th}/links", body: map[string]any{"kind": "progetto", "id": ref("pm")}},
		{as: "fede", method: "POST", path: "/api/mail/threads/{th}/links", body: map[string]any{"kind": "bogus", "id": 1}},
		{as: "fede", method: "POST", path: "/api/mail/threads/{th}/links", body: map[string]any{"kind": "doc", "id": 99999}},
		{as: "fede", method: "DELETE", path: "/api/mail/threads/{th}/links/articolo/{sch}"},
		{as: "fede", method: "DELETE", path: "/api/mail/threads/{th}/links/bogus/1"},
		{as: "fede", method: "POST", path: "/api/mail/topics/{tp}/links", body: map[string]any{"kind": "contatto", "id": 1}},
		{as: "fede", method: "DELETE", path: "/api/mail/topics/{tp}/links/contatto/1"},
		{as: "fede", method: "GET", path: "/api/mail/search?q=quote%20sch"},
		{as: "fede", method: "GET", path: "/api/mail/search?q=bob"},
		{as: "fede", method: "GET", path: "/api/mail/search?q=x"},
		{as: "fede", method: "POST", path: "/api/mail/messages/1/reply", body: map[string]any{"all": true}, save: "re1"},
		{as: "fede", method: "GET", path: "/api/entries/{re1}"},
		{as: "fede", method: "POST", path: "/api/mail/threads/{th}/draft", save: "dr1"},
		{as: "fede", method: "PATCH", path: "/api/entries/{dr1}", body: map[string]any{"notes": "see [[voce:{re1}]] and #SCH-044 for [[progetto:{pm}]]", "mail_subject": "Re: about #SCH-044"}},
		{as: "fede", method: "POST", path: "/api/entries/{dr1}/attachments?name=list.csv", raw: "a,b\n", ctype: "text/csv", save: "att"},
		{as: "fede", method: "GET", path: "/api/attachments/{att}/file"},
		{as: "fede", method: "POST", path: "/api/entries/{dr1}/attachments", body: map[string]any{"doc_id": 99999}},
		{as: "anna", method: "DELETE", path: "/api/attachments/{att}"},
		{as: "fede", method: "POST", path: "/api/mail/topics/{tp}/draft", save: "nd"},
		{as: "fede", method: "PATCH", path: "/api/entries/{nd}", body: map[string]any{"title": "Fresh subject #SCH-044"}},
		{as: "fede", method: "POST", path: "/api/entries/{nd}/compose"},
		// shared with anna: she reads it and prepares a reply that fede sends
		{as: "fede", method: "PATCH", path: "/api/admin/users/{anna_id}", body: map[string]any{"perms": nil}},
		{as: "anna", method: "GET", path: "/api/mail/threads/{th}"},
		{as: "fede", method: "PUT", path: "/api/shares/mail/{th}", body: map[string]any{"users": []any{ref("anna_id")}}},
		{as: "anna", method: "GET", path: "/api/mail/threads/{th}"},
		{as: "anna", method: "PATCH", path: "/api/mail/messages/1", body: map[string]any{"read": false}},
		{as: "anna", method: "PATCH", path: "/api/mail/threads/{th}", body: map[string]any{"archived": true}},
		{as: "anna", method: "POST", path: "/api/mail/messages/1/reply", body: map[string]any{"all": false}, save: "re2"},
		{as: "anna", method: "POST", path: "/api/entries/{re2}/send"},
		{as: "anna", method: "DELETE", path: "/api/mail/threads/{th}/links/progetto/{pm}"},
		{as: "anna", method: "POST", path: "/api/mail/threads/{th}/links", body: map[string]any{"kind": "articolo", "id": ref("sch")}},
		{as: "anna", method: "GET", path: "/api/sync", only: []string{"mailTopics", "topicLinks", "mailThreads", "mailMsgs", "threadLinks", "shares"}},
		// topics: moved, merged, its own again, trashed and restored
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th2}", body: map[string]any{"topic": ref("tp")}},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th3}", body: map[string]any{"topic": 99999}},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th2}", body: map[string]any{"topic": "new"}, save: "tp2", key: "topic"},
		{as: "fede", method: "POST", path: "/api/mail/topics/{tp2}/merge", body: map[string]any{"into": ref("tp")}},
		{as: "fede", method: "PATCH", path: "/api/mail/threads/{th3}", body: map[string]any{"topic": "new"}, save: "tp3", key: "topic"},
		{as: "fede", method: "DELETE", path: "/api/mail/threads/{th3}"},
		{as: "fede", method: "POST", path: "/api/mail/incoming", body: map[string]any{"message_id": "<q3@other.example>", "from": "carl@other.example", "subject": "Something else", "inbox": true}},
		{as: "fede", method: "GET", path: "/api/trash"},
		{as: "fede", method: "POST", path: "/api/trash/thread/{th3}/restore"},
		{as: "fede", method: "DELETE", path: "/api/mail/topics/{tp}"},
		{as: "fede", method: "DELETE", path: "/api/mail/topics/{tp}"},
		{as: "fede", method: "GET", path: "/api/mail/workspaces"},
		{as: "fede", method: "GET", path: "/api/mail/backfill"},
		{as: "fede", method: "GET", path: "/api/mail/outbox"},
		{as: "fede", method: "GET", path: "/api/mail/watch"},
		{as: "fede", method: "GET", path: "/api/mail/fetches"},
		{as: "fede", method: "PATCH", path: "/api/items/{sch}", body: map[string]any{"code": "SCH-045"}},
		{as: "fede", method: "GET", path: "/api/sync", only: append(sync, "trashCount", "mailTopics", "topicLinks", "mailThreads", "mailMsgs", "threadLinks", "myAddresses")},
	}

	// The ids of the people (the same on both).
	for _, who := range []string{"fede", "anna", "marco"} {
		me := first.call(t, who, "GET", "/api/me", nil, nil, "")
		ids[who+"_id"], _ = me.body.(map[string]any)["user"].(map[string]any)["id"].(float64)
	}
	for i, st := range steps {
		run(i, st)
	}

	// Rows of a database of each side, blanked (the workspace's own: wsFile).
	rows := func(s *side, file, q string) []map[string]any {
		d := db.OpenSqlite(filepath.Join(s.dir, file))
		defer d.Close()
		var out []map[string]any
		for _, r := range d.All(q) {
			m := map[string]any{}
			for k, v := range r.Map() {
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				m[k] = v
			}
			out = append(out, blank(m).(map[string]any))
		}
		return out
	}
	wsFile := func(s *side) string {
		d := db.OpenSqlite(filepath.Join(s.dir, "accounts.db"))
		defer d.Close()
		return d.Get("SELECT file FROM workspaces ORDER BY id LIMIT 1").Str("file")
	}
	// compare checks the answers of both sides to a request made by code (not a step).
	compare := func(what string, a, b answer, only ...string) {
		t.Helper()
		pick := func(v any) any {
			m, ok := v.(map[string]any)
			if !ok || only == nil {
				return v
			}
			out := map[string]any{}
			for _, k := range only {
				out[k] = m[k]
			}
			// Documents and conversations come newest first: those added in the same millisecond in either order.
			for _, k := range []string{"docs", "mailThreads"} {
				if l, ok := out[k].([]any); ok {
					l = append([]any{}, l...)
					sort.SliceStable(l, func(i, j int) bool {
						return l[i].(map[string]any)["id"].(float64) < l[j].(map[string]any)["id"].(float64)
					})
					out[k] = l
				}
			}
			return out
		}
		rec := func(x answer) any {
			body := blank(pick(x.body))
			if what == "tour workspace" {
				body = blankDates(body)
			}
			return map[string]any{"status": x.status, "body": body}
		}
		if nv, gv, ok := check("answer: "+what, rec(a), rec(b)); !ok {
			t.Errorf("%s:\n node %s\n go   %s", what, js(nv), js(gv))
		}
	}
	raw := func(s *side, as, method, path string, body []byte, ctype string) (answer, []byte) {
		req, _ := http.NewRequest(method, s.url+path, bytes.NewReader(body))
		req.Header.Set("X-Requested-With", "organizer")
		req.Header.Set("Content-Type", ctype)
		req.Header.Set("Cookie", s.cookies[as])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		a := answer{status: res.StatusCode}
		if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
			json.Unmarshal(data, &a.body)
		} else if res.Header.Get("Content-Type") == "application/zip" {
			a.body = unzipped(t, data)
		}
		return a, data
	}

	// Export and import (transfer.js): anna's data (with her draft in fede's conversation), taken by each server
	// into a new workspace of hers, twice (the second time nothing is doubled). Each side imports its own export;
	// the exports themselves must be the same.
	var exp, imp1, imp2, after, bad [2]answer
	for i, s := range sides {
		var data []byte
		exp[i], data = raw(s, "anna", "GET", "/api/export", nil, "")
		s.call(t, "anna", "POST", "/api/workspaces", map[string]any{"name": "Elsewhere"}, nil, "")
		imp1[i], _ = raw(s, "anna", "POST", "/api/import", data, "application/zip")
		imp2[i], _ = raw(s, "anna", "POST", "/api/import", data, "application/zip")
		bad[i], _ = raw(s, "anna", "POST", "/api/import", []byte("not a zip"), "application/zip")
		after[i] = s.call(t, "anna", "GET", "/api/sync", nil, nil, "")
	}
	compare("export", exp[0], exp[gi])
	compare("first import", imp1[0], imp1[gi])
	compare("second import", imp2[0], imp2[gi])
	compare("import of something else", bad[0], bad[gi])
	compare("sync after the import", after[0], after[gi], append(sync, "trashCount")...)

	// Export and import with mail (written straight into the tables, with ids far from the steps' ones): marco's
	// conversation, topic, message, attachment with its file, links, and texts that name them; into a new
	// workspace of his on each side, where the tables must come out the same.
	for _, s := range sides {
		d := db.OpenSqlite(filepath.Join(s.dir, wsFile(s)))
		uid := ids["marco_id"]
		now := "2026-10-27T10:00:00.000Z"
		d.Exec("INSERT INTO mail_topics (id, owner_id, title, created_at) VALUES (9001, ?, 'Offer for the boards', ?)", uid, now)
		d.Exec("INSERT INTO mail_threads (id, owner_id, topic_id, subject, last_at, created_at) VALUES (9001, ?, 9001, 'Offer for the boards', ?, ?)", uid, now, now)
		d.Exec(`INSERT INTO entries (id, kind, title, notes, contact, created_by, created_at, updated_at, thread_id, mail_subject)
      VALUES (9001, 'mail', 'offer for the boards', 'as in [[mail:t9001]] and [[topic:9001]], see [[voce:9002]] and [[doc:{d1}]]', 'buyer@example.com', ?, ?, ?, 9001, 'Offer #BRD-100')`, uid, now, now)
		d.Exec("INSERT INTO entries (id, kind, title, created_by, created_at, updated_at) VALUES (9002, 'todo', 'follow up the #offer', ?, ?, ?)", uid, now, now)
		d.Exec(`INSERT INTO mail_messages (id, thread_id, entry_id, direction, message_id, from_addr, to_addr, subject, body, date, created_at)
      VALUES (9001, 9001, 9001, 'out', '<offer-1@example.com>', 'marco', 'buyer@example.com', 'Offer', 'Hello', ?, ?)`, now, now)
		d.Exec("UPDATE entries SET reply_to = 9001 WHERE id = 9002")
		d.Exec("INSERT INTO mail_attachments (id, entry_id, doc_id, filename, mime, size, stored, created_by, created_at) VALUES (9001, 9001, NULL, 'offer.txt', 'text/plain', 9, 'feedc0de000000000000000000009001', ?, ?)", uid, now)
		os.WriteFile(filepath.Join(s.dir, "uploads", "feedc0de000000000000000000009001"), []byte("the offer"), 0o644)
		d.Exec("INSERT INTO mail_attachments (id, entry_id, doc_id, filename, mime, size, stored, created_by, created_at) VALUES (9002, 9001, ?, 'DS', 'application/pdf', 6, NULL, ?, ?)", ids["d1"], uid, now)
		d.Exec("INSERT INTO mail_thread_links (thread_id, kind, target_id) VALUES (9001, 'articolo', ?), (9001, 'voce', 9002)", ids["i1"])
		d.Exec("INSERT INTO mail_topic_links (topic_id, kind, target_id) VALUES (9001, 'progetto', ?), (9001, 'articolo', ?)", ids["p1"], ids["i1"])
		d.Exec("INSERT INTO entry_links (entry_id, kind, target_id) VALUES (9001, 'mail', 9001), (9001, 'voce', 9002), (9002, 'articolo', ?)", ids["i1"])
		d.Exec("UPDATE entries SET notes = replace(notes, '{d1}', ?) WHERE id = 9001", ids["d1"])
		d.Close()
	}
	var mexp, mimp [2]answer
	for i, s := range sides {
		var data []byte
		mexp[i], data = raw(s, "marco", "GET", "/api/export", nil, "")
		s.call(t, "marco", "POST", "/api/workspaces", map[string]any{"name": "Mailbox"}, nil, "")
		mimp[i], _ = raw(s, "marco", "POST", "/api/import", data, "application/zip")
	}
	compare("export with mail", mexp[0], mexp[gi])
	compare("import with mail", mimp[0], mimp[gi])
	for _, q := range []string{"SELECT * FROM entries ORDER BY id", "SELECT * FROM mail_topics ORDER BY id", "SELECT * FROM mail_threads ORDER BY id",
		"SELECT * FROM mail_messages ORDER BY id", "SELECT id, entry_id, doc_id, filename, mime, size, stored IS NOT NULL AS has_file, created_by FROM mail_attachments ORDER BY id",
		"SELECT * FROM mail_thread_links ORDER BY thread_id, kind, target_id", "SELECT * FROM mail_topic_links ORDER BY topic_id, kind, target_id",
		"SELECT * FROM entry_links ORDER BY entry_id, kind, target_id", "SELECT * FROM items ORDER BY id", "SELECT * FROM documents ORDER BY id"} {
		wsOf := func(s *side) string {
			d := db.OpenSqlite(filepath.Join(s.dir, "accounts.db"))
			defer d.Close()
			return d.Get("SELECT file FROM workspaces WHERE name = 'Mailbox'").Str("file")
		}
		nv, gv, ok := check("imported with mail: "+q, rows(first, wsOf(first), q), rows(g, wsOf(g), q))
		if l, _ := nv.([]any); len(l) == 0 || !ok {
			t.Errorf("imported with mail, %s:\n node %s\n go   %s", q, js(nv), js(gv))
		}
	}

	// The tour (tour.js) of marco, in Italian: its content, mail conversations included.
	var start, tourSync [2]answer
	for i, s := range sides {
		start[i], _ = raw(s, "marco", "POST", "/api/tour/start", nil, "application/json")
		s.call(t, "marco", "POST", fmt.Sprintf("/api/workspaces/%v/switch", start[i].body.(map[string]any)["workspace_id"]), nil, nil, "")
		tourSync[i] = s.call(t, "marco", "GET", "/api/sync", nil, nil, "")
	}
	compare("tour start", start[0], start[gi])
	compare("tour workspace", tourSync[0], tourSync[gi], "projects", "entries", "logs", "entryItems", "items", "itemLinks", "itemAliases",
		"projectItems", "docs", "docNotes", "contacts", "shares", "users", "chatChannels", "chat", "itemVersions", "releases",
		"mailTopics", "topicLinks", "mailThreads", "mailMsgs", "threadLinks")

	// What was written: the notifications (titles in the recipient's language) and the workspace's tables.
	same := func(what, file, q string) {
		fa, fb := file, file
		if file == "" {
			fa, fb = wsFile(first), wsFile(g)
		}
		nv, gv, ok := check("table: "+what, rows(first, fa, q), rows(g, fb, q))
		if l, _ := nv.([]any); len(l) == 0 && (what == "notifications" || strings.Contains(q, "FROM entries ") || strings.Contains(q, "FROM documents ")) {
			t.Errorf("%s: no rows on node", what)
		}
		if !ok {
			t.Errorf("%s:\n node %s\n go   %s", what, js(nv), js(gv))
		}
	}
	same("notifications", "accounts.db", "SELECT user_id, workspace_id, kind, title, body, url, actor_id FROM notifications ORDER BY id")
	for _, q := range []string{
		"SELECT * FROM entries ORDER BY id", "SELECT * FROM entry_log ORDER BY id", "SELECT * FROM entry_items ORDER BY entry_id, item_id",
		"SELECT * FROM entry_links ORDER BY entry_id, kind, target_id", "SELECT * FROM entry_deps ORDER BY entry_id, after_id",
		"SELECT * FROM entry_projects ORDER BY entry_id, project_id", "SELECT * FROM projects ORDER BY id", "SELECT * FROM project_items ORDER BY project_id, item_id",
		"SELECT * FROM items ORDER BY id", "SELECT * FROM item_aliases ORDER BY code", "SELECT * FROM item_links ORDER BY parent_id, child_id",
		"SELECT * FROM category_colors ORDER BY name", "SELECT * FROM documents ORDER BY id", "SELECT * FROM doc_kinds ORDER BY name",
		"SELECT * FROM doc_notes ORDER BY id", "SELECT * FROM contacts ORDER BY id", "SELECT * FROM shares ORDER BY kind, obj_id, user_id",
		"SELECT * FROM mail_topics ORDER BY id", "SELECT * FROM mail_threads ORDER BY id", "SELECT * FROM mail_messages ORDER BY id",
		"SELECT * FROM mail_thread_links ORDER BY thread_id, kind, target_id", "SELECT * FROM mail_topic_links ORDER BY topic_id, kind, target_id",
		"SELECT * FROM mail_attachments ORDER BY id", "SELECT * FROM id_floor ORDER BY tbl", "SELECT entry_id, expires_at FROM mail_tokens ORDER BY entry_id",
		"SELECT * FROM item_history ORDER BY id", "SELECT * FROM item_versions ORDER BY id", "SELECT * FROM releases ORDER BY id",
		"SELECT * FROM release_items ORDER BY release_id, item_id", "SELECT * FROM project_trees ORDER BY project_id, item_id",
		"SELECT COUNT(*) AS n FROM item_dirty",
	} {
		same(q, "", q)
	}
}
