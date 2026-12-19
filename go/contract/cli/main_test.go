// Package cli: the server behaviours that the JavaScript suite of 0.35 checked through the CLI of then (org), now as the
// direct HTTP calls each CLI command sent, since the CLI goes away. Every assertion on what the server did (statuses,
// values, texts, files) is kept; what only the CLI did on its own (its printed tables and colours, its configuration
// file and its permissions, refusing a command before calling the server) has no server counterpart and is left out
// (said where it was, in a comment).
//
// One server for the whole file, as in the JS (its `before`): the tests build on each other (luca, the token, the
// "Elsewhere" workspace), so they run in order as subtests of TestCLI.
package cli

import (
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }
