package webjs

// When an agent's scheduled task runs next: the app shows it with public/js/schedule.js, the server decides with
// internal/agents. The first test checks the app's schedule on its own, the second the app's answers against the
// Go schedule's, on the same tasks at many moments.

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"organizer/internal/agents"
	"organizer/internal/db"
	"organizer/internal/jsmod"
)

func loadSchedule(t *testing.T) (*jsmod.VM, map[string]any) {
	vm := jsmod.New()
	m, err := vm.Require(JS("schedule.js"))
	if err != nil {
		t.Fatal(err)
	}
	// at: a local time, as new Date('2026-12-14T08:00:00') is.
	if _, err := vm.RT.RunString(`var at = s => new Date(s);`); err != nil {
		t.Fatal(err)
	}
	return vm, map[string]any{"isDue": m.Get("isDue"), "nextRun": m.Get("nextRun"), "lastSlot": m.Get("lastSlot")}
}

func TestSchedule(t *testing.T) {
	vm, vars := loadSchedule(t)
	t.Run("schedule: every N minutes from the last run, daily at a time on some days, missed runs not made up", func(t *testing.T) {
		every := `({ kind: 'every', every: 60, active: 1, created_at: at('2026-12-14T08:00:00').toISOString() })`
		// Monday to Friday at 08:30 (14 December 2026 is a Monday).
		daily := `({ kind: 'daily', at: '08:30', days: '12345', active: 1, created_at: at('2026-12-13T10:00:00').toISOString() })`
		Expect(t, vm, vars, [][2]string{
			{`isDue(` + every + `, at('2026-12-14T08:30:00'))`, `false`},
			{`isDue(` + every + `, at('2026-12-14T09:00:00'))`, `true`},
			{`isDue({ ...` + every + `, last_run_at: at('2026-12-14T09:10:00').toISOString() }, at('2026-12-14T10:00:00'))`, `false`},
			{`nextRun({ ...` + every + `, last_run_at: at('2026-12-14T09:10:00').toISOString() }, at('2026-12-14T09:20:00')).getTime() === at('2026-12-14T10:10:00').getTime()`, `true`},
			{`isDue({ ...` + every + `, active: 0 }, at('2026-12-14T12:00:00'))`, `false`},
			{`isDue(` + daily + `, at('2026-12-14T08:29:00'))`, `false`},
			{`isDue(` + daily + `, at('2026-12-14T08:31:00'))`, `true`},
			{`isDue({ ...` + daily + `, last_run_at: at('2026-12-14T08:31:00').toISOString() }, at('2026-12-14T09:00:00'))`, `false`},
			{`isDue(` + daily + `, at('2026-12-14T10:00:00'))`, `false`},                                                     // missed by more than an hour: waits for tomorrow
			{`nextRun(` + daily + `, at('2026-12-18T09:00:00')).getTime() === at('2026-12-21T08:30:00').getTime()`, `true`},  // Friday → Monday
			{`lastSlot(` + daily + `, at('2026-12-20T12:00:00')).getTime() === at('2026-12-18T08:30:00').getTime()`, `true`}, // Sunday → Friday
			{`nextRun({ ...` + daily + `, active: 0 })`, `null`},
			// Run now also for a task switched off.
			{`isDue({ ...` + daily + `, active: 0, run_now: at('2026-12-14T11:00:00').toISOString() }, at('2026-12-14T11:00:10'))`, `true`},
		})
	})

	t.Run("the app shows the next run with the same schedule as the agent", func(t *testing.T) {
		iso := func(s string) string {
			d, err := time.ParseInLocation("2006-01-02T15:04:05", s, time.Local)
			if err != nil {
				t.Fatal(err)
			}
			return d.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		tasks := []map[string]any{
			{"kind": "every", "every": 60, "active": 1, "created_at": iso("2026-12-14T08:00:00")},
			{"kind": "every", "every": 5, "active": 1, "created_at": iso("2026-12-14T08:00:00"), "last_run_at": iso("2026-12-15T09:10:00")},
			{"kind": "every", "every": 60 * 24, "active": 0, "created_at": iso("2026-12-14T08:00:00")},
			{"kind": "every", "every": 30, "active": 1, "created_at": iso("2026-12-14T08:00:00"), "last_run_at": iso("2026-12-15T09:10:00"), "last_status": "running"},
			{"kind": "daily", "at": "08:30", "days": "12345", "active": 1, "created_at": iso("2026-12-13T10:00:00")},
			{"kind": "daily", "at": "23:45", "days": "67", "active": 1, "created_at": iso("2026-12-13T10:00:00"), "last_run_at": iso("2026-12-19T23:46:00")},
			{"kind": "daily", "at": "00:00", "days": "1234567", "active": 1, "created_at": iso("2026-12-16T00:00:00")},
			{"kind": "daily", "at": "08:30", "days": "3", "active": 0, "created_at": iso("2026-12-13T10:00:00"), "run_now": iso("2026-12-16T11:00:00")},
			{"kind": "daily", "at": "07:05", "days": "135", "active": 1, "created_at": iso("2026-12-13T10:00:00"), "last_run_at": iso("2026-12-16T07:06:00"), "last_status": "ok"},
			{"kind": "daily", "at": "09:00", "days": "1234567", "active": 1, "catch_up": 1, "created_at": iso("2026-12-13T10:00:00"), "last_run_at": iso("2026-12-15T09:02:00"), "last_status": "ok"},
			{"kind": "daily", "at": "09:00", "days": "5", "active": 1, "catch_up": 1, "created_at": iso("2026-12-13T10:00:00")},
		}
		start, _ := time.ParseInLocation("2006-01-02T15:04", "2026-12-13T00:00", time.Local)
		n := 0
		for i, task := range tasks {
			// The Go side reads the row of agent_tasks: the schedule as JSON, the rest as columns.
			sc := map[string]any{"kind": task["kind"]}
			for _, k := range []string{"every", "at", "days"} {
				if v, ok := task[k]; ok {
					sc[k] = v
				}
			}
			scj, _ := json.Marshal(sc)
			row := db.NewRow("schedule", string(scj), "active", task["active"], "catch_up", task["catch_up"])
			for _, k := range []string{"created_at", "last_run_at", "run_now", "last_status"} {
				if v, ok := task[k]; ok {
					row.Set(k, v)
				}
			}
			// Every 7 minutes for 8 days: across the slots, the grace hour, the week's end.
			for now := start; now.Before(start.AddDate(0, 0, 8)); now = now.Add(7 * time.Minute) {
				got, err := vm.Eval(`(n => { const r = nextRun(t, n); return [r ? r.getTime() : null, isDue(t, n)]; })(new Date(ms))`,
					map[string]any{"nextRun": vars["nextRun"], "isDue": vars["isDue"], "t": task, "ms": now.UnixMilli()})
				if err != nil {
					t.Fatal(err)
				}
				var js [2]any
				json.Unmarshal(got, &js)
				var next any
				if d, ok := agents.NextRun(row, now); ok {
					next = float64(d.UnixMilli())
				}
				due := agents.DueReason(row, now) != ""
				if fmt.Sprint(js[0]) != fmt.Sprint(next) || js[1] != due {
					t.Fatalf("task %d at %s: app next %v due %v, agents next %v due %v", i, now.Format(time.RFC3339), js[0], js[1], next, due)
				}
				n++
			}
		}
		if n < 1000 {
			t.Fatalf("only %d moments", n)
		}
	})
}
