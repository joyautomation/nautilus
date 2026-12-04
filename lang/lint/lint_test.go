package lint

import (
	"reflect"
	"strings"
	"testing"
)

func TestMagicNumber(t *testing.T) {
	for arg, want := range map[string]bool{
		"90.0": true, "2": true, "-5": true, "REAL#1.5": true, "1E3": true, "1_000": true, "1.0": true, "REAL#1": true, "-2": true,
		"0": false, "0.0": false, "REAL#0": false, " 0 ": false, "1": false, "-1": false, "INT#1": false, "+1": false,
		"T#5S": false, "HighSP": false, "'x'": false, "TRUE": false, "ADD(a, 1)": false,
	} {
		if got := MagicNumber(arg); got != want {
			t.Errorf("MagicNumber(%q) = %v, want %v", arg, got, want)
		}
	}
}

// A pragma covers the POU it sits in; one above every POU covers the file.
func TestFilterPragmaScope(t *testing.T) {
	src := `PROGRAM A
(* @allow LD003, LD005 — imported as-is *)
LD
END_LD
END_PROGRAM
FUNCTION_BLOCK B
LD
END_LD
END_FUNCTION_BLOCK
`
	fs := []Finding{
		{Rule: "LD003", Line: 3}, {Rule: "LD005", Line: 4}, {Rule: "LD004", Line: 3},
		{Rule: "LD003", Line: 7}, {Rule: "LD005", Line: 8},
	}
	got := Filter(src, Defaults(), fs)
	if len(got) != 3 || got[0].Rule != "LD004" || got[1].Line != 7 || got[2].Line != 8 {
		t.Errorf("POU-scoped pragma: got %v", got)
	}

	file := "(* @allow LD003 *)\n" + src
	got = Filter(file, Defaults(), []Finding{{Rule: "LD003", Line: 8}, {Rule: "LD005", Line: 9}})
	if len(got) != 1 || got[0].Rule != "LD005" {
		t.Errorf("file-wide pragma: got %v", got)
	}

	cfg := Defaults()
	cfg.Disabled = map[string]bool{"LD005": true}
	if got := Filter(src, cfg, []Finding{{Rule: "LD005", Line: 8}}); len(got) != 0 {
		t.Errorf("disabled rule: got %v", got)
	}
}

// A pragma in a RUNG header covers that rung, up to the next RUNG header or
// END_LD; one between rungs still covers the POU. A misspelt ID is
// reported where it is written, and the list goes on past it.
func TestFilterPragmaRungScopeAndUnknownIDs(t *testing.T) {
	src := `PROGRAM A
LD
  RUNG one (* @allow LD006: the vendor's trip point *)
    GT(L, 90.0) ( x )
  RUNG two (* r *)
    GT(L, 80.0) ( y )
  RUNG three (* @allow LD006 *)
    GT(L, 70.0) ( z )
END_LD
END_PROGRAM
FUNCTION_BLOCK B
LD
  RUNG four (* r *)
    GT(L, 60.0) ( w )
END_LD
END_FUNCTION_BLOCK
`
	fs := []Finding{{Rule: "LD006", Line: 3}, {Rule: "LD006", Line: 5}, {Rule: "LD006", Line: 7}, {Rule: "LD006", Line: 13}}
	got := Filter(src, Defaults(), fs)
	if len(got) != 2 || got[0].Line != 5 || got[1].Line != 13 {
		t.Errorf("rung-scoped pragmas: want rungs two and four left, got %v", got)
	}

	typo := "(* @allow LD0O5, LD003 FBD02: reasons *)\n" + src
	got = Filter(typo, Defaults(), []Finding{{Rule: "LD003", Line: 9}})
	if len(got) != 2 || got[0].Rule != PragmaRule || got[0].Col != 11 || got[1].Rule != PragmaRule || got[1].Col != 24 ||
		!strings.Contains(got[0].Message, "LD0O5 ") || !strings.Contains(got[1].Message, "FBD02 ") {
		t.Errorf("typos: want LD0O5 at col 11 and FBD02 at col 24 reported, LD003 allowed; got %v", got)
	}
	// Words after the IDs are the reason, not IDs, with or without a colon.
	if got := Filter("(* @allow LD003 kept as the vendor wrote it, in 2019 *)\n"+src, Defaults(), nil); len(got) != 0 {
		t.Errorf("a reason without a colon: got %v", got)
	}
}

