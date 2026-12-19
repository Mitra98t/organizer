package agents

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"

	"organizer/internal/db"
	"organizer/internal/util"
)

// When a task with a schedule is due (the app's copy is public/js/schedule.js). Two kinds:
//
//	every  every N minutes, counted from its last run (the first one N minutes after it was made)
//	daily  at HH:MM on the days in `days` (1 Monday … 7 Sunday), with the clock of the computer that runs it: the
//	       runner says its time zone (GET /api/agents/runner/work?tz=Europe/Rome), the server's otherwise
//
// Scheduled tasks run only while their owner's desktop app runs (docs/design/AGENTS.md). What went by meanwhile (the
// computer off, asleep, the app closed): when the runner looks for work again, the missed times are recorded as a
// run "skipped" (Missed, SkipMissed). A daily time missed by more than GRACE waits for the next one, unless the task
// is marked catch_up: then its latest missed time runs once, at once ("catch_up"). Of a task every N minutes only its
// latest time runs (late by less than its period), the ones before it are the skipped ones. A task that repeats is
// stopped by Active off or by cancelling it, not by its status done (its agent may close a run, not the task). DueReason is what the app shows too (public/js/schedule.js, its isDue): the skipped runs do not
// change it.

// GRACE: how late a daily run may still start.
const GRACE = time.Hour

// everySlot is the latest time a schedule every N minutes should have run, at or before now, and how many times
// it was due since from (0: not yet).
func everySlot(sc *Schedule, from, n int64) (slot int64, count int64) {
	period := int64(sc.Every) * 60e3
	if period <= 0 || n < from+period {
		return 0, 0
	}
	count = (n - from) / period
	return from + count*period, count
}

// STUCK: a run still "running" after this long is over (the runner stopped halfway).
const STUCK = 30 * time.Minute

// Schedule is a task's schedule (agent_tasks.schedule).
type Schedule struct {
	Kind  string `json:"kind"`
	Every int    `json:"every,omitempty"`
	At    string `json:"at,omitempty"`
	Days  string `json:"days,omitempty"`
}

// ParseSchedule reads agent_tasks.schedule (nil: none, or broken).
func ParseSchedule(s string) *Schedule {
	if s == "" {
		return nil
	}
	var sc Schedule
	if json.Unmarshal([]byte(s), &sc) != nil || (sc.Kind != "every" && sc.Kind != "daily") {
		return nil
	}
	return &sc
}

var atRe = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)

// CheckSchedule validates a schedule from a request: every 5 minutes to 31 days; daily at HH:MM
// on at least one day (default every day). nil value = no schedule.
func CheckSchedule(v any) *Schedule {
	if v == nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		util.Fail(400, "The schedule is every (minutes) or daily (at a time)")
	}
	b := util.Obj(m)
	sc := &Schedule{Kind: b.Str("kind", 10)}
	switch sc.Kind {
	case "every":
		n := int(util.JSNumber(b.Get("every")) + 0.5)
		if !(n >= 5 && n <= 60*24*31) {
			util.Fail(400, "Every: from 5 minutes to 31 days")
		}
		sc.Every = n
	case "daily":
		at := atRe.FindStringSubmatch(b.Str("at", 10))
		if at == nil {
			util.Fail(400, "The time is HH:MM")
		}
		h := at[1]
		if len(h) == 1 {
			h = "0" + h
		}
		sc.At = h + ":" + at[2]
		days := "1234567"
		if b.Has("days") {
			seen := map[rune]bool{}
			var ds []string
			for _, r := range util.JSString(b.Get("days")) {
				if r >= '1' && r <= '7' && !seen[r] {
					seen[r] = true
					ds = append(ds, string(r))
				}
			}
			sort.Strings(ds)
			days = strings.Join(ds, "")
			if days == "" {
				util.Fail(400, "Choose at least one day")
			}
		}
		sc.Days = days
	default:
		util.Fail(400, "The schedule is every (minutes) or daily (at a time)")
	}
	return sc
}

func isoDay(d time.Time) int { return (int(d.Weekday())+6)%7 + 1 }

func slotOn(sc *Schedule, base time.Time, days int) time.Time {
	var hh, mm int
	if m := atRe.FindStringSubmatch(sc.At); m != nil {
		hh, mm = int(util.JSNumber(m[1])), int(util.JSNumber(m[2]))
	}
	return time.Date(base.Year(), base.Month(), base.Day()+days, hh, mm, 0, 0, base.Location())
}

func onDay(sc *Schedule, d time.Time) bool {
	return strings.ContainsRune(sc.Days, rune('0'+isoDay(d)))
}

