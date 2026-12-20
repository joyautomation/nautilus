package writer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// The way out each logix/rung-order text gives for a reset or a preset the
// controller would read at another point of the scan is run: the rewritten
// program in nautilus and its written rungs in a small evaluator of the
// controller's instructions, scan by scan from the same inputs, give the
// same tags after every scan.
func TestResetOrderWayOutRuns(t *testing.T) {
	T, F := ir.BoolVal(true), ir.BoolVal(false)
	n := func(v int64) ir.Value { return ir.IntVal(v) }
	for _, c := range []struct {
		name, refused string
		rungs         []string
		before        []string // the rungs the refused rung was written as

		pre   map[string]int // a literal preset the tag's data holds
		scans []map[string]ir.Value
	}{
		{"a counter reset by its own done bit", "A k:CTU(PV := 2, R := k.Q, CV => C)",
			[]string{"k.Q ( Kq )", "A k:CTU(PV := 2, R := Kq, CV => C)"},
			[]string{"XIC(A)CTU(k,?,?);", "XIC(k.DN)RES(k);", "MOVE(k.ACC,C);"}, map[string]int{"k": 2},
			[]map[string]ir.Value{{"A": T}, {"A": F}, {"A": T}, {"A": F}, {"A": T}, {"A": F}, {"A": T}, {"A": F}}},
		{"a preset read ahead of its counter", "GT(k.PV, 2) k:CTU(PV := D, CV => C) ( Y )",
			[]string{"GT(k.PV, 2) ( Kq )", "Kq k:CTU(PV := D, CV => C) ( Y )"},
			[]string{"MOVE(D,k.PRE);", "GT(k.PRE,2)CTU(k,?,?);", "XIC(k.DN)OTE(Y);", "MOVE(k.ACC,C);"}, nil,
			[]map[string]ir.Value{{"D": n(1)}, {"D": n(5)}, {}, {"D": n(1)}, {"D": n(5)}, {}, {"D": n(1)}}},
		// not refused: the reset is written right after the count, and not
		// as RES, so an input on at the reset does not count again
		{"a counter reset with its done bit behind it", "",
			[]string{"A k:CTU(PV := 2, R := B, CV => C) ( Y )"},
			[]string{"XIC(A)CTU(k,?,?);", "XIC(k.DN)OTE(Y);", "XIC(B)RES(k);", "MOVE(k.ACC,C);"}, map[string]int{"k": 2},
			[]map[string]ir.Value{{"A": T}, {"A": F}, {"A": T}, {"B": T}, {}, {"A": F}, {"B": F}, {"A": T}, {"A": F}, {"A": T}, {"B": T, "A": F}, {"A": T}, {"B": F}}},
	} {
		was := c.refused
		if was != "" {
			if d := lateRung(t, c.refused, "", nil); !strings.Contains(fmt.Sprint(d), "[logix/rung-order]") {
				t.Fatalf("%s: want %q refused, got %v", c.name, c.refused, d)
			}
		} else {
			was = c.rungs[0]
		}
		// the evaluator sees the difference the change is for
		if differ(runNautilus(t, program([]string{was}), c.scans), runRungs(t, c.before, c.pre, c.scans)) == "" {
			t.Errorf("%s: the rung runs the same in nautilus and as it was written before", c.name)
		}
		src := program(c.rungs)
		out, diags, err := Write(src, Options{Controller: "T", ExportDate: "(pinned)"})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: the way out is refused: %v %v", c.name, err, diags)
		}
		var rungs []string
		for _, m := range regexp.MustCompile(`(?s)<Text>\s*<!\[CDATA\[(.*?)\]\]>`).FindAllStringSubmatch(string(out), -1) {
			rungs = append(rungs, m[1])
		}
		if d := differ(runNautilus(t, src, c.scans), runRungs(t, rungs, c.pre, c.scans)); d != "" {
			t.Errorf("%s: %s (rungs %v)", c.name, d, rungs)
		}
	}
}

func program(rungs []string) string {
	src := "PROGRAM P\nVAR_EXTERNAL A, B, Kq, Y : BOOL; C, D : DINT; END_VAR\nVAR k : CTU; END_VAR\nLD\n"
	for i, r := range rungs {
		src += fmt.Sprintf("  RUNG r%d\n    %s\n", i, r)
	}
	return src + "END_LD\nEND_PROGRAM\n"
}

// differ is the first tag the two runs disagree on after a scan, "" for none.
func differ(naut, ctl []map[string]string) string {
	for s := range naut {
		for _, tag := range []string{"A", "B", "Kq", "Y", "C"} {
			if naut[s][tag] != ctl[s][tag] {
				return fmt.Sprintf("scan %d: %s is %s in nautilus, %s on the controller", s+1, tag, naut[s][tag], ctl[s][tag])
			}
		}
	}
	return ""
}

