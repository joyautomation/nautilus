package importer

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// orderTrip imports rungs as routine Main of program Fill, with counter K
// (PRE 3), timer T1 (PRE 1000), DINT i and BOOL B beside the export's own
// tags, and gives the ladder it becomes and, when the writer takes it, the
// rungs written back.
func orderTrip(t *testing.T, rungs ...string) (program string, back []string) {
	t.Helper()
	return orderTripPRE(t, "3", rungs...)
}

// orderTripPRE is orderTrip with the PRE counter K's data holds.
func orderTripPRE(t *testing.T, kpre string, rungs ...string) (program string, back []string) {
	t.Helper()
	var b strings.Builder
	for i, r := range rungs {
		b.WriteString(fmt.Sprintf(`<Rung Number="%d" Type="N"><Text><![CDATA[%s]]></Text></Rung>`, i, r))
	}
	doc := strings.Replace(enoDoc, "@LOGIC@", enoRLL, 1)
	doc = strings.Replace(doc, "@MAIN@", `<Routine Name="Main" Type="RLL"><RLLContent>`+b.String()+`</RLLContent></Routine>`, 1)
	doc = strings.Replace(doc, `<Tag Name="Inst" `, `<Tag Name="K" TagType="Base" DataType="COUNTER" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="COUNTER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="`+kpre+`"/></Structure></Data></Tag>
<Tag Name="T1" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="1000"/></Structure></Data></Tag>
<Tag Name="i" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="B" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Inst" `, 1)
	p := mustImport(t, []byte(doc))
	program = string(p.Files["Fill.ld"])
	out, diags, err := writer.Write(program, writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		return program, nil
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		back = append(back, strings.TrimSpace(rg.Text))
	}
	return program, back
}

// A reset or a preset rung the controller runs before a read that nautilus
// would make ahead of it is not folded into the block's pin: a counter's
// reset on its own done bit (R would read it a scan later), a resettable
// timer read ahead of its TON after its reset rung, and a preset read
// ahead of its block after its MOVE. The preset becomes the variable it
// is, so the routine stays complete and is written back the same; a reset
// is said, with what the user can do, and the routine is not complete.
func TestResetOrderNotFolded(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		want  []string // in the ladder
		back  bool     // written back the same
		split bool     // complete, but written back as other rungs that do the same
	}{
		{"a counter reset by its own done bit", []string{"XIC(A)CTU(K,?,?);", "XIC(K.DN)RES(K);"},
			[]string{"A K:CTU(PV := 3)\n", "not imported (RES: the reset of counter K reads K.DN after CTU(K,?,?) writes it, where nautilus's R pin would read it at the CTU, before the count: the controller resets in the scan that writes it, nautilus a scan later; bind R := on the CTU by hand where a reset one scan later is right"}, false, false},
		{"a counter reset after its continuation", []string{"XIC(A)CTU(K,?,?);", "XIC(K.DN)OTE(Y);", "XIC(K.DN)RES(K);"},
			[]string{"A K:CTU(PV := 3) ( Y )\n", "the reset of counter K is not on the rung right after its CTU on rung 0"}, false, false},
		{"a resettable timer read ahead of its TON", []string{"XIC(X)RES(T1);", "XIO(T1.DN)TON(T1,?,?)XIC(T1.DN)OTE(Y);"},
			[]string{"/T1.Q T1:TON(PT := T#1S) ( Y )", "not imported (RES: the rungs that run timer T1 read it ahead of its TON, after this reset, where nautilus's Reset pin would reset it at the TON, after that read; give that read a tag set on a rung before this reset, here or by hand in nautilus"}, false, false},
		{"a timer's preset read ahead of it", []string{"MOVE(i,T1.PRE);", "XIC(A)GT(T1.PRE,2)TON(T1,?,?);"},
			[]string{"{ T1_PRE := i }", "A GT(T1_PRE, 2) T1:TON(PT := TO_TIME(T1_PRE))"}, true, false},
		{"a counter's preset read ahead of it", []string{"MOVE(i,K.PRE);", "GT(K.PRE,2)CTU(K,?,?);", "XIC(K.DN)OTE(Y);"},
			[]string{"{ K_PRE := i }", "GT(K_PRE, 2) K:CTU(PV := K_PRE) ( Y )"}, true, false},
		// still folded
		{"a counter reset by another bit", []string{"XIC(A)CTU(K,?,?);", "XIC(B)RES(K);"}, []string{"A K:CTU(PV := 3, R := B)\n"}, true, false},
		{"a counter reset by a bit its rung writes ahead of it", []string{"XIC(A)OTE(B)CTU(K,?,?);", "XIC(B)RES(K);"}, []string{"K:CTU(PV := 3, R := B)"}, false, true},
		{"a resettable timer read behind its TON", []string{"XIC(X)RES(T1);", "XIC(A)TON(T1,?,?)XIC(T1.DN)OTE(Y);"}, []string{"A T1:TONR(PT := T#1S, Reset := X) ( Y )"}, true, false},
		// K's own PRE is 3: the MOVE stays a rung that writes the preset variable (movepre-leftovers)
		{"a preset read behind its block, K with a PRE of 3", []string{"MOVE(i,K.PRE);", "XIC(A)CTU(K,?,?);", "XIC(K.DN)GT(K.PRE,2)OTE(Y);"}, []string{"{ K_PRE := i }", "A K:CTU(PV := K_PRE) GT(K_PRE, 2) ( Y )"}, true, false},
	} {
		program, back := orderTrip(t, c.rungs...)
		for _, w := range c.want {
			if !strings.Contains(program, w) {
				t.Errorf("%s: want %q in\n%s", c.name, w, program)
			}
		}
		if got := slices.Equal(back, c.rungs); got != c.back {
			t.Errorf("%s: written back the same: %v, want %v (%v)", c.name, got, c.back, back)
		}
		if notDeployable := strings.Contains(program, "NOT deployable"); notDeployable == (c.back || c.split) {
			t.Errorf("%s: NOT deployable is %v, want %v", c.name, notDeployable, !notDeployable)
		}
	}
}

