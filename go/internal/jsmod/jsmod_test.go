package jsmod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransform(t *testing.T) {
	code, deps, err := Transform(`import { a, b as c } from './x.js';
import it from './locales/it.js';
export const N = 1;
export function f() { return a + c + it.k; }
const hidden = 2;
export default { N };
`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deps, " ") != "./x.js ./locales/it.js" {
		t.Errorf("deps %v", deps)
	}
	for _, want := range []string{"const { a, b: c } = __m0;", "const it = __m1.default;", "const N = 1;", "function f()",
		"const __default = { N };", "return { N: N, f: f, default: __default }"} {
		if !strings.Contains(code, want) {
			t.Errorf("no %q in\n%s", want, code)
		}
	}
	for _, bad := range []string{"import * as x from './x.js';", "export * from './x.js';", "const m = await import('./x.js');", "export { a } from './x.js';"} {
		if _, _, err := Transform(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestRequire(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "locales"), 0o755)
	os.WriteFile(filepath.Join(dir, "x.js"), []byte("export const a = 'A';\nconst b0 = 'B';\nexport { b0 as b };\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "locales", "it.js"), []byte("export default { k: 'K' };\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "m.js"), []byte("import { a, b as c } from './x.js';\nimport it from './locales/it.js';\nexport function f(s) { return [a, c, it.k, s]; }\n"), 0o644)
	vm := New()
	m, err := vm.Require(filepath.Join(dir, "m.js"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := vm.Call(m, "f", "x")
	if err != nil || string(out) != `["A","B","K","x"]` {
		t.Errorf("%s %v", out, err)
	}
	out, err = vm.Eval(`m.f(n).length + extra.k`, map[string]any{"m": m, "n": 1, "extra": map[string]any{"k": 1}})
	if err != nil || string(out) != "5" {
		t.Errorf("%s %v", out, err)
	}
}
