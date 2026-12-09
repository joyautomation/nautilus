package deploy

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// #1762 b: a setting on a parameter the Add-On Instruction's own logic
// writes is refused by name, in each language the logic can be in.

// latchLibs is one Add-On Instruction, Latch, whose logic clears its own
// Ack input (a self-resetting command), in ST and ladder. Lim is an input
// it only reads; Q its output, Done one no logic writes. The writer has no FBD body for a block, so
// the FBD case is the ST definition with its routine replaced by latchFBD.
var latchLibs = map[string]string{
	"ST": `FUNCTION_BLOCK Latch
VAR_INPUT Set : BOOL; Ack : BOOL; Lim : DINT; END_VAR
VAR_OUTPUT Q : BOOL; Done : BOOL; END_VAR
IF Set AND Lim > 0 THEN Q := TRUE; END_IF;
IF Ack THEN Q := FALSE; Ack := FALSE; END_IF;
END_FUNCTION_BLOCK
`,
	"RLL": `FUNCTION_BLOCK Latch
VAR_INPUT Set : BOOL; Ack : BOOL; Lim : DINT; END_VAR
VAR_OUTPUT Q : BOOL; Done : BOOL; END_VAR
LD
  RUNG r0
    Set GT(Lim, 0) (S Q)
  RUNG r1
    Ack (R Q) (R Ack)
END_LD
END_FUNCTION_BLOCK
`,
}

// latchFBD is Latch's logic as an FBD routine: Q from Set, Ack cleared by
// an ORef; Lim only read (an IRef).
const latchFBD = `<Routine Name="Logic" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="40" Y="40" Operand="Set" HideDesc="false"/>
<IRef ID="1" X="40" Y="140" Operand="Lim" HideDesc="false"/>
<ICon ID="2" X="40" Y="240" Name="zero"/>
<ORef ID="3" X="340" Y="40" Operand="Q" HideDesc="false"/>
<ORef ID="4" X="340" Y="240" Operand="Ack" HideDesc="false"/>
<Wire FromID="0" ToID="3"/>
<Wire FromID="2" ToID="4"/>
</Sheet>
</FBDContent>
</Routine>`

func latchSrc(init string) string {
	return `PROGRAM Line_Main
VAR_EXTERNAL
    Start : BOOL;
    Line_Run : BOOL;
END_VAR
VAR
    L1 : Latch := (` + init + `);
END_VAR
FBD
  NETWORK
  L1(Set := Start)
  Line_Run := L1.Q
END_FBD
END_PROGRAM
`
}

