package diff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// timerDec is a Decorated TIMER (Structure or StructureMember) with its
// values.
func timerDec(elem, name string, pre, acc, en, tt, dn int) string {
	n := ""
	if name != "" {
		n = ` Name="` + name + `"`
	}
	return fmt.Sprintf(`<%s%s DataType="TIMER">`+
		`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`+
		`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="%d"/>`+
		`<DataValueMember Name="EN" DataType="BOOL" Value="%d"/>`+
		`<DataValueMember Name="TT" DataType="BOOL" Value="%d"/>`+
		`<DataValueMember Name="DN" DataType="BOOL" Value="%d"/>`+
		`</%s>`, elem, n, pre, acc, en, tt, dn, elem)
}

// counterDec is a Decorated COUNTER.
func counterDec(pre, acc, cu, dn int) string {
	return fmt.Sprintf(`<Structure DataType="COUNTER">`+
		`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`+
		`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="%d"/>`+
		`<DataValueMember Name="CU" DataType="BOOL" Value="%d"/>`+
		`<DataValueMember Name="CD" DataType="BOOL" Value="0"/>`+
		`<DataValueMember Name="DN" DataType="BOOL" Value="%d"/>`+
		`<DataValueMember Name="OV" DataType="BOOL" Value="0"/>`+
		`<DataValueMember Name="UN" DataType="BOOL" Value="0"/>`+
		`</Structure>`, pre, acc, cu, dn)
}

// dataTag is a tag of type dt (dims "" for a scalar) with L5K and
// Decorated data, as an export carries both.
func dataTag(name, dt, dims, l5k, dec string) string {
	d := ""
	if dims != "" {
		d = ` Dimensions="` + dims + `"`
	}
	return `<Tag Name="` + name + `" TagType="Base" DataType="` + dt + `"` + d + ` Constant="false" ExternalAccess="Read/Write">` +
		`<Data Format="L5K"><![CDATA[` + l5k + `]]></Data>` +
		`<Data Format="Decorated">` + dec + `</Data></Tag>`
}

// The words a controller's TIMER holds after it ran: EN, TT and DN in
// bits 31 to 29, and internal timing state in bits 0 to 28 (a measured
// pair: one controller's upload and the writer's word for the same tag).
const (
	runWord  = -1069702864 // EN, TT and timing state
	sentWord = -1073741824 // EN and TT alone
	doneWord = 536870912   // DN alone
)

