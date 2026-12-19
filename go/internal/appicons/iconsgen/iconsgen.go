// Package iconsgen makes appicons/icons.json from the app's own descriptions (public/js/appicons.js, with the colours
// of public/js/themes.js), reading them with goja: no Node. Used by `go generate ./internal/appicons` (gen.go) and by
// the test that fails when icons.json is behind public/js. Not imported by the server: goja stays out of the binary.
package iconsgen

import (
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/dop251/goja"

	"organizer/internal/jsmod"
)

// JSON is icons.json as public/js/appicons.js describes the icons now: each icon's id, glyph, colours (bg2 and box
// null when not given) and mark, as JSON.stringify(icons, null, 1) writes it (what gen.mjs wrote with Node).
func JSON() ([]byte, error) {
	_, file, _, _ := runtime.Caller(0)
	src := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "public", "js", "appicons.js")
	vm := jsmod.New()
	m, err := vm.Require(src)
	if err != nil {
		return nil, err
	}
	v, err := vm.RT.RunString(`(function (APP_ICONS) {
  const icons = APP_ICONS.map(({ id, glyph, bg, bg2 = null, box = null, mark }) => ({ id, glyph, bg, bg2, box, mark }));
  return JSON.stringify(icons, null, 1) + '\n';
})`)
	if err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(v)
	if !ok {
		return nil, fmt.Errorf("not a function")
	}
	out, err := fn(goja.Undefined(), m.Get("APP_ICONS"))
	if err != nil {
		return nil, err
	}
	return []byte(out.String()), nil
}
