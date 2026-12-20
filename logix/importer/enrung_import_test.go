package importer

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

const (
	gateLib  = "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	gate2Lib = "FUNCTION_BLOCK Gate2\nVAR_INPUT EN : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p EN GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	scaleLib = "FUNCTION_BLOCK Scale\nVAR_INPUT Go : BOOL; In : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nLD\n  RUNG p Go { Out := In }\nEND_LD\nEND_FUNCTION_BLOCK\n"
)

// enRound is one fixture's way round: the program written by naut, the
// export edited, imported, and what the import's self-check had the writer
// give back for the ladder routine of program P.
type enRound struct {
	doc     string   // the export, edited
	src     string   // the ladder file of P's routine
	p       *Project //
	export  []string // the export's rungs of P/MainRoutine
	written []string // the writer's rungs for that routine, at its last check
	checks  int      // the writer's checks of that routine
}

func enRoundTrip(t *testing.T, prog string, libs []string, edit func(string) string) enRound {
	t.Helper()
	doc, diags, err := writer.Write(prog, writer.Options{Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	r := enRound{doc: string(doc)}
	if edit != nil {
		r.doc = edit(r.doc)
	}
	f, err := l5x.Parse([]byte(r.doc))
	if err != nil {
		t.Fatal(err)
	}
	for _, pg := range f.Controller.Programs {
		for _, rt := range pg.Routines {
			if pg.Name == "P" && rt.Name == "MainRoutine" {
				for _, rg := range rt.Rungs {
					r.export = append(r.export, strings.TrimSuffix(strings.TrimSpace(rg.Text), ";"))
				}
			}
		}
	}
	real := writeRoutine
	writeRoutine = func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		w, d, err := real(src, block, program, own, libs...)
		if strings.Contains(src, "\nLD\n") && regexp.MustCompile(`(?m)^PROGRAM P(_MainRoutine)?$`).MatchString(src) {
			r.checks++
			r.written = nil
			for _, x := range w {
				r.written = append(r.written, strings.TrimSuffix(strings.TrimSpace(x.Text), ";"))
			}
		}
		return w, d, err
	}
	defer func() { writeRoutine = real }()
	r.p, err = Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	r.src = string(r.p.Files["P.ld"])
	if r.src == "" {
		r.src = string(r.p.Files["P_MainRoutine.ld"])
	}
	return r
}

// same says the round is whole: the routine is complete, the self-check's
// one check found nothing, and the writer gives every rung back as the
// export has it. A project of one routine is written once more whole, and
// gives the export's rungs back too.
func (r enRound) same(t *testing.T, name string) {
	t.Helper()
	for _, res := range r.p.RoutineResults {
		if !res.Complete {
			t.Errorf("%s: %s/%s not complete: %q\n%s", name, res.Program, res.Routine, res.Reasons, r.src)
		}
	}
	if r.checks != 1 || strings.Contains(r.src, "self-check") || strings.Contains(r.src, "@logix verbatim") {
		t.Errorf("%s: %d checks, want 1 that finds nothing:\n%s", name, r.checks, r.src)
	}
	if strings.Join(r.written, "\n") != strings.Join(r.export, "\n") {
		t.Errorf("%s: written\n  %s\nwant the export's\n  %s", name, strings.Join(r.written, "\n  "), strings.Join(r.export, "\n  "))
	}
	if ld, ok := r.p.Files["P.ld"]; ok {
		back, diags, err := writer.Write(string(ld), writer.Options{Libs: libsOf(r.p)})
		if err != nil || len(diags) > 0 || writtenRungs(string(back)) != writtenRungs(r.doc) {
			t.Errorf("%s: written again: %v %v\n%s\nwant\n%s", name, err, diags, writtenRungs(string(back)), writtenRungs(r.doc))
		}
	}
}

// gateProg is a program of n rungs r0… that each call a Gate behind a
// condition: the writer gives each an en_ helper rung, en_r<k>_g<k>.
func gateProg(n int) string {
	var ext, vars, rungs strings.Builder
	for k := 0; k < n; k++ {
		fmt.Fprintf(&ext, " Y%d : BOOL;", k)
		fmt.Fprintf(&vars, " g%d : Gate;", k)
		fmt.Fprintf(&rungs, "  RUNG r%d A B g%d:Gate(Level := L) ( Y%d )\n", k, k, k)
	}
	return "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; L : REAL; Z : BOOL;" + ext.String() + "\nEND_VAR\nVAR" + vars.String() + " END_VAR\nLD\n" + rungs.String() + "END_LD\nEND_PROGRAM\n"
}

// addRoutine puts a routine in program P of an export.
func addRoutine(doc, routine string) string {
	at := strings.Index(doc, `<Program Name="P"`)
	end := at + strings.Index(doc[at:], "</Routines>")
	return doc[:end] + routine + doc[end:]
}

func stRoutine(text string) string {
	return `<Routine Name="StR" Type="ST"><STContent><Line Number="0"><![CDATA[` + text + `]]></Line></STContent></Routine>` + "\n"
}

// n en_ helpers in one routine, the writer's, written by naut and imported
// (R0): each folds into its call, and the call's rung names the rung part
// of its helper (the export's en_r0_g0 on the import's rung r1), so the
// writer gives every helper back under the export's name. With another use
// (a structured text routine reads each), each is a tag of the program's:
// its coil rung stays and the call binds it by name. Either way the one
// check finds nothing and the routine is complete.
func TestEnHelperRoundTrip(t *testing.T) {
	for _, n := range []int{1, 2, 3, 5} {
		for _, other := range []bool{false, true} {
			name := fmt.Sprintf("%d helpers, another use %v", n, other)
			var reads strings.Builder
			for k := 0; k < n; k++ {
				fmt.Fprintf(&reads, "Z := en_r%d_g%d;", k, k)
			}
			edit := func(doc string) string {
				if other {
					return addRoutine(doc, stRoutine(reads.String()))
				}
				return doc
			}
			r := enRoundTrip(t, gateProg(n), []string{gateLib}, edit)
			r.same(t, name)
			for k := 0; k < n; k++ {
				marker := fmt.Sprintf("RUNG r%d (* @logix en-rung r%d *)", 2*k+1, k)
				bound := fmt.Sprintf("g%d:Gate(Open := P_en_r%d_g%d, Level := L)", k, k, k)
				if !other && !strings.Contains(r.src, marker) || other && (!strings.Contains(r.src, bound) || strings.Contains(r.src, "@logix en-rung")) {
					t.Errorf("%s: want %s:\n%s", name, map[bool]string{false: marker, true: bound + ", and no marker"}[other], r.src)
				}
			}
		}
	}
}

// Each kind of other use makes a helper a tag of the program's, its coil
// rung and the call's operand kept as they are: another rung, a function
// block diagram, an alias, another program that reads it as a controller
// tag. A tag a person named en_ that has not the writer's shape for the
// call's instance stays as it is too.
func TestEnHelperNamedElsewhere(t *testing.T) {
	const fbd = `<Routine Name="Sheet" Type="FBD"><FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="1"><IRef ID="1" X="60" Y="100" Operand="en_r0_g0" HideDesc="false"/><OCon ID="2" X="200" Y="100" Name="c"/><Wire FromID="1" ToID="2"/></Sheet></FBDContent></Routine>` + "\n"
	tagRe := regexp.MustCompile(`(?s)<Tag Name="en_r0_g0".*?</Tag>\n`)
	for _, c := range []struct {
		name  string
		edit  func(string) string
		bound string
	}{
		{"another rung reads it", func(doc string) string {
			at := strings.Index(doc, `<Program Name="P"`)
			end := at + strings.Index(doc[at:], "</RLLContent>")
			return doc[:end] + `<Rung Number="2" Type="N"><Text><![CDATA[XIC(en_r0_g0)OTE(Z);]]></Text></Rung>` + "\n" + doc[end:]
		}, "Open := en_r0_g0"},
		{"a function block diagram reads it", func(doc string) string { return addRoutine(doc, fbd) }, "Open := P_en_r0_g0"},
		{"the pending test edits of a diagram read it", func(doc string) string {
			sheet := func(edit, ref string) string {
				return `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape" OnlineEditType="` + edit + `"><Sheet Number="1"><IRef ID="1" X="60" Y="100" Operand="` + ref + `" HideDesc="false"/><OCon ID="2" X="200" Y="100" Name="c"/><Wire FromID="1" ToID="2"/></Sheet></FBDContent>`
			}
			return addRoutine(doc, `<Routine Name="Sheet" Type="FBD">`+sheet("Original", "Z")+sheet("TestEdits", "en_r0_g0")+"</Routine>\n")
		}, "Open := P_en_r0_g0"},
		{"an alias of it", func(doc string) string {
			return strings.Replace(doc, `<Tag Name="en_r0_g0"`, `<Tag Name="enAlias" TagType="Alias" Radix="Decimal" AliasFor="en_r0_g0" ExternalAccess="Read/Write"/>`+"\n"+`<Tag Name="en_r0_g0"`, 1)
		}, "Open := en_r0_g0"},
		{"another program reads it, a controller tag", func(doc string) string {
			tag := tagRe.FindString(doc)
			doc = strings.Replace(doc, tag, "", 1)
			doc = strings.Replace(doc, "<Tags>\n", "<Tags>\n"+tag, 1) // the controller's, the first
			p2 := `<Program Name="P2" MainRoutineName="M"><Tags/><Routines>` + strings.Replace(stRoutine("Z := en_r0_g0;"), `Name="StR"`, `Name="M"`, 1) + `</Routines></Program>` + "\n"
			return strings.Replace(doc, "</Programs>", p2+"</Programs>", 1)
		}, "Open := en_r0_g0"},
		{"a person's name, not the writer's shape", func(doc string) string { return strings.ReplaceAll(doc, "en_r0_g0", "en_pump") }, "Open := en_pump"},
	} {
		r := enRoundTrip(t, gateProg(1), []string{gateLib}, c.edit)
		r.same(t, c.name)
		if !strings.Contains(r.src, c.bound) || strings.Contains(r.src, "@logix en-rung") {
			t.Errorf("%s: want the call to bind %s, and no marker:\n%s", c.name, c.bound, r.src)
		}
	}
}

// The helper's name keeps an authored rung's name (en_start_g), no marker
// is written where the writer names it so anyway (an authored r1 on the
// import's rung r1), a block with an EN input folds as Gate does, and one
// with no BOOL output (the writer continues the rung from its helper,
// XIC(en_x)) keeps the helper a tag, as a contact names it. An edge in the
// helper's condition keeps its edge-rung part beside the en-rung one, the
// two naming different rungs.
func TestEnHelperShapes(t *testing.T) {
	prog := func(vars, rungs string) string {
		return "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; L : REAL; Y0 : BOOL;\nEND_VAR\nVAR " + vars + " END_VAR\nLD\n" + rungs + "END_LD\nEND_PROGRAM\n"
	}
	for _, c := range []struct {
		name, prog, lib, want, not string
	}{
		{"an authored rung name", prog("g : Gate;", "  RUNG start A B g:Gate(Level := L) ( Y0 )\n"), gateLib,
			"RUNG r1 (* @logix en-rung start *)\n    A B g:Gate(Level := L) g.Pass ( Y0 )", ""},
		{"the writer's name anyway", prog("g : Gate;", "  RUNG r1 A B g:Gate(Level := L) ( Y0 )\n"), gateLib,
			"RUNG r1\n    A B g:Gate(Level := L) g.Pass ( Y0 )", "@logix"},
		{"a block with an EN input", prog("g : Gate2;", "  RUNG start A B g:Gate2(Level := L) ( Y0 )\n"), gate2Lib,
			"RUNG r1 (* @logix en-rung start *)\n    A B g:Gate2(Level := L) g.Pass ( Y0 )", ""},
		{"a block with no BOOL output", prog("s : Scale;", "  RUNG start A B s:Scale(In := L) ( Y0 )\n"), scaleLib,
			"RUNG r0\n    A B ( en_start_s )\n\n  RUNG r1\n    s:Scale(Go := en_start_s, In := L) en_start_s ( Y0 )", "@logix"},
		{"an edge in the helper's condition, both markers", prog("g : Gate;", "  RUNG r9 (* @logix edge-rung e1 @logix en-rung s1 *)\n    A +B g:Gate(Level := L) ( Y0 )\n"), gateLib,
			"RUNG r2 (* @logix edge-rung e1 @logix en-rung s1 *)\n    A +B g:Gate(Level := L) g.Pass ( Y0 )", ""},
	} {
		r := enRoundTrip(t, c.prog, []string{c.lib}, nil)
		r.same(t, c.name)
		if body := ldBody(r.src); !strings.Contains(body, c.want) || c.not != "" && strings.Contains(body, c.not) {
			t.Errorf("%s: want\n%s\n(and no %q) in\n%s", c.name, c.want, c.not, body)
		}
	}
}
