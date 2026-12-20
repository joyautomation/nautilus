package importer

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// writeDiags writes the project back and returns the writer's refusals.
func writeDiags(t *testing.T, p *Project) (string, []string) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	m, err := project.ReadManifest(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	o := writer.Options{Libs: libsOf(p), AllTags: true, ExportDate: "(pinned)",
		Inits: map[string]any{}, Tags: map[string]string{}, Aliases: map[string]string{}}
	for _, tg := range m.Tags {
		if tg.Type != "" {
			o.Tags[tg.Name] = tg.Type
		}
	}
	out, diags, err := writer.Write(string(p.Files[m.Tasks[0].Program]), o)
	if err != nil {
		t.Fatal(err)
	}
	var ds []string
	for _, d := range diags {
		ds = append(ds, d.String())
	}
	return string(out), ds
}

// Where Logix converts to REAL and rounds, the import says so; where the
// conversion would change nothing, or a literal could not carry it, the
// text stays as it was.
func TestRealCompareWrapRules(t *testing.T) {
	tags := []string{"d:DINT", "r:REAL", "lo:DINT", "hi:DINT", "b:BOOL"}
	for rung, want := range map[string]string{
		"GEQ(r,16777217)OTE(b);":    "GE(r, DINT_TO_REAL(16777217))",
		"GEQ(r,100)OTE(b);":         "GE(r, 100)", // exact in a REAL: no noise
		"EQU(d,16777216.0)OTE(b);":  "EQ(DINT_TO_REAL(d), 16777216.0)",
		"EQU(d,16777217.0)OTE(b);":  "EQ(d, 16777217.0)", // inexact literal: as before
		"CMP(r >= 16777217)OTE(b);": "GE(r, DINT_TO_REAL(16777217))",
		"CMP(d = r)OTE(b);":         "reason: 'self-check: rung 0 comes back as EQ(d,r)OTE(b)'", // mixed types: kept
		"LIMIT(lo,r,hi)OTE(b);":     "DINT_TO_REAL(lo)",
	} {
		p := mustImport(t, miniL5X(tags, rung))
		if src := string(p.Files["Main.ld"]); !strings.Contains(src, want) {
			t.Errorf("%s: want %q in\n%s", rung, want, src)
		}
	}
}

// Every one of them writes back as it was exported.
func TestRealCompareRoundTrip(t *testing.T) {
	tags := []string{"d:DINT", "r:REAL", "lo:DINT", "hi:DINT", "b:BOOL"}
	rungs := []string{"GE(r,16777217)OTE(b);", "EQ(d,16777216.0)OTE(b);", "EQ(d,16777217.0)OTE(b);", "LIMIT(lo,r,hi)OTE(b);", "LIMIT(lo,r,16777217)OTE(b);"}
	p := mustImport(t, miniL5X(tags, rungs...))
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	for i := range rungs {
		if i < len(got) && !strings.Contains(strings.ReplaceAll(got[i], " ", ""), strings.TrimSuffix(strings.TrimSuffix(rungs[i], "OTE(b);"), "")) {
			t.Errorf("rung %d written back as %s, want %s", i, got[i], rungs[i])
		}
		if strings.Contains(got[i], "_TO_REAL") {
			t.Errorf("rung %d keeps a conversion: %s", i, got[i])
		}
	}
}

// An imported ST compare is wrapped by span (the rest of the text is
// untouched), runs as Logix does, and writes back as written.
func TestRealCompareST(t *testing.T) {
	doc := miniL5X([]string{"Tot:DINT", "Sp:REAL", "q:BOOL", "n:INT"})
	lines := []string{"IF Tot = Sp THEN q := 1; END_IF;", "q := Sp < 16777217;", "q := n = Sp;", "q := (Tot + 1) > Sp;"}
	var body strings.Builder
	for i, l := range lines {
		fmt.Fprintf(&body, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, l)
	}
	d := strings.Replace(string(doc), `Type="RLL">`, `Type="ST">`, 1)
	d = strings.Replace(d, "<RLLContent>", "<STContent>", 1)
	d = strings.Replace(d, "</RLLContent>", body.String()+"</STContent>", 1)
	p := mustImport(t, []byte(d))
	src := ""
	for name, raw := range p.Files {
		if strings.HasSuffix(name, "Main.st") {
			src = string(raw)
		}
	}
	for _, want := range []string{"IF DINT_TO_REAL(Tot) = Sp THEN", "q := Sp < DINT_TO_REAL(16777217);", "q := n = Sp;", "q := (Tot + 1) > Sp;"} {
		if !strings.Contains(src, want) {
			t.Errorf("want %q in\n%s", want, src)
		}
	}
	// Written back, the conversions are gone: Logix converts them itself.
	var res RoutineResult
	for _, r := range p.RoutineResults {
		res = r
	}
	out, diags, err := writer.WriteRoutine(res.File, string(p.Files[res.File]), writer.Options{Controller: "Mini", Program: res.Program, Routine: res.Routine})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	if strings.Contains(string(out), "_TO_REAL") || !strings.Contains(string(out), "IF (Tot = Sp) THEN") || !strings.Contains(string(out), "q := (Sp < 16777217);") {
		t.Errorf("written back with a conversion, or changed:\n%s", out)
	}
}

// Where the conversion is not beside a REAL the export is refused with a
// reason (never silently the exact integer compare), and a conversion
// stored back to an integer is not dropped.
func TestRealConversionNotFoldedWithoutRealBeside(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:DINT", "bb:DINT", "r:REAL", "c:DINT", "b:BOOL"}, "EQU(a,bb)OTE(b);", "EQU(a,r)OTE(b);"))
	for _, c := range []struct{ from, to string }{
		{"EQ(a, bb)", "EQ(DINT_TO_REAL(a), DINT_TO_REAL(bb))"}, // both converted
		{"EQ(DINT_TO_REAL(a), r)", "EQ(DINT_TO_REAL(a), bb)"},  // no REAL beside
	} {
		q := *p
		q.Files = map[string][]byte{}
		for k, v := range p.Files {
			q.Files[k] = []byte(strings.Replace(string(v), c.from, c.to, 1))
		}
		_, diags := writeDiags(t, &q)
		if len(diags) == 0 || !strings.Contains(strings.Join(diags, "\n"), "converted to REAL") {
			t.Errorf("%s: not refused: %v", c.to, diags)
		}
	}
}

// A store of REAL_TO_DINT(DINT_TO_REAL(a)) rounds a to 32 bits; written as
// a plain move of a it would not. It is never written that way.
func TestRealRoundTripStoreIsNotAMove(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:DINT", "c:DINT"}, "MOV(a,c);"))
	q := *p
	q.Files = map[string][]byte{}
	n := 0
	for k, v := range p.Files {
		src := string(v)
		if strings.Contains(src, "c := a") {
			src = strings.Replace(src, "c := a", "c := REAL_TO_DINT(DINT_TO_REAL(a))", 1)
			n++
		}
		q.Files[k] = []byte(src)
	}
	if n == 0 {
		t.Fatalf("no MOV in the import: %v", p.Files)
	}
	out, diags := writeDiags(t, &q)
	if len(diags) == 0 || !strings.Contains(strings.Join(diags, "\n"), "REAL_TO_DINT") {
		t.Errorf("not refused (a move or CPT of a would not round): %v\n%s", diags, out)
	}
}

// A negative integer literal past -2^24 beside a REAL imports as a typed
// literal, compiles and runs (REAL#-N inside the conversion did not), and
// writes back as exported.
func TestRealCompareNegativeLiteral(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"r:REAL", "b:BOOL", "c:BOOL"}, "GEQ(r,-16777217)OTE(b);", "CMP(r >= -16777217)OTE(c);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "DINT_TO_REAL(DINT#-16777217)") || strings.Contains(src, "REAL#-16777217") {
		t.Fatalf("negative literal not wrapped as a typed integer:\n%s", src)
	}
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatalf("does not compile: %v", err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	// -16777217 reads as -16777216 on Logix: r = -16777216 is >= it.
	if err := rt.Tags().Force("r", -16777216.0); err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan: %s", e)
	}
	if got, _ := rt.Tags().ReadGlobal("b"); !got.B {
		t.Errorf("GEQ(r,-16777217) with r=-16777216 is false, Logix gives true")
	}
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	if len(got) != 2 || strings.Contains(strings.Join(got, ""), "_TO_REAL") {
		t.Errorf("written back with a conversion: %v", got)
	}
}

// UDINT and ULINT tags are converted too (Logix has neither, but an
// export that carries the name is compared as a REAL would meet it).
func TestRealCompareUnsignedWrapped(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"u:UDINT", "w:ULINT", "r:REAL", "b:BOOL"}, "EQU(u,r)OTE(b);", "EQU(w,r)OTE(b);"))
	src := string(p.Files["Main.ld"])
	for _, want := range []string{"UDINT_TO_REAL(u)", "ULINT_TO_REAL(w)"} {
		if !strings.Contains(src, want) {
			t.Errorf("want %q in\n%s", want, src)
		}
	}
}

// Arithmetic folds the conversion only beside a REAL too: with none beside
// it Logix would add the integers exactly, where the conversions round.
func TestRealConversionInArithmeticNeedsAReal(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:DINT", "bb:DINT", "r:REAL", "c:DINT"}, "ADD(a,r,r);", "MOV(a,c);"))
	for _, c := range []struct {
		from, to string
		refused  bool
	}{
		{"r := DINT_TO_REAL(a) + r", "c := REAL_TO_DINT(DINT_TO_REAL(a) + DINT_TO_REAL(bb))", true},
		{"r := DINT_TO_REAL(a) + r", "r := DINT_TO_REAL(a) + r", false},
	} {
		q := *p
		q.Files = map[string][]byte{}
		n := 0
		for k, v := range p.Files {
			src := string(v)
			if strings.Contains(src, c.from) {
				src = strings.Replace(src, c.from, c.to, 1)
				n++
			}
			q.Files[k] = []byte(src)
		}
		if n == 0 {
			t.Fatalf("%q not in the import: %v", c.from, p.Files)
		}
		out, diags := writeDiags(t, &q)
		joined := strings.Join(diags, "\n")
		if c.refused != (strings.Contains(joined, "not beside a REAL")) {
			t.Errorf("%s: refused=%v, want %v\n%s\n%s", c.to, !c.refused, c.refused, joined, out)
		}
	}
}
