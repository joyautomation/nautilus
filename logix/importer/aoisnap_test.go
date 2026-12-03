package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

func aoiWith(r *l5x.Routine, outs ...string) *l5x.AddOnInstruction {
	r.Name = "Logic"
	a := &l5x.AddOnInstruction{Name: "Clock", Routines: []*l5x.Routine{r}}
	for _, o := range outs {
		a.Parameters = append(a.Parameters, l5x.Parameter{Name: o, DataType: "DINT", Usage: "Output"})
	}
	return a
}

func rll(rungs ...string) *l5x.Routine {
	r := &l5x.Routine{Type: "RLL"}
	for _, t := range rungs {
		r.Rungs = append(r.Rungs, l5x.Rung{Text: t})
	}
	return r
}

func fbdBody(sheet string) *l5x.Routine {
	return &l5x.Routine{Type: "FBD", Raw: []byte(`<FBDContent SheetSize="Letter"><Sheet Number="1">` + sheet + `</Sheet></FBDContent>`)}
}

func snapList(a *l5x.AddOnInstruction) string {
	var out []string
	for _, p := range a.Parameters {
		if snapshotOutputs(a)[strings.ToLower(p.Name)] {
			out = append(out, p.Name)
		}
	}
	return fmt.Sprint(out)
}

// An output is a snapshot only where the body writes it, whole, on every
// run before anything reads it; every other shape keeps its stored value.
func TestSnapshotOutputs(t *testing.T) {
	for _, c := range []struct {
		name string
		a    *l5x.AddOnInstruction
		want string
	}{
		{"ladder: a clock read on the rail, then MOVs",
			aoiWith(rll("GSV(WallClockTime,,LocalDateTime,DT[0])MOV(DT[0],Year)MOV(DT[1],Month);"), "Year", "Month"), "[Year Month]"},
		{"ladder: a clock read, one rung per output, MOVE spelt out",
			aoiWith(rll("GSV(WallClockTime,,LocalDateTime,DT[0]);", "MOVE(DT[0],YEAR);", "MOVE(DT[1],MONTH);", "EQ(MONTH,1)OTE(NewYear);"), "YEAR", "MONTH", "NewYear"), "[YEAR MONTH NewYear]"},
		{"ladder: an OTE writes every scan, true or false",
			aoiWith(rll("XIC(In)OTE(Run);"), "Run"), "[Run]"},
		{"ladder: a seal-in reads its coil first",
			aoiWith(rll("[XIC(Start),XIC(Run)]XIC(In)OTE(Run);"), "Run"), "[]"},
		{"ladder: a latch", aoiWith(rll("XIC(In)OTL(Held);", "XIC(Reset)OTU(Held);"), "Held"), "[]"},
		{"ladder: a MOV under a condition", aoiWith(rll("XIC(In)MOV(5,Count);"), "Count"), "[]"},
		{"ladder: a MOV in a branch", aoiWith(rll("[MOV(5,Count),MOV(6,Other)];"), "Count"), "[]"},
		{"ladder: read in an earlier rung", aoiWith(rll("XIC(In)MOV(Count,Other);", "MOV(5,Count);"), "Count"), "[]"},
		{"ladder: an ADD of itself", aoiWith(rll("ADD(Count,1,Count);"), "Count"), "[]"},
		{"ladder: a member write", aoiWith(rll("MOV(5,Count.0);"), "Count"), "[]"},
		{"ladder: a jump in the body", aoiWith(rll("JMP(Skip);", "MOV(5,Count);", "LBL(Skip);"), "Count"), "[]"},
		{"ladder: a condition in a branch ahead of the MOV", aoiWith(rll("[XIC(A),XIC(B)]MOV(5,Count);"), "Count"), "[]"},
		{"ladder: a CPT that reads itself", aoiWith(rll("CPT(Count,Count+1);"), "Count"), "[]"},
		{"ladder: never written", aoiWith(rll("XIC(In)OTE(Other);"), "Count"), "[]"},
		{"ST: a top-level assignment",
			aoiWith(&l5x.Routine{Type: "ST", Text: "(* clock *)\nGSV(WallClockTime, , LocalDateTime, DT[0]);\nYear := DT[0]; // the year\nMonth := DT[1] + 0;"}, "Year", "Month"), "[Year Month]"},
		{"ST: under IF", aoiWith(&l5x.Routine{Type: "ST", Text: "IF In THEN\n  Count := 5;\nEND_IF;"}, "Count"), "[]"},
		{"ST: a statement inside IF", aoiWith(&l5x.Routine{Type: "ST", Text: "IF In THEN Other := 1; Count := 5; END_IF;"}, "Count"), "[]"},
		{"ST: first named as a call's argument", aoiWith(&l5x.Routine{Type: "ST", Text: "Inner(Count := 1);\nCount := 5;"}, "Count"), "[]"},
		{"ST: a RETURN can end the run first", aoiWith(&l5x.Routine{Type: "ST", Text: "IF In THEN RETURN; END_IF;\nCount := 5;"}, "Count"), "[]"},
		{"ST: a TND can end the run first", aoiWith(&l5x.Routine{Type: "ST", Text: "IF In THEN TND(); END_IF;\nCount := 5;"}, "Count"), "[]"},
		{"ST: reads itself", aoiWith(&l5x.Routine{Type: "ST", Text: "Count := Count + 1;"}, "Count"), "[]"},
		{"ST: read before the write", aoiWith(&l5x.Routine{Type: "ST", Text: "Other := Count;\nCount := 5;"}, "Count"), "[]"},
		{"ST: after an IF that does not name it",
			aoiWith(&l5x.Routine{Type: "ST", Text: "IF In THEN Other := 1; END_IF;\nCount := 5;"}, "Count"), "[Count]"},
		{"ST: another tag's member of the same name", aoiWith(&l5x.Routine{Type: "ST", Text: "x.Count := 1;\nCount := 5;"}, "Count"), "[Count]"},
		{"ST: a block comment hides a read", aoiWith(&l5x.Routine{Type: "ST", Text: "/* Other := Count; */\nCount := 5;"}, "Count"), "[Count]"},
		{"FBD: an ORef, no IRef of it", aoiWith(fbdBody(`<IRef ID="1" X="0" Y="0" Operand="In"/><ORef ID="2" X="0" Y="0" Operand="Count"/><Wire FromID="1" ToID="2"/>`), "Count"), "[Count]"},
		{"FBD: an IRef reads it too", aoiWith(fbdBody(`<IRef ID="1" X="0" Y="0" Operand="Count"/><ORef ID="2" X="0" Y="0" Operand="Count"/><Wire FromID="1" ToID="2"/>`), "Count"), "[]"},
		{"FBD: never written", aoiWith(fbdBody(`<IRef ID="1" X="0" Y="0" Operand="In"/><ORef ID="2" X="0" Y="0" Operand="Other"/><Wire FromID="1" ToID="2"/>`), "Count"), "[]"},
		{"an alias output", func() *l5x.AddOnInstruction {
			a := aoiWith(rll("MOV(5,Count);"), "Count")
			a.Parameters[0].TagType = "Alias"
			return a
		}(), "[]"},
	} {
		if got := snapList(c.a); got != c.want {
			t.Errorf("%s: snapshots %s, want %s", c.name, got, c.want)
		}
	}
}

