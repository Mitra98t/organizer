package misc

// A fake computer that has connected folders: what `org files run` (cli/lib/foldershare.js, cli/lib/cmd-files.js) did
// for test/folders.test.js, written after go/internal/folders/PROTOCOL.md. It serves real folders of the disk with the
// computer's own rules (whatever the server asks): only what is really inside the folder (links resolved and
// checked), no hidden or system files, reads in pieces checked against the size and time the server saw, writes that
// never overwrite, read only refusing to write, and "Connect a folder" from the app with a window replaced by a
// channel (choice).
//
// The streams start again whenever its folders change (the CLI looked every 4 s), as the CLI's did.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"organizer/contract"
)

const (
	maxList = 3000 // entries of one folder
	findMax = 200
	maxRead = 4 * 1048576
)

var hidden = regexp.MustCompile(`(?i)^(\.|~\$|@eaDir$|#recycle$|\$RECYCLE\.BIN$|System Volume Information$|Thumbs\.db$|desktop\.ini$)`)

// pcFolder is what the computer keeps of a folder (folders.json for the CLI): the path never leaves it.
type pcFolder struct {
	ID      float64
	Name    string
	Path    string
	Write   bool
	Mounted bool
	WS      float64
}

type computer struct {
	srv    *contract.Srv
	token  string
	host   string
	choice chan string // the folder chosen in the window ("" = cancelled)

	mu      sync.Mutex
	folders []pcFolder
	wake    chan struct{}
	stop    context.CancelFunc
	wg      sync.WaitGroup
	logf    func(string, ...any)
}

func newComputer(srv *contract.Srv, token, host string, logf func(string, ...any)) *computer {
	return &computer{srv: srv, token: token, host: host, choice: make(chan string, 1), wake: make(chan struct{}, 1), logf: logf}
}

// ---------- the computer's HTTP ----------

func (pc *computer) request(ctx context.Context, method, p string, ws float64, body io.Reader, ctype string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, pc.srv.URL+"/api"+p, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+pc.token)
	if ws != 0 {
		req.Header.Set("X-Workspace", fmt.Sprint(ws))
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	return http.DefaultClient.Do(req)
}

// call is a JSON request: status and decoded answer.
func (pc *computer) call(ctx context.Context, method, p string, ws float64, body any) (int, any, error) {
	var rd io.Reader
	ctype := ""
	if body != nil {
		data, _ := json.Marshal(body)
		rd, ctype = bytes.NewReader(data), "application/json"
	}
	res, err := pc.request(ctx, method, p, ws, rd, ctype)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var v any
	json.Unmarshal(data, &v)
	return res.StatusCode, v, nil
}

// ---------- the folders kept here ----------

func (pc *computer) changed() {
	select {
	case pc.wake <- struct{}{}:
	default:
	}
}

func (pc *computer) local() []pcFolder {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	return append([]pcFolder{}, pc.folders...)
}

// names are the names of the folders kept here (the CLI's folders.json).
func (pc *computer) names() []string {
	var out []string
	for _, f := range pc.local() {
		out = append(out, f.Name)
	}
	return out
}

func (pc *computer) save(f pcFolder) {
	pc.mu.Lock()
	keep := pc.folders[:0:0]
	for _, x := range pc.folders {
		if !(x.WS == f.WS && x.ID == f.ID) {
			keep = append(keep, x)
		}
	}
	pc.folders = append(keep, f)
	pc.mu.Unlock()
	pc.changed()
}

func (pc *computer) forget(id, ws float64) {
	pc.mu.Lock()
	keep := pc.folders[:0:0]
	for _, x := range pc.folders {
		if !(x.WS == ws && x.ID == id) {
			keep = append(keep, x)
		}
	}
	pc.folders = keep
	pc.mu.Unlock()
	pc.changed()
}

func devOf(p string) uint64 {
	var st syscall.Stat_t
	if syscall.Stat(p, &st) != nil {
		return 0
	}
	return uint64(st.Dev)
}

func home() string { h, _ := os.UserHomeDir(); return h }

// tooMuch: the root, the home or a folder that contains it are never connected.
func tooMuch(real string) bool {
	h := home()
	return real == "/" || real == h || strings.HasPrefix(h, real+string(filepath.Separator))
}

