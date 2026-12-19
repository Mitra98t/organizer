package main

import "organizer/internal/demo"

func init() {
	// organizer demo [--force] [--workspace N]: the demo data (make seed / make demo).
	commands["demo"] = demo.Run
}