// A TIMER that differs from the project only in its timing state (the
// control word's bits 0 to 28) is SAME. EN, TT and DN are compared, in
// either form, and so are PRE and ACC; a COUNTER's control word and a
// DINT[3] whose first element differs the same way are compared too. A
// control word that is not a 32-bit decimal is compared as it is.
func TestTimerScanStateIsMasked(t *testing.T) {
	cases := []struct {
		name     string
		up, pr   string
		want     Verdict
		dt, dims string
	}{
		{"timing state only (bits 0-28)", dataTag("T", "TIMER", "", fmt.Sprintf("[%d,60000,58000]", runWord), timerDec("Structure", "", 60000, 58000, 1, 1, 0)),
			dataTag("T", "TIMER", "", fmt.Sprintf("[%d,60000,58000]", sentWord), timerDec("Structure", "", 60000, 58000, 1, 1, 0)), Same, "", ""},
		{"DN differs in both forms", dataTag("T", "TIMER", "", fmt.Sprintf("[%d,5000,5000]", doneWord), timerDec("Structure", "", 5000, 5000, 0, 0, 1)),
			dataTag("T", "TIMER", "", "[0,5000,5000]", timerDec("Structure", "", 5000, 5000, 0, 0, 0)), Changed, "", ""},
		{"DN differs in the L5K only", dataTag("T", "TIMER", "", fmt.Sprintf("[%d,5000,5000]", doneWord), timerDec("Structure", "", 5000, 5000, 0, 0, 0)),
			dataTag("T", "TIMER", "", "[0,5000,5000]", timerDec("Structure", "", 5000, 5000, 0, 0, 0)), Changed, "", ""},
		{"EN and TT differ in the L5K only", dataTag("T", "TIMER", "", fmt.Sprintf("[%d,5000,0]", sentWord), timerDec("Structure", "", 5000, 0, 0, 0, 0)),
			dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 0, 0, 0, 0)), Changed, "", ""},
		{"EN differs in the Decorated only", dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 0, 1, 0, 0)),
			dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 0, 0, 0, 0)), Changed, "", ""},
		{"a control word in hex", dataTag("T", "TIMER", "", "[16#C03D_A0B0,60000,58000]", timerDec("Structure", "", 60000, 58000, 1, 1, 0)),
			dataTag("T", "TIMER", "", "[16#C000_0000,60000,58000]", timerDec("Structure", "", 60000, 58000, 1, 1, 0)), Changed, "", ""},
		{"PRE differs", dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 0, 0, 0, 0)),
			dataTag("T", "TIMER", "", "[0,6000,0]", timerDec("Structure", "", 6000, 0, 0, 0, 0)), Changed, "", ""},
		{"ACC differs in the L5K only", dataTag("T", "TIMER", "", "[0,5000,10]", timerDec("Structure", "", 5000, 0, 0, 0, 0)),
			dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 0, 0, 0, 0)), Changed, "", ""},
		{"ACC differs in the Decorated only", dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 10, 0, 0, 0)),
			dataTag("T", "TIMER", "", "[0,5000,0]", timerDec("Structure", "", 5000, 0, 0, 0, 0)), Changed, "", ""},
		{"a COUNTER's control word", dataTag("C", "COUNTER", "", fmt.Sprintf("[%d,10,3]", runWord), counterDec(10, 3, 1, 0)),
			dataTag("C", "COUNTER", "", fmt.Sprintf("[%d,10,3]", sentWord), counterDec(10, 3, 1, 0)), Changed, "", ""},
		{"a COUNTER's CU", dataTag("C", "COUNTER", "", "[0,10,3]", counterDec(10, 3, 1, 0)),
			dataTag("C", "COUNTER", "", "[0,10,3]", counterDec(10, 3, 0, 0)), Changed, "", ""},
		{"a COUNTER's DN (its Decorated data alone)", dataTag("C", "COUNTER", "", "[0,10,10]", counterDec(10, 10, 0, 1)),
			dataTag("C", "COUNTER", "", "[0,10,10]", counterDec(10, 10, 0, 0)), Changed, "", ""},
		{"a DINT[3] shaped like a TIMER", dataTag("D", "DINT", "3", fmt.Sprintf("[%d,60000,58000]", runWord), dintArray(runWord, 60000, 58000)),
			dataTag("D", "DINT", "3", fmt.Sprintf("[%d,60000,58000]", sentWord), dintArray(sentWord, 60000, 58000)), Changed, "", ""},
	}
	for _, c := range cases {
		r := cmpXML(t, sections{tags: c.up}, sections{tags: c.pr})
		name := c.up[len(`<Tag Name="`):strings.Index(c.up, `" TagType`)]
		if it := verdictOf(t, r, "tag", name); it.Verdict != c.want {
			t.Errorf("%s: %s, want %s: %v", c.name, it.Verdict, c.want, it.Details)
		}
	}
}

