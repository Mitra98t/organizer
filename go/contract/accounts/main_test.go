// Package accounts: the contract of accounts and sessions (setup, login, invites, the account, tokens, workspaces,
// the admin's people), of GET /api/sync and the events stream, of approved devices, of the access log and usage
// (test/contract-auth.test.js, test/contract-sync.test.js, test/contract-devices.test.js, test/access.test.js, the
// tests of test/bots.test.js that ran against the Go server, and test/workspaces.test.js's scenarios over HTTP).
package accounts

import (
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }
