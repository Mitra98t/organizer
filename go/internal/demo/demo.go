// Package demo loads the demo data (port of server/demo.js): projects, todos, mails, journal, inventory with
// documents, the history with a release. It is the binary's subcommand `organizer demo` (make seed / make demo with
// GO=1):
//
//	organizer demo                  refuses if the workspace already has entries or items
//	organizer demo --force          adds them anyway
//	organizer demo --workspace 2    into a given workspace (default: the first one; if none, "Demo")
//
// Accounts created if missing: demo (workspace admin) and marco, password "demo1234".
package demo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/auth"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/history"
	"organizer/internal/parse"
	"organizer/internal/util"
)

const DEMO_PASSWORD = "demo1234"

func ensureAccount(username, name string) *db.Row {
	acc := accounts.Acc
	if found := acc.Get("SELECT id, username, name FROM users WHERE username = ?", username); found != nil {
		return found
	}
	acc.Exec("INSERT INTO users (username, name, pass, created_at) VALUES (?, ?, ?, ?)", username, name, auth.HashPassword(DEMO_PASSWORD), util.Now())
	return acc.Get("SELECT id, username, name FROM users WHERE username = ?", username)
}

// Run loads the demo data (args: the command's arguments after "demo"); accounts.db must be open. The exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	force := false
	var wsArg any
	for i, a := range args {
		switch a {
		case "--force":
			force = true
		case "--workspace":
			if i+1 < len(args) {
				wsArg = args[i+1]
			}
		}
	}
	defer db.CloseAll() // closing folds the WAL into the workspace's file

	acc := accounts.Acc
	demoAcc := ensureAccount("demo", "Demo")
	marcoAcc := ensureAccount("marco", "Marco")
	if !util.Truthy(wsArg) {
		if f := acc.Get("SELECT id FROM workspaces WHERE deleted_at IS NULL ORDER BY id LIMIT 1"); f != nil {
			wsArg = f.Get("id")
		}
	}
	var ws *db.Row
	if wsArg != nil {
		ws = accounts.WorkspaceByID(wsArg)
	}
	if ws == nil {
		ws = accounts.CreateWorkspace("Demo", demoAcc.Int("id"))
	}
	accounts.AddMember(ws, demoAcc.Int("id"), "admin")
	if accounts.RoleIn(ws.Get("id"), demoAcc.Get("id")) != "admin" {
		acc.Exec("UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", ws.Get("id"), demoAcc.Get("id"))
		accounts.SyncMirror(ws, demoAcc.Int("id"))
	}
	accounts.AddMember(ws, marcoAcc.Int("id"), "member")

	w := accounts.Scope(ws)
	counts := w.Get("SELECT (SELECT COUNT(*) FROM entries) AS e, (SELECT COUNT(*) FROM items) AS i")
	if (counts.Int("e") != 0 || counts.Int("i") != 0) && !force {
		fmt.Fprintf(stderr, "Workspace \"%s\" already has %d entries and %d items. Run \"make reset\" first, or use --force.\n", ws.Str("name"), counts.Int("e"), counts.Int("i"))
		return 1
	}
	// The demo acts as these two, outside any request: texts the server writes (log lines) are in English, as
	// demo.js wrote them (no request, no language).
	user := func(a *db.Row) *api.User {
		return &api.User{ID: a.Int("id"), Username: a.Str("username"), Name: a.Str("name"), WorkspaceID: ws.Int("id"), Lang: "en"}
	}
	demo, marco := user(demoAcc), user(marcoAcc)
	t := parse.Today()
	now := util.Now

	w.Tx(func() {
		add := func(text string, u *api.User, extra ...any) int64 {
			b := util.Obj{"text": text, "today": t}
			for i := 0; i+1 < len(extra); i += 2 {
				b[extra[i].(string)] = extra[i+1]
			}
			return entries.CreateEntry(w, b, u)
		}
		entry := func(id int64) *db.Row { return w.Get("SELECT * FROM entries WHERE id = ?", id) }
		log := func(id int64, text string, u *api.User) {
			entries.AddLog(w, id, u.ID, text, false)
			entries.SyncEntryItems(w, id, u)
		}

		// --- entries: projects and items are born from the tokens, as from the quick bar ---
		flash := add("flash fw 2.3.1 on all the #SCH-042 @rover !2d", demo)
		add("build with arm-none-eabi-gcc 13.2", demo, "parent_id", flash)
		jtag := add("find the #CAB-JTAG programmer", demo, "parent_id", flash)
		entries.UpdateEntry(w, entry(jtag), util.Obj{"done": true}, demo)
		log(flash, "the bench JTAG cable is broken, I am using Marco's", demo)
		entries.UpdateEntry(w, entry(flash), util.Obj{"due": parse.AddDays(t, 5), "today": t}, demo) // postponed: leaves a trace in the history

		add("check the #PSU-12 supply ripple @rover !yesterday", demo)
		add("update the README of the firmware repo https://github.com/example/rover-fw @rover", demo)
		solder := add("solder the motor connectors #SCH-042 @rover", demo)
		entries.UpdateEntry(w, entry(solder), util.Obj{"done": true}, demo)

		add("calibrate humidity sensors #SCH-051 @greenhouse-iot !today +marco", marco)
		// Projects are private to whoever creates them: Marco's is shared with everyone, so demo works on it too.
		w.Exec("UPDATE projects SET shared_all = 1 WHERE tag = 'greenhouse-iot'")
		ota := add("OTA over MQTT on #ESP32-S3-DEVKIT @greenhouse-iot !2w", demo)
		log(ota, "the broker cannot handle payloads > 256 KB, the image must be split", marco)
		add("order 2 #CAB-JTAG !3d", marco)

		add("m: quote for 50 #SCH-051 rev C >purchasing@pcbfab.example @greenhouse-iot !tomorrow", demo)
		add("m: burn-in test report >luca@customer.example @test-bench !mon", demo)
		sent := add("m: confirm the connector order >orders@supplier.example @rover", demo)
		entries.UpdateEntry(w, entry(sent), util.Obj{"done": true}, demo)

		add("n: rev B of #SCH-042 needs bootloader >= 2.3, with 2.2 it stays in a reset loop @rover !yesterday", demo)
		add("n: greenhouse gateway: default password changed, it is in the vault @greenhouse-iot !3/10", marco)
		add("n: the burn-in bench goes above 60°C with 8 boards, max 6 at a time @test-bench !15/9", demo)

		add("birthday present for Marco !eom", demo, "private", true)

		// --- projects: readable names, notes, statuses ---
		proj := func(tag, name, notes, status string) {
			w.Exec("UPDATE projects SET name = ?, notes = ?, status = ? WHERE tag = ?", name, notes, status, tag)
		}
		proj("rover", "Tracked rover", "repo: https://github.com/example/rover-fw\nbench IP: 192.168.10.20\ntoolchain: arm-none-eabi-gcc 13.2", "open")
		proj("greenhouse-iot", "IoT greenhouse", "MQTT broker: 192.168.10.5:1883\nESP32-S3 nodes, 1 gateway", "open")
		proj("test-bench", "Burn-in bench", "48h test at 55°C", "paused")

		// --- inventory: details, composition, documents ---
		type fields struct {
			name, category, firmware, location string
			qty                                any
			notes                              string
		}
		item := func(code string, f fields) int64 {
			w.Exec("INSERT OR IGNORE INTO items (code, created_by, created_at, updated_at) VALUES (?, ?, ?, ?)", code, demo.ID, now(), now())
			w.Exec("UPDATE items SET name = ?, category = ?, firmware = ?, location = ?, qty = ?, notes = ? WHERE code = ?",
				f.name, f.category, f.firmware, f.location, f.qty, f.notes, code)
			return w.Get("SELECT id FROM items WHERE code = ?", code).Int("id")
		}
		sch042 := item("SCH-042", fields{name: "Motor control board", category: "board", firmware: "2.3.1", location: "Shelf B2", qty: 4, notes: "Jumper J3 closed to enter the bootloader.\nSWD on CN5: 1=VCC 2=SWDIO 3=GND 4=SWCLK"})
		sch051 := item("SCH-051", fields{name: "Greenhouse sensor board", category: "board", firmware: "1.4.0", location: "Shelf B3", qty: 12})
		psu := item("PSU-12", fields{name: "12V 5A power supply", category: "power supply", location: "Drawer 4", qty: 3})
		item("ESP32-S3-DEVKIT", fields{name: "ESP32-S3 N16R8 devkit", category: "module", firmware: "ESP-IDF 5.3", location: "Drawer 1", qty: 6})
		item("CAB-JTAG", fields{name: "10-pin 1.27mm JTAG cable", category: "cable", location: "Drawer 2", qty: 1})
		rover := item("PRD-ROVER-1", fields{name: "Complete tracked rover", category: "product", qty: 1, notes: "Serial number R1-0007"})
		for _, child := range []int64{sch042, sch051, psu} {
			w.Exec("INSERT OR IGNORE INTO item_links (parent_id, child_id) VALUES (?, ?)", rover, child)
		}

		file := func(itemID int64, kind, version, filename, mime, content string) {
			stored := documents.RandomName()
			if err := os.WriteFile(documents.FileOf(stored), []byte(content), 0o644); err != nil {
				panic(err)
			}
			sum := sha256.Sum256([]byte(content))
			w.Exec(`INSERT INTO documents (item_id, kind, version, filename, mime, size, sha256, stored, created_by, created_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, itemID, kind, version, filename, mime, len(content), hex.EncodeToString(sum[:]), stored, demo.ID, now())
		}
		file(sch042, "firmware", "2.3.1", "sch042_fw_2.3.1_notes.txt", "text/plain", "SCH-042 firmware 2.3.1\n- fix reset loop with bootloader 2.2\n- motor PWM at 20 kHz\n")
		file(sch042, "firmware", "2.2.0", "sch042_fw_2.2.0_notes.txt", "text/plain", "SCH-042 firmware 2.2.0\n- first stable release\n")
		file(sch051, "schema", "C", "sch051_revC_bom.txt", "text/plain", "BOM SCH-051 rev C\nU1 SHT40\nU2 ESP32-S3-MINI\n")
		w.Exec("INSERT INTO documents (item_id, kind, label, url, created_by, created_at) VALUES (?, 'datasheet', ?, ?, ?, ?)",
			w.Get("SELECT id FROM items WHERE code = ?", "ESP32-S3-DEVKIT").Get("id"), "Datasheet ESP32-S3",
			"https://www.espressif.com/sites/default/files/documentation/esp32-s3_datasheet_en.pdf", demo.ID, now())
		w.Exec("INSERT OR IGNORE INTO project_trees (project_id, item_id, created_at) SELECT id, ?, ? FROM projects WHERE tag = ?", rover, now(), "rover")
	})

	// --- history: the state of now is the start; the rover released once, then the board changes ---
	history.FlushHistory(w, demo.ID)
	rover := w.Get("SELECT * FROM items WHERE code = ?", "PRD-ROVER-1")
	history.CreateRelease(w, rover, demo, "Rover R1", "First rover delivered: bench test passed.", map[string]any{})
	w.Exec("UPDATE items SET location = ?, qty = ?, updated_at = ? WHERE code = ?", "Shelf B1", 3, now(), "SCH-042")
	history.FlushHistory(w, marco.ID)

	c := w.Get("SELECT (SELECT COUNT(*) FROM entries) AS e, (SELECT COUNT(*) FROM items) AS i, (SELECT COUNT(*) FROM projects) AS p")
	fmt.Fprintf(stdout, "Demo data loaded into \"%s\": %d entries, %d projects, %d items.\n", ws.Str("name"), c.Int("e"), c.Int("p"), c.Int("i"))
	fmt.Fprintf(stdout, "Login: demo / %s  (or marco / %s)\n", DEMO_PASSWORD, DEMO_PASSWORD)
	return 0
}
