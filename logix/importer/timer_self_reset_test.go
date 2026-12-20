package importer

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A TON followed by the RES of its own done bit (the self-resetting timer)
// folds into a TONR with Reset := t.Q, and the pragma @logix reset: after
// keeps the RES right after the TON on the way back. Anything the
// controller and nautilus would read differently stays a comment, with the
// reason.

// timerDoc is a program with a program-scoped timer t (preset 1 s), a
// second routine with the rungs other (none: one routine), and the pulse
// tags.
func timerDoc(other []string, rungs ...string) []byte {
	var tags []string
	for _, tg := range pulseTags {
		if !strings.HasPrefix(tg, "t:") {
			tags = append(tags, tg)
		}
	}
	doc := string(miniL5X(tags, rungs...))
	t := `<Tags><Tag Name="t" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="1000"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/></Structure></Data></Tag></Tags>`
	doc = strings.Replace(doc, "<Tags/>\n<Routines>", t+"\n<Routines>", 1)
	if len(other) > 0 {
		var b strings.Builder
		b.WriteString("<Routine Name=\"Other\" Type=\"RLL\">\n<RLLContent>\n")
		for i, r := range other {
			fmt.Fprintf(&b, "<Rung Number=\"%d\" Type=\"N\">\n<Text>\n<![CDATA[%s]]>\n</Text>\n</Rung>\n", i, r)
		}
		b.WriteString("</RLLContent>\n</Routine>\n")
		doc = strings.Replace(doc, "</Routines>\n</Program>", b.String()+"</Routines>\n</Program>", 1)
	}
	return []byte(doc)
}

func TestSelfResettingTimerFoldsAndComesBack(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		line  string
	}{
		{"bare", []string{"XIC(a)TON(t,?,?);", "XIC(t.DN)RES(t);"}, "a t:TONR(PT := T#1S, Reset := t.Q)"},
		{"a reader between", []string{"XIC(a)TON(t,?,?)XIC(t.DN)OTE(y);", "XIC(t.DN)RES(t);"}, "a t:TONR(PT := T#1S, Reset := t.Q) ( y )"},
		{"more rungs around it", []string{"XIC(b)OTE(x);", "XIC(a)TON(t,?,?);", "XIC(t.DN)RES(t);", "XIC(c)OTE(z);"}, "a t:TONR(PT := T#1S, Reset := t.Q)"},
	} {
		t.Run(c.name+"/program", func(t *testing.T) {
			p := mustImport(t, timerDoc(nil, c.rungs...))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "    "+c.line+"\n") || !strings.Contains(src, "@logix reset: after") || strings.Contains(src, "NOT deployable") {
				t.Fatalf("want %s with the mark, complete:\n%s", c.line, src)
			}
			noted := false
			for _, n := range p.Notes {
				noted = noted || n.Reason == "reset-after" && strings.Contains(n.Text, "timers t:")
			}
			if !noted {
				t.Errorf("no reset-after note: %v", p.Notes)
			}
			if _, back, _ := pulsePlaces[0].back(t, p); !slices.Equal(back, c.rungs) {
				t.Errorf("written back\n  %s\nwant\n  %s\n%s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "), src)
			}
			// Without the mark the writer puts the RES ahead of the TON, as before.
			bare := strings.ReplaceAll(src, "(* @logix reset: after *)", "")
			doc, diags, err := writer.Write(bare, writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write without the mark: %v %v\n%s", err, diags, bare)
			}
			f, _ := l5x.Parse(doc)
			var got []string
			for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
				got = append(got, strings.TrimSpace(rg.Text))
			}
			if i := slices.Index(got, "XIC(t.DN)RES(t);"); i < 0 || !strings.HasPrefix(got[i+1], "XIC(a)TON(t,?,?)") {
				t.Errorf("without the mark the RES goes ahead of the TON: %v", got)
			}
		})
		t.Run(c.name+"/aoi", func(t *testing.T) {
			p := mustImport(t, pulsePlaces[1].doc(c.rungs...))
			src := string(p.Files["lib/Pulser.ld"])
			if !strings.Contains(src, "    "+c.line+"\n") || !strings.Contains(src, "@logix reset: after") {
				t.Fatalf("want %s with the mark:\n%s", c.line, src)
			}
			if _, back, _ := pulsePlaces[1].back(t, p); !slices.Equal(back, c.rungs) {
				t.Errorf("written back\n  %s\nwant\n  %s\n%s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "), src)
			}
		})
	}
}

