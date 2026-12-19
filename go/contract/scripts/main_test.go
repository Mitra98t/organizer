// Package scripts: the server as a program with an API token uses it (signing in with a password, then requests with
// Authorization: Bearer, X-Workspace and X-Lang), next to the app's session: entries, documents, Thunderbird, sharing,
// notifications, the tour, chat, feedback, permissions, app icons, export and import, mail.
//
// One server for the whole package: the tests build on each other (luca, the token, the "Elsewhere" workspace), so
// they run in order as subtests of TestScripts.
package scripts

import (
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }
