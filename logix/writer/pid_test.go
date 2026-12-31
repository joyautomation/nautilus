package writer

import (
	"math/rand"
	"os"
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
	return pidPairOf(t, pidST)
}

// pidPairOf is pidPair with the twin taken from the given source.
func pidPairOf(t *testing.T, twin string) *ir.Program {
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
	src := twin + "PROGRAM P\nVAR_EXTERNAL\n" + decl.String() + "END_VAR\nVAR a : PID; b : NT_PID; END_VAR\n" +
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

// lateTON is a timer that counts, on the scan that enables it, the time
// since it was last called. nautilus's TON reads 0 there; a controller's TONR
// has not been measured.
const lateTON = `FUNCTION_BLOCK LateTON
VAR_INPUT IN : BOOL; PT : TIME; END_VAR
VAR_OUTPUT ET : TIME; END_VAR
VAR free : TON; last : TIME; END_VAR
free(IN := TRUE, PT := T#100000d);
IF IN THEN
    ET := ET + (free.ET - last);
    IF ET > PT THEN
        ET := PT;
    END_IF;
ELSE
    ET := T#0s;
END_IF;
last := free.ET;
END_FUNCTION_BLOCK
`

// Gaps long enough that the twin's two timers take over from each other
// many times, with DT unbound so every output hangs on the measured time. The
// scan that hands over, and the one after it, each get a 0 ms step, a long
// gap and a change of mode. The answer is the same whether the timer taking
// over reads 0 on its first scan or the time since the scan before.
func TestPIDTwinTimersTakeTurns(t *testing.T) {
	late := pidST
	for _, name := range []string{"clk", "clk2"} {
		decl := "    " + name + " : TON;"
		if !strings.Contains(late, decl) {
			t.Fatal("pid.st no longer declares " + name)
		}
		late = strings.Replace(late, decl, "    "+name+" : LateTON;", 1)
	}
	for name, twin := range map[string]string{"TON": pidST, "late TON": lateTON + late} {
		t.Run(name, func(t *testing.T) { timersTakeTurns(t, pidPairOf(t, twin)) })
	}
}

func timersTakeTurns(t *testing.T, prog *ir.Program) {
	h := &scanHost{vals: map[string]ir.Value{}, now: 1000}
	for _, n := range pidReals {
		h.vals["g"+n] = ir.RealVal(0)
	}
	for _, n := range pidBools {
		h.vals["g"+n] = ir.BoolVal(false)
	}
	for _, n := range pidOuts {
		h.vals["a"+n], h.vals["b"+n] = ir.RealVal(0), ir.RealVal(0)
	}
	h.vals["gSP"], h.vals["gCV_MAN"] = ir.RealVal(50), ir.RealVal(5)
	h.vals["gKP"], h.vals["gKI"], h.vals["gKD"] = ir.RealVal(1), ir.RealVal(1e-9), ir.RealVal(1e5)
	h.vals["gCV_MIN"], h.vals["gCV_MAX"] = ir.RealVal(-1e12), ir.RealVal(1e12)
	fr := ir.NewFrame(prog)
	r := rand.New(rand.NewSource(1))
	// since mirrors the twin's lastMs, to tell which scans hand over.
	var since int64
	auto, after := true, false
	seen := map[string]int{}
	for scan := range 2000 {
		step := []int64{0, 100, 107, 200_000_000, 200_000_000, 400_000_000, 501_000_000}[r.Intn(7)]
		was := auto
		auto = r.Intn(4) != 0
		h.now += step
		hand := since > 500_000_000
		if scan > 0 {
			since += step
		}
		if hand {
			since = 0
		}
		for where, ok := range map[string]bool{"handover": hand, "after": after} {
			if !ok {
				continue
			}
			if step == 0 {
				seen[where+", 0 ms"]++
			}
			if step >= 200_000_000 {
				seen[where+", long gap"]++
			}
			if auto != was {
				seen[where+", mode change"]++
			}
		}
		// A timer taking over that counts this step reads past the
		// threshold.
		if hand && step > 500_000_000 {
			seen["handover, past the threshold"]++
		}
		after = hand
		h.vals["gAUTO"] = ir.BoolVal(auto)
		h.vals["gPV"] = ir.RealVal(float64(scan%11) * 3)
		if err := ir.Run(prog, fr, h); err != nil {
			t.Fatal(err)
		}
		for _, n := range pidOuts {
			if a, b := h.vals["a"+n], h.vals["b"+n]; a.F != b.F || a.B != b.B {
				t.Fatalf("scan %d: %s is %v on nautilus, %v on the twin", scan, n, a.F, b.F)
			}
		}
	}
	if len(seen) != 7 {
		t.Fatalf("handover shapes reached: %v", seen)
	}
}

// Logix Designer warns "Duplicate AOI Backing Tag Reference" at a timer
// that a definition calls in more than one place.
func TestPIDTwinCallsEachTimerOnce(t *testing.T) {
	doc, diags, err := WriteST(pidSTProg, Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	a := f.Controller.AOIs[0]
	timers := 0
	for _, tag := range a.LocalTags {
		if tag.DataType != "FBD_TIMER" {
			continue
		}
		timers++
		if n := strings.Count(a.Routines[0].Text, "TONR("+tag.Name+")"); n != 1 {
			t.Errorf("TONR(%s) is in the routine %d times", tag.Name, n)
		}
	}
	if timers == 0 {
		t.Fatal("no timer found")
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
		h.vals["gDT"] = ir.RealVal(1)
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
	after := map[string]ir.Value{}
	for _, n := range pidOuts {
		after[n] = h.vals["b"+n]
	}
	run(ir.NewFrame(prog))
	if twin == ran {
		t.Errorf("a restart left the twin's CV at %v", ran)
	}
	// Every output: CV alone hides a filter or a flag that was kept.
	for _, n := range pidOuts {
		if a, b := h.vals["a"+n], after[n]; a.F != b.F || a.B != b.B {
			t.Errorf("%s after a restart is %v on the twin, %v on nautilus's fresh PID", n, b.F, a.F)
		}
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

func messages(ds []Diag) string {
	var all []string
	for _, d := range ds {
		all = append(all, d.Message)
	}
	return strings.Join(all, "\n")
}

// A block or a type of the project's own called NT_PID stays the project's,
// and cannot share the name with a PID.
func TestPIDLeavesAProjectsOwnNTPIDAlone(t *testing.T) {
	const block = "FUNCTION_BLOCK NT_PID\nVAR_INPUT x : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\nLD\n  RUNG one\n    x ( y )\nEND_LD\nEND_FUNCTION_BLOCK\n\n"
	prog := func(vars string) string {
		return block + "PROGRAM p\nVAR c : NT_PID; r : BOOL; " + vars + "END_VAR\nLD\n  RUNG one\n    c:NT_PID() ( r )\nEND_LD\nEND_PROGRAM\n"
	}
	doc, diags, err := Write(prog(""), Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, messages(diags))
	}
	if strings.Contains(string(doc), "naut-pid-twin") || strings.Contains(string(doc), "SAT_HI") {
		t.Error("the project's own NT_PID was replaced by the PID")
	}
	_, diags, err = Write(prog("t : PID; "), Options{})
	if err != nil || !strings.Contains(messages(diags), "rename your block") {
		t.Errorf("a ladder block NT_PID beside a PID: %v %s", err, messages(diags))
	}
	_, diags, err = WriteST("PROGRAM p\nVAR c : PID; s : NT_PID; END_VAR\nc();\nEND_PROGRAM\n",
		Options{Libs: []string{"TYPE NT_PID : STRUCT a : REAL; END_STRUCT; END_TYPE\n"}})
	if err != nil || !strings.Contains(messages(diags), "rename your block or type") {
		t.Errorf("a type NT_PID beside a PID: %v %s", err, messages(diags))
	}
}

// A ladder PID is refused: never the controller's own PID instruction with
// the Add-On Instruction's operands.
func TestPIDInLadderIsRefused(t *testing.T) {
	for _, typ := range []string{"PID", "NT_PID"} {
		src := "PROGRAM p\nVAR c : " + typ + "; Run : BOOL; PV : REAL; END_VAR\nLD\n  RUNG one\n    Run c:" + typ + "(PV := PV, SP := 50.0)\nEND_LD\nEND_PROGRAM\n"
		_, diags, err := Write(src, Options{})
		if err != nil || !strings.Contains(messages(diags), "PID in a ladder program") {
			t.Errorf("%s: %v %s", typ, err, messages(diags))
		}
	}
}

// Anything Logix Designer can change in the definition makes it a block of
// its own; what Designer stamps by itself, and stored zeroes, do not.
func TestPIDTwinEditsAreNoticed(t *testing.T) {
	doc, diags, err := WriteST("PROGRAM p\nVAR c : PID; END_VAR\nc();\nEND_PROGRAM\n", Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	read := func() *l5x.AddOnInstruction {
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		return f.Controller.AOIs[0]
	}
	param := func(a *l5x.AddOnInstruction, name string) *l5x.Parameter {
		for i := range a.Parameters {
			if a.Parameters[i].Name == name {
				return &a.Parameters[i]
			}
		}
		t.Fatal("no parameter " + name)
		return nil
	}
	for name, edit := range map[string]func(*l5x.AddOnInstruction){
		"a default":                 func(a *l5x.AddOnInstruction) { param(a, "KP").Default = 2.0 },
		"required":                  func(a *l5x.AddOnInstruction) { param(a, "KD").Required = false },
		"visible":                   func(a *l5x.AddOnInstruction) { param(a, "KD").Visible = !param(a, "KD").Visible },
		"revision":                  func(a *l5x.AddOnInstruction) { a.Revision = "2.3" },
		"a local":                   func(a *l5x.AddOnInstruction) { a.LocalTags[1].Value = int64(7) },
		"description":               func(a *l5x.AddOnInstruction) { a.Description = "tuned" },
		"a parameter's description": func(a *l5x.AddOnInstruction) { param(a, "KP").Description = "gain" },
	} {
		a := read()
		edit(a)
		if IsPIDTwin(a) {
			t.Errorf("%s: an edited NT_PID is taken for the twin", name)
		}
	}
	a := read()
	a.EditedBy, a.EditedDate, a.SoftwareRevision = "someone", "today", "v37"
	param(a, "KP").Default = nil // the writer states 0.0
	param(a, "KP").Radix, param(a, "KP").ExternalAccess = "Float", "Read Only"
	a.Class = "" // a project with no safety controller states none
	if a.LocalTags[0].DataType != "FBD_TIMER" {
		t.Fatal("the first local is", a.LocalTags[0].DataType)
	}
	a.LocalTags[0].Value = map[string]any{"EnableIn": true, "PRE": int64(0), "EnableOut": false}
	if !IsPIDTwin(a) {
		t.Error("Designer's own stamps make the twin another block")
	}
}

// The NT_PID body is what controllers already hold: a change to how it is
// written shows up there as a changed Add-On Instruction, so it is pinned.
// Change the golden only with a change to pid.st or a deliberate one here.
func TestPIDTwinBodyIsPinned(t *testing.T) {
	doc, diags, err := WriteST(pidSTProg, Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	got := f.Controller.AOIs[0].Routines[0].Text + "\n"
	want, err := os.ReadFile("testdata/nt_pid_body.golden.st")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the NT_PID body changed:\n%s", got)
	}
}

// Under all-tags a PID tag no program names is the controller's NT_PID,
// with its init:, never left out.
func TestAllTagsWritesAnUnnamedPID(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Go : BOOL; Out : BOOL; END_VAR\nOut := Go;\nEND_PROGRAM\n"
	doc, diags, err := WriteProgram("main.st", src, Options{Controller: "C", AllTags: true,
		Tags:  map[string]string{"Go": "BOOL", "Out": "BOOL", "c": "PID"},
		Inits: map[string]any{"c": map[string]any{"KP": 2.5}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	got := tagXML(string(doc), "c")
	for _, want := range []string{`DataType="NT_PID"`, `<DataValueMember Name="KP" DataType="REAL" Radix="Float" Value="2.5"/>`} {
		if !strings.Contains(got, want) {
			t.Errorf("c =\n%s\nwant %s", got, want)
		}
	}
}
