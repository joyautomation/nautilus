package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// A counter's reset comes back as R := on its CTU from the writer's own
// form, <cond>CLR(k.ACC)OTU(k.DN) on the rung right after the CTU, and
// from a RES there, which also gets (* @logix reset: RES *) on the
// counter's declaration and one note per routine naming the counters:
// the writer writes each back as it was. Any other spelling of the
// reset is not folded.
func TestCounterResetForms(t *testing.T) {
	for _, c := range []struct {
		name   string
		tags   []string // added to pulseTags; the program only
		rungs  []string
		ladder string // a line of the import
		mark   string // the counters the note names; "" no pragma, no note
	}{
		{"the writer's reset", nil, []string{"XIC(a)CTU(k,?,?);", "XIC(b)CLR(k.ACC)OTU(k.DN);", "XIC(k.DN)OTE(y);"}, "a k:CTU(PV := 5, R := b, Q => y)", ""},
		{"a RES", nil, []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)XIC(c)OTE(y);"}, "a k:CTU(PV := 5, R := b) c ( y )", "k"},
		{"two counters of one array, each with a RES", []string{"ks:COUNTER[2]"},
			[]string{"XIC(a)CTU(ks[0],?,?);", "XIC(b)RES(ks[0]);", "XIC(c)CTU(ks[1],?,?);", "XIC(x)RES(ks[1]);"}, "c ks[1]:CTU(PV := 0, R := x)", "ks"},
		{"two counts, each with the writer's reset", nil,
			[]string{"XIC(a)CTU(k,?,?);", "XIC(b)CLR(k.ACC)OTU(k.DN);", "XIC(c)CTU(k,?,?);", "XIC(x)CLR(k.ACC)OTU(k.DN);"}, "c k:CTU(PV := 5, R := x)", ""},
		{"two counts, each with a RES", nil,
			[]string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(c)CTU(k,?,?);", "XIC(x)RES(k);"}, "c k:CTU(PV := 5, R := x)", "k"},
		{"a counter of the controller's", []string{"kr:COUNTER=5"},
			[]string{"XIC(a)CTU(kr,?,?);", "XIC(b)RES(kr);"}, "a kr:CTU(PV := 5, R := b)", "kr"},
	} {
		for _, pl := range pulsePlaces {
			if c.tags != nil && pl.name != "program" {
				continue
			}
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				doc := pl.doc(c.rungs...)
				if c.tags != nil {
					doc = miniL5X(append(append([]string{}, pulseTags...), c.tags...), c.rungs...)
				}
				p := mustImport(t, doc)
				src := string(p.Files[pl.file])
				if !strings.Contains(src, "    "+c.ladder+"\n") || strings.Contains(src, "NOT deployable") {
					t.Fatalf("want the line %s, complete:\n%s", c.ladder, src)
				}
				var notes []string
				for _, n := range p.Notes {
					if n.Reason == "reset-res" {
						notes = append(notes, n.Text)
					}
				}
				if c.mark == "" {
					if strings.Contains(src, "reset: RES") || len(notes) > 0 {
						t.Errorf("want no pragma and no note: %v\n%s", notes, src)
					}
				} else {
					decl := "(* @logix reset: RES *)\n    " + c.mark + " "
					if strings.Count(src, "reset: RES") != 1 || !strings.Contains(src, decl) {
						t.Errorf("want one pragma on %s:\n%s", c.mark, src)
					}
					if len(notes) != 1 || !strings.HasPrefix(notes[0], "counters "+c.mark+": ") || !strings.Contains(notes[0], "on the controller an input still on at the reset counts once more, and in nautilus it does not") {
						t.Errorf("want one note on %s: %q", c.mark, notes)
					}
				}
				if _, back, _ := pl.back(t, p); strings.Join(back, "|") != strings.Join(c.rungs, "|") {
					t.Errorf("written back\n  %s\nwant\n  %s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "))
				}
			})
		}
	}
}

// Only the writer's exact form folds, and only on a counter: another bit,
// another order or a branch stays a rung of its own (logic on the
// counter's members, or not carried), and so does the form ahead of a TON
// (a TONR resets with RES). The fold passes them by itself, not the
// self-check after it.
func TestCounterResetOtherFormsStay(t *testing.T) {
	for _, rungs := range [][]string{
		{"XIC(a)CTU(k,?,?);", "XIC(b)CLR(k.ACC)OTU(k.OV);"},
		{"XIC(a)CTU(k,?,?);", "XIC(b)OTU(k.DN)CLR(k.ACC);"},
		{"XIC(a)CTU(k,?,?);", "XIC(b)CLR(k.ACC)OTU(k.CU)OTU(k.DN);"},
		{"XIC(a)CTU(k,?,?);", "XIC(b)[CLR(k.ACC) ,OTU(k.DN) ];"},
		{"XIC(a)CTU(k,?,?);", "XIC(b)CLR(k.PRE)OTU(k.DN);"},
		{"XIC(b)CLR(t.ACC)OTU(t.DN);", "XIC(a)TON(t,?,?);"},
	} {
		t.Run(rungs[1], func(t *testing.T) {
			p := mustImport(t, miniL5X(pulseTags, rungs...))
			if src := string(p.Files["Main.ld"]); strings.Contains(src, "R := b") || strings.Contains(src, "Reset := b") || strings.Contains(src, "self-check") {
				t.Errorf("folded:\n%s", src)
			}
		})
	}
}

