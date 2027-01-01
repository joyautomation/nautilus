package writer

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// warnLines writes src as program P and returns the lines of its
// time-range warnings, and its pragma notes.
func warnLines(t *testing.T, path, src string) (lines []int, notes []Diag) {
	t.Helper()
	out, diags, err := Write(Input{Programs: []Program{{Path: path, Source: src}}, BlockPrefix: "naut_",
		Tasks: []Task{{Name: "main", Program: "P", Interval: time.Second}}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, w := range out.Warnings {
		switch w.Rule {
		case TimeRangeRule:
			lines = append(lines, w.Line)
		case "lint/pragma", "LINT000":
			notes = append(notes, w)
		default:
			if strings.HasPrefix(w.Message, "@allow") {
				notes = append(notes, w)
			}
		}
	}
	slices.Sort(lines)
	return lines, notes
}

// TestAllowSilencesSiemensWarnings (#1815 review R1): every warning can
// be silenced. An @allow pragma switches a Siemens warning off over its
// scope: the file (outside any POU), the POU it sits in, an LD rung's
// header. A pragma naming a Siemens error, or no Siemens rule, switches
// nothing off and says so.
func TestAllowSilencesSiemensWarnings(t *testing.T) {
	const body = "PROGRAM P\nFUNCTION_BLOCK F\nVAR_IN_OUT a : TIME; END_VAR\n%sa := a + T#1s;\nEND_FUNCTION_BLOCK\nVAR t : TIME; f : F; END_VAR\n%st := t + T#1s;\nf(a := t);\nEND_PROGRAM\n"
	fill := func(fb, prog string) string {
		return strings.Replace(strings.Replace(body, "%s", fb, 1), "%s", prog, 1)
	}
	none, _ := warnLines(t, "p.st", fill("", ""))
	if !slices.Equal(none, []int{4, 7}) {
		t.Fatalf("without a pragma: warnings on %v, want [4 7]", none)
	}
	const allow = "(* @allow siemens/time-range: the sums stay under a day *)\n"
	// The file: before the PROGRAM.
	if got, _ := warnLines(t, "p.st", allow+fill("", "")); len(got) != 0 {
		t.Errorf("file scope: warnings on %v", got)
	}
	// The POU: inside the FUNCTION_BLOCK silences its line only (5 with
	// the pragma's line; the program's sum moves to 8).
	if got, _ := warnLines(t, "p.st", fill(allow, "")); !slices.Equal(got, []int{8}) {
		t.Errorf("FB scope: warnings on %v, want [8]", got)
	}
	// An error rule, and a name that is no rule: noted, nothing silenced.
	for _, id := range []string{"siemens/time", "siemens/no-such"} {
		got, notes := warnLines(t, "p.st", "(* @allow "+id+": no *)\n"+fill("", ""))
		if !slices.Equal(got, []int{5, 8}) {
			t.Errorf("@allow %s: warnings on %v, want [5 8]", id, got)
		}
		if !slices.ContainsFunc(notes, func(d Diag) bool {
			return d.Line == 1 && strings.Contains(d.Message, id+" is not a Siemens target warning")
		}) {
			t.Errorf("@allow %s: no note in %v", id, notes)
		}
	}
}

// TestAllowInALadderRung: a pragma in an LD rung's header (its line
// position) silences that rung's warning, not the next rung's.
func TestAllowInALadderRung(t *testing.T) {
	src := `PROGRAM P
VAR t, u : TIME; go : BOOL; END_VAR
LD
  RUNG a (* @allow siemens/time-range: under a day *)
    go { t := t + T#1s; }
  RUNG b
    go { u := u + T#1s; }
END_LD
END_PROGRAM
`
	// The LD writer reports a rung's warning on its RUNG line.
	if got, _ := warnLines(t, "p.ld", strings.Replace(src, " (* @allow siemens/time-range: under a day *)", "", 1)); !slices.Equal(got, []int{4, 6}) {
		t.Fatalf("without the pragma: warnings on %v, want [4 6]", got)
	}
	if got, _ := warnLines(t, "p.ld", src); !slices.Equal(got, []int{6}) {
		t.Errorf("rung scope: warnings on %v, want [6]", got)
	}
}

// Every warning rule an @allow switches off is handed back with its reason
// (Output.Silenced), for naut check to list.
func TestEverySiemensWarningSilencedIsHandedBack(t *testing.T) {
	for _, rule := range WarningRules() {
		programs := []Program{{Path: "p.st", Source: "(* @allow " + rule + ": why *)\n"}}
		kept, silenced := allowWarnings(programs, []Diag{{Rule: rule, Path: "p.st", Line: 1}})
		if len(kept) != 0 || len(silenced) != 1 || silenced[0].Reason != "why" {
			t.Errorf("%s: kept %v, silenced %+v", rule, kept, silenced)
		}
	}
}