// runNautilus runs src's one program a scan per element of scans, each
// setting its inputs first, and gives its tags after each scan.
func runNautilus(t *testing.T, src string, scans []map[string]ir.Value) []map[string]string {
	t.Helper()
	fbdSrc, err := ld.Transpile(src)
	if err != nil {
		t.Fatal(err)
	}
	stSrc, err := fbd.TranspileLadder(fbdSrc)
	if err != nil {
		t.Fatal(err)
	}
	ast, err := st.Parse(stSrc)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := st.Lower(ast)
	if err != nil {
		t.Fatal(err)
	}
	h := &scanHost{vals: map[string]ir.Value{}}
	fr := ir.NewFrame(prog)
	var out []map[string]string
	for _, set := range scans {
		for k, v := range set {
			h.vals[k] = v
		}
		h.now += 100
		if err := ir.Run(prog, fr, h); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for k, v := range h.vals {
			if v.Kind == ir.TypeBool {
				got[k] = strconv.FormatBool(v.B)
			} else {
				got[k] = strconv.FormatInt(v.I, 10)
			}
		}
		out = append(out, got)
	}
	return out
}

type scanHost struct {
	vals map[string]ir.Value
	now  int64
}

func (h *scanHost) ReadGlobal(name string) (ir.Value, error)  { return h.vals[name], nil }
func (h *scanHost) WriteGlobal(name string, v ir.Value) error { h.vals[name] = v; return nil }
func (h *scanHost) NowMs() int64                              { return h.now }

// runRungs runs Logix rungs the way the controller does, for the
// instructions the tests write (contacts, coils, GRT, MOVE, CLR, CTU, RES),
// a scan per element of scans, and gives the tags the scans set or a coil
// or a MOVE writes, after each scan. A counter counts when its rung goes
// true (its CU bit was off) and its DN is ACC >= PRE; RES clears ACC and its
// bits, CU among them (as an Echo run of the controller showed).
func runRungs(t *testing.T, rungs []string, pre map[string]int, scans []map[string]ir.Value) []map[string]string {
	t.Helper()
	bits, ints := map[string]bool{}, map[string]int{}
	shown := map[string]bool{}
	for k, v := range pre {
		ints[k+".PRE"] = v
	}
	val := func(a string) int {
		if n, err := strconv.Atoi(a); err == nil {
			return n
		}
		return ints[a]
	}
	var run func(terms []l5x.Term, in bool) bool
	run = func(terms []l5x.Term, in bool) bool {
		for _, tm := range terms {
			if tm.Branch() {
				out := false
				for _, leg := range tm.Legs {
					out = run(leg, in) || out
				}
				in = out
				continue
			}
			a := tm.Instr.Args
			switch strings.ToUpper(tm.Instr.Mnemonic) {
			case "XIC":
				in = in && bits[a[0]]
			case "XIO":
				in = in && !bits[a[0]]
			case "GT", "GRT":
				in = in && val(a[0]) > val(a[1])
			case "OTE":
				bits[a[0]], shown[a[0]] = in, true
			case "OTU":
				if in {
					bits[a[0]] = false
				}
			case "CLR":
				if in {
					ints[a[0]] = 0
				}
			case "MOVE", "MOV":
				if in {
					ints[a[1]], shown[a[1]] = val(a[0]), true
				}
			case "CTU":
				k := a[0]
				if in && !bits[k+".CU"] {
					ints[k+".ACC"]++
				}
				bits[k+".CU"] = in
				bits[k+".DN"] = ints[k+".ACC"] >= ints[k+".PRE"]
			case "RES":
				if in {
					ints[a[0]+".ACC"] = 0
					bits[a[0]+".DN"], bits[a[0]+".CU"] = false, false
				}
			default:
				t.Fatalf("runRungs: no %s", tm.Instr.Mnemonic)
			}
		}
		return in
	}
	var parsed [][]l5x.Term
	for _, r := range rungs {
		terms, err := l5x.ParseRung(r)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, terms)
	}
	var out []map[string]string
	for _, set := range scans {
		for k, v := range set {
			if v.Kind == ir.TypeBool {
				bits[k] = v.B
			} else {
				ints[k] = int(v.I)
			}
			shown[k] = true
		}
		for _, terms := range parsed {
			run(terms, true)
		}
		got := map[string]string{}
		for k := range shown {
			if _, ok := ints[k]; ok {
				got[k] = strconv.Itoa(ints[k])
			} else {
				got[k] = strconv.FormatBool(bits[k])
			}
		}
		out = append(out, got)
	}
	return out
}

// A preset and a reset the writer sets ahead for one timer are one set: the
// reset rung names the timer whose preset the MOVE ahead of it writes, and
// that is no read of the new preset.
func TestResetOrderOneSetAhead(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL B, Y : BOOL; TD : TIME; END_VAR\nVAR t3 : TONR; END_VAR\nLD\n  RUNG r\n    B t3:TONR(PT := TD, Reset := B) ( Y )\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(src, Options{Controller: "T", ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(out), "MOVE(TD,t3.PRE);") || !strings.Contains(string(out), "XIC(B)RES(t3);") {
		t.Fatalf("want the preset and the reset set ahead, got\n%s", out)
	}
}
