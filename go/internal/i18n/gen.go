//go:build ignore

// Brings the Node server's catalog (server/locales/it.js) into it.json: `go generate ./internal/i18n`, read with goja
// (internal/jsmod), no Node. Texts only the Go server has (added to it.json by hand) stay; Node's translations win for
// the texts both have. The JSON is committed, so building needs nothing. When server/ is deleted this step goes with
// it: it.json is then the only catalog, edited by hand.
package main

import (
	"fmt"
	"os"

	"github.com/dop251/goja"

	"organizer/internal/jsmod"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	vm := jsmod.New()
	it, err := vm.Require("../../../server/locales/it.js")
	if err != nil {
		return err
	}
	mine, err := os.ReadFile("it.json")
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(mine) == 0 {
		mine = []byte("{}")
	}
	// The merge as gen.mjs did it, in JavaScript: the same key order and the same JSON.stringify(…, null, 1).
	v, err := vm.RT.RunString(`(function (it, mineText) {
  let mine = {};
  try { mine = JSON.parse(mineText); } catch {}
  return JSON.stringify({ ...it, ...Object.fromEntries(Object.entries(mine).filter(([k]) => !(k in it))) }, null, 1) + '\n';
})`)
	if err != nil {
		return err
	}
	fn, _ := goja.AssertFunction(v)
	out, err := fn(goja.Undefined(), it.Get("default"), vm.RT.ToValue(string(mine)))
	if err != nil {
		return err
	}
	return os.WriteFile("it.json", []byte(out.String()), 0o644)
}
