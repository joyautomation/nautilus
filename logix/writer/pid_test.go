package writer

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

var (
	pidReals = []string{"PV", "SP", "KP", "KI", "KD", "CV_MAN", "CV_MIN", "CV_MAX", "DT", "DB"}
	pidBools = []string{"AUTO", "DIRECT", "RESET"}
	pidOuts  = []string{"CV", "ERR", "SAT_HI", "SAT_LO", "P_TERM", "I_TERM", "D_TERM"}
)

// pidPair is a program running nautilus's PID and the twin on the same
// inputs, each output of each in a global of its own.
func pidPair(t *testing.T) *ir.Program {
	t.Helper()
	var decl, binds, body strings.Builder
	for _, n := range pidReals {
		decl.WriteString("  g" + n + " : REAL;\n")
		binds.WriteString(n + " := g" + n + ", ")
	}
	for _, n := range pidBools {
		decl.WriteString("  g" + n + " : BOOL;\n")
		binds.WriteString(n + " := g" + n + ", ")
	}
	args := strings.TrimSuffix(binds.String(), ", ")
	for _, n := range pidOuts {
		typ := "REAL"
		if strings.HasPrefix(n, "SAT") {
			typ = "BOOL"
		}
		decl.WriteString("  a" + n + " : " + typ + "; b" + n + " : " + typ + ";\n")
		body.WriteString("a" + n + " := a." + n + "; b" + n + " := b." + n + ";\n")
	}
	src := pidST + "PROGRAM P\nVAR_EXTERNAL\n" + decl.String() + "END_VAR\nVAR a : PID; b : NT_PID; END_VAR\n" +
		"a(" + args + ");\nb(" + args + ");\n" + body.String() + "END_PROGRAM\n"
	ast, err := st.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := st.Lower(ast)
	if err != nil {
		t.Fatal(err)
	}
	return prog
}

// TestPIDTwinMatchesNautilus: pid.st behaves as lang/ir/builtins_pid.go,
// every output of every scan, to the bit.
func TestPIDTwinMatchesNautilus(t *testing.T) {
	prog := pidPair(t)
	for seed := int64(1); seed <= 40; seed++ {
		r := rand.New(rand.NewSource(seed))
		h := &scanHost{vals: map[string]ir.Value{}, now: 1000}
		fr := ir.NewFrame(prog)
		for _, n := range pidReals {
			h.vals["g"+n] = ir.RealVal(0)
		}
		for _, n := range pidBools {
			h.vals["g"+n] = ir.BoolVal(false)
		}
		for _, n := range pidOuts {
			for _, p := range []string{"a", "b"} {
				if strings.HasPrefix(n, "SAT") {
					h.vals[p+n] = ir.BoolVal(false)
				} else {
					h.vals[p+n] = ir.RealVal(0)
				}
			}
		}
		set := func(n string, v float64) { h.vals["g"+n] = ir.RealVal(v) }
		flag := func(n string, v bool) { h.vals["g"+n] = ir.BoolVal(v) }
		pick := func(v ...float64) float64 { return v[r.Intn(len(v))] }
		flag("AUTO", seed%2 == 0) // the first call in AUTO and in MANUAL (#1709)
		for scan := 0; scan < 600; scan++ {
			change := func() bool { return scan == 0 || r.Intn(12) == 0 }
			if change() {
				set("SP", pick(0, 20, 50, 80, 120))
			}
			set("PV", h.vals["gPV"].F+r.Float64()*6-3)
			if change() {
				set("KP", pick(0, 0.5, 1, 4, -1))
			}
			if change() {
				set("KI", pick(0, 0.1, 1, 5))
			}
			if change() {
				set("KD", pick(0, 0, 0.5, 3))
			}
			if change() {
				set("CV_MAN", pick(-20, 0, 40, 100, 150))
			}
			if change() {
				set("CV_MIN", pick(0, 0, -50, 90))
				set("CV_MAX", pick(0, 100, 100, 60))
			}
			if change() {
				set("DT", pick(0, 0, 0.1, 2))
				set("DB", pick(0, 0, 2))
			}
			if change() && scan > 0 {
				flag("AUTO", r.Intn(3) != 0)
				flag("DIRECT", r.Intn(4) == 0)
			}
			flag("RESET", r.Intn(50) == 0)
			step := []int64{0, 10, 100, 100, 100, 250, 5000}[r.Intn(7)]
			if r.Intn(150) == 0 {
				step = 400_000_000 // the twin's timer is started over
			}
			h.now += step
			if err := ir.Run(prog, fr, h); err != nil {
				t.Fatal(err)
			}
			for _, n := range pidOuts {
				if a, b := h.vals["a"+n], h.vals["b"+n]; a.F != b.F || a.B != b.B {
					t.Fatal("seed " + strconv.FormatInt(seed, 10) + " scan " + strconv.Itoa(scan) + ": " + n +
						": PID " + strconv.FormatFloat(a.F, 'g', -1, 64) + "/" + strconv.FormatBool(a.B) +
						", NT_PID " + strconv.FormatFloat(b.F, 'g', -1, 64) + "/" + strconv.FormatBool(b.B))
				}
			}
		}
	}
}
