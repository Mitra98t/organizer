package entries

import "testing"

// The lookaheads of api.js regexps, written by hand (Go's regexps have none).
func TestCodeInText(t *testing.T) {
	for _, c := range []struct {
		text, code string
		want       bool
	}{
		{"about SCH-042 today", "SCH-042", true},
		{"about sch-042.", "SCH-042", true},
		{"SCH-042", "SCH-042", true},
		{"#SCH-042 was written with #", "SCH-042", false},
		{"xSCH-042", "SCH-042", false},
		{"SCH-0421", "SCH-042", false},
		{"SCH-042.1 is another", "SCH-042", false},
		{"SCH-042/B", "SCH-042", false},
		{"SCH-042-", "SCH-042", true},
		{"(SCH-042)", "SCH-042", true},
		{"é SCH-042", "SCH-042", true},
	} {
		if got := codeIn(c.text, c.code); got != c.want {
			t.Errorf("codeIn(%q, %q) = %v", c.text, c.code, got)
		}
	}
}

func TestRenameCode(t *testing.T) {
	for in, want := range map[string]string{
		"#BRD-1 and #brd-1; (#Brd-1.)":     "#NEW and #NEW; (#NEW.)",
		"x#BRD-1 #BRD-10 #BRD-1.2 #BRD-1/": "x#BRD-1 #BRD-10 #BRD-1.2 #NEW/",
		"[#BRD-1],#BRD-1:#BRD-1\n#BRD-1":   "[#NEW],#NEW:#NEW\n#NEW",
		"#BRD-1#BRD-1":                     "#NEW#BRD-1", // as JavaScript: # is not a word character
	} {
		if got := renameCode(in, "BRD-1", "NEW"); got != want {
			t.Errorf("renameCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanTag(t *testing.T) {
	for in, want := range map[string]string{"Città nuova! Ünïcode": "citta-nuova-unicode", "--x--": "x", "!!": "", "a_b-c": "a_b-c"} {
		if got := cleanTag(in); got != want {
			t.Errorf("cleanTag(%q) = %q, want %q", in, got, want)
		}
	}
}
