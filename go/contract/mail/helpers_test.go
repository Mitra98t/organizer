package mail

// Small helpers for the lists of decoded JSON, as the JS suite wrote them with filter/some/map.

import (
	"bufio"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"
)

// objs is a list of objects (the elements that are not objects are left out).
func objs(list any) []map[string]any {
	l, _ := list.([]any)
	out := make([]map[string]any, 0, len(l))
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// filter is list.filter(pred).
func filter(list any, pred func(m map[string]any) bool) []map[string]any {
	var out []map[string]any
	for _, m := range objs(list) {
		if pred(m) {
			out = append(out, m)
		}
	}
	return out
}

// some is list.some(pred).
func some(list any, pred func(m map[string]any) bool) bool { return len(filter(list, pred)) > 0 }

// pick is list.map(x => [x[k1], x[k2], …]).
func pick(list any, keys ...string) [][]any {
	out := [][]any{}
	for _, m := range objs(list) {
		row := make([]any, len(keys))
		for i, k := range keys {
			row[i] = m[k]
		}
		out = append(out, row)
	}
	return out
}

// ids is list.map(x => x.id).
func ids(list any) []any {
	out := []any{}
	for _, m := range objs(list) {
		out = append(out, m["id"])
	}
	return out
}

// sortedNums is a list of numbers sorted (the JS suite sorted both sides to compare them as sets).
func sortedNums(xs ...any) []float64 {
	out := make([]float64, 0, len(xs))
	for _, x := range xs {
		n, _ := x.(float64)
		out = append(out, n)
	}
	sort.Float64s(out)
	return out
}

// nowISO is new Date().toISOString().
func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// stream reads a Server-Sent Events answer in the background: the names of the events seen so far.
type stream struct {
	res  *http.Response
	mu   sync.Mutex
	text string
}

var eventRe = regexp.MustCompile(`(?m)^event: (\w+)$`)

func readStream(res *http.Response) *stream {
	s := &stream{res: res}
	go func() {
		r := bufio.NewReader(res.Body)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			s.mu.Lock()
			s.text += string(buf[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *stream) events() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, m := range eventRe.FindAllStringSubmatch(s.text, -1) {
		out = append(out, m[1])
	}
	return out
}

func (s *stream) has(event string) bool {
	for _, e := range s.events() {
		if e == event {
			return true
		}
	}
	return false
}

func (s *stream) close() { s.res.Body.Close() }
