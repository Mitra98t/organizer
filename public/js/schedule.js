// When an agent's scheduled task is due (set up in the app, Agents → Tasks; run by the desktop app's runner). Two kinds:
//   every  every N minutes, counted from its last run (the first one N minutes after it was made)
//   daily  at HH:MM on the days in `days` (1 Monday … 7 Sunday), with the clock of the computer that runs the agent
// A daily run missed by more than GRACE (the computer was off) waits for the next one, unless the task is marked
// catch_up: then it runs as soon as the app runs again.
// The server decides with its own port, go/internal/agents/schedule.go: here only to show the next run. Keep them the
// same (go/internal/webjs checks this file against it).
export const GRACE = 60 * 60e3;
const STUCK = 30 * 60e3; // a run marked "running" for longer than this is over (the agent stopped halfway)

const isoDay = d => ((d.getDay() + 6) % 7) + 1;
const slotOn = (t, base, days) => {
  const [hh, mm] = String(t.at).split(':').map(Number);
  const d = new Date(base);
  d.setDate(d.getDate() + days);
  d.setHours(hh, mm, 0, 0);
  return d;
};
const ms = iso => (iso ? Date.parse(iso) : 0);

// The latest time a daily task should have run, at or before now (null: none in the last week).
export function lastSlot(t, now = new Date()) {
  for (let i = 0; i >= -7; i--) {
    const d = slotOn(t, now, i);
    if (d <= now && String(t.days).includes(String(isoDay(d)))) return d;
  }
  return null;
}

// The next time it runs (for showing it): a Date, or null when it is switched off.
export function nextRun(t, now = new Date()) {
  if (!t.active) return null;
  if (t.kind === 'every') return new Date(Math.max(now.getTime(), (ms(t.last_run_at) || ms(t.created_at)) + t.every * 60e3));
  for (let i = 0; i <= 7; i++) {
    const d = slotOn(t, now, i);
    if (d > now && String(t.days).includes(String(isoDay(d)))) return d;
  }
  return null;
}

// Whether it has to run now: asked with Run now, or its time has come (and it is not already running).
export function isDue(t, now = new Date()) {
  const last = ms(t.last_run_at);
  if (t.last_status === 'running' && now.getTime() - last < STUCK) return false;
  if (t.run_now && ms(t.run_now) > last) return true;
  if (!t.active) return false;
  if (t.kind === 'every') return now.getTime() >= (last || ms(t.created_at)) + t.every * 60e3;
  const slot = lastSlot(t, now);
  return !!slot && slot.getTime() > Math.max(last, ms(t.created_at)) && (now.getTime() - slot.getTime() < GRACE || !!t.catch_up);
}
