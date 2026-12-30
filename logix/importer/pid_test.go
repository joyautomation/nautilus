package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The writer's NT_PID imports as nautilus's PID, with no block of the
// project's, and writes back as the same export.
func TestPIDTwinImportsAsPID(t *testing.T) {
	const src = "PROGRAM Main\nVAR c : PID; Run : BOOL; PV : REAL; CV : REAL; END_VAR\n" +
		"c(AUTO := Run AND PV < 90.0, PV := PV, SP := 50.0, KP := 2.0);\nCV := c.CV;\nEND_PROGRAM\n"
	write := func(src string, libs []string) string {
		doc, diags, err := writer.WriteST(src, writer.Options{Libs: libs})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags, src)
		}
		return string(doc)
	}
	first := write(src, nil)
	f, err := l5x.Parse([]byte(first))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var main string
	var libs []string
	for name, body := range p.Files {
		if strings.Contains(name, "NT_PID") || strings.Contains(string(body), "NT_PID") {
			t.Errorf("%s still names the twin:\n%s", name, body)
		}
		if strings.HasPrefix(name, "lib/") {
			libs = append(libs, string(body))
		} else if strings.HasSuffix(name, ".st") {
			main = string(body)
		}
	}
	if !regexp.MustCompile(`\bc\s*:\s*PID;`).MatchString(main) {
		t.Fatalf("no c : PID in:\n%s", main)
	}
	if again := write(main, libs); again != first {
		a, b := strings.Split(first, "\n"), strings.Split(again, "\n")
		for i := range min(len(a), len(b)) {
			if a[i] != b[i] {
				t.Fatalf("line %d: %q, written back %q\n%s", i+1, a[i], b[i], main)
			}
		}
		t.Fatalf("%d lines, written back %d", len(a), len(b))
	}
}

// A rung or a sheet that runs NT_PID, added in Logix Designer, is not
// translated: it stays as the controller has it, and the rest says PID.
func TestPIDTwinInLadderStaysVerbatim(t *testing.T) {
	doc, diags, err := writer.WriteST("PROGRAM Main\nVAR c : PID; END_VAR\nc();\nEND_PROGRAM\n", writer.Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	const rung = "NT_PID(c,c.AUTO,c.PV,c.SP,c.KP,c.KI,c.KD,c.CV_MAN,c.CV_MIN,c.CV_MAX,c.DIRECT,c.DT,c.DB,c.RESET);"
	r := f.Controller.Programs[0].Routines[0]
	r.Type, r.Text = "RLL", ""
	r.Rungs = []l5x.Rung{{Text: rung, Comment: "see also : NT_PID"}}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var ladder string
	for name, body := range p.Files {
		if strings.HasSuffix(name, ".ld") {
			ladder += string(body)
		}
	}
	if !regexp.MustCompile(`(?m)^\s*c\s*:\s*PID\b`).MatchString(ladder) {
		t.Errorf("no c : PID in:\n%s", ladder)
	}
	if !strings.Contains(ladder, rung) || strings.Contains(ladder, "c:PID(") {
		t.Errorf("the rung is not kept verbatim:\n%s", ladder)
	}
	if !strings.Contains(ladder, "see also : NT_PID") {
		t.Errorf("the comment was rewritten:\n%s", ladder)
	}
}

// The same for a sheet: not carried, and the project still loads.
func TestPIDTwinInFBDIsNotCarried(t *testing.T) {
	doc, diags, err := writer.WriteST("PROGRAM Main\nVAR c : PID; END_VAR\nc();\nEND_PROGRAM\n", writer.Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	sheet := `Type="FBD"><FBDContent SheetSize="Letter" SheetOrientation="Landscape"><Sheet Number="1">` +
		`<AddOnInstruction Name="NT_PID" ID="0" X="200" Y="100" Operand="c" VisiblePins="PV SP CV" HideDesc="false"/>` +
		`</Sheet><Sheet Number="2"><IRef ID="0" X="100" Y="100" Operand="c.CV" HideDesc="false"/>` +
		`<ORef ID="1" X="300" Y="100" Operand="c.CV_MAN" HideDesc="false"/>` +
		`<Wire FromID="0" ToID="1"/></Sheet></FBDContent></Routine>`
	routine := regexp.MustCompile(`(?s)Type="ST">\s*<STContent>.*?</STContent>\s*</Routine>`)
	// The program's routine is the last ST body: the first is the twin's own.
	at := routine.FindAllIndex(doc, -1)
	if len(at) != 2 {
		t.Fatalf("%d ST routines", len(at))
	}
	last := at[1]
	f, err := l5x.Parse([]byte(string(doc[:last[0]]) + sheet + string(doc[last[1]:])))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	loads(t, p)
	var all string
	for name, body := range p.Files {
		if strings.HasSuffix(name, ".fbd") {
			all += string(body)
		}
	}
	code := regexp.MustCompile(`(?s)\(\*.*?\*\)|//[^\n]*`).ReplaceAllString(all, "")
	if strings.Contains(code, "NT_PID") {
		t.Errorf("the sheet runs a block that no file declares:\n%s", all)
	}
	if !strings.Contains(all, "written in ST programs only") {
		t.Errorf("the refusal does not say why:\n%s", all)
	}
}
