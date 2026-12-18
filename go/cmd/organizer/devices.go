package main

import "organizer/internal/devices"

func init() {
	// organizer devices [on | off | approve CODE USER]: approved devices from the server's terminal (the way back in
	// for whoever lost every device).
	commands["devices"] = devices.Command
}
