package pragma

import (
	"strings"
	"testing"
)

func TestScanBindsStrictly(t *testing.T) {
	src := `FUNCTION_BLOCK Valve (* @logix revision: "2.1", vendor: Acme, class: Safety *)
VAR_INPUT
  Cmd : BOOL; (* @logix required: false, visible: false, external-access: "Read Only" *)
  (* @logix radix: Hex *)
  Mask : DINT;
  A, B : INT; (* @logix radix: Hex *)
  Gap : INT;

  (* @logix radix: Hex *)

  After : INT;
END_VAR
Name : STRING; (* @logix bogus: 1 *)
Bad : INT; (* @logix radix: Nope *)
Flag : BOOL; (* just a description *)
x := 1; (* @logix radix: Hex *)
END_FUNCTION_BLOCK
`
	fs, errs := Scan(src)
	by := ByLine(fs)
	if f := by[1]; !f.FB || f.Revision != "2.1" || f.Vendor != "Acme" || f.Class != "Safety" {
		t.Errorf("FUNCTION_BLOCK pragma = %+v", f)
	}
	if f := by[3]; f.Required == nil || *f.Required || f.Visible == nil || *f.Visible || f.ExternalAccess != "Read Only" {
		t.Errorf("Cmd pragma = %+v", f)
	}
	if f, ok := by[5]; !ok || f.Radix != "Hex" || f.Line != 4 {
		t.Errorf("a pragma on the line above binds to the declaration: %+v %v", f, ok)
	}
	want := map[int]string{
		6:  "several names",
		9:  "binds to nothing",
		13: "unknown key",
		14: "radix \"Nope\"",
		16: "not a declaration",
	}
	got := map[int]string{}
	for _, e := range errs {
		got[e.Line] = e.Msg
	}
	for line, sub := range want {
		if !strings.Contains(got[line], sub) {
			t.Errorf("line %d error = %q, want it to mention %q (all: %v)", line, got[line], sub, errs)
		}
	}
	if len(errs) != len(want) {
		t.Errorf("%d errors, want %d: %v", len(errs), len(want), errs)
	}
}

func TestScanIgnoresOtherComments(t *testing.T) {
	fs, errs := Scan("VAR\n  x : INT; (* @allow LD001 *)\n  y : INT; // @logixy\nEND_VAR\n")
	if len(fs) != 0 || len(errs) != 0 {
		t.Errorf("found %v %v", fs, errs)
	}
}

func TestScanLeavesTheOlderMarkersAlone(t *testing.T) {
	fs, errs := Scan("VAR\n  S : STRING; (* @logix STRING 20 *)\n  M : DINT; (* @logix MSG.Flags *)\n  (* @logix-merged *)\n  x : INT; (* @logix COPRANGE 0 4 *)\nEND_VAR\n")
	if len(fs) != 0 || len(errs) != 0 {
		t.Errorf("found %v %v", fs, errs)
	}
	_, errs = Scan("VAR\n  x : INT; (* @logix radix Hex *)\nEND_VAR\n")
	if len(errs) != 1 {
		t.Errorf("a key without a colon is a typo to report: %v", errs)
	}
}
