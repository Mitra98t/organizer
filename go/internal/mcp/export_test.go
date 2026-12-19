package mcp

import "time"

// SetWaitTick shortens the inbox's keep-alive for a test; it gives a function that puts it back.
func SetWaitTick(d time.Duration) func() {
	old := waitTick
	waitTick = d
	return func() { waitTick = old }
}