// latchLive is the running project as an upload of a whole controller
// reads it: the routine with its tags and their data, and Latch's
// definition in lang.
func latchLive(t *testing.T, lang, src string) []byte {
	t.Helper()
	lib := latchLibs[lang]
	if lang == "FBD" {
		lib = latchLibs["ST"]
	}
	doc, diags, err := writer.WriteRoutine("main.fbd", src, writer.Options{Controller: "Plant", Program: "Line", Routine: "Main", Upload: fbdUploadTags(), Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("running: %v %v", err, diags)
	}
	full, diags, err := writer.Write("PROGRAM P\nVAR L : Latch; END_VAR\nL(Set := TRUE);\nEND_PROGRAM\n", writer.Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("definition: %v %v", err, diags)
	}
	def := regexp.MustCompile(`(?s)<AddOnInstructionDefinitions>.*?</AddOnInstructionDefinitions>`).Find(full)
	if def == nil {
		t.Fatal("the premise: the project has Latch's definition")
	}
	if lang == "FBD" {
		def = regexp.MustCompile(`(?s)<Routine Name="Logic" Type="ST">.*?</Routine>`).ReplaceAll(def, []byte(latchFBD))
	}
	raw := strings.Replace(string(doc), "<Tags Use=\"Context\">", string(def)+"\n<Tags Use=\"Context\">", 1)
	for _, b := range []struct{ name, v string }{{"Start", "1"}, {"Run", "1"}} {
		re := regexp.MustCompile(`<Tag Name="` + b.name + `"([^>]*?)/>`)
		raw = re.ReplaceAllString(raw, `<Tag Name="`+b.name+`"$1>
<Data Format="L5K">
<![CDATA[`+b.v+`]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="BOOL" Radix="Decimal" Value="`+b.v+`"/>
</Data>
</Tag>`)
	}
	return []byte(raw)
}

// latchRun downloads latchSrc(init) to a controller running
// latchSrc(live).
func latchRun(t *testing.T, lang, live, init string) (*Report, error, *fakeAgent) {
	t.Helper()
	f, c := newFakeAgent(t, latchLive(t, lang, latchSrc(live)))
	f.fbdOverwrite = true
	tg := fbdTarget()
	tg.Libs = []string{latchLibs["ST"]}
	if lang == "RLL" {
		tg.Libs = []string{latchLibs["RLL"]}
	}
	rep, err := Run(context.Background(), latchSrc(init), Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	return rep, err, f
}

func TestFBDDownloadRefusesASettingTheAOIWrites(t *testing.T) {
	for _, lang := range []string{"ST", "RLL", "FBD"} {
		t.Run(lang, func(t *testing.T) {
			up, err := l5x.Parse(latchLive(t, lang, latchSrc("Lim := 3")))
			if err != nil {
				t.Fatal(err)
			}
			if a := aoiOf(up, "Latch"); a == nil || len(a.Routines) == 0 || !strings.EqualFold(a.Routines[0].Type, lang) {
				t.Fatalf("the premise: Latch's logic is %s", lang)
			}
			// The controller holds what the source states, so the plan
			// would go on, its token carrying a value the logic moves.
			_, err, f := latchRun(t, lang, "Ack := TRUE, Lim := 3", "Ack := TRUE, Lim := 3")
			want := "Line.L1.Ack: Add-On Instruction Latch's own logic writes Ack (routine "
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "take it out of the initializer") {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if calledFBD(f, "/partial-import") || calledFBD(f, "/download") {
				t.Errorf("imported or sent: %v", f.calls)
			}
		})
	}
}

// An input the logic only reads keeps its setting as before (stated at
// the controller's value: a download cannot change an instance's packed
// data yet); an output is refused (the instruction produces it).
func TestFBDDownloadAOISettingOnAReadInputAndAnOutput(t *testing.T) {
	for _, lang := range []string{"ST", "RLL", "FBD"} {
		t.Run(lang, func(t *testing.T) {
			rep, err, _ := latchRun(t, lang, "Lim := 3", "Lim := 3")
			if err != nil {
				t.Fatalf("a setting on an input the logic only reads: %v", err)
			}
			if rep.Applied != Download || !rep.Verified {
				t.Errorf("report %+v", rep)
			}
			// Done: an output no logic writes, refused as an output.
			_, err, _ = latchRun(t, lang, "Done := TRUE", "Done := TRUE")
			if err == nil || !strings.Contains(err.Error(), "Line.L1.Done: Done is an output of Add-On Instruction Latch") {
				t.Errorf("a setting on an output: %v", err)
			}
		})
	}
}

// The ladder table: the operand each instruction writes, and every
// operand of one it does not know.
func TestRungWrites(t *testing.T) {
	for _, c := range []struct {
		rung string
		want bool
	}{
		{"XIC(P)OTE(Q);", false},
		{"XIC(A)OTE(P);", true},
		{"XIC(A)OTU(P.3);", true},
		{"CPT(P,A+1);", true},  // CPT's destination is its first operand
		{"CPT(Q,P+1);", false}, // a read in the expression
		{"MOV(P,Q);", false},
		{"MOV(Q,P);", true},
		{"TON(P,?,?);", true}, // a timer writes its structure
		{"GRT(P,0)OTE(Q);", false},
		{"ADD(P,1,Q);", false},
		{"ADD(Q,1,P[2]);", true},
		{"COP(P,Q,1);", false},
		{"COP(Q,P,1);", true},
		{"ZZZ(Q,P);", true}, // not in the table: every operand
		{"[XIC(A),XIC(B)]OSR(P,Q);", true},
		{"XIC(Arr[P])OTE(Q);", false}, // an index is a read
	} {
		if got := rungWrites(c.rung, "P"); got != c.want {
			t.Errorf("%s: writes P = %v, want %v", c.rung, got, c.want)
		}
	}
}

func TestSTWrites(t *testing.T) {
	for _, c := range []struct {
		src  string
		want bool
	}{
		{"Q := P;", false},
		{"P := FALSE;", true},
		{"IF A THEN p.Sub := 1; END_IF;", true},
		{"X.P := 1;", false},
		{"Arr[P] := 1;", false},
		{"(* P := 1; *) Q := 1;", false},
		{"IF A THEN TONR(P); END_IF;", true},
		{"Q := ABS(P);", false},
		{"CASE n OF 1: OSRI(InputBit := A, OutputBit => P); END_CASE;", true},
	} {
		if got := stWrites(c.src, "P"); got != c.want {
			t.Errorf("%s: writes P = %v, want %v", c.src, got, c.want)
		}
	}
}
