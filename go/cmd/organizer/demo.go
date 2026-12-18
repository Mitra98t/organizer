package main

import "organizer/internal/demo"

func init() {
	// organizer demo [--force] [--workspace N]: the demo data (demo.js; make seed / make demo with GO=1).
	commands["demo"] = demo.Run
}
