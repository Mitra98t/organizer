// Package accounts: the contract of accounts and sessions (setup, login, invites, the account, tokens, workspaces,
// the admin's people), of GET /api/sync and the events stream, of approved devices, of the access log and usage.
package accounts

import (
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }
