package diff

import (
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

func file(progs ...*l5x.Program) *l5x.File {
	return &l5x.File{Controller: &l5x.Controller{Name: "Plant", ProcessorType: "1756-L85E", MajorRev: "38", Programs: progs}}
}

func prog(rs ...*l5x.Routine) *l5x.Program {
	return &l5x.Program{Name: "Main", MainRoutineName: "R", Routines: rs}
}

func rll(rungs ...string) *l5x.Routine {
	r := &l5x.Routine{Name: "R", Type: "RLL"}
	for i, t := range rungs {
		r.Rungs = append(r.Rungs, l5x.Rung{Number: i, Type: "N", Text: t})
	}
	return r
}

func st(text string) *l5x.Routine { return &l5x.Routine{Name: "R", Type: "ST", Text: text} }

// verdictOf is the verdict of the one item of this kind and name.
func verdictOf(t *testing.T, r *Report, kind, name string) Item {
	t.Helper()
	for _, it := range r.Items {
		if it.Kind == kind && it.Name == name {
			return it
		}
	}
	t.Fatalf("no %s %s in %+v", kind, name, r.Items)
	return Item{}
}

func routineVerdict(t *testing.T, up, pr *l5x.Routine) Item {
	t.Helper()
	r := compareFiles(file(prog(up)), file(prog(pr)), Options{})
	return verdictOf(t, r, "routine", "Main/R")
}

func want(t *testing.T, it Item, v Verdict) {
	t.Helper()
	if it.Verdict != v {
		t.Fatalf("%s %s = %s, want %s: %v", it.Kind, it.Name, it.Verdict, v, it.Details)
	}
}

func TestIdenticalIsSame(t *testing.T) {
	s := func() *l5x.Routine { r := st("x := 1;"); r.Name = "S"; return r }
	r := compareFiles(file(prog(rll("XIC(a)OTE(b);"), s())), file(prog(rll("XIC(a)OTE(b);"), s())), Options{})
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Items)
	}
	want(t, verdictOf(t, r, "program", "Main"), Same)
}

// The four mutations James cares about: each must read CHANGED.
func TestMutationsAreChanged(t *testing.T) {
	cases := []struct {
		name   string
		up, pr *l5x.Routine
	}{
		{"flip a coil", rll("XIC(a)OTE(b);"), rll("XIC(a)OTL(b);")},
		{"flip a contact", rll("XIC(a)OTE(b);"), rll("XIO(a)OTE(b);")},
		{"drop an ST statement", st("a := 1;\nb := 2;\nc := 3;"), st("a := 1;\nc := 3;")},
		{"reorder two branch legs", rll("[XIC(a)OTE(x),XIC(b)OTL(y)];"), rll("[XIC(b)OTL(y),XIC(a)OTE(x)];")},
		{"another operand", rll("XIC(a)OTE(b);"), rll("XIC(a)OTE(c);")},
		{"one rung fewer", rll("XIC(a)OTE(b);", "XIC(c)OTE(d);"), rll("XIC(a)OTE(b);")},
		{"drop the last ST statement", st("a := 1;\nb := 2;"), st("a := 1;")},
		{"another ST name", st("a := b;"), st("a := c;")},
		{"another ST operator", st("a := b + c;"), st("a := b - c;")},
		{"ST value", st("x := 1;"), st("x := 2;")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want(t, routineVerdict(t, c.up, c.pr), Changed)
			if compareFiles(file(prog(c.up)), file(prog(c.pr)), Options{}).ExitCode() != ExitChanged {
				t.Fatal("exit code is not 1")
			}
		})
	}
}

func TestChangedInitialValue(t *testing.T) {
	tag := func(v any) *l5x.File {
		f := file(prog(rll("XIC(a)OTE(b);")))
		f.Controller.Tags = []*l5x.Tag{{Name: "Speed", TagType: "Base", DataType: "DINT", Value: v}}
		return f
	}
	r := compareFiles(tag(int64(5)), tag(int64(6)), Options{})
	want(t, verdictOf(t, r, "tag", "Speed"), Changed)
	r = compareFiles(tag(int64(5)), tag(int64(5)), Options{})
	want(t, verdictOf(t, r, "tag", "Speed"), Same)
}