func dintArray(vs ...int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<Array DataType="DINT" Dimensions="%d" Radix="Decimal">`, len(vs))
	for i, v := range vs {
		fmt.Fprintf(&b, `<Element Index="[%d]" Value="%d"/>`, i, v)
	}
	b.WriteString(`</Array>`)
	return b.String()
}

// tmrBox is a UDT holding a TIMER, a TIMER array and BOOLs, in the layout
// Logix Designer exports (measured on the lab Logix VM: a UDT given as
// Decorated data, imported and exported again).
const tmrBox = `<DataType Name="TmrBox" Family="NoFamily" Class="User"><Members>` +
	`<Member Name="Flag" DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>` +
	`<Member Name="Count" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>` +
	`<Member Name="T" DataType="TIMER" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>` +
	`<Member Name="Ts" DataType="TIMER" Dimension="2" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>` +
	`<Member Name="Flag2" DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>` +
	`<Member Name="Vals" DataType="DINT" Dimension="3" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>` +
	`</Members></DataType>`

// outer nests a TmrBox in another UDT, after a DINT.
const outer = `<DataType Name="Outer" Family="NoFamily" Class="User"><Members>` +
	`<Member Name="N" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>` +
	`<Member Name="Box" DataType="TmrBox" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>` +
	`</Members></DataType>`

func boxDec(elem, name string, en0, en1, pre1, count int) string {
	n := ""
	if name != "" {
		n = ` Name="` + name + `"`
	}
	return fmt.Sprintf(`<%s%s DataType="TmrBox">`, elem, n) +
		`<DataValueMember Name="Flag" DataType="BOOL" Value="1"/>` +
		fmt.Sprintf(`<DataValueMember Name="Count" DataType="DINT" Radix="Decimal" Value="%d"/>`, count) +
		timerDec("StructureMember", "T", 1500, 20, en0, en0, 0) +
		`<ArrayMember Name="Ts" DataType="TIMER" Dimensions="2">` +
		`<Element Index="[0]">` + timerDec("Structure", "", 100, 0, 0, 0, 1) + `</Element>` +
		`<Element Index="[1]">` + timerDec("Structure", "", pre1, 5, en1, 0, 0) + `</Element>` +
		`</ArrayMember>` +
		`<DataValueMember Name="Flag2" DataType="BOOL" Value="1"/>` +
		`<ArrayMember Name="Vals" DataType="DINT" Dimensions="3" Radix="Decimal"><Element Index="[0]" Value="1"/><Element Index="[1]" Value="2"/><Element Index="[2]" Value="3"/></ArrayMember>` +
		fmt.Sprintf(`</%s>`, elem)
}

// boxL5K is a TmrBox's L5K: Logix Designer's own words, w0 the member T's
// control word and w1 that of Ts[1].
func boxL5K(w0, w1, pre1, count int) string {
	return fmt.Sprintf("[1,%d,[%d,1500,20],[[536870912,100,0],[%d,%d,5]],1,[1,2,3]]", count, w0, w1, pre1)
}

// The mask follows the document's own UDTs into a TIMER member, a TIMER
// array member and a nested UDT, and a TIMER array of two dimensions; a
// PRE or a DINT member that differs is still CHANGED. L5K that is not the
// shape the type gives is compared as it is.
func TestTimerScanStateInsideStructuresAndArrays(t *testing.T) {
	udts := tmrBox + outer
	grid := func(w int, pre int) string {
		var l, d strings.Builder
		d.WriteString(`<Array DataType="TIMER" Dimensions="2,2">`)
		l.WriteString("[")
		for i := 0; i < 4; i++ {
			p := i
			if i == 3 {
				p = pre
			}
			if i > 0 {
				l.WriteString(",")
			}
			fmt.Fprintf(&l, "[%d,%d,0]", w, p)
			en := 0
			if w != 0 {
				en = 1
			}
			fmt.Fprintf(&d, `<Element Index="[%d,%d]">%s</Element>`, i/2, i%2, timerDec("Structure", "", p, 0, en, 0, 0))
		}
		l.WriteString("]")
		d.WriteString(`</Array>`)
		return dataTag("Grid", "TIMER", "2 2", l.String(), d.String())
	}
	outerTag := func(w0, w1, pre1, count int) string {
		en := 0
		if w0 != 0 {
			en = 1
		}
		return dataTag("O", "Outer", "", fmt.Sprintf("[9,%s]", boxL5K(w0, w1, pre1, count)),
			`<Structure DataType="Outer"><DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="9"/>`+boxDec("StructureMember", "Box", en, en, pre1, count)+`</Structure>`)
	}
	box := func(w0, w1, pre1, count int) string {
		en := 0
		if w0 != 0 {
			en = 1
		}
		return dataTag("B", "TmrBox", "", boxL5K(w0, w1, pre1, count), boxDec("Structure", "", en, en, pre1, count))
	}
	cases := []struct {
		name, item string
		up, pr     string
		want       Verdict
	}{
		{"UDT: timing state only", "B", box(runWord, runWord, 200, 7), box(sentWord, sentWord, 200, 7), Same},
		{"UDT: a TIMER member's EN and TT", "B", box(sentWord, sentWord, 200, 7), box(0, 0, 200, 7), Changed},
		{"UDT: a TIMER array member's PRE", "B", box(runWord, runWord, 200, 7), box(sentWord, sentWord, 300, 7), Changed},
		{"UDT: a DINT member", "B", box(0, 0, 200, 7), box(0, 0, 200, 8), Changed},
		{"nested UDT: timing state only", "O", outerTag(runWord, runWord, 200, 7), outerTag(sentWord, sentWord, 200, 7), Same},
		{"nested UDT: a PRE", "O", outerTag(runWord, runWord, 200, 7), outerTag(sentWord, sentWord, 300, 7), Changed},
		{"TIMER[2,2]: timing state only", "Grid", grid(runWord, 3), grid(sentWord, 3), Same},
		{"TIMER[2,2]: EN and TT", "Grid", grid(sentWord, 3), grid(0, 3), Changed},
		{"TIMER[2,2]: a PRE", "Grid", grid(runWord, 3), grid(sentWord, 4), Changed},
	}
	for _, c := range cases {
		r := cmpXML(t, sections{udts: udts, tags: c.up}, sections{udts: udts, tags: c.pr})
		if it := verdictOf(t, r, "tag", c.item); it.Verdict != c.want {
			t.Errorf("%s: %s, want %s: %v", c.name, it.Verdict, c.want, it.Details)
		}
	}

	// The L5K Logix Designer exported for a TmrBox, with timing state in
	// the control words of T, Ts[0] and Ts[1], masked: those bits alone.
	udt := map[string]*l5x.DataType{}
	f, err := l5x.Parse(sections{udts: udts}.xml())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range typesOf(f) {
		udt[strings.ToLower(d.Name)] = d
	}
	const lab = "[1,7,[-1073741824,1500,20],[[536870912,100,0],[-2147483648,200,5]],1,[1,2,3]]"
	if got, ok := maskL5K("[1,7,[-1069702864,1500,20],[[805318713,100,0],[-2147483643,200,5]],1,[1,2,3]]", "TmrBox", nil, udt); !ok || got != lab {
		t.Errorf("the lab TmrBox: %q, %v", got, ok)
	}
	// A control word that is not a 32-bit decimal: nothing is masked.
	for _, bad := range []string{"[16#0000_0001,1,2]", "[4294967295,1,2]", "[1.5,1,2]"} {
		if got, ok := maskL5K(bad, "TIMER", nil, udt); ok || got != bad {
			t.Errorf("%s: %q, %v", bad, got, ok)
		}
	}
	// Not the type's shape: one member short, a Hidden host, a TIMER
	// that is not three numbers. Nothing is masked.
	for _, bad := range []string{"[1,7,[-1073741824,1500,20],[[536870912,100,0],[-2147483648,200,5]],1]", "[1,7,[-1,2],[[0,1,0],[0,2,0]],1,[1,2,3]]"} {
		if got, ok := maskL5K(bad, "TmrBox", nil, udt); ok || got != bad {
			t.Errorf("%s: %q, %v", bad, got, ok)
		}
	}
	hidden := map[string]*l5x.DataType{"tmrbox": {Name: "TmrBox", Members: append([]l5x.Member{{Name: "ZZZZZZZZZZTmrBox0", DataType: "SINT", Hidden: true}}, udt["tmrbox"].Members[1:]...)}}
	if got, ok := maskL5K(lab, "TmrBox", nil, hidden); ok || got != lab {
		t.Errorf("a UDT with a Hidden host: %q, %v", got, ok)
	}
}

// A rendered project's L5K follows the UDTs of every piece: a program
// tag's TmrBox is masked though its definition is in another piece.
func TestTimerScanStateAcrossRenders(t *testing.T) {
	progTag := func(w0 int) string {
		return `<Program Name="P" MainRoutineName="R"><Tags>` + dataTag("B", "TmrBox", "", boxL5K(w0, w0, 200, 7), boxDec("Structure", "", 0, 0, 200, 7)) +
			`</Tags><Routines><Routine Name="R" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text>XIC(a)OTE(b);</Text></Rung></RLLContent></Routine></Routines></Program>`
	}
	up := sections{udts: tmrBox, programs: progTag(runWord)}.xml()
	// The project's words are the same timers' EN and TT, without the
	// timing state.
	decls := sections{udts: tmrBox}.xml()
	prog := []byte(`<RSLogix5000Content SchemaRevision="1.0" TargetName="C" TargetType="Controller"><Controller Name="C"><Programs>` + progTag(sentWord) + `</Programs></Controller></RSLogix5000Content>`)
	rep, err := CompareRenders(up, []Piece{{XML: decls, Part: PartDecls}, {XML: prog, Part: PartProgram}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if it := verdictOf(t, rep, "tag", "P.B"); it.Verdict != Same {
		t.Errorf("program tag P.B: %s: %v", it.Verdict, it.Details)
	}
}

// Decorated data is never masked, so text that looks like a TIMER cannot
// carry a mask on to the next element: a self-closing TIMER member, or a
// description whose text holds a TIMER's opening tag, before a COUNTER
// whose DN differs leaves that COUNTER CHANGED.
func TestDecoratedLookalikesDoNotMask(t *testing.T) {
	selfClosing := func(dn int) string {
		return dataTag("C", "COUNTER", "", "[0,10,10]", `<StructureMember Name="X" DataType="TIMER"/>`+counterDec(10, 10, 0, dn))
	}
	described := func(dn int) string {
		return strings.Replace(dataTag("C", "COUNTER", "", "[0,10,10]", counterDec(10, 10, 0, dn)), `ExternalAccess="Read/Write">`,
			`ExternalAccess="Read/Write"><Description><![CDATA[see <Structure DataType="TIMER"> notes]]></Description>`, 1)
	}
	for name, tag := range map[string]func(int) string{"a self-closing TIMER member": selfClosing, "a TIMER tag in a description": described} {
		r := cmpXML(t, sections{tags: tag(1)}, sections{tags: tag(0)})
		if it := verdictOf(t, r, "tag", "C"); it.Verdict != Changed {
			t.Errorf("%s: %s: %v", name, it.Verdict, it.Details)
		}
	}
}