// A RES on a program counter whose declaration already has a pragma: the
// mark joins it, and the writer keeps both.
func TestCounterResetBesideAPragma(t *testing.T) {
	var b strings.Builder
	for i, r := range []string{"XIC(A)CTU(K,?,?);", "XIC(B)RES(K);", "XIC(K.DN)OTE(Y);"} {
		b.WriteString(fmt.Sprintf(`<Rung Number="%d" Type="N"><Text><![CDATA[%s]]></Text></Rung>`, i, r))
	}
	doc := strings.Replace(enoDoc, "@LOGIC@", enoRLL, 1)
	doc = strings.Replace(doc, "@MAIN@", `<Routine Name="Main" Type="RLL"><RLLContent>`+b.String()+`</RLLContent></Routine>`, 1)
	doc = strings.Replace(doc, `<Tag Name="Inst" `, `<Tag Name="K" TagType="Base" DataType="COUNTER" Constant="false" ExternalAccess="Read Only"/>
<Tag Name="B" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Inst" `, 1)
	p := mustImport(t, []byte(doc))
	src := string(p.Files["Fill.ld"])
	if !strings.Contains(src, `(* @logix external-access: "Read Only", reset: RES *)`+"\n    K ") {
		t.Fatalf("want both attributes on K:\n%s", src)
	}
	out, diags, err := writer.Write(src, writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if s := string(out); !strings.Contains(s, "XIC(B)RES(K);") || !strings.Contains(s, `<Tag Name="K" TagType="Base" DataType="COUNTER" Constant="false" ExternalAccess="Read Only">`) {
		t.Errorf("want RES and K Read Only:\n%s", s)
	}
}

// The writer's form that does not fold is the logic it was, never
// refused: complete and written back the same. So is one beside a RES of
// its declaration that folds (one declaration, one form: the RES keeps
// its mark).
func TestCounterResetPairStaysLogic(t *testing.T) {
	for _, c := range []struct {
		name  string
		tags  []string // added to pulseTags; the program only
		rungs []string
		fold  string // the RES fold's line, or ""
	}{
		{"after a continuation", nil, []string{"XIC(a)CTU(k,?,?);", "XIC(k.DN)OTE(y);", "XIC(b)CLR(k.ACC)OTU(k.DN);"}, ""},
		{"a second pair", nil, []string{"XIC(a)CTU(k,?,?);", "XIC(b)CLR(k.ACC)OTU(k.DN);", "XIC(c)CLR(k.ACC)OTU(k.DN);"}, ""},
		{"on its own done bit", nil, []string{"XIC(a)CTU(k,?,?);", "XIC(k.DN)CLR(k.ACC)OTU(k.DN);"}, ""},
		{"beside a RES of the counter", nil, []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(c)CLR(k.ACC)OTU(k.DN);"}, "a k:CTU(PV := 5, R := b)"},
		{"beside a RES of the array, after it", []string{"ks:COUNTER[2]"},
			[]string{"XIC(a)CTU(ks[0],?,?);", "XIC(b)RES(ks[0]);", "XIC(c)CTU(ks[1],?,?);", "XIC(x)CLR(ks[1].ACC)OTU(ks[1].DN);"}, "a ks[0]:CTU(PV := 0, R := b)"},
		{"beside a RES of the array, ahead of it", []string{"ks:COUNTER[2]"},
			[]string{"XIC(c)CTU(ks[1],?,?);", "XIC(x)CLR(ks[1].ACC)OTU(ks[1].DN);", "XIC(a)CTU(ks[0],?,?);", "XIC(b)RES(ks[0]);"}, "a ks[0]:CTU(PV := 0, R := b)"},
	} {
		for _, pl := range pulsePlaces {
			if c.tags != nil && pl.name != "program" {
				continue
			}
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				doc := pl.doc(c.rungs...)
				if c.tags != nil {
					doc = miniL5X(append(append([]string{}, pulseTags...), c.tags...), c.rungs...)
				}
				p := mustImport(t, doc)
				src := string(p.Files[pl.file])
				if strings.Contains(src, "NOT deployable") || strings.Contains(src, "R := x") || strings.Contains(src, "R := c") ||
					c.fold != "" && (!strings.Contains(src, "    "+c.fold+"\n") || strings.Count(src, "reset: RES") != 1) {
					t.Fatalf("want the pair as logic, complete (and %q):\n%s", c.fold, src)
				}
				if _, back, _ := pl.back(t, p); strings.Join(back, "|") != strings.Join(c.rungs, "|") {
					t.Errorf("written back\n  %s\nwant\n  %s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "))
				}
			})
		}
	}
}

// A RES of a counter an Add-On Instruction gets as an InOut parameter is
// not folded, and no note names it: a parameter takes no @logix reset:
// RES (the CTU on it does not come back from the writer either).
func TestCounterResetOfAParameter(t *testing.T) {
	doc := string(pulseAOI("XIC(a)CTU(kp,?,?);", "XIC(b)RES(kp);"))
	doc = strings.Replace(doc, "</Parameters>", `<Parameter Name="kp" TagType="Base" DataType="COUNTER" Usage="InOut" Required="true" Visible="true" Constant="false"/>
</Parameters>`, 1)
	doc = strings.Replace(doc, "Pulser(p1,i1,i1,i1);", "Pulser(p1,i1,i1,i1,kc);", 1)
	doc = strings.Replace(doc, `<Tag Name="i1" `, `<Tag Name="kc" TagType="Base" DataType="COUNTER" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="i1" `, 1)
	p := mustImport(t, []byte(doc))
	src := string(p.Files["lib/Pulser.ld"])
	if !strings.Contains(src, "XIC(b)RES(kp);") || strings.Contains(src, "R := b") || strings.Contains(src, "reset: RES") {
		t.Errorf("want the RES not folded:\n%s", src)
	}
	for _, n := range p.Notes {
		if n.Reason == "reset-res" {
			t.Errorf("want no note: %s", n.Text)
		}
	}
}
