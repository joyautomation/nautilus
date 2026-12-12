package importer

import (
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Two synthetic structures of the shape a message handle uses: Msg is a
// SINT, a byte of two bits, an INT and two STRINGs; Hdl is a DINT and then
// the same body. (#1844)
const rangeTypes = `<DataTypes>
<DataType Name="Msg" Family="NoFamily" Class="User"><Members>
<Member Name="qos" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="ZZZZZZZZZZMsg0" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>
<Member Name="flagA" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZMsg0" BitNumber="0" ExternalAccess="Read/Write"/>
<Member Name="flagB" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZMsg0" BitNumber="1" ExternalAccess="Read/Write"/>
<Member Name="id" DataType="INT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="topic" DataType="STRING" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="payload" DataType="STRING" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
<DataType Name="Hdl" Family="NoFamily" Class="User"><Members>
<Member Name="Cmd" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="qos" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="ZZZZZZZZZZHdl0" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>
<Member Name="flagA" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZHdl0" BitNumber="0" ExternalAccess="Read/Write"/>
<Member Name="flagB" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZHdl0" BitNumber="1" ExternalAccess="Read/Write"/>
<Member Name="id" DataType="INT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="topic" DataType="STRING" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="payload" DataType="STRING" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
<DataType Name="Odd" Family="NoFamily" Class="User"><Members>
<Member Name="qos" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="big" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
<DataType Name="Gap" Family="NoFamily" Class="User"><Members>
<Member Name="x" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="ZZZZZZZZZZGap0" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>
<Member Name="y" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
<DataType Name="Tight" Family="NoFamily" Class="User"><Members>
<Member Name="x" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="y" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
<DataType Name="Wide" Family="NoFamily" Class="User"><Members>
<Member Name="qos" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="f" DataType="REAL" Dimension="0" Radix="Float" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
</DataTypes>`

func rangeImporter(t *testing.T) *importer {
	t.Helper()
	doc := strings.Replace(string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);")), "<DataTypes/>", rangeTypes, 1)
	f, err := l5x.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return &importer{file: f}
}

// The layout is Logix's data table. Checked on an Echo controller
// (ControlLogix 5580 emulator, 2026-12-12): COP(par.qos, h.qos, N) into a
// zeroed Hdl (the destination is a SINT, so N is bytes) changed, for
// N = 1: qos; 2: qos and the flag byte; 3: those and the id's LOW byte
// only; 4: the whole id; 5: those and topic.LEN's low byte; 92: everything
// through the topic, DATA bytes past LEN included; 180: all of Msg. Cmd
// (before the range) never changed. COP(arr[1].qos, par2.qos, 4) copied
// exactly qos, the flag byte and id. That is the layout below: qos@0, the
// flag byte@1, id@2, topic@4, payload@92, 180 bytes. The layout is a
// layout of those members; REAL, LINT, arrays and nested types are not
// measured and are refused.
func TestLayoutOffsets(t *testing.T) {
	im := rangeImporter(t)
	want := map[string][2]int{
		"Msg": {180, 4}, // 1+1+2, then two 88-byte STRINGs
		"Hdl": {184, 4},
	}
	for name, w := range want {
		l, err := im.layoutOf(name, 0)
		if err != nil || l.size != w[0] || l.align != w[1] {
			t.Fatalf("%s: size %d align %d err %v, want %v", name, l.size, l.align, err, w)
		}
	}
	l, _ := im.layoutOf("Msg", 0)
	got := ""
	for _, f := range l.fields {
		got += f.path + "@" + strconv.Itoa(f.off) + "/" + strconv.Itoa(f.size) + " "
	}
	if w := ".qos@0/1 .flagA@1/1 .flagB@1/1 .id@2/2 .topic@4/88 .payload@92/88 "; got != w {
		t.Errorf("Msg fields %s, want %s", got, w)
	}
}

func rangeDoc(rungs ...string) []byte {
	doc := miniL5X([]string{"a:BOOL", "index:DINT", "arr:Msg[3]", "par:Msg", "hndl:Hdl", "hndl2:Hdl", "odd:Odd", "gap:Gap", "w1:Wide", "w2:Wide", "tight:Tight", "dd:DINT[4]"}, rungs...)
	return []byte(strings.Replace(string(doc), "<DataTypes/>", rangeTypes, 1))
}

// COP of a length from one member through the ones after it imports as
// member assignments when the memory of both sides lines up, and writes
// back as the same COP.
func TestByteRangeCopyRoundTrips(t *testing.T) {
	doc := rangeDoc(
		"XIC(a)COP(arr[index].qos,par.qos,4)COP(arr[index].payload,par.payload,1);",
		"XIC(a)COP(par.qos,hndl.qos,180);",
		"XIC(a)CPS(par.qos,hndl2.qos,180);",
	)
	doc = []byte(strings.Replace(string(doc), `DataType="Msg" Radix`, `DataType="Msg" Dimensions="3" Radix`, 1))
	p := mustImport(t, doc)
	for _, nt := range p.Notes {
		if nt.Rung >= 0 {
			t.Errorf("note: %s", nt)
		}
	}
	src := string(p.Files["Main.ld"])
	for _, want := range []string{
		"arr[index].qos",
		"@logix COPRANGE 4 4",
		"@logix COPRANGE 6 180",
		"@logix CPSRANGE 6 180",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	back := writeBackL5X(t, p)
	got := strings.Join(rungTexts(back, "Main", "MainRoutine"), "\n")
	for _, want := range []string{
		"COP(arr[index].qos,par.qos,4)",
		"COP(arr[index].payload,par.payload,1)",
		"COP(par.qos,hndl.qos,180)",
		"CPS(par.qos,hndl2.qos,180)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("written back lacks %q:\n%s", want, got)
		}
	}
}

// What does not line up stays refused, by name.
func TestByteRangeCopyRefusals(t *testing.T) {
	cases := []struct{ rung, why string }{
		{"XIC(a)COP(par.qos,hndl.qos,181);", "runs past the end"},
		{"XIC(a)COP(par.qos,hndl.qos,3);", "ends inside the member"},
		{"XIC(a)COP(par.id,hndl.id,3);", "ends inside the member"},
		{"XIC(a)COP(par.id,hndl.Cmd,2);", "reinterprets bytes"},
		{"XIC(a)COP(par.qos,odd.qos,4);", "hold different members"},
		{"XIC(a)COP(gap.x,tight.x,3);", "do not line up byte for byte"},
		{"XIC(a)COP(par.qos,par.qos,4);", "share par"},
		{"XIC(a)COP(arr[0].qos,arr[1].qos,4);", "share arr"},
		{"XIC(a)COP(w1.qos,w2.qos,8);", "not measured"},
		{"XIC(a)COP(par.qos,hndl.qos,5);", "ends inside the member"},
	}
	for _, c := range cases {
		doc := strings.Replace(string(rangeDoc(c.rung)), `DataType="Msg" Radix`, `DataType="Msg" Dimensions="3" Radix`, 1)
		p := mustImport(t, []byte(doc))
		found := false
		for _, nt := range p.Notes {
			found = found || strings.Contains(nt.String(), c.why)
		}
		if !found {
			t.Errorf("%s: no refusal containing %q: %v", c.rung, c.why, p.Notes)
		}
	}
}

// An export that reads a string's .DATA sees the bytes past LEN, which an
// assignment does not copy: the member form is refused there.
func TestByteRangeCopyRefusedWhenDataIsRead(t *testing.T) {
	doc := rangeDoc("XIC(a)COP(par.qos,hndl.qos,180);", "XIC(a)MOVE(par.topic.DATA[3],dd[0]);")
	p := mustImport(t, doc)
	found := false
	for _, nt := range p.Notes {
		found = found || strings.Contains(nt.String(), "reads .DATA")
	}
	if !found {
		t.Errorf("no .DATA refusal: %v", p.Notes)
	}
}

// The ranges the Echo ladder ran: those ending on a member's end import,
// those ending inside a member (3 bytes into the INT, 5 into topic.LEN)
// are refused, as the controller's partial copies are not member copies.
func TestByteRangeEchoLadder(t *testing.T) {
	for n, ok := range map[int]bool{1: true, 2: true, 3: false, 4: true, 5: false, 92: true, 180: true} {
		rung := "XIC(a)COP(par.qos,hndl.qos," + strconv.Itoa(n) + ");"
		p := mustImport(t, rangeDoc(rung))
		refused := false
		for _, nt := range p.Notes {
			refused = refused || nt.Rung >= 0
		}
		if refused == ok {
			t.Errorf("N=%d: imported=%v, want %v: %v", n, !refused, ok, p.Notes)
		}
	}
}

// An alias of a string's bytes counts as reading .DATA.
func TestByteRangeCopyRefusedWhenAnAliasReachesData(t *testing.T) {
	doc := string(rangeDoc("XIC(a)COP(par.qos,hndl.qos,180);"))
	doc = strings.Replace(doc, "<Tags>\n", "<Tags>\n<Tag Name=\"al\" TagType=\"Alias\" AliasFor=\"par.topic.DATA[40]\" Radix=\"Decimal\" ExternalAccess=\"Read/Write\"/>\n", 1)
	p := mustImport(t, []byte(doc))
	found := false
	for _, nt := range p.Notes {
		found = found || strings.Contains(nt.String(), "reads .DATA")
	}
	if !found {
		t.Errorf("no .DATA refusal for an alias: %v", p.Notes)
	}
}
