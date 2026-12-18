package misc

// Out of reach once gone: a document in the trash is not downloaded, the number of a mail topic or conversation
// deleted for good is never given to a new one (links like #/t/12 would lead elsewhere). And the server's messages
// speak the request's language. (test/ids.test.js)

import (
	"fmt"
	"testing"

	. "organizer/contract"
)

func TestIds(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	req := func(t *testing.T, method, p string, body any, opts ...Opt) Res {
		t.Helper()
		return srv.JSON(t, method, p, body, opts...)
	}

	t.Run("a document in the trash is not downloaded; restored, it is again", func(t *testing.T) {
		item := req(t, "POST", "/items", map[string]any{"code": "SCH-042", "name": "Relay board"}).Num("id")
		doc := req(t, "POST", fmt.Sprintf("/items/%v/docs?name=notes.txt", item), nil, Raw("bench notes", "text/plain")).Num("id")
		Equal(t, req(t, "GET", fmt.Sprintf("/docs/%v/file", doc), nil).Status, 200)
		Equal(t, req(t, "DELETE", fmt.Sprintf("/docs/%v", doc), nil).Status, 204)
		Equal(t, req(t, "GET", fmt.Sprintf("/docs/%v/file", doc), nil).Status, 404)
		Equal(t, req(t, "POST", fmt.Sprintf("/trash/doc/%v/restore", doc), nil).Status, 204)
		Equal(t, req(t, "GET", fmt.Sprintf("/docs/%v/file", doc), nil).Status, 200)
	})

	t.Run("the number of a mail topic deleted for good is never given again", func(t *testing.T) {
		mail := func(n int) float64 {
			return req(t, "POST", "/mail/incoming", map[string]any{"message_id": fmt.Sprintf("<m%d@supplier.example>", n),
				"from": fmt.Sprintf("ada%d@supplier.example", n), "to": "fede@lab.example", "subject": fmt.Sprintf("Quote number %d", n),
				"body": "Here it is.", "inbox": true}).Num("thread")
		}
		topicOf := func(tid float64) float64 {
			n, _ := Find(req(t, "GET", "/sync", nil).Get("mailThreads"), "id", tid)["topic_id"].(float64)
			return n
		}
		first := mail(1)
		second := mail(2)
		gone := topicOf(second)
		// Merged into the first: the second topic, the highest number, is deleted for good.
		Equal(t, req(t, "POST", fmt.Sprintf("/mail/topics/%v/merge", gone), map[string]any{"into": topicOf(first)}).Status, 204)
		True(t, Find(req(t, "GET", "/sync", nil).Get("mailTopics"), "id", gone) == nil, "the merged topic is gone")
		third := mail(3)
		True(t, topicOf(third) > gone, "a new topic takes a new number")
		// Its own topic again ("new"): a new number too.
		moved := req(t, "PATCH", fmt.Sprintf("/mail/threads/%v", second), map[string]any{"topic": "new"})
		True(t, moved.Num("topic") > topicOf(third), "the thread's new topic takes a new number")
	})

	t.Run("the server's messages speak the request's language: the feedback's images limit", func(t *testing.T) {
		id := req(t, "POST", "/feedback", map[string]any{"text": "the bench page is slow"}).Num("id")
		for i := 0; i < 6; i++ {
			Equal(t, req(t, "POST", fmt.Sprintf("/feedback/%v/files?name=s%d.png", id, i), nil, Raw("png", "image/png")).Status, 200)
		}
		en := req(t, "POST", fmt.Sprintf("/feedback/%v/files?name=s7.png", id), nil, Raw("png", "image/png"), Lang("en"))
		Equal(t, []any{en.Status, en.Get("error")}, []any{400, "At most 6 images"})
		it := req(t, "POST", fmt.Sprintf("/feedback/%v/files?name=s7.png", id), nil, Raw("png", "image/png"), Lang("it"))
		Equal(t, it.Get("error"), "Al massimo 6 immagini")
	})
}