// A rung header comment can run over several lines; a pragma written
// after it on its last line is that rung's, as it is after a one-line
// header comment, not the POU's (#1568).
func TestFilterPragmaInMultiLineRungHeader(t *testing.T) {
	src := `PROGRAM A
LD
  RUNG one (* the vendor's trip point,
              kept as imported *) (* @allow LD006 *)
    GT(L, 90.0) ( x )
  RUNG two (* r *)
    GT(L, 80.0) ( y )
END_LD
END_PROGRAM
`
	got := Filter(src, Defaults(), []Finding{{Rule: "LD006", Line: 5}, {Rule: "LD006", Line: 7}})
	if len(got) != 1 || got[0].Line != 7 {
		t.Errorf("want rung one allowed and rung two reported, got %v", got)
	}
	// The line after the RUNG line, inside the header comment (comments
	// nest): still the header.
	nested := strings.Replace(src, "  RUNG one (* the vendor's trip point,\n              kept as imported *) (* @allow LD006 *)",
		"  RUNG one (* the vendor's trip point,\n              (* @allow LD006 *) kept as imported *)", 1)
	if nested == src {
		t.Fatal("test source not rewritten")
	}
	got = Filter(nested, Defaults(), []Finding{{Rule: "LD006", Line: 5}, {Rule: "LD006", Line: 7}})
	if len(got) != 1 || got[0].Line != 7 {
		t.Errorf("nested in the header: want rung one allowed and rung two reported, got %v", got)
	}
	// On its own line below the header it is not in the header, with a
	// one-line header comment or a longer one: the POU's.
	below := strings.Replace(src, " (* @allow LD006 *)\n", "\n  (* @allow LD006 *)\n", 1)
	if got := Filter(below, Defaults(), []Finding{{Rule: "LD006", Line: 6}, {Rule: "LD006", Line: 8}}); len(got) != 0 {
		t.Errorf("below the header: want the POU covered, got %v", got)
	}
}

func TestIsPragma(t *testing.T) {
	if !IsPragma(" @allow LD005: x") || IsPragma("why the rung exists") || IsPragma("") {
		t.Error("IsPragma")
	}
}

func TestKnown(t *testing.T) {
	if !Known("ld001") || !Known("SFC002") || Known("LD999") || Known("") {
		t.Error("Known disagrees with the catalog")
	}
}

// A target's rule ID (logix/pair-state) is listed like a structure
// rule's, with the same scope, for the target's writer (TargetAllows).
// Filter neither switches it off nor calls it a typo, and the list goes on
// past it.
func TestTargetIDsInAPragma(t *testing.T) {
	src := `PROGRAM A
(* @allow logix/pair-state, LD003 Logix/Fb-Pin: kept as imported *)
LD
END_LD
END_PROGRAM
FUNCTION_BLOCK B
(* @allow logix/name *)
END_FUNCTION_BLOCK
`
	got := Filter(src, Defaults(), []Finding{{Rule: "LD003", Line: 3}, {Rule: "LD003", Line: 7}})
	if len(got) != 1 || got[0].Line != 7 {
		t.Errorf("Filter: %v, want only the LD003 outside A", got)
	}
	as := TargetAllows(src)
	if len(as) != 2 {
		t.Fatalf("TargetAllows: %+v", as)
	}
	a := as[0]
	if a.From != 1 || a.To != 5 || len(a.IDs) != 2 || a.IDs[0] != (TargetID{"logix/pair-state", 2, 11}) || a.IDs[1].ID != "logix/fb-pin" {
		t.Errorf("first pragma: %+v", a)
	}
	if !a.Covers("logix/pair-state", 3) || a.Covers("logix/pair-state", 7) || a.Covers("logix/name", 3) {
		t.Errorf("Covers is wrong for %+v", a)
	}
	if b := as[1]; b.From != 6 || b.To != 8 || len(b.IDs) != 1 || b.IDs[0].ID != "logix/name" {
		t.Errorf("second pragma: %+v", b)
	}
	if as := TargetAllows("PROGRAM A\n(* @allow LD003: no target here *)\nEND_PROGRAM\n"); len(as) != 0 {
		t.Errorf("no target IDs: %+v", as)
	}
}

// Every @allow says why: a pragma with nothing after the ID list is
// reported (the reason may follow a colon or not), and still takes effect.
func TestReasonFindings(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []int // lines warned
	}{
		{"none", "PROGRAM P\nEND_PROGRAM\n", nil},
		{"no reason", "(* @allow LD003 *)\nPROGRAM P\nEND_PROGRAM\n", []int{1}},
		{"colon, no text", "(* @allow LD003: *)\n", []int{1}},
		{"reason after a colon", "(* @allow LD003: the vendor's rungs *)\n", nil},
		{"reason without a colon", "(* @allow LD003 LD005 kept as imported *)\n", nil},
		{"target rule, no reason", "(* @allow logix/pair-state *)\n", []int{1}},
		{"target rule, reason", "(* @allow logix/pair-state: runs on a pair *)\n", nil},
		{"one of two", "(* @allow LD003: why *)\nPROGRAM P\n  (* @allow LD006 *)\nEND_PROGRAM\n", []int{3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []int
			for _, f := range ReasonFindings(c.src) {
				if f.Rule != NoReasonRule {
					t.Errorf("rule %s", f.Rule)
				}
				got = append(got, f.Line)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("warned lines %v, want %v", got, c.want)
			}
		})
	}
}