func TestEquivalentText(t *testing.T) {
	cases := []struct {
		name   string
		up, pr *l5x.Routine
	}{
		{"ST identifier case", st("Total := Count + 1;"), st("total := count + 1;")},
		{"ST comment", st("a := 1; // note"), st("a := 1; // other note")},
		{"ST whitespace", st("a := 1;"), st("a  :=\n 1;")},
		{"ST radix", st("a := 16#FF;"), st("a := 255;")},
		{"ST real spelling", st("a := 1.0;"), st("a := 1.0e0;")},
		{"rung spacing and case", rll("XIC(a)OTE(b);"), rll("xic( A ) OTE(b) ;")},
		{"rung comment", &l5x.Routine{Name: "R", Type: "RLL", Rungs: []l5x.Rung{{Type: "N", Text: "XIC(a)OTE(b);", Comment: "x"}}},
			&l5x.Routine{Name: "R", Type: "RLL", Rungs: []l5x.Rung{{Type: "N", Text: "XIC(a)OTE(b);", Comment: "y"}}}},
		{"rung operand radix", rll("MOV(16#10,b);"), rll("MOV(16,b);")},
		{"routine description", &l5x.Routine{Name: "R", Type: "ST", Text: "a := 1;", Description: "x"}, &l5x.Routine{Name: "R", Type: "ST", Text: "a := 1;"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want(t, routineVerdict(t, c.up, c.pr), EquivalentText)
			if code := compareFiles(file(prog(c.up)), file(prog(c.pr)), Options{}).ExitCode(); code != 0 {
				t.Fatalf("exit %d, want 0", code)
			}
		})
	}
}

// 1 and 1.0 are an integer and a real: not the same value of the same type.
func TestLiteralTypeAndValueMustMatch(t *testing.T) {
	want(t, routineVerdict(t, st("a := 1;"), st("a := 1.0;")), Changed)
	want(t, routineVerdict(t, st("a := 16#FF;"), st("a := 256;")), Changed)
	want(t, routineVerdict(t, rll("MOV(1,b);"), rll("MOV(1.0,b);")), Changed)
}

// Outputs in series at the rung's end read as a branch of the same outputs
// in the same order (the writer's spelling); nothing else gets that.
func TestPassThroughOutputsAtTheEnd(t *testing.T) {
	want(t, routineVerdict(t, rll("XIC(a)OTE(b)TND();"), rll("XIC(a)[OTE(b) ,TND() ];")), EquivalentText)
	want(t, routineVerdict(t, rll("XIC(a)OTE(b)OTE(c);"), rll("XIC(a)[OTE(b) ,OTE(c) ];")), EquivalentText)
	// The other side of the line: a different order, a contact between, a
	// block that changes rung-out, or a branch not at the end stay strict.
	want(t, routineVerdict(t, rll("XIC(a)OTE(b)TND();"), rll("XIC(a)[TND() ,OTE(b) ];")), Changed)
	want(t, routineVerdict(t, rll("XIC(a)OTE(b)XIC(c)OTE(d);"), rll("XIC(a)[OTE(b) ,XIC(c)OTE(d) ];")), Changed)
	want(t, routineVerdict(t, rll("XIC(a)TON(t,1,0)OTE(b);"), rll("XIC(a)[TON(t,1,0) ,OTE(b) ];")), Changed)
	want(t, routineVerdict(t, rll("XIC(a)OTE(b)XIC(c);"), rll("XIC(a)[OTE(b) ,XIC(c) ];")), Changed)
	want(t, routineVerdict(t, rll("[XIC(a)OTE(x),XIC(b)OTE(y)]OTE(z);"), rll("[XIC(a)OTE(x),XIC(b)OTE(y)]OTE(q);")), Changed)
}

func TestOneSidedItemsAreChanged(t *testing.T) {
	up := file(prog(rll("XIC(a)OTE(b);")))
	pr := file(prog())
	r := compareFiles(up, pr, Options{})
	want(t, verdictOf(t, r, "routine", "Main/R"), Changed)
	r = compareFiles(pr, up, Options{})
	want(t, verdictOf(t, r, "routine", "Main/R"), Changed)

	// A tag, a UDT member, an AOI parameter and a task, each on one side.
	a, b := file(prog()), file(prog())
	a.Controller.Tags = []*l5x.Tag{{Name: "T", DataType: "DINT"}}
	a.Controller.DataTypes = []*l5x.DataType{{Name: "U", Members: []l5x.Member{{Name: "m", DataType: "DINT"}}}}
	b.Controller.DataTypes = []*l5x.DataType{{Name: "U"}}
	a.Controller.AOIs = []*l5x.AddOnInstruction{{Name: "A", Parameters: []l5x.Parameter{{Name: "p", DataType: "BOOL"}}}}
	b.Controller.AOIs = []*l5x.AddOnInstruction{{Name: "A"}}
	a.Controller.Tasks = []*l5x.Task{{Name: "Fast", Type: "CONTINUOUS"}}
	r = compareFiles(a, b, Options{})
	for _, k := range [][2]string{{"tag", "T"}, {"udt-member", "U.m"}, {"aoi-param", "A.p"}, {"task", "Fast"}} {
		want(t, verdictOf(t, r, k[0], k[1]), Changed)
	}
}

