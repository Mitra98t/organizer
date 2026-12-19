package agents

import (
	"testing"
	"time"

	"organizer/internal/db"
	"organizer/internal/util"
)

// When tasks are due, on tasks as agent_tasks keeps them.
func TestDueReason(t *testing.T) {
	rome, _ := time.LoadLocation("Europe/Rome")
	at := func(s string) time.Time {
		d, err := time.ParseInLocation("2006-01-02 15:04", s, rome)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	iso := func(s string) string { return util.ISO(at(s)) }
	task := func(kv ...any) *db.Row {
		r := db.NewRow("status", "todo", "active", int64(1), "auto", int64(0), "created_at", iso("2026-12-01 08:00"))
		for i := 0; i < len(kv); i += 2 {
			r.Set(kv[i].(string), kv[i+1])
		}
		return r
	}
	every := `{"kind":"every","every":30}`
	daily := `{"kind":"daily","at":"09:30","days":"12345"}` // Monday to Friday
	// 2026-12-14 is a Monday, 2026-12-19 a Saturday.
	for _, c := range []struct {
		name string
		t    *db.Row
		now  string
		want string
	}{
		{"every: not yet", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:20", ""},
		{"every: due", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:30", "schedule"},
		{"every: first, from its creation", task("schedule", every), "2026-12-01 08:31", "schedule"},
		{"every: switched off", task("schedule", every, "active", int64(0)), "2026-12-14 10:30", ""},
		{"daily: before the time", task("schedule", daily), "2026-12-14 09:00", ""},
		{"daily: at the time", task("schedule", daily), "2026-12-14 09:31", "schedule"},
		{"daily: already run", task("schedule", daily, "last_run_at", iso("2026-12-14 09:31")), "2026-12-14 09:45", ""},
		{"daily: missed by more than an hour", task("schedule", daily), "2026-12-14 11:00", ""},
		{"daily: not on Saturday", task("schedule", daily), "2026-12-19 09:31", ""},
		{"daily, catch up: missed, made up", task("schedule", daily, "catch_up", int64(1), "created_at", iso("2026-12-14 08:00")), "2026-12-14 11:00", "catch_up"},
		{"daily, catch up: Friday missed, made up on Monday morning", task("schedule", daily, "catch_up", int64(1), "last_run_at", iso("2026-12-10 09:31")), "2026-12-14 08:00", "catch_up"},
		{"daily, catch up: Friday ran, Monday not yet", task("schedule", daily, "catch_up", int64(1), "last_run_at", iso("2026-12-11 09:31")), "2026-12-14 08:00", ""},
		{"daily, catch up: already made up", task("schedule", daily, "catch_up", int64(1), "last_run_at", iso("2026-12-14 11:00")), "2026-12-14 12:00", ""},
		{"daily, catch up: within the hour, on time", task("schedule", daily, "catch_up", int64(1)), "2026-12-14 09:31", "schedule"},
		{"daily, catch up: switched off", task("schedule", daily, "catch_up", int64(1), "active", int64(0)), "2026-12-14 11:00", ""},
		{"running", task("run_now", iso("2026-12-14 10:05"), "last_run_at", iso("2026-12-14 10:00"), "last_status", "running"), "2026-12-14 10:10", ""},
		{"running for too long: over", task("schedule", every, "last_run_at", iso("2026-12-14 10:00"), "last_status", "running"), "2026-12-14 10:45", "schedule"},
		{"run now", task("run_now", iso("2026-12-14 10:05"), "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:06", "run_now"},
		{"run now, already taken", task("run_now", iso("2026-12-14 09:00"), "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:06", ""},
		{"run now, switched off", task("schedule", every, "active", int64(0), "run_now", iso("2026-12-14 10:05")), "2026-12-14 10:06", "run_now"},
		{"auto, never run", task("auto", int64(1)), "2026-12-14 10:00", "auto"},
		{"auto, already run", task("auto", int64(1), "last_run_at", iso("2026-12-14 09:00")), "2026-12-14 10:00", ""},
		{"auto, not todo", task("auto", int64(1), "status", "doing"), "2026-12-14 10:00", ""},
		{"no schedule", task(), "2026-12-14 10:00", ""},
	} {
		if got := DueReason(c.t, at(c.now)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// Missed: what went by without the owner's app, recorded as skipped and never made up.
	for _, c := range []struct {
		name  string
		t     *db.Row
		now   string
		slot  string // "" = nothing missed
		count int
	}{
		{"every: late, its only time runs now", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:50", "", 0},
		{"every: two times went by, the first missed", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 11:05", "2026-12-14 10:30", 1},
		{"every: off for hours", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 15:20", "2026-12-14 14:30", 9},
		{"every: due now, not missed", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:31", "", 0},
		{"every: not yet", task("schedule", every, "last_run_at", iso("2026-12-14 10:00")), "2026-12-14 10:20", "", 0},
		{"daily: missed by more than an hour", task("schedule", daily, "created_at", iso("2026-12-14 08:00")), "2026-12-14 11:00", "2026-12-14 09:30", 1},
		{"daily: made long ago, never run (a week counted at most)", task("schedule", daily), "2026-12-14 11:00", "2026-12-14 09:30", 6},
		{"daily: off since Friday, Monday at noon", task("schedule", daily, "last_run_at", iso("2026-12-11 09:31")), "2026-12-14 12:00", "2026-12-14 09:30", 1},
		{"daily: off for two working days", task("schedule", daily, "last_run_at", iso("2026-12-14 09:31")), "2026-12-16 12:00", "2026-12-16 09:30", 2},
		{"daily: on time", task("schedule", daily), "2026-12-14 09:40", "", 0},
		{"daily: already recorded", task("schedule", daily, "last_run_at", iso("2026-12-14 09:30"), "last_status", "skipped"), "2026-12-14 11:00", "", 0},
		{"switched off", task("schedule", daily, "active", int64(0)), "2026-12-14 11:00", "", 0},
		{"running", task("schedule", every, "last_run_at", iso("2026-12-14 10:00"), "last_status", "running"), "2026-12-14 10:20", "", 0},
		{"Run now waiting: it runs anyway", task("schedule", daily, "run_now", iso("2026-12-14 10:50")), "2026-12-14 11:00", "", 0},
		{"no schedule", task(), "2026-12-14 11:00", "", 0},
		{"catch up: made up, not missed", task("schedule", daily, "catch_up", int64(1), "created_at", iso("2026-12-14 08:00")), "2026-12-14 11:00", "", 0},
	} {
		slot, count, ok := Missed(c.t, at(c.now))
		switch {
		case c.slot == "" && ok:
			t.Errorf("%s: missed %v ×%d, want nothing", c.name, slot, count)
		case c.slot != "" && (!ok || !slot.Equal(at(c.slot)) || count != c.count):
			t.Errorf("%s: %v ×%d (%v), want %s ×%d", c.name, slot, count, ok, c.slot, c.count)
		}
	}
	// The next run, for showing it.
	next, ok := NextRun(task("schedule", daily, "last_run_at", iso("2026-12-19 09:31")), at("2026-12-19 10:00"))
	if !ok || !next.Equal(at("2026-12-21 09:30")) {
		t.Errorf("next daily run after Saturday: %v", next)
	}
}

func TestCheckSchedule(t *testing.T) {
	sc := CheckSchedule(map[string]any{"kind": "daily", "at": "7:05", "days": "531x5"})
	if sc.At != "07:05" || sc.Days != "135" {
		t.Errorf("daily: %+v", sc)
	}
	for _, bad := range []map[string]any{
		{"kind": "every", "every": 4.0}, {"kind": "every", "every": 50000.0}, {"kind": "daily", "at": "25:00"},
		{"kind": "daily", "at": "09:00", "days": "0"}, {"kind": "weekly"},
	} {
		func() {
			defer func() {
				if e := recover(); e == nil {
					t.Errorf("accepted %v", bad)
				}
			}()
			CheckSchedule(bad)
		}()
	}
	if CheckSchedule(nil) != nil {
		t.Error("null is no schedule")
	}
}
