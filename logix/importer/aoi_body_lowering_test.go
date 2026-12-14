package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/pragma"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An Add-On Instruction body imports and writes back as it came: what the
// importer lowers to several elements (a GSV of the wall clock, a LIMIT with
// literal bounds) the writer gives back as the one instruction, in a
// program and in an AOI body alike, and a compare pair the author wrote is
// never turned into a LIMIT.

const bodyAOI = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Stamp" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Lim" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Yr" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Mo" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Dy" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags>
<LocalTag Name="snap" DataType="DINT" Dimensions="7" Radix="Decimal" ExternalAccess="Read/Write">
<DefaultData Format="L5K"><![CDATA[[0,0,0,0,0,0,0]]]></DefaultData>
</LocalTag>
</LocalTags>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
@RUNGS@
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags/>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Inst" TagType="Base" DataType="Stamp" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text><![CDATA[Stamp(Inst,5);]]></Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Fill"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

// aoiRoundTrip imports an export whose Add-On Instruction logic is rungs
// and writes it back, returning the logic's rung texts and the AOI's local
// tag names as written.
func aoiRoundTrip(t *testing.T, rungs ...string) (texts, locals []string) {
	t.Helper()
	var b strings.Builder
	for i, r := range rungs {
		b.WriteString(`<Rung Number="` + string(rune('0'+i)) + `" Type="N"><Text><![CDATA[` + r + `]]></Text></Rung>` + "\n")
	}
	p := mustImport(t, []byte(strings.Replace(bodyAOI, "@RUNGS@", b.String(), 1)))
	opts := writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"}
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.Controller.AOIs {
		if a.Name != "Stamp" {
			continue
		}
		for _, r := range a.Routines {
			for _, rg := range r.Rungs {
				texts = append(texts, norm(rg.Text))
			}
		}
		for _, lt := range a.LocalTags {
			locals = append(locals, lt.Name)
		}
	}
	return texts, locals
}

// The wall clock read in an AOI body is one GSV on the way back, with no
// LOCAL_TIME local left behind; the same GSV in a program already was.
func TestAOIBodyGSVWritesBackAsOneGSV(t *testing.T) {
	rungs := []string{
		"GSV(WallClockTime,,LocalDateTime,snap[0]);",
		"MOVE(snap[0],Yr);",
	}
	texts, locals := aoiRoundTrip(t, rungs...)
	if strings.Join(texts, "|") != strings.Join(rungs, "|") {
		t.Errorf("AOI body written back as %q, want %q", texts, rungs)
	}
	if strings.Join(locals, ",") != "snap" {
		t.Errorf("AOI locals %v, want just snap (no LOCAL_TIME helper)", locals)
	}
}

// A LIMIT with literal bounds in an AOI body is a LIMIT on the way back;
// compares the author wrote (GEQ + LEQ) stay two compares, with the same
// bounds and the same operand, in the same body.
func TestAOIBodyLimitVersusAuthoredCompares(t *testing.T) {
	rungs := []string{
		"LIMIT(1,Lim,3000)MOVE(Lim,Yr);",
		"GEQ(Lim,1)LEQ(Lim,3000)MOVE(Lim,Mo);",
	}
	// The writer spells the compares GE and LE (the diff reads them as the
	// upload's GEQ and LEQ); what matters here is that they stay two.
	want := []string{rungs[0], "GE(Lim,1)LE(Lim,3000)MOVE(Lim,Mo);"}
	texts, _ := aoiRoundTrip(t, rungs...)
	for i, w := range want {
		if i >= len(texts) || texts[i] != w {
			t.Errorf("AOI rung %d written back as %q, want %q", i, texts, w)
		}
	}
}