// Every other RES after a TON stays a comment with its reason, and the TON
// a plain TON: only the timer's own done bit, alone on its rung, read
// nowhere but between the TON and the RES, and written by nothing else.
func TestSelfResetRefusals(t *testing.T) {
	const res = "XIC(t.DN)RES(t);"
	const ton = "XIC(a)TON(t,?,?);"
	for _, c := range []struct {
		name  string
		rungs []string
		other []string
		extra string // spliced before </Program>... (a protected routine)
		why   string
	}{
		{"another bit", []string{ton, "XIC(b)RES(t);"}, nil, "", "comes after its TON"},
		{"another timer's done bit", []string{ton, "XIC(t2.DN)RES(t);"}, nil, "", "comes after its TON"},
		{"own bit and another", []string{ton, "XIC(t.DN)XIC(b)RES(t);"}, nil, "", "comes after its TON"},
		{"own bit, inverted", []string{ton, "XIO(t.DN)RES(t);"}, nil, "", "comes after its TON"},
		{"in a branch leg", []string{ton, "[XIC(t.DN) ,XIC(b) ]RES(t);"}, nil, "", "comes after its TON"},
		{"its TT bit", []string{ton, "XIC(t.TT)RES(t);"}, nil, "", "not on its own rung"},
		{"a reader after the reset", []string{ton, res, "XIC(t.DN)OTE(y);"}, nil, "", "a rung other than the TON's and its reset reads timer t"},
		{"a reader of its time after the reset", []string{ton, res, "MOVE(t.ACC,n);"}, nil, "", "a rung other than the TON's and its reset reads timer t"},
		{"a reader ahead of the TON", []string{"XIC(t.DN)OTE(y);", ton, res}, nil, "", "a rung other than the TON's and its reset reads timer t"},
		{"a reader ahead of the TON on its rung", []string{"XIC(t.DN)XIC(a)TON(t,?,?);", res}, nil, "", "ahead of its TON"},
		{"a MOVE after the TON on its rung", []string{"XIC(a)TON(t,?,?)MOVE(t.ACC,n);", res}, nil, "", "more than a read after it"},
		{"another writer of its done bit", []string{ton, res, "XIC(b)OTU(t.DN);"}, nil, "", "a rung other than the TON's and its reset reads timer t"},
		{"a MOVE onto its time", []string{"XIC(b)MOVE(0,t.ACC);", ton, res}, nil, "", "a rung other than the TON's and its reset reads timer t"},
		{"a rung between the TON and the reset", []string{ton, "XIC(c)OTE(x);", res}, nil, "", "right after its TON"},
		{"two resets", []string{"XIC(b)RES(t);", ton, res}, nil, "", "2 RES on t"},
		{"another routine reads it", []string{ton, res}, []string{"XIC(t.DN)OTE(y);"}, "", "other routines also use"},
		{"a source-protected routine", []string{ton, res}, nil, `<EncodedData EncodedType="Routine" Name="Hid" Type="RLL" EncryptionConfig="1">AAAA</EncodedData>`, "source-protected routine Main/Hid may name timer t"},
		{"an element of an array", []string{"XIC(a)TON(ts[1],?,?);", "XIC(ts[1].DN)RES(ts[1]);"}, nil, "", "array"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := string(timerDoc(c.other, c.rungs...))
			if c.extra != "" {
				doc = strings.Replace(doc, "</Routines>\n</Program>", c.extra+"\n</Routines>\n</Program>", 1)
			}
			p := mustImport(t, []byte(doc))
			src := string(p.Files["Main.ld"])
			found := false
			for _, n := range p.Notes {
				found = found || (n.Reason == "RES" || n.Reason == "shared-instance") && !n.Kept && strings.Contains(n.Why, c.why)
			}
			if !found || p.Complete == p.Routines || strings.Contains(src, "reset: after") || strings.Contains(src, "TONR(") && !strings.Contains(c.name, "two resets") {
				t.Errorf("want the RES a comment for %q, not folded:\n%v\n%s", c.why, p.Notes, src)
			}
		})
	}
}

