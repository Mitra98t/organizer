// Package misc: the contract of contacts, feedback, the tour, usage, backup and restore, connected folders, link
// documents and uploaded pages, and the ids that are never given again (test/contract-misc.test.js,
// test/webpage.test.js, test/folders.test.js, test/ids.test.js).
package misc

import (
	"testing"

	"organizer/contract"
)

func TestMain(m *testing.M) { contract.Main(m) }