// With K's own PRE at 0 a MOVE onto it still folds into the call when the
// rung reads the preset only behind the block.
func TestResetOrderPresetFoldsAtPREZero(t *testing.T) {
	rungs := []string{"MOVE(i,K.PRE);", "XIC(A)CTU(K,?,?);", "XIC(K.DN)GT(K.PRE,2)OTE(Y);"}
	program, back := orderTripPRE(t, "0", rungs...)
	if !strings.Contains(program, "A K:CTU(PV := i) GT(K.PV, 2) ( Y )") || strings.Contains(program, "NOT deployable") {
		t.Errorf("want the MOVE folded\n%s", program)
	}
	if !slices.Equal(back, rungs) {
		t.Errorf("written back as %v, want %v", back, rungs)
	}
}

// A counter's RES on its own done bit is said, not folded, in an Add-On
// Instruction's ladder (this rule's reason) and for a counter array element
// (the older "away from its counter's rung" reason): the lost reset is named,
// the routine is not complete, and the write-back is refused.
func TestResetOrderNotFoldedArrayAndAOI(t *testing.T) {
	why := "the reset of counter %s reads %s after CTU(%s,?,?) writes it"
	rungs := []string{"XIC(a)CTU(ks[1],?,?);", "XIC(ks[1].DN)RES(ks[1]);"}
	p := mustImport(t, miniL5X([]string{"a:BOOL", "ks:COUNTER[4]"}, rungs...))
	src := string(p.Files["Main.ld"])
	// an array element is not found as the block of its rung, so the older reason says it
	if !strings.Contains(src, "not imported (RES: ") || !strings.Contains(src, "XIC(ks[1].DN)RES(ks[1]);") || !strings.Contains(src, "NOT deployable") {
		t.Errorf("array element: the lost reset is not said\n%s", src)
	}
	if _, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err == nil && len(diags) == 0 {
		t.Errorf("array element: write-back is not refused\n%s", src)
	}
	aoi := mustImport(t, pulseAOI("XIC(a)CTU(k,?,?);", "XIC(k.DN)RES(k);"))
	src = string(aoi.Files["lib/Pulser.ld"])
	if !strings.Contains(src, "not imported (RES: "+fmt.Sprintf(why, "k", "k.DN", "k")) || !strings.Contains(src, "NOT deployable") {
		t.Errorf("Add-On Instruction: the lost reset is not said\n%s", src)
	}
}
