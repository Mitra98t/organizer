// Package mail: the contract of mail (mails written in the app, attachments, the .eml, the package for the local
// helper, conversations and topics, the Thunderbird extension's side) and of the workspace chat and notifications
// (test/contract-mail.test.js, test/contract-chat.test.js).
package mail

import (
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }
