// Package jsmod runs the web app's own JavaScript (public/js, ES modules) in Go, with goja (a JavaScript engine in
// pure Go): the tests check that the browser's code and the server's agree (the quick bar's parser, the schedule of
// the agents' tasks, the versions' names) and the generators read the app's data (the app icons), all without Node.
//
//	vm := jsmod.New()
//	parse, err := vm.Require(filepath.Join(root, "public/js/parse.js"))
//	out, err := vm.Call(parse, "parseQuick", "fix #SCH-042 !fri", map[string]any{"today": "2026-10-27"})
//
// goja runs scripts, not modules: each file is turned into a function of its own scope, its `import { a, b as c }
// from './x.js'` into reading x.js's exports (loaded first, once), its `export` declarations into the names it returns.
// That covers how public/js is written (named imports and exports, `export default` of a catalog); anything else
// (import *, dynamic import(), export from) is refused with an error, so a change there is seen, not misread.
package jsmod

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dop251/goja"
)

// VM is a JavaScript runtime with the modules loaded in it.
type VM struct {
	RT      *goja.Runtime
	modules map[string]*goja.Object // absolute path → its exports
}

// New is an empty runtime. Dates use the local time zone, as in the browser.
func New() *VM {
	return &VM{RT: goja.New(), modules: map[string]*goja.Object{}}
}

var (
	importRe  = regexp.MustCompile(`(?m)^import\s+(.*?)\s+from\s+'([^']+)';?[ \t]*$`)
	exportRe  = regexp.MustCompile(`(?m)^export\s+(const|let|var|function\*?|async\s+function|class)\s+([A-Za-z_$][\w$]*)`)
	defaultRe = regexp.MustCompile(`(?m)^export\s+default\s+`)
	listRe    = regexp.MustCompile(`(?m)^export\s+\{([^}]*)\};?[ \t]*$`)
	otherRe   = regexp.MustCompile(`(?m)^\s*(import\s*[*('"]|export\s+\*|export\s+\{[^}]*\}\s+from)|\bimport\s*\(`)
)