func ms(iso string) int64 {
	if t, ok := util.ParseISO(iso); ok {
		return t.UnixMilli()
	}
	return 0
}

// LastSlot is the latest time a daily schedule should have run, at or before now (false: none in the last week).
func LastSlot(sc *Schedule, now time.Time) (time.Time, bool) {
	for i := 0; i >= -7; i-- {
		d := slotOn(sc, now, i)
		if !d.After(now) && onDay(sc, d) {
			return d, true
		}
	}
	return time.Time{}, false
}

// NextRun is when the task runs next (for showing it): false when it has no schedule or is switched off.
func NextRun(t *db.Row, now time.Time) (time.Time, bool) {
	sc := ParseSchedule(t.Str("schedule"))
	if sc == nil || !t.Truthy("active") {
		return time.Time{}, false
	}
	if sc.Kind == "every" {
		from := ms(t.Str("last_run_at"))
		if from == 0 {
			from = ms(t.Str("created_at"))
		}
		next := time.UnixMilli(from + int64(sc.Every)*60e3).In(now.Location())
		if next.Before(now) {
			next = now
		}
		return next, true
	}
	for i := 0; i <= 7; i++ {
		d := slotOn(sc, now, i)
		if d.After(now) && onDay(sc, d) {
			return d, true
		}
	}
	return time.Time{}, false
}

// DueReason: why the task has to run now ("" = it does not): run_now (asked with Run now), schedule (its time has
// come), catch_up (a daily time missed while the app was not running, made up), auto (a task marked to start by
// itself, assigned and never run). Never while a run is in progress.
func DueReason(t *db.Row, now time.Time) string {
	last := ms(t.Str("last_run_at"))
	n := now.UnixMilli()
	if t.Str("last_status") == "running" && n-last < STUCK.Milliseconds() {
		return ""
	}
	if t.Truthy("run_now") && ms(t.Str("run_now")) > last {
		return "run_now"
	}
	sc := ParseSchedule(t.Str("schedule"))
	if sc == nil {
		if t.Truthy("auto") && t.Str("status") == "todo" && last == 0 {
			return "auto"
		}
		return ""
	}
	if !t.Truthy("active") {
		return ""
	}
	created := ms(t.Str("created_at"))
	if sc.Kind == "every" {
		from := last
		if from == 0 {
			from = created
		}
		if n >= from+int64(sc.Every)*60e3 {
			return "schedule"
		}
		return ""
	}
	slot, ok := LastSlot(sc, now)
	if ok && slot.UnixMilli() > max(last, created) {
		if n-slot.UnixMilli() < GRACE.Milliseconds() {
			return "schedule"
		}
		// Missed by more than GRACE: made up now if the task says so (catch_up), otherwise skipped (Missed).
		if t.Truthy("catch_up") {
			return "catch_up"
		}
	}
	return ""
}

// Missed: the task's schedule had times that went by without a run (the owner's app was not running) and are not
// made up: the latest of them and how many (false: none, or a run is in progress, or Run now is waiting, which runs
// it anyway). Every N minutes: the times before the latest one (which is due now); daily: a time missed by more than
// GRACE.
func Missed(t *db.Row, now time.Time) (slot time.Time, count int, ok bool) {
	sc := ParseSchedule(t.Str("schedule"))
	if sc == nil || !t.Truthy("active") {
		return time.Time{}, 0, false
	}
	last := ms(t.Str("last_run_at"))
	n := now.UnixMilli()
	if t.Str("last_status") == "running" && n-last < STUCK.Milliseconds() {
		return time.Time{}, 0, false
	}
	if t.Truthy("run_now") && ms(t.Str("run_now")) > last {
		return time.Time{}, 0, false
	}
	created := ms(t.Str("created_at"))
	if sc.Kind == "every" {
		from := last
		if from == 0 {
			from = created
		}
		// The latest time runs now (DueReason); the ones before it were missed.
		s, c := everySlot(sc, from, n)
		if c < 2 {
			return time.Time{}, 0, false
		}
		return time.UnixMilli(s - int64(sc.Every)*60e3).In(now.Location()), int(c - 1), true
	}
	if DueReason(t, now) != "" {
		return time.Time{}, 0, false
	}
	from := max(last, created)
	s, found := LastSlot(sc, now)
	if !found || s.UnixMilli() <= from {
		return time.Time{}, 0, false
	}
	// The daily times since the last run, within the week LastSlot looks at.
	for i := 0; i >= -7; i-- {
		d := slotOn(sc, now, i)
		if !d.After(now) && d.UnixMilli() > from && onDay(sc, d) {
			count++
		}
	}
	return s, count, true
}