// In a program: a LIMIT comes back a LIMIT, and the compares an upload
// wrote (a pair, and the three-leg branch shape) come back as compares.
func TestProgramLimitVersusAuthoredCompares(t *testing.T) {
	rungs := []string{
		"LIMIT(1,n,3000)OTE(a);",
		"GEQ(n,1)LEQ(n,3000)OTE(b);",
		"LIMIT(lo,n,hi)OTE(a);",
		"[LEQ(lo,hi)GEQ(n,lo)LEQ(n,hi),GRT(lo,hi)GEQ(n,lo),GRT(lo,hi)LEQ(n,hi)]OTE(b);",
	}
	p := mustImport(t, miniL5X([]string{"lo:DINT", "hi:DINT", "n:DINT", "a:BOOL", "b:BOOL"}, rungs...))
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	want := []string{
		rungs[0],
		"GE(n,1)LE(n,3000)OTE(b);", // the writer's spelling of GEQ and LEQ
		rungs[2],
		"[LE(lo,hi) GE(n,lo) LE(n,hi) ,GT(lo,hi) GE(n,lo) ,GT(lo,hi) LE(n,hi) ]OTE(b);",
	}
	for i, w := range want {
		if i >= len(got) || got[i] != w {
			t.Errorf("rung %d written back as %v, want %s", i, got, w)
		}
	}
}

// A header that names a LIMIT does not fold a shape edited since: the
// bounds changed in the .ld stay two compares, and a pair the header does
// not name (hand-written, or from an upload's GEQ/LEQ) never folds.
func TestLimitHeaderNamesWhatFolds(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"n:DINT", "m:DINT", "b:BOOL"}, "LIMIT(1,n,3000)OTE(b);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "@logix LIMIT") || !strings.Contains(src, "GE(n, 1) LE(n, 3000)") {
		t.Fatalf("the import does not name its LIMIT:\n%s", src)
	}
	for name, mut := range map[string]string{
		"bound edited":   strings.Replace(src, "LE(n, 3000)", "LE(n, 2999)", 1),
		"header removed": strings.Replace(src, "(* @logix LIMIT", "(* LIMIT", 1),
		"other operand":  strings.Replace(src, "GE(n, 1) LE(n, 3000)", "GE(m, 1) LE(m, 3000)", 1),
	} {
		out, _, err := writer.Write(mut, writer.Options{Controller: "Mini", Libs: libsOf(p)})
		if err != nil {
			continue // refused outright: not folded either
		}
		back, _ := l5x.Parse(out)
		for _, r := range rungTexts(back, "Main", "MainRoutine") {
			if strings.Contains(r, "LIMIT(") {
				t.Errorf("%s: folded into %s", name, r)
			}
		}
	}
}

// The header's LIMIT note is the writer's own: the rung's comment in the
// controller is what the author wrote, and nothing else.
func TestLimitNoteNeverReachesTheControllerComment(t *testing.T) {
	doc := strings.Replace(string(miniL5X([]string{"n:DINT", "b:BOOL"}, "LIMIT(1,n,3000)OTE(b);", "LIMIT(2,n,9)OTE(b);")),
		`<Rung Number="0" Type="N">`, `<Rung Number="0" Type="N"><Comment><![CDATA[band check]]></Comment>`, 1)
	p := mustImport(t, []byte(doc))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "band check @logix LIMIT") {
		t.Fatalf("import does not carry the comment and the note:\n%s", src)
	}
	back := writeBackL5X(t, p)
	for _, pr := range back.Controller.Programs {
		for _, r := range pr.Routines {
			for i, rg := range r.Rungs {
				want := ""
				if i == 0 {
					want = "band check"
				}
				if strings.TrimSpace(rg.Comment) != want {
					t.Errorf("rung %d comment %q, want %q", i, rg.Comment, want)
				}
			}
		}
	}
}

// A LIMIT and an authored pair with the same operands in one rung: one
// folds, the other stays two compares (the header lists the LIMIT once).
func TestLimitBesideAuthoredPairSameRung(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"n:DINT", "a:BOOL", "b:BOOL"}, "LIMIT(1,n,10)GEQ(n,1)LEQ(n,10)OTE(a);"))
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	if want := "LIMIT(1,n,10)GE(n,1)LE(n,10)OTE(a);"; len(got) != 1 || got[0] != want {
		t.Errorf("written back %v, want %s", got, want)
	}
}

