// Package tour is the Organizer tour (port of server/tour.js): a demo workspace of your own ("Organizer tour"),
// full of fake content, on which the app shows its parts one step at a time (public/js/tour.js). You can write in
// it; at the end it is deleted with a click. It also has two fake people (Anna and Luca) who exist only in that
// workspace: they have no account and receive nothing. The content is created in the language of whoever starts
// the tour (the request's).
package tour

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/events"
	"organizer/internal/history"
	"organizer/internal/i18n"
	"organizer/internal/parse"
	"organizer/internal/util"
)

// NewThread is maildata.js newThread(ownerId, subject, at): a new mail conversation (in a topic of its own) whose
// last activity is at; its id. The mail package sets it (it imports what the tour imports, so the tour cannot
// import it). Until then the tour has no mail conversations: the delivery mail's messages and the received mail
// are left out.
var NewThread func(w *db.WS, ownerID int64, subject, at string) int64

var FAKE = []struct {
	ID             int64
	Username, Name string
}{
	{990000001, "anna", "Anna Bianchi"},
	{990000002, "luca", "Luca Verdi"},
}

// ---------- sample files ----------

var combining = regexp.MustCompile(`[\x{0300}-\x{036f}]`)
var pdfEsc = regexp.MustCompile(`[\\()]`)

