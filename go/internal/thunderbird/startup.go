package thunderbird

import (
	"log"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/mail"
)

// RelinkAllActive: the rules of automatic links may change between versions (e.g. 2-character codes): active
// conversations are checked again at every start. Archived ones when they become active again.
func RelinkAllActive() int {
	n := 0
	for _, r := range accounts.Acc.All("SELECT id FROM workspaces WHERE deleted_at IS NULL") {
		ws := accounts.WorkspaceByID(r.Get("id"))
		if ws == nil {
			continue
		}
		w := accounts.Scope(ws)
		w.Tx(func() {
			for _, t := range w.All("SELECT id FROM mail_threads WHERE archived_at IS NULL AND deleted_at IS NULL") {
				mail.RelinkThread(w, t.Int("id"))
				n++
			}
		})
	}
	return n
}

func init() {
	// Active conversations checked again, 1.5 s after the start.
	api.Startup("thunderbird-relink", func() {
		time.AfterFunc(1500*time.Millisecond, func() {
			defer func() {
				if e := recover(); e != nil {
					log.Printf("Re-checking the mail links failed %v", e)
				}
			}()
			RelinkAllActive()
		})
	})
}