// A hand-written marker over reversed literal bounds does not fold: the
// pair is no LIMIT unless low <= high.
func TestLimitMarkerOverReversedBoundsDoesNotFold(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL\n  n : DINT;\n  b : BOOL;\nEND_VAR\nLD\n  RUNG r0 (* @logix LIMIT " +
		pragma.LimitSig("pair", "5", "n", "2") + " *)\n    GE(n, 5) LE(n, 2) ( b )\nEND_LD\nEND_PROGRAM\n"
	out, _, err := writer.Write(src, writer.Options{Controller: "Mini"})
	if err != nil {
		t.Fatal(err)
	}
	back, _ := l5x.Parse(out)
	for _, r := range rungTexts(back, "Main", "MainRoutine") {
		if strings.Contains(r, "LIMIT(") {
			t.Errorf("reversed bounds folded: %s", r)
		}
	}
}

// A LIMIT ahead of an Add-On Instruction call sits on the writer's enable
// helper rung; the second import must still name it, so the second export
// is the LIMIT again (review of #1913).
func TestLimitAheadOfAOICallSurvivesTwoRoundTrips(t *testing.T) {
	ldLib := "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	for name, cond := range map[string]string{
		"pair":   "GE(m, 1) LE(m, 10)",
		"branch": "[ LE(lo, hi) GE(m, lo) LE(m, hi) | GT(lo, hi) GE(m, lo) | GT(lo, hi) LE(m, hi) ]",
	} {
		sig, tail := pragma.LimitSig("pair", "1", "m", "10"), "LIMIT(1,m,10)"
		if name == "branch" {
			sig, tail = pragma.LimitSig("branch", "lo", "m", "hi"), "LIMIT(lo,m,hi)"
		}
		src := "PROGRAM P\nVAR_EXTERNAL\n  L : REAL; Y : BOOL; m : DINT; lo : DINT; hi : DINT;\nEND_VAR\nVAR g : Gate; END_VAR\nLD\n  RUNG r (* @logix LIMIT " + sig + " *)\n    " + cond + " g:Gate(Level := L) ( Y )\nEND_LD\nEND_PROGRAM\n"
		doc, diags, err := writer.Write(src, writer.Options{Libs: []string{ldLib}})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", name, err, diags)
		}
		first, _ := l5x.Parse(doc)
		one := strings.Join(rungTexts(first, "P", "MainRoutine"), " ")
		p := mustImport(t, doc)
		two := strings.Join(rungTexts(writeBackL5X(t, p), "P", "MainRoutine"), " ")
		if !strings.Contains(one, tail) || !strings.Contains(two, tail) {
			t.Errorf("%s: LIMIT lost\n first  %s\n second %s", name, one, two)
		}
	}
}

// The round-trip comparator accepts a named LIMIT as the one instruction.
func TestRoundTripComparatorKnowsLimit(t *testing.T) {
	for _, rung := range []string{
		"RUNG r (* @logix LIMIT " + pragma.LimitSig("pair", "1", "n", "10") + " *)\n    GE(n, 1) LE(n, 10) ( b )",
		"RUNG r (* @logix LIMIT " + pragma.LimitSig("branch", "lo", "n", "hi") + " *)\n    [ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) GE(n, lo) | GT(lo, hi) LE(n, hi) ] ( b )",
	} {
		src := "PROGRAM Main\nVAR_EXTERNAL\n  n : DINT;\n  lo : DINT;\n  hi : DINT;\n  b : BOOL;\nEND_VAR\nLD\n  " + rung + "\nEND_LD\nEND_PROGRAM\n"
		_, problems, err := writer.RoundTrip(src, writer.Options{Controller: "Mini"})
		if err != nil || len(problems) > 0 {
			t.Errorf("%s: %v %v", rung, err, problems)
		}
	}
}