// A controller-scoped timer is read by every program: another program that
// names it, or a source-protected one, keeps the RES a comment.
func TestSelfResetOfAControllerTimerNeedsNoOtherReader(t *testing.T) {
	rungs := []string{"XIC(a)TON(t,?,?);", "XIC(t.DN)RES(t);"}
	other := `<Program Name="Other" TestEdits="false" MainRoutineName="R" Disabled="false" UseAsFolder="false"><Tags/><Routines><Routine Name="R" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(t.DN)OTE(y);]]></Text></Rung></RLLContent></Routine></Routines></Program>`
	for _, c := range []struct{ name, extra, why string }{
		{"alone", "", ""},
		{"another program", other, "names timer t too"},
		{"a protected program", `<EncodedData EncodedType="Program" Name="Prot" EncryptionConfig="1">AAAA</EncodedData>`, "source-protected program Prot may name timer t"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.Replace(string(miniL5X(pulseTags, rungs...)), "</Programs>", c.extra+"</Programs>", 1)
			p := mustImport(t, []byte(doc))
			src := string(p.Files["Main.ld"])
			if c.why == "" {
				if !strings.Contains(src, "Reset := t.Q") || !strings.Contains(src, "reset: after") {
					t.Errorf("want it folded:\n%s", src)
				}
				return
			}
			found := false
			for _, n := range p.Notes {
				found = found || n.Reason == "RES" && strings.Contains(n.Why, c.why)
			}
			if !found || strings.Contains(src, "reset: after") {
				t.Errorf("want the RES kept for %q:\n%v\n%s", c.why, p.Notes, src)
			}
		})
	}
}

// A MESSAGE names the timer by its LocalElement: a write sets it, a read
// sends it (also from a rung nobody sees here), so the RES stays a comment
// whatever the message's type: "a MESSAGE may name timer t".
func TestSelfResetStopsAtAMessageNamingTheTimer(t *testing.T) {
	rungs := []string{"XIC(a)TON(t,?,?);", "XIC(t.DN)RES(t);"}
	for _, c := range []struct{ name, msg string }{
		{"a write", "msg1|CIP Data Table Write|rem|t|1, 0|"},
		{"a read", "msg1|CIP Data Table Read|rem|t|1, 0|"},
		{"a generic reply", "msg1|CIP Generic|rem||1, 0| DestinationTag=\"t.ACC\""},
		{"a generic request", "msg1|CIP Generic|rem||1, 0| SourceTag=\"t.PRE\""},
		{"a member", "msg1|CIP Data Table Read|rem|t.PRE|1, 0|"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, msgL5X(pulseTags, []string{c.msg}, rungs...))
			src := string(p.Files["Main.ld"])
			found := false
			for _, n := range p.Notes {
				found = found || n.Reason == "RES" && strings.Contains(n.Why, "may name timer t")
			}
			if !found || strings.Contains(src, "reset: after") {
				t.Errorf("want the RES kept, a message may name timer t:\n%v\n%s", p.Notes, src)
			}
		})
	}
	// Another tag's message leaves it folded.
	p := mustImport(t, msgL5X(pulseTags, []string{"msg1|CIP Data Table Write|rem|n|1, 0|"}, rungs...))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "reset: after") {
		t.Errorf("want it folded beside a message of another tag:\n%s", src)
	}
}

// An alias of the timer, or of its done bit, is the timer: a reader through
// it keeps the RES a comment.
func TestSelfResetCountsAliases(t *testing.T) {
	for _, c := range []struct{ name, alias, rung string }{
		{"an alias of the timer", "t", "XIC(al.DN)OTE(y);"},
		{"a bit alias of its done bit", "t.DN", "XIC(al)OTE(y);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := string(timerDoc(nil, "XIC(a)TON(t,?,?);", "XIC(t.DN)RES(t);", c.rung))
			dt := "BOOL"
			if c.alias == "t" {
				dt = "TIMER"
			}
			al := `<Tag Name="al" TagType="Alias" DataType="` + dt + `" AliasFor="` + c.alias + `" ExternalAccess="Read/Write"/>`
			doc = strings.Replace(doc, "<Tags><Tag Name=\"t\"", "<Tags>"+al+"<Tag Name=\"t\"", 1)
			p := mustImport(t, []byte(doc))
			if src := string(p.Files["Main.ld"]); strings.Contains(src, "reset: after") {
				t.Errorf("want the RES kept, the alias reads the timer:\n%v\n%s", p.Notes, src)
			}
		})
	}
}
