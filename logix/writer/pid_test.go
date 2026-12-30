package writer

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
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

const pidSTProg = `PROGRAM p
VAR_EXTERNAL Level : REAL; Valve : REAL; Auto : BOOL; Hi : REAL; END_VAR
VAR c : PID; END_VAR
c(AUTO := Auto AND Level < Hi, PV := Level, SP := 50.0, KP := 2.0);
Valve := c.CV;
END_PROGRAM
`

// TestPIDWritesAsItsAddOnInstruction: PID, a Logix mnemonic, goes out as
// NT_PID, its instances typed so; an input bound to an expression is stored
// into the instance's parameter ahead of the call.
func TestPIDWritesAsItsAddOnInstruction(t *testing.T) {
	doc, diags, err := WriteST(pidSTProg, Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range f.Controller.AOIs {
		names = append(names, a.Name)
		if !IsPIDTwin(a) {
			t.Error("the written NT_PID is not recognised as the twin")
		}
		a.Routines[0].Text = strings.Replace(a.Routines[0].Text, "10.0", "9.0", 1)
		if IsPIDTwin(a) {
			t.Error("an edited NT_PID is taken for the twin")
		}
	}
	if strings.Join(names, ",") != "NT_PID" {
		t.Fatalf("Add-On Instructions %v", names)
	}
	out := string(doc)
	ahead := strings.Index(out, "c.AUTO := ")
	call := strings.Index(out, "NT_PID(c, c.AUTO, Level, 50.0, 2.0, c.KI,")
	if ahead < 0 || call < ahead {
		t.Errorf("the expression input is not stored ahead of the call (%d, %d)", ahead, call)
	}
}

// TestPIDRefusals: what the writer does not translate yet says so.
func TestPIDRefusals(t *testing.T) {
	clash := "FUNCTION_BLOCK NT_PID\nVAR_INPUT x : REAL; END_VAR\nEND_FUNCTION_BLOCK\n"
	for _, c := range []struct{ name, src, want string }{
		{"a global instance", "PROGRAM p\nVAR_EXTERNAL c : PID; END_VAR\nc();\nEND_PROGRAM\n", "global instance"},
		{"an array", "PROGRAM p\nVAR c : ARRAY [0..1] OF PID; END_VAR\nEND_PROGRAM\n", "array of PID"},
		{"a value reading a pin stored ahead", "PROGRAM p\nVAR c : PID; a : REAL; END_VAR\nc(PV := a + 1.0, SP := c.PV);\nEND_PROGRAM\n", "does not yet translate"},
		{"a block that has its name", "PROGRAM p\nVAR c : PID; END_VAR\nc();\nEND_PROGRAM\n", "rename your block"},
	} {
		opts := Options{}
		if c.want == "rename your block" {
			opts.Libs = []string{clash}
		}
		_, diags, err := WriteST(c.src, opts)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var all []string
		for _, d := range diags {
			all = append(all, d.Message)
		}
		if !strings.Contains(strings.Join(all, "\n"), c.want) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, all)
		}
	}
}

type restartHost struct {
	*scanHost
	first bool
}

func (h restartHost) FirstScan() bool { return h.first }

// The controller keeps an Add-On Instruction's data over a restart; on the
// first scan after one the twin starts over, as nautilus's PID does.
func TestPIDTwinStartsOverOnFirstScan(t *testing.T) {
	prog := pidPair(t)
	h := restartHost{scanHost: &scanHost{vals: map[string]ir.Value{}}}
	set := func() {
		for _, n := range pidReals {
			h.vals["g"+n] = ir.RealVal(0)
		}
		for _, n := range pidBools {
			h.vals["g"+n] = ir.BoolVal(false)
		}
		h.vals["gAUTO"], h.vals["gPV"], h.vals["gSP"] = ir.BoolVal(true), ir.RealVal(10), ir.RealVal(50)
		h.vals["gKP"], h.vals["gKI"], h.vals["gKD"] = ir.RealVal(1), ir.RealVal(1), ir.RealVal(1)
		h.vals["gCV_MAN"] = ir.RealVal(30)
	}
	set()
	for _, n := range pidOuts {
		h.vals["a"+n], h.vals["b"+n] = ir.RealVal(0), ir.RealVal(0)
	}
	run := func(fr *ir.Frame) {
		h.now += 1000
		if err := ir.Run(prog, fr, h); err != nil {
			t.Fatal(err)
		}
	}
	kept := ir.NewFrame(prog)
	for range 5 {
		h.vals["gPV"] = ir.RealVal(h.vals["gPV"].F + 1)
		run(kept)
	}
	ran := h.vals["bCV"].F
	// The restart: the twin keeps its data, the builtin starts fresh.
	h.first = true
	run(kept)
	twin := h.vals["bCV"].F
	run(ir.NewFrame(prog))
	if fresh := h.vals["aCV"].F; twin != fresh || twin == ran {
		t.Errorf("after a restart the twin's CV is %v, nautilus's fresh PID %v (before it, %v)", twin, fresh, ran)
	}
}

// TestPIDTwinRecognisedAsWritten: every way the writer writes NT_PID is
// taken back as PID; one it did not recognise would import as a block of
// the project's.
func TestPIDTwinRecognisedAsWritten(t *testing.T) {
	for name, o := range map[string]Options{
		"own text": {}, "tree": {TreeSTBlocks: true}, "v36": {MajorRev: "36", MinorRev: "11"},
		"another processor": {ProcessorType: "5069-L320ER"},
	} {
		doc, diags, err := WriteST("PROGRAM p\nVAR c : PID; END_VAR\nc();\nEND_PROGRAM\n", o)
		if err != nil || len(diags) > 0 {
			t.Fatal(name, err, diags)
		}
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Controller.AOIs) != 1 || !IsPIDTwin(f.Controller.AOIs[0]) {
			t.Errorf("%s: NT_PID is not recognised", name)
		}
	}
}