// samplePdf is a one-page PDF, written by hand (plain text in Helvetica, so ASCII only): the datasheet of a board.
func samplePdf(tr func(string) string) []byte {
	lines := []string{tr("SCH-042 - Motor control board"), "", tr("Revision: B"), tr("Supply: 12 V, 2 A max"),
		tr("Microcontroller: STM32G431, 170 MHz"), tr("Outputs: 2 H-bridges, PWM up to 40 kHz"), tr("Programming: SWD on CN5 (1 VCC, 2 SWDIO, 3 GND, 4 SWCLK)"),
		tr("Bootloader: jumper J3 closed at power-up"), "", tr("Warning: with bootloader 2.2 rev B stays in a reset loop."), tr("Use firmware 2.3 or later.")}
	for i, l := range lines {
		lines[i] = combining.ReplaceAllString(norm.NFD.String(l), "")
	}
	esc := func(s string) string { return pdfEsc.ReplaceAllString(s, `\$0`) }
	content := []string{"BT", "/F1 20 Tf", "60 770 Td", "(" + esc(lines[0]) + ") Tj", "/F1 12 Tf", "0 -34 Td"}
	for _, l := range lines[1:] {
		content = append(content, "("+esc(l)+") Tj", "0 -20 Td")
	}
	text := strings.Join(append(content, "ET"), "\n")
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var out strings.Builder
	out.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, o := range objs {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return []byte(out.String())
}

// jsHypot is V8's Math.hypot (finite values): scaled by the largest, summed with Kahan's compensation, so a normal
// is divided by the same length as in Node, to the last bit.
func jsHypot(xs ...float64) float64 {
	top := 0.0
	for _, x := range xs {
		top = math.Max(top, math.Abs(x))
	}
	if top == 0 {
		return 0
	}
	sum, comp := 0.0, 0.0
	for _, x := range xs {
		n := x / top
		summand := float64(n*n) - comp
		pre := sum + summand
		comp = (pre - sum) - summand
		sum = pre
	}
	return math.Sqrt(sum) * top
}

// sampleStl is an L-shaped bracket with a pin, as binary STL: for the 3D viewer.
func sampleStl() []byte {
	type v3 = [3]float64
	var tris [][3]v3
	box := func(x0, y0, z0, x1, y1, z1 float64) {
		var v []v3
		for _, x := range []float64{x0, x1} {
			for _, y := range []float64{y0, y1} {
				for _, z := range []float64{z0, z1} {
					v = append(v, v3{x, y, z})
				}
			}
		}
		for _, f := range [][4]int{{0, 1, 3, 2}, {4, 6, 7, 5}, {0, 4, 5, 1}, {2, 3, 7, 6}, {0, 2, 6, 4}, {1, 5, 7, 3}} {
			tris = append(tris, [3]v3{v[f[0]], v[f[1]], v[f[2]]}, [3]v3{v[f[0]], v[f[2]], v[f[3]]})
		}
	}
	cyl := func(cx, cy, z0, z1, r float64, n int) {
		for i := 0; i < n; i++ {
			a := 2 * math.Pi * float64(i) / float64(n)
			b := 2 * math.Pi * float64(i+1) / float64(n)
			p := func(t, z float64) v3 { return v3{cx + float64(r*math.Cos(t)), cy + float64(r*math.Sin(t)), z} }
			tris = append(tris, [3]v3{p(a, z0), p(b, z0), p(b, z1)}, [3]v3{p(a, z0), p(b, z1), p(a, z1)},
				[3]v3{{cx, cy, z1}, p(a, z1), p(b, z1)}, [3]v3{{cx, cy, z0}, p(b, z0), p(a, z0)})
		}
	}
	box(0, 0, 0, 60, 30, 4)
	box(0, 0, 4, 4, 30, 40)
	cyl(35, 15, 4, 14, 4, 32)
	buf := make([]byte, 84+len(tris)*50)
	copy(buf, "motor bracket")
	le := binary.LittleEndian
	le.PutUint32(buf[80:], uint32(len(tris)))
	for i, t := range tris {
		o := 84 + i*50
		a, b, c := t[0], t[1], t[2]
		u := v3{b[0] - a[0], b[1] - a[1], b[2] - a[2]}
		w := v3{c[0] - a[0], c[1] - a[1], c[2] - a[2]}
		// float64(…) rounds each product, as JavaScript does: without it Go may fuse a*b - c*d into one instruction
		// (FMA, on arm64) and a normal that is 0 in Node comes out as 1e-19.
		n := v3{float64(u[1]*w[2]) - float64(u[2]*w[1]), float64(u[2]*w[0]) - float64(u[0]*w[2]), float64(u[0]*w[1]) - float64(u[1]*w[0])}
		l := jsHypot(n[0], n[1], n[2])
		if l == 0 {
			l = 1
		}
		vals := []float64{n[0] / l, n[1] / l, n[2] / l, a[0], a[1], a[2], b[0], b[1], b[2], c[0], c[1], c[2]}
		for k, x := range vals {
			le.PutUint32(buf[o+k*4:], math.Float32bits(float32(x)))
		}
	}
	return buf
}

// ---------- content ----------

// Seed fills the tour's workspace ws for owner (id, username, name), in the language lang. Returns the ids the tour
// shows: pdf, model, entry, thread (the delivery's topic).
func Seed(ws, owner *db.Row, lang string) map[string]any {
	tr := func(s string, vars ...map[string]any) string {
		var v map[string]any
		if len(vars) > 0 {
			v = vars[0]
		}
		return i18n.TrIn(lang, s, v)
	}
	tr1 := func(s string) string { return tr(s) }
	wsID := ws.Int("id")
	me := &api.User{ID: owner.Int("id"), Username: owner.Str("username"), Name: owner.Str("name"), IsAdmin: true, WorkspaceID: wsID, Lang: lang}
	fake := func(i int) *api.User {
		return &api.User{ID: FAKE[i].ID, Username: FAKE[i].Username, Name: FAKE[i].Name, WorkspaceID: wsID, Lang: lang}
	}
	anna, luca := fake(0), fake(1)
	t := parse.Today()
	out := map[string]any{}
	greenhouse, bench := tr("greenhouse"), tr("bench") // project tags
	w := accounts.Scope(ws)
	now := util.Now
	ago := func(d time.Duration) string { return util.ISO(time.Now().Add(-d)) }
	w.Tx(func() {
		for _, f := range FAKE {
			w.Exec(`INSERT OR IGNORE INTO users (id, username, name, pass, is_admin, member, created_at) VALUES (?, ?, ?, '', 0, 1, ?)`, f.ID, f.Username, f.Name, now())
		}
		add := func(text string, user *api.User, extra ...any) int64 {
			b := util.Obj{"text": text, "today": t}
			for i := 0; i+1 < len(extra); i += 2 {
				b[extra[i].(string)] = extra[i+1]
			}
			return entries.CreateEntry(w, b, user)
		}
		entry := func(id int64) *db.Row { return w.Get("SELECT * FROM entries WHERE id = ?", id) }
		shareAll := func(kind string, id int64) { entries.AddShares(w, kind, id, nil, true) }

		// Projects: created by whoever takes the tour and seen by everyone, as in a real workspace.
		proj := func(tag, name, notes, status string) {
			id := w.Exec("INSERT INTO projects (name, tag, notes, status, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
				name, tag, notes, status, me.ID, now(), now()).LastInsertID
			shareAll("project", id)
		}
		proj("rover", tr("Tracked rover"), tr("repo: https://github.com/example/rover-fw\nbench IP: 192.168.10.20"), "open")
		proj(greenhouse, tr("IoT greenhouse"), tr("MQTT broker: 192.168.10.5:1883\nESP32-S3 nodes, 1 gateway"), "open")
		proj(bench, tr("Burn-in bench"), tr("48h test at 55°C"), "paused")

		// Inventory and documents (everyone's), with a PDF and a 3D model for the previews.
		type fields struct {
			name, category, firmware, location string
			qty                                any
			notes                              string
		}
		item := func(code string, f fields) int64 {
			w.Exec(`INSERT OR IGNORE INTO items (code, name, category, firmware, location, qty, notes, created_by, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, code, f.name, f.category, f.firmware, f.location, f.qty, f.notes, me.ID, now(), now())
			return w.Get("SELECT id FROM items WHERE code = ?", code).Int("id")
		}
		sch042 := item("SCH-042", fields{name: tr("Motor control board"), category: tr("board"), firmware: "2.3.1", location: tr("Shelf B2"), qty: 4, notes: tr("Jumper J3 closed to enter the bootloader.")})
		sch051 := item("SCH-051", fields{name: tr("Greenhouse sensor board"), category: tr("board"), firmware: "1.4.0", location: tr("Shelf B3"), qty: 12})
		psu := item("PSU-12", fields{name: tr("12V 5A power supply"), category: tr("power supply"), location: tr("Drawer 4"), qty: 3})
		mec := item("MEC-BRACKET", fields{name: tr("Printed motor bracket"), category: tr("mechanics"), location: tr("Drawer 6"), qty: 8})
		item("CAB-JTAG", fields{name: tr("10-pin JTAG cable"), category: tr("cable"), location: tr("Drawer 2"), qty: 1})
		rover := item("PRD-ROVER", fields{name: tr("Complete tracked rover"), category: tr("product"), qty: 1})
		for _, child := range []int64{sch042, psu, mec} {
			w.Exec("INSERT OR IGNORE INTO item_links (parent_id, child_id) VALUES (?, ?)", rover, child)
		}
		w.Exec("INSERT OR IGNORE INTO project_items (project_id, item_id) SELECT id, ? FROM projects WHERE tag = ?", rover, "rover")
		file := func(itemID int64, kind, version, filename, mime string, buf []byte, label string) int64 {
			stored := documents.RandomName()
			if err := os.WriteFile(documents.FileOf(stored), buf, 0o644); err != nil {
				panic(err)
			}
			sum := sha256.Sum256(buf)
			return w.Exec(`INSERT INTO documents (item_id, kind, label, version, filename, mime, size, sha256, stored, created_by, created_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, itemID, kind, label, version, filename, mime, len(buf), hex.EncodeToString(sum[:]), stored, me.ID, now()).LastInsertID
		}
		pdf := file(sch042, "datasheet", "B", "sch042_revB_datasheet.pdf", "application/pdf", samplePdf(tr1), tr("SCH-042 datasheet"))
		model := file(mec, "altro", "3", "motor_bracket.stl", "model/stl", sampleStl(), tr("Motor bracket"))
		out["pdf"], out["model"] = pdf, model
		file(sch042, "firmware", "2.3.1", "sch042_fw_2.3.1_notes.txt", "text/plain", []byte(tr("SCH-042 firmware 2.3.1\n- fix reset loop with bootloader 2.2\n- motor PWM at 20 kHz\n")), "")
		file(sch051, "schema", "C", "sch051_revC_bom.txt", "text/plain", []byte("BOM SCH-051 rev C\nU1 SHT40\nU2 ESP32-S3-MINI\n"), "")
		note := func(docID int64, text string, page, x, y float64, z any, user *api.User) int64 {
			return w.Exec(`INSERT INTO doc_notes (doc_id, page, x, y, z, text, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				docID, page, x, y, z, text, user.ID, now(), now()).LastInsertID
		}
		note(pdf, tr("This is the reset loop problem: marked in red on rev B"), 1, 0.12, 0.44, nil, me)
		shareAll("docnote", note(pdf, tr("Checked on the bench with fw 2.3.1: ok"), 1, 0.12, 0.47, nil, anna))
		note(model, tr("Widen this hole to 3.2 mm for M3 screws"), 1, 0.58, 0.5, 1, me)

		// Entries: todos, subtasks, updates, due dates, shared and assigned.
		flash := add(tr("flash fw 2.3.1 on all the #SCH-042 @rover !2d"), me)
		add(tr("build with arm-none-eabi-gcc 13.2"), me, "parent_id", flash)
		jtag := add(tr("find the #CAB-JTAG programmer"), me, "parent_id", flash)
		entries.UpdateEntry(w, entry(jtag), util.Obj{"done": true}, me)
		entries.AddLog(w, flash, me.ID, tr("the bench JTAG cable is broken, I am using Luca's"), false)
		out["entry"] = flash
		add(tr("check the #PSU-12 supply ripple @rover !yesterday"), me)
		add(tr("print 4 new #MEC-BRACKET @rover !fri +anna"), me)
		add(tr("calibrate humidity sensors #SCH-051 @{tag} !today ++{me}", map[string]any{"tag": greenhouse, "me": me.Username}), anna)
		ota := add(tr("OTA over MQTT on the #SCH-051 @{tag} !2w +{me}", map[string]any{"tag": greenhouse, "me": me.Username}), luca)
		entries.AddLog(w, ota, luca.ID, tr("the broker cannot handle payloads > 256 KB, the image must be split"), false)
		add(tr("order 2 #CAB-JTAG !3d +all"), anna)
		add(tr("birthday present for Luca !eom"), me)

		// Journal.
		add(tr("n: rev B of #SCH-042 needs bootloader >= 2.3, with 2.2 it stays in a reset loop @rover !yesterday"), me)
		add(tr("n: the burn-in bench goes above 60°C with 8 boards, max 6 at a time @{tag} !15/9 +all", map[string]any{"tag": bench}), me)

		// Contacts and mail: one to send with an attachment from the inventory, one sent with its reply received.
		contact := func(name, email, company, role string) {
			id := w.Exec("INSERT INTO contacts (name, email, company, role, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
				name, email, company, role, me.ID, now(), now()).LastInsertID
			shareAll("contact", id)
		}
		contact("Marta Neri", "purchasing@pcbfab.example", "PCB Fab", tr("purchasing"))
		contact("Paolo Rossi", "paolo@customer.example", tr("Customer Ltd"), tr("technical lead"))
		quote := add(tr("m: quote for 50 #SCH-051 rev C >purchasing@pcbfab.example @{tag} !tomorrow", map[string]any{"tag": greenhouse}), me)
		w.Exec("UPDATE entries SET notes = ? WHERE id = ?", tr("Hello Marta,\nwe would need a quote for 50 SCH-051 rev C boards (BOM attached).\n\nThanks"), quote)
		bom := w.Get("SELECT * FROM documents WHERE filename = 'sch051_revC_bom.txt'")
		w.Exec("INSERT INTO mail_attachments (entry_id, doc_id, filename, mime, size, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			quote, bom.Get("id"), bom.Get("filename"), bom.Get("mime"), bom.Get("size"), me.ID, now())
		subject := tr("Demo rover delivery")
		sentText := tr("Hi Paolo,\nthe demo rover is ready: we ship it on Monday.")
		sent := add(tr("m: demo rover delivery >paolo@customer.example @rover"), me)
		w.Exec("UPDATE entries SET notes = ?, mail_subject = ? WHERE id = ?", sentText, subject, sent)
		entries.UpdateEntry(w, entry(sent), util.Obj{"done": true}, me)
		// Thread messages: the delivery one (sent and reply received, unread) and a received mail opening a thread of
		// its own (unread, linked to an item).
		tSent := entry(sent).Get("thread_id")
		w.Exec("UPDATE mail_threads SET subject = ? WHERE id = ?", subject, tSent)
		w.Exec("UPDATE mail_topics SET title = ? WHERE id = (SELECT topic_id FROM mail_threads WHERE id = ?)", subject, tSent)
		mid := func(id int) string { return fmt.Sprintf("tour-%d-%d@organizer.local", wsID, id) }
		msg := func(thread any, direction string, id int, from, to, subj, body string, hoursAgo float64, read bool, parent int) {
			var entryID, readAt any
			if direction == "out" {
				entryID = sent
			}
			if read {
				readAt = now()
			}
			inReplyTo, refs := "", "[]"
			if parent != 0 {
				inReplyTo, refs = mid(parent), util.JSON([]string{mid(parent)})
			}
			w.Exec(`INSERT INTO mail_messages
      (thread_id, entry_id, direction, message_id, in_reply_to, refs, from_addr, to_addr, subject, body, date, read_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				thread, entryID, direction, mid(id), inReplyTo, refs, from, to, subj, body, ago(time.Duration(hoursAgo*float64(time.Hour))), readAt, now())
		}
		// Without the mail package the mail has no conversation (see NewThread): its messages have nowhere to go.
		if tSent != nil {
			msg(tSent, "out", 1, owner.Str("username"), "paolo@customer.example", subject, sentText, 26, true, 0)
			msg(tSent, "in", 2, "Paolo Rossi <paolo@customer.example>", owner.Str("username"), "Re: "+subject, tr("Perfect, thanks! Could you also send us the SCH-042 datasheet?"), 3, false, 1)
		}
		w.Exec("UPDATE entries SET awaiting_reply = 0 WHERE id = ?", sent)
		w.Exec("UPDATE mail_threads SET last_at = ?, archived_at = NULL WHERE id = ?", ago(3*time.Hour), tSent)
		psuSubject := tr("12V power supplies available")
		if NewThread != nil {
			tIn := NewThread(w, me.ID, psuSubject, ago(5*time.Hour))
			msg(tIn, "in", 3, "Marta Neri <purchasing@pcbfab.example>", owner.Str("username"), psuSubject,
				tr("Hello,\nwe have the PSU-12 (12V 5A) in stock again: do you need any? Same price.\n\nMarta"), 5, false, 0)
			w.Exec("INSERT OR IGNORE INTO mail_thread_links (thread_id, kind, target_id, auto) VALUES (?, 'articolo', ?, 1)", tIn, psu)
		}
		if tSent != nil {
			w.Exec("INSERT OR REPLACE INTO mail_thread_links (thread_id, kind, target_id) SELECT ?, 'progetto', id FROM projects WHERE tag = 'rover'", tSent)
		}
		out["thread"] = w.Get("SELECT topic_id FROM mail_threads WHERE id = ?", tSent).Get("topic_id") // the tour opens its topic

		// Chat: everyone's #general and a channel with only some people.
		w.Exec("UPDATE chat_channels SET name = ? WHERE id = 1", tr("general"))
		say := func(channel int64, user *api.User, text string, minutesAgo float64) {
			w.Exec("INSERT INTO chat_messages (channel_id, user_id, text, created_at) VALUES (?, ?, ?, ?)",
				channel, user.ID, text, ago(time.Duration(minutesAgo*float64(time.Minute))))
		}
		say(1, anna, tr("Good morning! I am in the lab until 5pm today"), 180)
		say(1, luca, tr("The @rover leaves on Monday, is the #SCH-042 ready? +{me}", map[string]any{"me": me.Username}), 95)
		say(1, anna, tr("The note about the reset loop is here: [[doc:{id}]]", map[string]any{"id": pdf}), 60)
		off := w.Exec("INSERT INTO chat_channels (name, everyone, created_by, created_at) VALUES (?, 0, ?, ?)", tr("workshop"), me.ID, now()).LastInsertID
		for _, m := range []struct {
			u *api.User
			w int
		}{{me, 1}, {anna, 1}, {luca, 0}} {
			w.Exec("INSERT INTO chat_members (channel_id, user_id, can_write) VALUES (?, ?, ?)", off, m.u.ID, m.w)
		}
		say(off, anna, tr("I printed 2 test brackets, the hole is too tight"), 40)
		w.Exec("INSERT OR REPLACE INTO chat_reads (channel_id, user_id, read_id) VALUES (1, ?, 0)", me.ID)
	})
	history.FlushHistory(w, owner.Int("id")) // the items start their history
	// A couple of notifications, to see the bell (only in the app, no push).
	for _, n := range [][4]string{
		{"mention", tr("{actor} assigned you a todo", map[string]any{"actor": "Anna Bianchi"}), tr("calibrate humidity sensors"), "#/agenda"},
		{"mail", tr("Mail from {name}", map[string]any{"name": "Paolo Rossi"}), "Re: " + tr("Demo rover delivery"), "#/t/" + util.JSString(out["thread"])},
		{"chat", tr("{who} mentioned you in #{channel}", map[string]any{"who": "Luca Verdi", "channel": tr("general")}), tr("The rover leaves on Monday, is the SCH-042 ready?"), "#/chat?c=1"},
	} {
		accounts.Acc.Exec("INSERT INTO notifications (user_id, workspace_id, kind, title, body, url, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			owner.Get("id"), wsID, n[0], n[1], n[2], n[3], util.Now())
	}
	return out
}

// tourIds are the documents to show in the tour (also if the workspace was already there). Older tours have the
// Italian file names; the delivery thread is the one of the tour's first message.
func tourIds(ws *db.Row, userID int64) map[string]any {
	w := accounts.Scope(ws)
	id := func(r *db.Row, k string) any { return r.Get(k) }
	return map[string]any{
		"pdf":   id(w.Get("SELECT id FROM documents WHERE filename IN ('sch042_revB_datasheet.pdf', 'sch042_revB_scheda.pdf') AND deleted_at IS NULL"), "id"),
		"model": id(w.Get("SELECT id FROM documents WHERE filename IN ('motor_bracket.stl', 'staffa_motore.stl') AND deleted_at IS NULL"), "id"),
		"entry": id(w.Get("SELECT id FROM entries WHERE title LIKE 'flash fw 2.3.1%' AND created_by = ? AND deleted_at IS NULL", userID), "id"),
		"thread": id(w.Get(`SELECT t.topic_id FROM mail_threads t JOIN mail_messages m ON m.thread_id = t.id
      WHERE t.owner_id = ? AND m.message_id = ?`, userID, fmt.Sprintf("tour-%d-1@organizer.local", ws.Int("id"))), "topic_id"),
	}
}

// ---------- routes ----------

func init() {
	// Starts (or resumes) the tour: the demo workspace is created the first time.
	api.Route("POST", "/api/tour/start", func(c *api.Ctx) any {
		user := c.User
		ws := accounts.TourOf(user.ID)
		if ws == nil {
			owner := accounts.Acc.Get("SELECT id, username, name FROM users WHERE id = ?", user.ID)
			ws = accounts.CreateWorkspace(c.Tr("Organizer tour"), user.ID)
			accounts.Acc.Exec("UPDATE workspaces SET tour_of = ? WHERE id = ?", user.ID, ws.Get("id"))
			Seed(ws, owner, c.Lang)
		}
		accounts.Acc.Exec("UPDATE users SET onboarded_at = COALESCE(onboarded_at, ?) WHERE id = ?", util.Now(), user.ID)
		return map[string]any{"workspace_id": ws.Get("id"), "ids": tourIds(ws, user.ID)}
	}, api.NoWS)

	// End of the tour: the demo workspace is deleted (its notifications with it) or kept.
	api.Route("POST", "/api/tour/end", func(c *api.Ctx) any {
		b := c.Body()
		tws := accounts.TourOf(c.User.ID)
		if tws != nil && b.Truthy("delete") {
			accounts.Atx(func(q db.Q) {
				q.Exec("UPDATE workspaces SET deleted_at = ? WHERE id = ?", util.Now(), tws.Get("id"))
				q.Exec("DELETE FROM memberships WHERE workspace_id = ?", tws.Get("id"))
				q.Exec("UPDATE sessions SET workspace_id = NULL WHERE workspace_id = ?", tws.Get("id"))
				q.Exec("DELETE FROM notifications WHERE workspace_id = ?", tws.Get("id"))
			})
			events.DropUser(c.User.ID, tws.Int("id"))
		}
		return nil
	}, api.NoWS)

	// "Later": the invitation does not come back (the tour stays in Settings → App and help).
	api.Route("POST", "/api/tour/seen", func(c *api.Ctx) any {
		accounts.Acc.Exec("UPDATE users SET onboarded_at = COALESCE(onboarded_at, ?) WHERE id = ?", util.Now(), c.User.ID)
		return nil
	}, api.NoWS, api.Quiet)
}
