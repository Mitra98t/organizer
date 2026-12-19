// The text functions of server/maildata.js and server/mail.js that are not exported (bare, shortCode, matcher,
// safeNames) and cleanSubject, taken from the Node source as it is and run on the inputs below: the answers are
// what the Go port must give (text_test.go). `NODE_GOLDEN=1 go test ./internal/mail` writes vectors.json again
// (`git diff` shows what changed). This file goes away with Node; vectors.json stays.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../..');
const source = f => fs.readFileSync(path.join(root, 'server', f), 'utf8');
// One top-level declaration of the file, by name: `const name = …;` on one line, or `function name(…) {…}`.
function pick(src, name) {
  const one = src.match(new RegExp(`^(?:export )?const ${name} = .*;$`, 'm'));
  if (one) return one[0].replace(/^export /, '');
  const start = src.search(new RegExp(`^(?:export )?function ${name}\\(`, 'm'));
  if (start < 0) throw new Error(`${name} not found`);
  const end = src.indexOf('\n}\n', start);
  return src.slice(start, end + 2).replace(/^export /, '');
}
const maildata = source('maildata.js');
// eslint-disable-next-line no-new-func
const fns = new Function(`${['bare', 'shortCode', 'matcher', 'cleanSubject'].map(n => pick(maildata, n)).join('\n')}
${pick(source('mail.js'), 'safeNames')}
return { bare, matcher, cleanSubject, safeNames };`)();

const bare = ['SCH-044', 'sch44', 'SCH.044', 'SCH000', 'A00B', '0042', 'R-01', 'x/0/0', 'PSU-12V/B', '007-0', 'straße-01', 'ﬁ-07', ''];
const texts = [
  'Need 10 pcs of sch44 and the R1 cable', 'quote for SCH-042 and sch.044', 'board SCH-0420 only', 'see Q5, OK, 12 and r-01',
  'the ok-board is fine', 'mixed: PSU12VB please', 'straße-01 delivered', 'BRD-1 and BRD-100', 'xSCH-042x', '@rover and #bench',
  'Ref: 0042-A', 'Ünïcode SCH-042ß', '',
];
const codes = ['SCH-044', 'SCH-42', 'SCH-042', 'R1', 'Q5', 'OK', '12', 'R01', 'PSU-12V/B', 'STRASSE-1', 'straße-01', 'BRD-1', 'BRD-10',
  'rover', 'bench', '42-A', 'AB', 'Ü', ''];
const names = [
  ['Offerta é.pdf', 'a.pdf', 'A.pdf', 'a.pdf', '', '..hidden', 'tab\there,x.tar.gz', 'ﬁle №1.txt', 'emoji 😀.png', 'noext', 'noext', 'Ünïcode — “quoted”.doc'],
  ['a.b.c', 'a.b.c', 'a.b.c', 'a.b-2.c'],
];
const subjects = ['Re: R: Fwd: I: subject', 'RE [2]: AW: sv: hi', '  re:re:  x ', 'Ri: no', 'Fw:', 'Re: x', 'Réponse: y', 'I: Re : fwd[3]:z', ''];

const out = {
  bare: bare.map(s => [s, fns.bare(s)]),
  matcher: texts.map(t => [t, codes.map(c => { const has = fns.matcher(t); return [c, has(c), has(c, false)]; })]),
  safeNames: names.map(n => [n, fns.safeNames(n)]),
  cleanSubject: subjects.map(s => [s, fns.cleanSubject(s)]),
};
// One case per line.
console.log(`{\n${Object.entries(out).map(([k, list]) => `"${k}": [\n${list.map(x => ` ${JSON.stringify(x)}`).join(',\n')}\n]`).join(',\n')}\n}`);