// Require loads a module (once) and gives its exports.
func (vm *VM) Require(file string) (*goja.Object, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	if m, ok := vm.modules[file]; ok {
		if m == nil {
			return nil, fmt.Errorf("%s: circular import", file)
		}
		return m, nil
	}
	vm.modules[file] = nil
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	code, deps, err := Transform(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	// The imports, loaded before this module runs (as ES modules are).
	args := []goja.Value{}
	for _, d := range deps {
		m, err := vm.Require(filepath.Join(filepath.Dir(file), d))
		if err != nil {
			return nil, err
		}
		args = append(args, m)
	}
	fnv, err := vm.RT.RunScript(file, code)
	if err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(fnv)
	if !ok {
		return nil, fmt.Errorf("%s: not a module function", file)
	}
	out, err := fn(goja.Undefined(), args...)
	if err != nil {
		return nil, err
	}
	m := out.ToObject(vm.RT)
	vm.modules[file] = m
	return m, nil
}

// Transform turns an ES module into `(function (__m0, __m1, …) { …; return { exports } })`, __mN being the
// exports of its imports, in the order of deps.
func Transform(src string) (code string, deps []string, err error) {
	if m := otherRe.FindString(src); m != "" {
		return "", nil, fmt.Errorf("module syntax not handled: %q", strings.TrimSpace(m))
	}
	var params []string
	var failed error
	src = importRe.ReplaceAllStringFunc(src, func(line string) string {
		g := importRe.FindStringSubmatch(line)
		what, from := strings.TrimSpace(g[1]), g[2]
		p := fmt.Sprintf("__m%d", len(deps))
		deps = append(deps, from)
		params = append(params, p)
		switch {
		case strings.HasPrefix(what, "{") && strings.HasSuffix(what, "}"):
			// { a, b as c } → const { a, b: c } = __mN;
			var names []string
			for _, n := range strings.Split(what[1:len(what)-1], ",") {
				if n = strings.TrimSpace(n); n == "" {
					continue
				}
				f := strings.Fields(n)
				if len(f) == 3 && f[1] == "as" {
					n = f[0] + ": " + f[2]
				}
				names = append(names, n)
			}
			return "const { " + strings.Join(names, ", ") + " } = " + p + ";"
		case regexp.MustCompile(`^[A-Za-z_$][\w$]*$`).MatchString(what):
			return "const " + what + " = " + p + ".default;"
		}
		failed = fmt.Errorf("import not handled: %q", line)
		return line
	})
	if failed != nil {
		return "", nil, failed
	}
	var exports []string
	src = exportRe.ReplaceAllStringFunc(src, func(line string) string {
		g := exportRe.FindStringSubmatch(line)
		exports = append(exports, g[2]+": "+g[2])
		return strings.TrimPrefix(line, "export ")
	})
	src = listRe.ReplaceAllStringFunc(src, func(line string) string {
		g := listRe.FindStringSubmatch(line)
		for _, n := range strings.Split(g[1], ",") {
			if f := strings.Fields(n); len(f) == 3 && f[1] == "as" {
				exports = append(exports, f[2]+": "+f[0])
			} else if len(f) == 1 {
				exports = append(exports, f[0]+": "+f[0])
			}
		}
		return ""
	})
	hasDefault := defaultRe.MatchString(src)
	src = defaultRe.ReplaceAllString(src, "const __default = ")
	if hasDefault {
		exports = append(exports, "default: __default")
	}
	return "(function (" + strings.Join(params, ", ") + ") {\n" + src + "\n;return { " + strings.Join(exports, ", ") + " };\n})", deps, nil
}

// Call calls an exported function with Go values (converted by goja) and gives its result as JSON (JSON.stringify:
// undefined keys left out; an undefined result is nil).
func (vm *VM) Call(m *goja.Object, name string, args ...any) (json.RawMessage, error) {
	fn, ok := goja.AssertFunction(m.Get(name))
	if !ok {
		return nil, fmt.Errorf("%s is not a function", name)
	}
	vals := make([]goja.Value, len(args))
	for i, a := range args {
		vals[i] = vm.RT.ToValue(a)
	}
	v, err := fn(goja.Undefined(), vals...)
	if err != nil {
		return nil, err
	}
	return vm.JSON(v)
}

// JSON is JSON.stringify(v) (nil for undefined).
func (vm *VM) JSON(v goja.Value) (json.RawMessage, error) {
	if v == nil || goja.IsUndefined(v) {
		return nil, nil
	}
	stringify, _ := goja.AssertFunction(vm.RT.Get("JSON").ToObject(vm.RT).Get("stringify"))
	s, err := stringify(goja.Undefined(), v)
	if err != nil {
		return nil, err
	}
	if goja.IsUndefined(s) {
		return nil, nil
	}
	return json.RawMessage(s.String()), nil
}

// Eval runs an expression in a function that sees the given values by name (JSON-compatible Go values or goja
// objects such as a module's exports), and gives its result as JSON.
//
//	vm.Eval(`p.parseQuick(text, { today })`, map[string]any{"p": parse, "text": "x", "today": "2026-10-27"})
func (vm *VM) Eval(expr string, vars map[string]any) (json.RawMessage, error) {
	names := make([]string, 0, len(vars))
	vals := make([]goja.Value, 0, len(vars))
	for k, v := range vars {
		names = append(names, k)
		vals = append(vals, vm.RT.ToValue(v))
	}
	fnv, err := vm.RT.RunString("(function (" + strings.Join(names, ", ") + ") { return (" + expr + "); })")
	if err != nil {
		return nil, err
	}
	fn, _ := goja.AssertFunction(fnv)
	v, err := fn(goja.Undefined(), vals...)
	if err != nil {
		return nil, err
	}
	return vm.JSON(v)
}