// connectFolder registers a folder in a workspace and keeps it here (cmd-files.js connectFolder).
func (pc *computer) connectFolder(ctx context.Context, ws float64, real, name string, write bool) (map[string]any, error) {
	st, v, err := pc.call(ctx, "POST", "/folders", ws, map[string]any{"name": name, "host": pc.host, "write": write})
	if err != nil {
		return nil, err
	}
	r, _ := v.(map[string]any)
	if st != 200 {
		return nil, fmt.Errorf("%d %v", st, v)
	}
	pc.save(pcFolder{ID: r["id"].(float64), Name: r["name"].(string), Path: real, Write: write, Mounted: devOf(real) != devOf(home()), WS: ws})
	return r, nil
}

// connect is `org files connect DIR [--name NAME] [--read-only]`, in the workspace of the token's user.
func (pc *computer) connect(dir, name string, write bool) (map[string]any, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err == nil {
		var fi os.FileInfo
		if fi, err = os.Stat(real); err == nil && !fi.IsDir() {
			err = errors.New("not a folder")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: no such folder (is the file server mounted?)", dir)
	}
	if tooMuch(real) {
		return nil, errors.New("Not the whole computer nor your home: choose a folder inside")
	}
	ctx := context.Background()
	_, me, err := pc.call(ctx, "GET", "/me", 0, nil)
	if err != nil {
		return nil, err
	}
	ws, _ := contract.Path(me, "workspace", "id").(float64)
	if name == "" {
		name = filepath.Base(real)
	}
	// Another folder of this computer with the same name would be replaced, and the links to its files with it.
	for _, f := range pc.local() {
		if f.WS == ws && strings.EqualFold(f.Name, name) && f.Path != real {
			return nil, fmt.Errorf("%s is already connected, from %s: give this one another name with --name", f.Name, f.Path)
		}
	}
	return pc.connectFolder(ctx, ws, real, name, write)
}

// disconnect is `org files disconnect NAME`: out of Organizer and of this computer.
func (pc *computer) disconnect(name string) error {
	for _, f := range pc.local() {
		if strings.EqualFold(f.Name, name) || fmt.Sprint(f.ID) == name {
			st, _, err := pc.call(context.Background(), "DELETE", fmt.Sprintf("/folders/%v", f.ID), f.WS, nil)
			if err != nil || (st >= 300 && st != 404) {
				return fmt.Errorf("disconnect: %d %v", st, err)
			}
			pc.forget(f.ID, f.WS)
			return nil
		}
	}
	return fmt.Errorf("No folder of this computer called %s", name)
}

// ---------- running: `org files run` ----------

// run keeps the folders connected and waits for the app's "Connect a folder", until kill.
func (pc *computer) run() {
	ctx, cancel := context.WithCancel(context.Background())
	pc.stop = cancel
	pc.wg.Add(2)
	go func() {
		defer pc.wg.Done()
		pc.waitForPicks(ctx)
	}()
	go func() {
		defer pc.wg.Done()
		for ctx.Err() == nil {
			// The folders, per workspace: one stream each, started again when they change.
			sub, done := context.WithCancel(ctx)
			groups := map[float64][]pcFolder{}
			for _, f := range pc.local() {
				groups[f.WS] = append(groups[f.WS], f)
			}
			var wg sync.WaitGroup
			for ws, list := range groups {
				wg.Add(1)
				go func() { defer wg.Done(); pc.serve(sub, ws, list) }()
			}
			select {
			case <-ctx.Done():
			case <-pc.wake:
			}
			done()
			wg.Wait()
		}
	}()
}

// kill stops it, as killing the process did: the connections close.
func (pc *computer) kill() {
	if pc.stop != nil {
		pc.stop()
		pc.wg.Wait()
		pc.stop = nil
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// events reads a text/event-stream: fn(type, data) for each event, until the stream ends or fn says false.
func events(body io.Reader, fn func(typ string, data map[string]any) bool) {
	sc := bufio.NewReader(body)
	typ := ""
	for {
		line, err := sc.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			typ = line[7:]
		case strings.HasPrefix(line, "data: "):
			var data map[string]any
			json.Unmarshal([]byte(line[6:]), &data)
			if !fn(typ, data) {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// serve keeps the stream of a workspace's folders open and answers its jobs (foldershare.js serve).
func (pc *computer) serve(ctx context.Context, ws float64, list []pcFolder) {
	ids := make([]string, len(list))
	for i, f := range list {
		ids[i] = fmt.Sprint(f.ID)
	}
	for ctx.Err() == nil && len(list) > 0 {
		res, err := pc.request(ctx, "GET", "/folders/link?ids="+strings.Join(ids, ","), ws, nil, "")
		if err == nil && res.StatusCode == 200 {
			events(res.Body, func(typ string, data map[string]any) bool {
				switch typ {
				case "job":
					var f *pcFolder
					for i := range list {
						if list[i].ID == data["folder"] {
							f = &list[i]
						}
					}
					go pc.handle(ctx, ws, f, data)
				case "gone":
					// Disconnected from the app: forgotten here too.
					id, _ := data["folder"].(float64)
					pc.forget(id, ws)
					return false
				}
				return true
			})
		}
		if res != nil {
			res.Body.Close()
		}
		sleepCtx(ctx, 300*time.Millisecond)
	}
}

// waitForPicks is this computer, ready for the app's "Connect a folder" (cmd-files.js waitForPicks).
func (pc *computer) waitForPicks(ctx context.Context) {
	var mu sync.Mutex
	var open struct {
		id   string
		stop context.CancelFunc
	}
	q := url.Values{"host": {pc.host}, "pick": {"1"}}
	for ctx.Err() == nil {
		res, err := pc.request(ctx, "GET", "/folders/computer?"+q.Encode(), 0, nil, "")
		if err == nil && res.StatusCode == 200 {
			events(res.Body, func(typ string, job map[string]any) bool {
				id, _ := job["id"].(string)
				mu.Lock()
				defer mu.Unlock()
				if typ == "unpick" && open.id == id && open.stop != nil {
					open.stop()
				}
				if typ != "pick" {
					return true
				}
				if open.stop != nil {
					open.stop()
				}
				win, stop := context.WithCancel(ctx)
				open.id, open.stop = id, stop
				go func() {
					r := pc.choose(win, job)
					stop()
					pc.call(ctx, "POST", "/folders/pick/"+id, 0, r) // 404: too late
				}()
				return true
			})
		}
		if res != nil {
			res.Body.Close()
		}
		sleepCtx(ctx, 300*time.Millisecond)
	}
}

// choose: the folder chosen in the window takes its own name, or "name (2)" when it is taken (cmd-files.js choose).
func (pc *computer) choose(win context.Context, job map[string]any) map[string]any {
	ws, _ := job["workspace"].(float64)
	write, _ := job["write"].(bool)
	_, me, err := pc.call(win, "GET", "/me", ws, nil)
	if err != nil {
		return map[string]any{"problem": "cancelled"}
	}
	var dir string
	select {
	case <-win.Done(): // the window closed by the app
	case dir = <-pc.choice:
	}
	if dir == "" {
		return map[string]any{"problem": "cancelled"}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return map[string]any{"problem": "failed"}
	}
	if tooMuch(real) {
		return map[string]any{"problem": "whole"}
	}
	uid := contract.Path(me, "user", "id")
	_, list, _ := pc.call(win, "GET", "/folders", ws, nil)
	taken := map[string]bool{}
	for _, x := range list.([]any) {
		f := x.(map[string]any)
		if f["created_by"] == uid {
			taken[strings.ToLower(f["name"].(string))] = true
		}
	}
	name := ""
	for _, f := range pc.local() {
		if f.WS == ws && f.Path == real {
			name = f.Name // connected already: only whether it is read only may change
		}
	}
	base := filepath.Base(real)
	for n := 1; name == ""; n++ {
		x := base
		if n > 1 {
			x = fmt.Sprintf("%s (%d)", base, n)
		}
		if !taken[strings.ToLower(x)] {
			name = x
		}
	}
	r, err := pc.connectFolder(win, ws, real, name, write)
	if err != nil {
		return map[string]any{"problem": "failed"}
	}
	return map[string]any{"folder": r["id"], "name": r["name"]}
}

// ---------- the answers (foldershare.js answer) ----------

type problem string

func (p problem) Error() string { return string(p) }

// problemOf is the word for an error of the file system.
func problemOf(err error) string {
	var p problem
	switch {
	case errors.As(err, &p):
		return string(p)
	case errors.Is(err, fs.ErrNotExist):
		return "missing"
	case errors.Is(err, fs.ErrPermission):
		return "denied"
	case errors.Is(err, syscall.ENOTDIR):
		return "notdir"
	case errors.Is(err, syscall.EISDIR):
		return "notfile"
	case errors.Is(err, syscall.EROFS):
		return "readonly"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "full"
	}
	return "failed"
}

func inside(root, p string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// rootOf is the folder's real path: "unmounted" when it is gone, or back on the home's disk (the empty mount point).
func rootOf(f *pcFolder) (string, error) {
	root, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", problem("unmounted")
		}
		return "", problem(problemOf(err))
	}
	if f.Mounted && devOf(root) == devOf(home()) {
		return "", problem("unmounted")
	}
	return root, nil
}

// locate is the real path of something in the folder: never outside it, also through a link.
func locate(f *pcFolder, rel string) (root, real string, err error) {
	if root, err = rootOf(f); err != nil {
		return
	}
	parts := []string{root}
	for _, x := range strings.Split(rel, "/") {
		if x == "" {
			continue
		}
		if x == ".." || strings.Contains(x, "\x00") || hidden.MatchString(x) {
			return "", "", problem("missing")
		}
		parts = append(parts, x)
	}
	if real, err = filepath.EvalSymlinks(filepath.Join(parts...)); err != nil {
		return
	}
	if !inside(root, real) {
		return "", "", problem("missing")
	}
	return
}

func ms(t time.Time) int64 { return int64(math.Round(float64(t.UnixNano()) / 1e6)) }

// entry describes a file or folder. ("created", only where the file system keeps it, is left out: no test reads it.)
func entry(name string, fi os.FileInfo) map[string]any {
	e := map[string]any{"name": name, "dir": fi.IsDir(), "mtime": ms(fi.ModTime())}
	if !fi.IsDir() {
		e["size"] = fi.Size()
	}
	return e
}

// naturalLess is localeCompare with numeric: true, near enough: case-insensitive, digits by their value.
func naturalLess(a, b string) bool {
	la, lb := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	i, j := 0, 0
	for i < len(la) && j < len(lb) {
		if unicode.IsDigit(la[i]) && unicode.IsDigit(lb[j]) {
			si, sj := i, j
			for i < len(la) && unicode.IsDigit(la[i]) {
				i++
			}
			for j < len(lb) && unicode.IsDigit(lb[j]) {
				j++
			}
			na, nb := strings.TrimLeft(string(la[si:i]), "0"), strings.TrimLeft(string(lb[sj:j]), "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue
		}
		if la[i] != lb[j] {
			return la[i] < lb[j]
		}
		i++
		j++
	}
	if len(la)-i != len(lb)-j {
		return len(la)-i < len(lb)-j
	}
	return a < b
}

func listing(root, dir string) (map[string]any, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, d := range des {
		if !hidden.MatchString(d.Name()) {
			names = append(names, d.Name())
		}
	}
	cut := len(names) > maxList
	if cut {
		names = names[:maxList]
	}
	out := []map[string]any{}
	for _, name := range names {
		p := filepath.Join(dir, name)
		l, err := os.Lstat(p)
		if err != nil {
			continue
		}
		st := l
		if l.Mode()&os.ModeSymlink != 0 {
			real, err := filepath.EvalSymlinks(p)
			if err != nil || !inside(root, real) {
				continue // a link to nowhere, or leading out
			}
			if st, err = os.Stat(p); err != nil {
				continue
			}
		}
		if st.IsDir() || st.Mode().IsRegular() {
			out = append(out, entry(name, st))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := out[i]["dir"].(bool), out[j]["dir"].(bool)
		if di != dj {
			return di
		}
		return naturalLess(out[i]["name"].(string), out[j]["name"].(string))
	})
	return map[string]any{"entries": out, "cut": cut}, nil
}

// find: names with every word, level by level; links are not followed.
func find(start, rel, q string) map[string]any {
	words := strings.Fields(strings.ToLower(norm.NFC.String(q)))
	until := time.Now().Add(18 * time.Second)
	entries := []map[string]any{}
	cut := false
	type at struct{ dir, rel string }
	level := []at{{start, rel}}
	for len(level) > 0 && !cut {
		var next []at
		for _, l := range level {
			des, _ := os.ReadDir(l.dir)
			for _, d := range des {
				if hidden.MatchString(d.Name()) || !(d.IsDir() || d.Type().IsRegular()) {
					continue
				}
				p := filepath.Join(l.dir, d.Name())
				r := d.Name()
				if l.rel != "" {
					r = l.rel + "/" + d.Name()
				}
				if d.IsDir() {
					next = append(next, at{p, r})
				}
				name := strings.ToLower(norm.NFC.String(d.Name()))
				all := true
				for _, w := range words {
					all = all && strings.Contains(name, w)
				}
				if !all {
					continue
				}
				if len(entries) >= findMax {
					cut = true
					break
				}
				if fi, err := os.Stat(p); err == nil {
					e := entry(d.Name(), fi)
					e["path"] = r
					entries = append(entries, e)
				}
			}
			if cut || time.Now().After(until) {
				cut = true
				break
			}
		}
		level = next
	}
	return map[string]any{"entries": entries, "cut": cut}
}

func num(v any) int64 { f, _ := v.(float64); return int64(f) }

func read(real string, job map[string]any) ([]byte, error) {
	h, err := os.Open(real)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	st, err := h.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, problem("notfile")
	}
	size, offset := num(job["size"]), num(job["offset"])
	if st.Size() != size || ms(st.ModTime()) != num(job["mtime"]) {
		return nil, problem("changed")
	}
	n := min(num(job["length"]), maxRead, size-offset)
	buf := make([]byte, max(0, n))
	if _, err := h.ReadAt(buf, offset); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	} else if errors.Is(err, io.EOF) {
		return nil, problem("changed")
	}
	return buf, nil
}

func badName(n string) bool {
	return n == "" || strings.ContainsAny(n, "\\/\x00") || hidden.MatchString(n)
}

// write makes a new file, never over one already there: "name (2).ext", and so on; its bytes come from the server.
func (pc *computer) write(ctx context.Context, ws float64, job map[string]any, dir string) (string, error) {
	jn, _ := job["name"].(string)
	if badName(jn) {
		return "", problem("failed")
	}
	ext := path.Ext(jn)
	var h *os.File
	var name string
	for n := 1; h == nil; n++ {
		name = jn
		if n > 1 {
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(jn, ext), n, ext)
		}
		var err error
		h, err = os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil && (!errors.Is(err, fs.ErrExist) || n > 200) {
			return "", err
		}
	}
	file := filepath.Join(dir, name)
	fail := func(err error) (string, error) {
		h.Close()
		os.Remove(file) // the half-written file made here, nobody else's
		return "", err
	}
	res, err := pc.request(ctx, "GET", fmt.Sprintf("/folders/jobs/%v/data", job["id"]), ws, nil, "")
	if err != nil {
		return fail(err)
	}
	defer res.Body.Close()
	got, err := io.Copy(h, res.Body)
	if err != nil {
		return fail(err)
	}
	if got != num(job["size"]) {
		return fail(fmt.Errorf("%d bytes of %d", got, num(job["size"])))
	}
	return name, h.Close()
}

// answer is one request → an object or bytes.
func (pc *computer) answer(ctx context.Context, ws float64, f *pcFolder, job map[string]any) (any, error) {
	if f == nil {
		return nil, problem("missing")
	}
	jp, _ := job["path"].(string)
	join := func(name string) string {
		var parts []string
		for _, x := range strings.Split(jp, "/") {
			if x != "" {
				parts = append(parts, x)
			}
		}
		return strings.Join(append(parts, name), "/")
	}
	root, real, err := locate(f, jp)
	if err != nil {
		return nil, err
	}
	switch job["op"] {
	case "ls":
		fi, err := os.Stat(real)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			return nil, problem("notdir")
		}
		return listing(root, real)
	case "stat":
		fi, err := os.Stat(real)
		if err != nil {
			return nil, err
		}
		return entry(filepath.Base(real), fi), nil
	case "find":
		q, _ := job["q"].(string)
		return find(real, jp, q), nil
	case "read":
		return read(real, job)
	case "write", "mkdir":
		if !f.Write {
			return nil, problem("readonly")
		}
		fi, err := os.Stat(real)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			return nil, problem("notdir")
		}
		if job["op"] == "write" {
			name, err := pc.write(ctx, ws, job, real)
			if err != nil {
				return nil, err
			}
			return map[string]any{"path": join(name)}, nil
		}
		name, _ := job["name"].(string)
		if badName(name) {
			return nil, problem("failed")
		}
		if err := os.Mkdir(filepath.Join(real, name), 0o755); err != nil {
			if fi, e := os.Stat(filepath.Join(real, name)); !errors.Is(err, fs.ErrExist) || e != nil || !fi.IsDir() {
				return nil, err
			}
		}
		return map[string]any{"path": join(name)}, nil
	}
	return nil, problem("failed")
}

// handle answers a job once: an object as JSON, bytes as octet-stream, a failure as {"problem": word}.
func (pc *computer) handle(ctx context.Context, ws float64, f *pcFolder, job map[string]any) {
	out, err := pc.answer(ctx, ws, f, job)
	if err != nil {
		p := problemOf(err)
		if p == "failed" || p == "denied" {
			pc.logf("job %v %v: %v", job["op"], job["path"], err)
		}
		out = map[string]any{"problem": p}
	}
	var body io.Reader
	ctype := "application/json"
	if b, ok := out.([]byte); ok {
		body, ctype = bytes.NewReader(b), "application/octet-stream"
	} else {
		data, _ := json.Marshal(out)
		body = bytes.NewReader(data)
	}
	res, err := pc.request(ctx, "POST", fmt.Sprintf("/folders/jobs/%v", job["id"]), ws, body, ctype)
	if err == nil {
		res.Body.Close() // 404: too late
	}
}