func TestRefusedAndNotCarriedExit3(t *testing.T) {
	up := file(prog(rll("XIC(a)OTE(b);")))
	r := compareFiles(up, file(), Options{RefuseAll: "the Logix v1 target takes exactly one task"})
	it := verdictOf(t, r, "routine", "Main/R")
	want(t, it, Refused)
	if !strings.Contains(strings.Join(it.Details, " "), "one task") {
		t.Fatalf("the reason is missing: %v", it.Details)
	}
	if r.ExitCode() != ExitRefused {
		t.Fatalf("exit %d, want 3", r.ExitCode())
	}

	// NOT-CARRIED only for an upload item the project lacks; 3 beats 1.
	up2 := file(prog())
	up2.Controller.AOIs = []*l5x.AddOnInstruction{{Name: "A"}}
	up2.Controller.Tags = []*l5x.Tag{{Name: "T", DataType: "DINT"}}
	r = compareFiles(up2, file(prog()), Options{NotCarried: func(kind, name string) string {
		if kind == "aoi" {
			return "AOIs are written by deploy"
		}
		return ""
	}})
	want(t, verdictOf(t, r, "aoi", "A"), NotCarried)
	want(t, verdictOf(t, r, "tag", "T"), Changed)
	if r.ExitCode() != ExitRefused {
		t.Fatalf("exit %d, want 3", r.ExitCode())
	}

	// One routine refused by name leaves the others compared.
	two := file(prog(rll("XIC(a)OTE(b);")))
	two.Controller.Programs[0].Routines = append(two.Controller.Programs[0].Routines,
		&l5x.Routine{Name: "Q", Type: "RLL", Rungs: []l5x.Rung{{Type: "N", Text: "XIC(c)OTE(d);"}}})
	pr := file(prog(rll("XIC(a)OTE(b);")))
	r = compareFiles(two, pr, Options{Refuse: map[string]string{"routine Main/Q": "no writer for it"}})
	want(t, verdictOf(t, r, "routine", "Main/R"), Same)
	want(t, verdictOf(t, r, "routine", "Main/Q"), Refused)
}

// An unchanged rung the writer carries verbatim is an ordinary pair of
// equal rungs: SAME, never NOT-CARRIED (logix-verbatim-rungs).
func TestVerbatimRungReadsSame(t *testing.T) {
	want(t, routineVerdict(t, rll("XIC(a)JSR(Sub,0);"), rll("XIC(a)JSR(Sub,0);")), Same)
}

func TestUnparseableRungIsRefusedNotGuessed(t *testing.T) {
	want(t, routineVerdict(t, rll("XIC(a)OTE(b)"), rll("XIC(a)OTE(c)")), Refused)
}

func TestReportListsEveryDriftAndCounts(t *testing.T) {
	r := compareFiles(file(prog(st("a := 1; // x"))), file(prog(st("a := 1; // y"))), Options{})
	var b strings.Builder
	r.Write(&b, false)
	for _, w := range []string{"EQUIVALENT-TEXT", "routine Main/R", "comments differ", "EQUIVALENT-TEXT"} {
		if !strings.Contains(b.String(), w) {
			t.Fatalf("report lacks %q:\n%s", w, b.String())
		}
	}
}

// logix/diff judges the Logix side alone: lang/l5x and the standard
// library, nothing else (docs/design/context-map.md).
func TestImportsOnlyL5xAndStdlib(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, _ := os.ReadFile(f)
		af, err := parser.ParseFile(gotoken.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			p := strings.Trim(im.Path.Value, `"`)
			if strings.Contains(strings.SplitN(p, "/", 2)[0], ".") && p != "github.com/joyautomation/nautilus/lang/l5x" {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
}

// A rung count says "1 rung", not "1 rungs": the plan of an online edit
// that adds a routine's second rung quotes this line.
func TestRungCountReadsInTheSingular(t *testing.T) {
	it := routineVerdict(t, rll("NOP();"), rll("NOP();", "NOP();"))
	want(t, it, Changed)
	got := strings.Join(it.Details, "\n")
	if !strings.Contains(got, "1 rung in the upload, 2 rungs in the project") {
		t.Fatalf("details = %q", got)
	}
}
