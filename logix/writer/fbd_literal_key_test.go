package writer_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A literal into a block is either a stored setting (backing tag Data) or a
// literal IRef, by whether the drawing places it. That reading must not
// move when the program is edited elsewhere: a stored setting turned IRef
// overrides an operator's tuning every scan, an IRef turned Data stops
// reaching the controller online. The @layout keys a literal by its
// consumer and pin, so an edit elsewhere leaves every other literal's form.

// importedLineLogic is the fixture's Line/Logic routine as imported, and the
// options the deploy writes it with.
func importedLineLogic(t *testing.T) (string, writer.Options) {
	t.Helper()
	_, f := fbdExport(t)
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var scoped []string
	for _, m := range regexp.MustCompile(`(?m)^\s+- \{ name: (\w+) \}`).FindAllStringSubmatch(string(p.Files["nautilus.yaml"]), -1) {
		scoped = append(scoped, m[1])
	}
	for _, r := range p.RoutineResults {
		if r.Program == "Line" && r.Routine == "Logic" {
			return string(p.Files[r.File]), writer.Options{Controller: f.Controller.Name, Program: r.Program, Routine: r.Routine, ControllerScoped: scoped}
		}
	}
	t.Fatal("no Line/Logic routine imported")
	return "", writer.Options{}
}

// literalForms is each backing tag setting pin of a written routine:
// "iref <value>" when a literal IRef feeds it, "wired" when anything else
// does, else "data <value>" (its stored setting).
func literalForms(t *testing.T, doc []byte, program, routine string) map[string]string {
	t.Helper()
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatalf("written L5X does not parse: %v", err)
	}
	_, r := routineOf(f, program, routine)
	if r == nil {
		t.Fatalf("no routine %s/%s", program, routine)
	}
	body, err := l5x.ParseFBD(r)
	if err != nil {
		t.Fatal(err)
	}
	forms := map[string]string{}
	for _, sh := range body.Sheets {
		els := map[string]l5x.FBDElement{}
		for _, el := range sh.Elements {
			els[el.ID] = el
		}
		for _, w := range sh.Wires {
			to, from := els[w.ToID], els[w.FromID]
			if to.Kind != "Block" {
				continue
			}
			k := strings.ToLower(to.Operand + "." + w.ToParam)
			if _, err := strconv.ParseFloat(from.Operand, 64); from.Kind == "IRef" && err == nil {
				forms[k] = "iref " + from.Operand
			} else {
				forms[k] = "wired"
			}
		}
	}
	var tags []*l5x.Tag
	for _, p := range f.Controller.Programs {
		tags = append(tags, p.Tags...)
	}
	tags = append(tags, f.Controller.Tags...)
	for _, tg := range tags {
		for _, pin := range settings(tg.DataType) {
			k := strings.ToLower(tg.Name + "." + pin)
			if _, ok := forms[k]; !ok {
				forms[k] = "data " + member(tg, pin)
			}
		}
	}
	return forms
}

// withOut declares ZZ_Out, the coil an inserted statement writes.
func withOut(src string) string {
	return strings.Replace(src, "VAR_EXTERNAL\n", "VAR_EXTERNAL\n    ZZ_Out : BOOL;\n", 1)
}

func writeLiteralForms(t *testing.T, src string, opts writer.Options) (map[string]string, bool) {
	t.Helper()
	doc, diags, err := writer.WriteRoutine("Line_Logic.fbd", src, opts)
	if err != nil || len(diags) > 0 {
		return nil, false
	}
	return literalForms(t, doc, opts.Program, opts.Routine), true
}

// sameForms reports every setting pin both writes have whose form differs,
// but those of the block named by skip (the statement an edit deleted).
func sameForms(t *testing.T, what, skip string, want, got map[string]string) {
	t.Helper()
	for k, w := range want {
		if skip != "" && strings.HasPrefix(k, strings.ToLower(skip)+".") {
			continue
		}
		if g, ok := got[k]; ok && g != w {
			t.Errorf("%s: %s was %q, now %q", what, k, w, g)
		}
	}
}

// The review's case: a compare added at the top of the routine. Before the
// key change, its literal took ordinal k:0 and every later literal's
// @layout entry shifted one: BAND_02's stored In1 became an IRef.
func TestFBDAddedLiteralLeavesStoredSettingsStored(t *testing.T) {
	src, opts := importedLineLogic(t)
	before, ok := writeLiteralForms(t, src, opts)
	if !ok {
		t.Fatal("the imported routine does not write")
	}
	if got := before["band_02.in1"]; got != "data 0" {
		t.Fatalf("BAND_02.In1 is %q before the edit, want its stored setting data 0", got)
	}
	edited := strings.Replace(withOut(src), "  GT_01 = GT(", "  NewHi = GT(Level, 1.0)\n  ZZ_Out := NewHi\n  GT_01 = GT(", 1)
	if edited == src {
		t.Fatal("fixture changed: no GT_01 line to insert before")
	}
	after, ok := writeLiteralForms(t, edited, opts)
	if !ok {
		t.Fatal("the edited routine does not write")
	}
	if got := after["band_02.in1"]; got != "data 0" {
		t.Errorf("BAND_02.In1 is %q after an unrelated edit, want data 0 (its stored setting)", got)
	}
	sameForms(t, "insert", "", before, after)
}

// For every statement: deleting it, or inserting a statement with a literal
// before it, leaves the form of every literal it does not touch.
func TestFBDEditElsewhereKeepsEveryLiteralsForm(t *testing.T) {
	src, opts := importedLineLogic(t)
	base, ok := writeLiteralForms(t, src, opts)
	if !ok {
		t.Fatal("the imported routine does not write")
	}
	lines := strings.Split(withOut(src), "\n")
	in, wrote := false, 0
	for i, l := range lines {
		tl := strings.TrimSpace(l)
		switch {
		case tl == "FBD":
			in = true
			continue
		case tl == "END_FBD":
			in = false
		}
		if !in || tl == "" || strings.HasPrefix(tl, "NETWORK") {
			continue
		}
		del := strings.Join(append(append([]string(nil), lines[:i]...), lines[i+1:]...), "\n")
		if got, ok := writeLiteralForms(t, del, opts); ok {
			wrote++
			sameForms(t, "delete "+tl, strings.FieldsFunc(tl, func(r rune) bool { return r == ' ' || r == ':' || r == '=' })[0], base, got)
		}
		ins := strings.Join(append(append(append([]string(nil), lines[:i]...), "  ZZ_New = GT(Level, 1.5)", "  ZZ_Out := ZZ_New"), lines[i:]...), "\n")
		if got, ok := writeLiteralForms(t, ins, opts); ok {
			wrote++
			sameForms(t, "insert before "+tl, "", base, got)
		}
	}
	t.Logf("%d edited routines written", wrote)
	if wrote < 20 {
		t.Errorf("only %d edited routines wrote; the property is barely exercised", wrote)
	}
}
