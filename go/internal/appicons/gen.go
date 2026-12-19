//go:build ignore

// The app icons' descriptions (public/js/appicons.js, with the colours of public/js/themes.js) as icons.json for the
// Go server: `go generate ./internal/appicons`, read with goja (iconsgen), no Node. The JSON is committed, so
// building needs nothing; a test fails when it is behind public/js.
package main

import (
	"fmt"
	"os"

	"organizer/internal/appicons/iconsgen"
)

func main() {
	out, err := iconsgen.JSON()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile("icons.json", out, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
