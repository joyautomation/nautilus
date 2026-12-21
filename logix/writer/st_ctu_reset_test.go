package writer

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// ctudModel is the controller's CTUD on an FBD_COUNTER as an ST block: it
// counts on a rising CUEnable (CDEnable: down) against its CU (CD) bit, and
// Reset clears ACC and both bits, so a CUEnable still on when Reset drops
// counts again (Echo E3, 1756-L85E v38.11). The CD half is assumed to work
// like the CU half until Echo E5-E9 measure it.
const ctudModel = `FUNCTION_BLOCK FBDC
VAR_INPUT CUEnable, CDEnable, Reset : BOOL; PRE : DINT; END_VAR
VAR_OUTPUT ACC : DINT; DN, CU, CD : BOOL; END_VAR
IF Reset THEN
  ACC := 0; CU := FALSE; CD := FALSE;
ELSE
  IF CUEnable AND NOT CU THEN ACC := ACC + 1; END_IF;
  IF CDEnable AND NOT CD THEN ACC := ACC - 1; END_IF;
  CU := CUEnable; CD := CDEnable;
END_IF;
DN := ACC >= PRE;
END_FUNCTION_BLOCK
`

// runSTScans runs src's program a scan per element of scans and gives the
// tags after each scan.
func runSTScans(t *testing.T, src string, scans []map[string]ir.Value) []map[string]string {
	t.Helper()
	ast, err := st.Parse(src)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	prog, err := st.Lower(ast)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	h := &scanHost{vals: map[string]ir.Value{}}
	fr := ir.NewFrame(prog)
	var out []map[string]string
	for _, set := range scans {
		for k, v := range set {
			h.vals[k] = v
		}
		if err := ir.Run(prog, fr, h); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for k, v := range h.vals {
			got[k] = fmt.Sprint(v.B, v.I)
		}
		out = append(out, got)
	}
	return out
}

// A CTU in an ST routine with R: the written routine, run with the
// controller's CTUD in place of CTUD(k), gives nautilus's Q and CV on every
// scan, a CU held through the reset's drop included (it was counted again).
func TestSTCounterResetDoesNotRecount(t *testing.T) {
	const decl = "VAR_EXTERNAL A, B, En, Y : BOOL; C : DINT; END_VAR\nVAR k : %s; END_VAR\n"
	for _, body := range []string{
		"k(CU := A, R := B, PV := 3);\nY := k.Q;\nC := k.CV;",
		// a call some scans skip, and one that leaves R out after one that passed it
		"IF En THEN\n  k(CU := A, R := B, PV := 2);\nELSE\n  k(CU := A, PV := 2);\nEND_IF;\nY := k.Q;\nC := k.CV;",
		// a call some scans skip
		"IF En THEN\n  k(CU := A, R := B, PV := 2);\nEND_IF;\nY := k.Q;\nC := k.CV;",
		// R read from the counter's own Q: read before either call
		"k(CU := A, R := k.Q AND B, PV := 1);\nY := k.Q;\nC := k.CV;",
	} {
		src := "PROGRAM P\n" + fmt.Sprintf(decl, "CTU") + body + "\nEND_PROGRAM\n"
		text := writeRoutine(t, src)
		// The written text as nautilus ST: the model for CTUD(k), TRUE / FALSE for 1 / 0.
		text = strings.ReplaceAll(text, "CTUD(k);", "k();")
		text = regexp.MustCompile(`CDEnable := 1;`).ReplaceAllString(text, "CDEnable := TRUE;")
		text = regexp.MustCompile(`(CDEnable|Reset) := 0;`).ReplaceAllString(text, "$1 := FALSE;")
		ctl := ctudModel + "PROGRAM P\n" + fmt.Sprintf(decl, "FBDC") + text + "\nEND_PROGRAM\n"

		rng := rand.New(rand.NewSource(1))
		var scans []map[string]ir.Value
		// E1's steps first (count to done, A held through four reset scans), then random ones.
		for _, ab := range []string{"10", "00", "10", "00", "10", "00", "10", "11", "11", "11", "11", "10", "10", "00", "10"} {
			scans = append(scans, map[string]ir.Value{"A": ir.BoolVal(ab[0] == '1'), "B": ir.BoolVal(ab[1] == '1'), "En": ir.BoolVal(true)})
		}
		for range 400 {
			scans = append(scans, map[string]ir.Value{"A": ir.BoolVal(rng.Intn(2) == 0), "B": ir.BoolVal(rng.Intn(4) == 0), "En": ir.BoolVal(rng.Intn(5) > 0)})
		}
		naut, got := runSTScans(t, src, scans), runSTScans(t, ctl, scans)
		for s := range scans {
			if naut[s]["Y"] != got[s]["Y"] || naut[s]["C"] != got[s]["C"] {
				t.Fatalf("%q, scan %d (A %s B %s En %s): nautilus Y %s C %s, the controller Y %s C %s\n%s", body, s+1,
					naut[s]["A"], naut[s]["B"], naut[s]["En"], naut[s]["Y"], naut[s]["C"], got[s]["Y"], got[s]["C"], text)
			}
		}
	}
}

// The undo reads k.CUEnable as the CU of k's last call: a write of k.CU
// outside a call of a counter some call resets is refused; without a
// reset, or passed in the call, it is not.
func TestSTCounterCUWriteRefused(t *testing.T) {
	wrap := func(body string) string {
		return "PROGRAM P\nVAR A, B, Y : BOOL; k : CTU; t : TON; END_VAR\n" + body + "\nEND_PROGRAM\n"
	}
	for _, c := range []struct {
		body    string
		refused bool
	}{
		{"k.CU := A;\nk(R := B, PV := 3);", true},
		{"t(IN := A, PT := T#1S, Q => k.CU);\nIF Y THEN\n  k(R := B, PV := 3);\nEND_IF;", true},
		{"k.CU := A;\nk(PV := 3);", false},
		{"k(CU := A, R := B, PV := 3);\nY := k.CU;", false},
	} {
		diags, err := CheckST(wrap(c.body))
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Contains(fmt.Sprint(diags), "k.CU: written outside a call of k")
		if got != c.refused {
			t.Errorf("%q: refused %v, want %v (%v)", c.body, got, c.refused, diags)
		}
	}
	// the same in a user block's body, written as an Add-On Instruction
	lib := "FUNCTION_BLOCK Cnt\nVAR_INPUT A, B : BOOL; END_VAR\nVAR k : CTU; END_VAR\nk.CU := A;\nk(R := B, PV := 3);\nEND_FUNCTION_BLOCK\n"
	diags, err := CheckST("PROGRAM P\nVAR X, Z : BOOL; c : Cnt; END_VAR\nc(A := X, B := Z);\nEND_PROGRAM\n", lib)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(diags), "k.CU: written outside a call of k") {
		t.Errorf("a user block's k.CU write is not refused: %v", diags)
	}
}
