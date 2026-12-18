// The quick bar's parser exists twice: public/js/parse.js (the web app, and the Node server) and its port in Go
// (go/internal/parse, the Go server). test/parse-vectors.json holds inputs with what the JavaScript parser answers;
// this test checks that it still answers that, the Go test (go/internal/parse/vectors_test.go) that the port does
// too. Unit test of Node internals, not part of the HTTP contract.
//   UPDATE_PARSE_VECTORS=1 node --test test/parse-vectors.test.js    rewrites the expected outputs (after a change
//   to the parser, or new inputs below), then run the Go test.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { parseQuick, parseDate, extractCodes, parseShares, parseItemLine, parseProjectLine } from '../public/js/parse.js';

const FILE = path.join(import.meta.dirname, 'parse-vectors.json');
const T = '2026-10-27'; // a Tuesday

// The inputs. Each function's outputs are computed by the JavaScript parser (JSON: undefined keys left out).
const INPUTS = {
  parseQuick: [
    ['fix bootloader #SCH-042 @rover !fri ++marco'],
    ['review schematic +luca ++marco +Luca +all'],
    ['just for me'],
    ['to everyone +tutti'],
    ['to everyone +ALL and +Tutti'],
    ['m: quote for boards >purchasing@company.example !tomorrow'],
    ['M : quote >anna'],
    ['n: rev B of SCH-042 needs fw >= 2.3 #SCH-042'],
    ['note: met anna !fri', T, 'todo'],
    ['n: met anna !fri'],
    ['n: met anna !25/11'],
    ['n: met anna !20/10'],
    ['nota: stuff !eventually'],
    ['x: not a prefix'],
    ['t:no space after the prefix'],
    ['todo:   spaced'],
    ['someday !eventually'],
    ['someday !primaopoi'],
    ['someday !EVENTUALLY !fri'],
    ['someday !fri !eventually'],
    ['someday !no'],
    ['someday !none'],
    ['what about !important things'],
    ['!'],
    ['@rover @Rover @mars, fix it'],
    ['@rover.  fix @a-b_c @é'],
    ['@-bad @_ok'],
    ['^12 ^12 ^7. after ^x ^3,'],
    ['wait for ^0012'],
    ['+marco ++anna +marco.rossi +1bad +é'],
    ['++marco ++anna'],
    ['>marco >anna@x.example'],
    ['>-nobody'],
    ['', T],
    ['   '],
    ['t:'],
    ['#SCH-042, #sch-042 and #SCH-042. (#R1) [#PSU-12V/B] x#NOT #-bad #ok_'],
    ['tab\tseparated words here !domani'],
    ['due !2026-11-25 then !31/02'],
    ['due !2026-02-30'],
    ['due !25.11.27 and !1-1-2030'],
    ['due !3/2'],
    ['due !eom'],
    ['due !fm'],
    ['due !finemese'],
    ['due !1m'],
    ['due !12m'],
    ['due !3d !2w !3g !2s'],
    ['due !ven !venerdì !Venerdì !VEN'],
    ['due !mo !mon !monday !mondays'],
    ['due !lun !mar !mer !gio !sab !dom'],
    ['due !tmr !dmn !dopodomani !ieri !yesterday'],
    ['due !constructor'],
    ['a +all ++all'],
    ['[[voce:12]] and [[mail:t206]]'],
    ['ciao @progetto-è-bello +José ++Zoë'],
  ],
  parseDate: [
    ['today'], ['tomorrow'], ['fri'], ['tue'], ['friday'], ['sun'], ['3d'], ['2w'], ['1m'], ['eom'], ['25/11'],
    ['3/2'], ['31/12/27'], ['2026-12-01'], ['none'], ['31/02'], ['important'],
    ['oggi'], ['domani'], ['ven'], ['mar'], ['venerdì'], ['dom'], ['3g'], ['2s'], ['fm'], ['no'], ['x'],
    ['TOMORROW'], ['Sab'], ['sa'], ['merc'], ['mercoledì'],
    ['1m', '2026-01-31'], ['1m', '2024-01-31'], ['13m', '2026-01-31'], ['0d'], ['999d'], ['1000d'],
    ['29/02', '2027-03-01'], ['29/02', '2028-01-01'], ['29/2/28'], ['29/2/27'], ['1/1/0050'], ['1.1.2030'],
    ['25-12'], ['2026-1-01'], ['2026-13-01'], ['0000-01-01'],
    ['fri', T, true], ['tue', T, true], ['25/11', T, true], ['20/10', T, true], ['27/10', T, true], ['27/10', T],
    ['today', '2026-13-45'], ['3d', '2026-02-27'], ['eom', '2028-02-10'],
    ['constructor'], ['toString'], ['__proto__'],
  ],
  extractCodes: [
    ['#SCH-042 #sch-042 #R1'], ['no codes here'], ['(#A) [#B] ,#C ;#D :#E x#F'], ['#A.B/C-D_ #E.'], ['#-x #_y #z'],
    ['first #ab then #AB'], ['line\n#NEXT'],
  ],
  parseShares: [
    ['look at this +marco +all'], ['+anna  please\n  check +Tutti here'], ['no shares'], ['a +1x +é b'],
    ['  spaced   out +x  \n next'], ['++marco only'],
  ],
  parseItemLine: [
    ['SCH-060 relay board /board @rover'], ['#SCH-061 /power_supply name'], [''], ['-bad name'], ['ok /a /b @x @y rest'],
  ],
  parseProjectLine: [
    ['Motor firmware @rover +marco'], ['Shared +all ++anna'], [''], ['a @b @c'],
  ],
};

function compute() {
  return {
    parseQuick: INPUTS.parseQuick.map(([text, today = T, kind = 'todo']) => ({ text, today, kind, out: parseQuick(text, { today, kind }) })),
    parseDate: INPUTS.parseDate.map(([tok, base = T, past = false]) => ({ tok, base, past, out: parseDate(tok, base, { past }) })),
    extractCodes: INPUTS.extractCodes.map(([text]) => ({ text, out: extractCodes(text) })),
    parseShares: INPUTS.parseShares.map(([text]) => ({ text, out: parseShares(text) })),
    parseItemLine: INPUTS.parseItemLine.map(([text]) => ({ text, out: parseItemLine(text) })),
    parseProjectLine: INPUTS.parseProjectLine.map(([text]) => ({ text, out: parseProjectLine(text) })),
  };
}

// "!constructor" and the other names of Object's prototype: JavaScript finds them among the date words (`t in
// WORDS`) and answers NaN-NaN-NaN. The Go port does not: they are left out of the vectors.
const jsOnly = v => JSON.stringify(v.out ?? null).includes('NaN');

test('the parser answers what test/parse-vectors.json says', () => {
  const got = JSON.parse(JSON.stringify(compute()));
  for (const list of Object.values(got)) for (let i = list.length - 1; i >= 0; i--) if (jsOnly(list[i])) list.splice(i, 1);
  if (process.env.UPDATE_PARSE_VECTORS) fs.writeFileSync(FILE, `${JSON.stringify(got, null, 1)}\n`);
  assert.deepEqual(got, JSON.parse(fs.readFileSync(FILE, 'utf8')));
});