// The fixture's Scaler, called every scan from Line/Logic: Fault (an OTE,
// written every scan) leaves its stored value out; Value (written only
// when the span is good) keeps it. Called from a routine that may not run
// each scan (an event task), both keep it.
func TestFBDLeavesAnAOIOutputSnapshotOut(t *testing.T) {
	stored := func(doc string) string {
		return string(edit(t, doc,
			`<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="0.0"/>`, `<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="1.5"/>`,
			`<DataValueMember Name="Fault" DataType="BOOL" Value="0"/>`, `<DataValueMember Name="Fault" DataType="BOOL" Value="1"/>`))
	}
	decl := func(doc string) string {
		src := string(mustImport(t, []byte(doc)).Files["Line_Logic.fbd"])
		for _, l := range strings.Split(src, "\n") {
			if strings.Contains(l, "LevelScale : Scaler") {
				return strings.TrimSpace(strings.SplitN(l, ";", 2)[0])
			}
		}
		t.Fatalf("no LevelScale declaration:\n%s", src)
		return ""
	}
	doc := stored(string(fbdFixture(t)))
	if got := decl(doc); got != "LevelScale : Scaler := (Value := 1.5)" {
		t.Errorf("every scan: %q, want Value kept and Fault left out", got)
	}
	both := "LevelScale : Scaler := (Value := 1.5, Fault := TRUE)"
	for name, d := range map[string][]byte{
		// An event task runs the routine only now and then: between runs
		// the outputs hold.
		"event task": edit(t, doc, `<Task Name="MainTask" Type="CONTINUOUS"`, `<Task Name="MainTask" Type="EVENT"`),
		// Logic is then a routine the ladder main may call under a
		// condition (its JSRs are not imported).
		"not the main routine, no dispatcher": edit(t, doc, `MainRoutineName="Main"`, `MainRoutineName="Ladder"`),
		// MUL reads Fault through a feedback wire, ahead of the call.
		"read through a feedback wire": edit(t, doc, `<Wire FromID="3" ToID="21" ToParam="SourceB"/>`, `<FeedbackWire FromID="30" FromParam="Fault" ToID="21" ToParam="SourceB"/>`),
	} {
		if got := decl(string(d)); got != both {
			t.Errorf("%s: %q, want both kept", name, got)
		}
	}
	// A wired EnableIn (a call that may not run) is refused by name, so
	// its stored values are never judged a snapshot.
	enable := edit(t, doc, `<IRef ID="7" X="60" Y="170" Operand="100.0" HideDesc="false"/>`,
		`<IRef ID="7" X="60" Y="170" Operand="100.0" HideDesc="false"/>`+"\n"+`<IRef ID="8" X="60" Y="60" Operand="Permit" HideDesc="false"/>`,
		`<Wire FromID="0" ToID="30" ToParam="Raw"/>`, `<Wire FromID="0" ToID="30" ToParam="Raw"/>`+"\n"+`<Wire FromID="8" ToID="30" ToParam="EnableIn"/>`)
	if r := lineLogic(t, mustImport(t, enable)); r.Complete || !strings.Contains(strings.Join(r.Reasons, "; "), "Scaler LevelScale: pin EnableIn has no nautilus form") {
		t.Errorf("a wired EnableIn: complete %v, reasons %v", r.Complete, r.Reasons)
	}
}
