package writer_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Gap f: the import names a Logix program's tags <Program>_<Tag>. With
// the controller's tag list (Options.Upload) the FBD writer gives each
// one back to its program tag, keeps a real controller tag, and refuses
// a name that is both or neither, so an online import never creates one.

// TestFBDUploadWritesTheExportsOwnTags is the round trip: import the
// export, write each FBD routine back with the export's own tag list, and
// compare with the export WITHOUT a rename. Every operand must be the
// export's, and every tag the partial names must be one the export has,
// at the same scope.
func TestFBDUploadWritesTheExportsOwnTags(t *testing.T) {
	_, f := fbdExport(t)
	written := writeImportedWith(t, f, writer.UploadTagsOf(f))
	if len(written) == 0 {
		t.Fatal("no FBD routine written")
	}
	mapped := 0
	for key, wf := range written {
		program, routine, _ := strings.Cut(key, "/")
		op, or := routineOf(f, program, routine)
		_, wr := routineOf(wf, program, routine)
		if or == nil || wr == nil {
			t.Fatalf("%s: routine missing (export %v, written %v)", key, or != nil, wr != nil)
		}
		want, got := viewOf(t, or, nil), viewOf(t, wr, nil)
		for n, ws := range want {
			diffSorted(t, key+" element", ws.els, got[n].els)
			diffSorted(t, key+" line", ws.lines, got[n].lines)
		}
		has := map[string]bool{}
		for _, tg := range f.Controller.Tags {
			has["/"+strings.ToLower(tg.Name)] = true
		}
		for _, tg := range op.Tags {
			has[strings.ToLower(program)+"/"+strings.ToLower(tg.Name)] = true
		}
		for _, tg := range wf.Controller.Tags {
			if !has["/"+strings.ToLower(tg.Name)] {
				t.Errorf("%s: controller tag %s is not one the export has", key, tg.Name)
			}
			if strings.HasPrefix(strings.ToLower(tg.Name), strings.ToLower(program)+"_") {
				t.Errorf("%s: %s is still written as a promoted controller tag", key, tg.Name)
			}
		}
		for _, p := range wf.Controller.Programs {
			for _, tg := range p.Tags {
				if !has[strings.ToLower(p.Name)+"/"+strings.ToLower(tg.Name)] {
					t.Errorf("%s: program tag %s/%s is not one the export has", key, p.Name, tg.Name)
				}
				mapped++
			}
		}
	}
	if mapped == 0 {
		t.Fatal("no program tag written: the fixture does not exercise the map")
	}
}

// upload is a synthetic controller: controller tags and program Line's.
func upload(ctrl []string, line ...string) *writer.UploadTags {
	c := &l5x.Controller{Name: "Plant"}
	for _, n := range ctrl {
		c.Tags = append(c.Tags, &l5x.Tag{Name: n})
	}
	p := &l5x.Program{Name: "Line"}
	for _, n := range line {
		p.Tags = append(p.Tags, &l5x.Tag{Name: n})
	}
	c.Programs = []*l5x.Program{p}
	return writer.UploadTagsOf(&l5x.File{Controller: c})
}

const promotedSrc = `PROGRAM Line_Main
VAR_EXTERNAL
    Line_Run : BOOL;
    Start    : BOOL;
    Line_Cmd : BOOL;
END_VAR
FBD
  NETWORK
  Line_Run := Start
  NETWORK
  Line_Cmd := Line_Run
END_FBD
END_PROGRAM
`

func writePromoted(t *testing.T, src string, u *writer.UploadTags) (*l5x.File, []byte, error) {
	t.Helper()
	doc, diags, err := writer.WriteRoutine("main.fbd", src, writer.Options{Controller: "Plant", Program: "Line", Routine: "Main", Upload: u})
	if len(diags) > 0 {
		t.Fatalf("diags: %v", diags)
	}
	if err != nil {
		return nil, doc, err
	}
	f, perr := l5x.Parse(doc)
	if perr != nil {
		t.Fatalf("written L5X does not parse: %v\n%s", perr, doc)
	}
	return f, doc, nil
}

func scopes(f *l5x.File) map[string]string {
	out := map[string]string{}
	for _, tg := range f.Controller.Tags {
		out[tg.Name] = "controller"
	}
	for _, p := range f.Controller.Programs {
		for _, tg := range p.Tags {
			out[tg.Name] = p.Name
		}
	}
	return out
}

func operands(t *testing.T, f *l5x.File) []string {
	t.Helper()
	_, r := routineOf(f, "Line", "Main")
	if r == nil {
		t.Fatal("routine Line/Main not written")
	}
	body, err := l5x.ParseFBD(r)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, sh := range body.Sheets {
		for _, el := range sh.Elements {
			if el.Operand != "" {
				out = append(out, el.Kind+" "+el.Operand)
			}
		}
	}
	return out
}

func TestFBDUploadMapsAPromotedNameToTheProgramTag(t *testing.T) {
	// Line_Run is program Line's Run; Line_Cmd is a real controller tag
	// that happens to start with the program's name.
	f, doc, err := writePromoted(t, promotedSrc, upload([]string{"Start", "Line_Cmd"}, "Run"))
	if err != nil {
		t.Fatal(err)
	}
	got := scopes(f)
	want := map[string]string{"Run": "Line", "Start": "controller", "Line_Cmd": "controller"}
	for n, s := range want {
		if got[n] != s {
			t.Errorf("tag %s: scope %q, want %q\n%s", n, got[n], s, doc)
		}
	}
	if _, ok := got["Line_Run"]; ok {
		t.Errorf("Line_Run still written as a tag: %v", got)
	}
	ops := strings.Join(operands(t, f), ", ")
	for _, o := range []string{"ORef Run", "IRef Start", "IRef Run", "ORef Line_Cmd"} {
		if !strings.Contains(ops+", ", o+", ") {
			t.Errorf("operand %q missing: %s", o, ops)
		}
	}
	if strings.Contains(ops, "Line_Run") {
		t.Errorf("an operand still names Line_Run: %s", ops)
	}
}

func TestFBDUploadKeepsAMemberAfterTheMappedName(t *testing.T) {
	src := `PROGRAM Line_Main
VAR_EXTERNAL
    Line_Cnt : DINT;
    Done     : BOOL;
END_VAR
FBD
  NETWORK
  Done := Line_Cnt.3
END_FBD
END_PROGRAM
`
	f, doc, err := writePromoted(t, src, upload([]string{"Done"}, "Cnt"))
	if err != nil {
		t.Fatal(err)
	}
	ops := strings.Join(operands(t, f), ", ")
	if !strings.Contains(ops, "IRef Cnt.3") {
		t.Errorf("want IRef Cnt.3, got %s\n%s", ops, doc)
	}
}

func TestFBDUploadRefusesAPromotedNameThatIsNotOneTag(t *testing.T) {
	cases := []struct {
		name, src string
		u         *writer.UploadTags
		want      string
	}{
		{"both", promotedSrc, upload([]string{"Start", "Line_Cmd", "Line_Run"}, "Run"),
			"Line_Run could be controller tag Line_Run or program Line's tag Run"},
		{"neither", promotedSrc, upload([]string{"Start", "Line_Cmd"}),
			"Line_Run is neither a controller tag nor program Line's tag Run"},
		{"declared too", strings.Replace(promotedSrc, "END_VAR\n", "END_VAR\nVAR\n    Run : BOOL;\nEND_VAR\n", 1),
			upload([]string{"Start", "Line_Cmd"}, "Run"),
			"Line_Run is program Line's tag Run, which the routine also declares as Run"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, doc, err := writePromoted(t, c.src, c.u)
			var pe *writer.PromotedNameError
			if !errors.As(err, &pe) {
				t.Fatalf("want a PromotedNameError, got %v\n%s", err, doc)
			}
			if doc != nil {
				t.Errorf("a refused routine was written anyway")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q\nwant it to say %q", err, c.want)
			}
		})
	}
}

func TestUploadIsRefusedOutsideFBD(t *testing.T) {
	ld := "PROGRAM Main\nVAR_EXTERNAL\n    A : BOOL;\n    B : BOOL;\nEND_VAR\n|--[ A ]--( B )--|\nEND_PROGRAM\n"
	st := "PROGRAM Main\nVAR_EXTERNAL\n    A : BOOL;\n    B : BOOL;\nEND_VAR\nB := A;\nEND_PROGRAM\n"
	u := upload([]string{"A", "B"})
	opts := writer.Options{Program: "Main", Upload: u}
	for name, call := range map[string]func() error{
		"Write":           func() error { _, _, err := writer.Write(ld, opts); return err },
		"WriteRungs":      func() error { _, _, err := writer.WriteRungs(ld, opts); return err },
		"WriteST":         func() error { _, _, err := writer.WriteST(st, opts); return err },
		"WriteRoutine ld": func() error { _, _, err := writer.WriteRoutine("p.ld", ld, opts); return err },
		"WriteRoutine st": func() error { _, _, err := writer.WriteRoutine("p.st", st, opts); return err },
		"CodeValues":      func() error { _, err := writer.CodeValues("p.ld", ld, opts); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "FBD routine only") {
			t.Errorf("%s with Upload: %v, want the FBD-only refusal", name, err)
		}
	}
}

// A block's generated backing tag never takes a mapped program tag's name.
func TestFBDUploadKeepsAGeneratedTagOffTheMappedName(t *testing.T) {
	src := `PROGRAM Line_Main
VAR_EXTERNAL
    Line_BAND_01 : BOOL;
    A : BOOL;
    B : BOOL;
    Out : BOOL;
END_VAR
FBD
  NETWORK
  Out := AND(A, B)
  NETWORK
  Line_BAND_01 := A
END_FBD
END_PROGRAM
`
	f, doc, err := writePromoted(t, src, upload([]string{"A", "B", "Out"}, "BAND_01"))
	if err != nil {
		t.Fatal(err)
	}
	var band []string
	for _, p := range f.Controller.Programs {
		for _, tg := range p.Tags {
			if strings.HasPrefix(tg.Name, "BAND_") {
				band = append(band, tg.Name+":"+tg.DataType)
			}
		}
	}
	if strings.Join(band, " ") != "BAND_01:BOOL BAND_02:FBD_BOOLEAN_AND" {
		t.Errorf("program tags %v, want the mapped BAND_01 BOOL and the block's BAND_02\n%s", band, doc)
	}
}
