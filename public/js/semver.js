// Version names of the inventory in major.minor.patch, shared by the server (server/history.js) and the app.
export const BUMPS = ['patch', 'minor', 'major'];

// The x.y.z of a version name (a "v" in front and missing parts are fine: v2 = 2.0.0), otherwise null.
export function semver(tag) {
  const m = String(tag ?? '').match(/^(v?)(\d+)(?:\.(\d+))?(?:\.(\d+))?$/i);
  return m && { prefix: m[1], n: [+m[2], +(m[3] || 0), +(m[4] || 0)] };
}

// The highest x.y.z among the names (null if none is one).
export function topSemver(tags) {
  let top = null;
  for (const t of tags) {
    const s = semver(t);
    if (s && (!top || (s.n[0] - top.n[0] || s.n[1] - top.n[1] || s.n[2] - top.n[2]) > 0)) top = s;
  }
  return top;
}

// The next version name: the highest x.y.z among the names with the part chosen up by one (the "v" in front is kept);
// the first one is 1.0.0. Being above all of them it never clashes.
export function bumpTag(tags, bump = 'minor') {
  const top = topSemver(tags);
  if (!top) return '1.0.0';
  const [a, b, c] = top.n;
  const n = bump === 'major' ? [a + 1, 0, 0] : bump === 'patch' ? [a, b, c + 1] : [a, b + 1, 0];
  return top.prefix + n.join('.');
}
