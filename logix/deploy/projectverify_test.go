package deploy

import (
	"strings"
	"testing"
)

const verifyUp = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="C" TargetType="Controller" ContainsContext="false">
<Controller Use="Target" Name="C" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<EncodedData EncodedType="AddOnInstructionDefinition" Name="Locked" Revision="1.0" EncryptionConfig="8">AAAA</EncodedData>
<AddOnInstructionDefinition Name="Open" Revision="1.0"><Parameters/><LocalTags/><Routines><Routine Name="Logic" Type="RLL"><RLLContent/></Routine><EncodedData EncodedType="Routine" Name="Hidden" Type="RLL" EncryptionConfig="8">CCCC</EncodedData></Routines></AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="Level" TagType="Base" DataType="ALARM_ANALOG" Constant="false" ExternalAccess="Read/Write">
<Data Format="Alarm">
<AlarmAnalogParameters EnableIn="true" InFault="false" HHEnabled="true" In="1.0" HHLimit="90.0" HHSeverity="500" HHOperAck="false" Deadband="0.0"/>
</Data>
</Tag>
</Tags>
<Programs>
<Program Name="P" MainRoutineName="Main" Disabled="false">
<Tags><EncodedData EncodedType="Tag" Name="Hid" EncryptionConfig="8">EEEE</EncodedData></Tags>
<Routines>
<Routine Name="Main" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine>
<Routine Name="Seq" Type="SFC"><SFCContent><Step ID="1"/></SFCContent></Routine>
<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="8">BBBB</EncodedData>
</Routines>
</Program>
</Programs>
<Tasks/>
</Controller>
</RSLogix5000Content>
`

// Code the comparison cannot read is compared as it stands in the export,
// wherever it stands; an alarm's state is said, its configuration compared.
func TestVerifyComparesWhatTheDiffCannotRead(t *testing.T) {
	for _, bom := range []string{"", "\ufeff"} {
		up := bom + verifyUp
		v, err := differsFrom([]byte(up), []byte(up))
		if err != nil || len(v.diffs)+len(v.text)+len(v.alarms)+len(v.unread) != 0 {
			t.Fatalf("the same export: %+v, %v", v, err)
		}
		for _, c := range []struct{ from, to, diff, alarm string }{
			{">AAAA<", ">AAAB<", "aoi Locked: naut cannot read its code", ""},
			{">EEEE<", ">EEEF<", "tag Hid: naut cannot read its code", ""},
			{">BBBB<", ">BBBC<", "routine P/Secret: naut cannot read its code", ""},
			{`<Routine Name="Seq" Type="SFC"><SFCContent><Step ID="1"/>`, `<Routine Name="Seq" Type="SFC"><SFCContent><Step ID="2"/>`, "routine P/Seq: SFC routine body differs", ""},
			{">CCCC<", ">CCCD<", "routine AOI:Open/Hidden: naut cannot read its code", ""},
			{` In="1.0"`, ` In="2.0"`, "", "tag Level: In 1.0 → 2.0"},
			{`HHOperAck="false"`, `HHOperAck="true"`, "", "tag Level: HHOperAck false → true"},
			{`HHLimit="90.0"`, `HHLimit="95.0"`, "tag Level", ""},
		} {
			after := strings.Replace(up, c.from, c.to, 1)
			if after == up {
				t.Fatalf("no %q", c.from)
			}
			v, err := differsFrom([]byte(up), []byte(after))
			if err != nil {
				t.Fatal(err)
			}
			if d := strings.Join(v.diffs, "\n"); (d != "") != (c.diff != "") || !strings.Contains(d, c.diff) {
				t.Errorf("%s: differences %q, want %q", c.to, d, c.diff)
			}
			got := ""
			for _, a := range v.alarms {
				got += a.String()
			}
			if got != c.alarm {
				t.Errorf("%s: alarms %q, want %q", c.to, got, c.alarm)
			}
		}
	}
}

// Protected code the controller no longer has is a difference, by name: the
// comparison has nothing to say of an item only the project side holds when
// it cannot read it.
func TestVerifyNamesProtectedCodeThatIsGone(t *testing.T) {
	for el, want := range map[string]string{
		`<EncodedData EncodedType="AddOnInstructionDefinition" Name="Locked" Revision="1.0" EncryptionConfig="8">AAAA</EncodedData>`: "aoi Locked",
		`<EncodedData EncodedType="Routine" Name="Hidden" Type="RLL" EncryptionConfig="8">CCCC</EncodedData>`:                        "routine AOI:Open/Hidden",
		`<EncodedData EncodedType="Tag" Name="Hid" EncryptionConfig="8">EEEE</EncodedData>`:                                          "tag Hid",
		`<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="8">BBBB</EncodedData>`:                        "routine P/Secret",
	} {
		after := strings.Replace(verifyUp, el, "", 1)
		if after == verifyUp {
			t.Fatalf("no %q", el)
		}
		v, err := differsFrom([]byte(verifyUp), []byte(after))
		if err != nil || len(v.diffs) != 1 || !strings.HasPrefix(v.diffs[0], want+": gone from the controller's export") {
			t.Errorf("%s gone: %+v, %v", want, v, err)
		}
	}
}

// What can be neither read nor found to compare is named, and does not put
// the edit in doubt.
func TestVerifyNamesWhatItCannotFind(t *testing.T) {
	up := strings.Replace(verifyUp, "<DataTypes/>", `<DataTypes/><EncodedData EncodedType="Trend" Name="Odd" EncryptionConfig="8">DDDD</EncodedData>`, 1)
	v, err := differsFrom([]byte(up), []byte(up))
	if err != nil || len(v.diffs) != 0 || strings.Join(v.unread, ",") != "encoded Odd" {
		t.Errorf("%+v, %v", v, err)
	}
}
