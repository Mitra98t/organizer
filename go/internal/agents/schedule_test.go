package agents

import (
	"testing"
	"time"

	"organizer/internal/db"
	"organizer/internal/util"
)

// The cases of cli/lib/schedule.js, on tasks as agent_tasks keeps them.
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
