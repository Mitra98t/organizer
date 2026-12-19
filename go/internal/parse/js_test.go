package parse

// The browser's parser (public/js/parse.js) itself, in goja: the assertions of test/parse.test.js (the Node unit
// test), each a JavaScript expression and the JSON of what it must give ("undefined" when it gives nothing).

import (
	"testing"

	"organizer/internal/jsmod"
	"organizer/internal/webjs"
)

func TestJSParser(t *testing.T) {
	vm := jsmod.New()
	js, err := vm.Require(webjs.JS("parse.js"))
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"T": "2026-10-27"} // a Tuesday
	for _, f := range []string{"parseQuick", "parseDate", "extractCodes", "parseItemLine", "parseProjectLine"} {
		vars[f] = js.Get(f)
	}
	groups := []struct {
		name  string
		cases [][2]string
	}{
		{"relative and absolute dates", [][2]string{
			{`parseDate('today', T)`, `"2026-10-27"`},
			{`parseDate('tomorrow', T)`, `"2026-10-28"`},
			{`parseDate('fri', T)`, `"2026-10-30"`},
			{`parseDate('tue', T)`, `"2026-11-03"`}, // same day -> the week after
			{`parseDate('friday', T)`, `"2026-10-30"`},
			{`parseDate('sun', T)`, `"2026-11-01"`},
			{`parseDate('3d', T)`, `"2026-10-30"`},
			{`parseDate('2w', T)`, `"2026-11-10"`},
			{`parseDate('1m', T)`, `"2026-11-27"`},
			{`parseDate('eom', T)`, `"2026-10-31"`},
			{`parseDate('25/11', T)`, `"2026-11-25"`},
			{`parseDate('3/2', T)`, `"2027-02-03"`}, // already past -> next year
			{`parseDate('31/12/27', T)`, `"2027-12-31"`},
			{`parseDate('2026-12-01', T)`, `"2026-12-01"`},
			{`parseDate('none', T)`, `null`},
			{`parseDate('31/02', T)`, `undefined`},
			{`parseDate('important', T)`, `undefined`},
		}},
		{"the Italian date words work too", [][2]string{
			{`parseDate('oggi', T)`, `"2026-10-27"`},
			{`parseDate('domani', T)`, `"2026-10-28"`},
			{`parseDate('ven', T)`, `"2026-10-30"`},
			{`parseDate('mar', T)`, `"2026-11-03"`},
			{`parseDate('venerdì', T)`, `"2026-10-30"`},
			{`parseDate('dom', T)`, `"2026-11-01"`},
			{`parseDate('3g', T)`, `"2026-10-30"`},
			{`parseDate('2s', T)`, `"2026-11-10"`},
			{`parseDate('fm', T)`, `"2026-10-31"`},
			{`parseDate('no', T)`, `null`},
		}},
		{"full quick line", [][2]string{
			{`(p => ({ kind: p.kind, title: p.title, due: p.due, project: p.project, assignee: p.assignee, shares: p.shares, codes: p.codes }))(parseQuick('fix bootloader #SCH-042 @rover !fri ++marco', { today: T }))`,
				`{"kind":"todo","title":"fix bootloader #SCH-042","due":"2026-10-30","project":"rover","assignee":"marco","shares":["marco"],"codes":["SCH-042"]}`},
		}},
		{"sharing: +person, ++person, +all", [][2]string{
			{`(p => [p.title, p.shares, p.assignee, p.shareAll])(parseQuick('review schematic +luca ++marco +Luca +all', { today: T }))`, `["review schematic",["luca","marco"],"marco",true]`},
			{`[parseQuick('just for me').shares, parseQuick('just for me').shareAll]`, `[[],false]`},
			{`parseQuick('to everyone +tutti').shareAll`, `true`},
		}},
		{"kind prefix and recipient", [][2]string{
			{`(p => [p.kind, p.kindExplicit, p.contact, p.title, p.due])(parseQuick('m: quote for boards >purchasing@company.example !tomorrow', { today: T }))`,
				`["mail",true,"purchasing@company.example","quote for boards","2026-10-28"]`},
		}},
		{"normal text is not eaten", [][2]string{
			{`parseQuick('write to mario@x.example, add +1 to the counter !! if fw >= 2.3 -> ok', { today: T }).title`, `"write to mario@x.example, add +1 to the counter !! if fw >= 2.3 -> ok"`},
			{`parseQuick('write to mario@x.example, add +1 to the counter !! if fw >= 2.3 -> ok', { today: T }).assignee`, `null`},
			{`parseQuick('write to mario@x.example, add +1 to the counter !! if fw >= 2.3 -> ok', { today: T }).contact`, `null`},
			{`parseQuick('write to mario@x.example, add +1 to the counter !! if fw >= 2.3 -> ok', { today: T }).due`, `undefined`},
		}},
		{"code extraction", [][2]string{
			{`extractCodes('use #PRD-10.2, (#sch_7) and#no #A/B')`, `["PRD-10.2","sch_7","A/B"]`},
			{`extractCodes('#X1 and #x1')`, `["x1"]`},
		}},
		{"in notes the dates look at the past", [][2]string{
			{`parseDate('fri', T, { past: true })`, `"2026-10-23"`},
			{`parseDate('tue', T, { past: true })`, `"2026-10-20"`},
			{`parseDate('15/9', T, { past: true })`, `"2026-09-15"`},
			{`parseDate('3/12', T, { past: true })`, `"2025-12-03"`},
			{`parseQuick('n: bench crashed !mon', { today: T }).due`, `"2026-10-26"`},
			{`parseQuick('bench crashed !mon', { today: T }).due`, `"2026-11-02"`},
		}},
		{"item line and project line", [][2]string{
			{`parseItemLine('#SCH-060 8-channel relay board /board @rover')`, `{"code":"SCH-060","name":"8-channel relay board","category":"board","project":"rover","valid":true}`},
			{`parseItemLine('/board').valid`, `false`},
			{`parseItemLine('CAB-1 /radio_module').category`, `"radio module"`},
			{`parseProjectLine('Motor firmware @rover')`, `{"name":"Motor firmware","parent":"rover","share":[]}`},
			{`parseProjectLine('Test bench +marco +all').share`, `["marco","all"]`},
		}},
		{"several projects", [][2]string{
			{`(p => [p.project, p.projects, p.title])(parseQuick('align fw @rover @greenhouse-iot @Rover !fri', { today: T }))`, `["rover",["rover","greenhouse-iot"],"align fw"]`},
		}},
		{"^ID: the entry waits for another", [][2]string{
			{`(p => [p.title, p.after, p.due])(parseQuick('try the PS5 with Mirko ^12 ^7 ^12 !fri', { today: T }))`, `["try the PS5 with Mirko",[12,7],"2026-10-30"]`},
			{`parseQuick('2^10 is 1024').after`, `[]`}, // not at the start of a word
			{`parseQuick('2^10 is 1024').title`, `"2^10 is 1024"`},
		}},
		{"!eventually: no date, it will happen (the last date written wins)", [][2]string{
			{`[parseQuick('try the PS5 !eventually', { today: T }).eventually, parseQuick('try the PS5 !eventually', { today: T }).due]`, `[true,null]`},
			{`parseQuick('provare la PS5 !primaopoi', { today: T }).eventually`, `true`},
			{`(p => [p.eventually, p.due])(parseQuick('try the PS5 !eventually !fri', { today: T }))`, `[false,"2026-10-30"]`},
			{`parseQuick('try the PS5 !fri', { today: T }).eventually`, `false`},
			{`parseQuick('try the PS5', { today: T }).eventually`, `undefined`},                           // nothing said: unchanged
			{`parseQuick('n: it happened !eventually', { today: T }).title`, `"it happened !eventually"`}, // not for notes
		}},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) { webjs.Expect(t, vm, vars, g.cases) })
	}
}
