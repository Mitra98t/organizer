// Package contacts: the address book, people and companies mails are sent to (port of server/contacts.js). Each
// contact is private to whoever creates it and is shared with some people or with everyone ("Visible to" panel,
// see PUT /api/shares/contact/:id).
package contacts

import (
	"math"
	"regexp"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/util"
	"organizer/internal/vis"
)

var fieldMax = []struct {
	k   string
	max int
}{{"name", 120}, {"email", 200}, {"phone", 60}, {"company", 120}, {"role", 120}, {"timeslot", 60}, {"notes", 20000}}

var emailRe = regexp.MustCompile(`^[^@\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+@[^@\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+$`)

func fields(b util.Obj) *db.Row {
	f := db.NewRow()
	for _, c := range fieldMax {
		if b.Has(c.k) {
			f.Set(c.k, b.Str(c.k, c.max))
		}
	}
	if e := f.Str("email"); e != "" && !emailRe.MatchString(e) {
		util.Fail(400, "Invalid email")
	}
	// Colour: hue 0..359, or null to go back to the automatic one.
	if b.Has("hue") {
		if b.IsNull("hue") || b.Get("hue") == "" {
			f.Set("hue", nil)
		} else {
			n := b.Num("hue")
			if n != math.Trunc(n) || math.IsInf(n, 0) || n < 0 || n >= 360 {
				util.Fail(400, "Invalid colour")
			}
			f.Set("hue", n)
		}
	}
	return f
}

func getContact(w *db.WS, id string, user *api.User) *db.Row {
	c := w.Get("SELECT * FROM contacts c WHERE c.id = $id AND c.deleted_at IS NULL AND "+vis.CVIS_ANY, db.P{"id": util.Num(id), "uid": user.ID})
	if c == nil {
		util.Fail(404, "Contact not found")
	}
	return c
}

func init() {
	api.Route("POST", "/api/contacts", func(c *api.Ctx) any {
		f := fields(c.Body())
		if f.Str("name") == "" && f.Str("email") == "" {
			util.Fail(400, "A name or an email is needed")
		}
		t := util.Now()
		cols := f.Keys()
		args := db.P{"u": c.User.ID, "t": t}
		names := append([]string{}, cols...)
		vals := []string{}
		for _, k := range cols {
			args[k] = f.Get(k)
			vals = append(vals, "$"+k)
		}
		names = append(names, "created_by", "created_at", "updated_at")
		vals = append(vals, "$u", "$t", "$t")
		id := entries.InsertId(c.WS.Exec("INSERT INTO contacts ("+strings.Join(names, ", ")+") VALUES ("+strings.Join(vals, ", ")+")", args))
		return db.NewRow("id", id)
	}, api.Area("contatti"))

	api.Route("PATCH", "/api/contacts/:id", func(c *api.Ctx) any {
		ct := getContact(c.WS, c.Params["id"], c.User)
		f := fields(c.Body())
		f.Set("updated_at", util.Now())
		args := db.P{"id": ct.Get("id")}
		var sets []string
		for _, k := range f.Keys() {
			sets = append(sets, k+" = $"+k)
			args[k] = f.Get(k)
		}
		c.WS.Exec("UPDATE contacts SET "+strings.Join(sets, ", ")+" WHERE id = $id", args)
		return nil
	}, api.Area("contatti"))

	api.Route("DELETE", "/api/contacts/:id", func(c *api.Ctx) any {
		ct := getContact(c.WS, c.Params["id"], c.User)
		c.WS.Exec("UPDATE contacts SET deleted_at = ?, deleted_by = ? WHERE id = ?", util.Now(), c.User.ID, ct.Get("id"))
		return nil
	}, api.Area("contatti"))

	// The address book of /api/sync: the contacts one sees, who they are shared with, those in the trash.
	api.Sync("contacts", func(s *api.SyncReq) map[string]any {
		w := s.C.WS
		uid := db.P{"uid": s.UID}
		var trash int64
		if s.Can("contatti") {
			trash = w.Get("SELECT COUNT(*) AS n FROM contacts c WHERE c.deleted_at IS NOT NULL AND "+vis.CVIS_ANY, uid).Int("n")
		}
		return map[string]any{
			"contacts": s.All("contatti", "SELECT c.* FROM contacts c WHERE c.deleted_at IS NULL AND "+vis.CVIS_ANY+" ORDER BY c.name COLLATE NOCASE, c.email", uid),
			"shares": w.All(`SELECT s.kind, s.obj_id, s.user_id FROM shares s WHERE s.kind = 'contact'
      AND s.obj_id IN (SELECT c.id FROM contacts c WHERE c.deleted_at IS NULL AND `+vis.CVIS_ANY+`)`, uid),
			"trashCount": trash,
		}
	})
}
