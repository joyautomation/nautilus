package deploy

import (
	"slices"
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

// Code the comparison cannot read is compared as it stands in the export; an
// alarm's state is said, its configuration compared.
func TestVerifyComparesWhatTheDiffCannotRead(t *testing.T) {
	for _, bom := range []string{"", "\ufeff"} {
		up := bom + verifyUp
		v, err := differsFrom([]byte(up), []byte(up))
		if err != nil || len(v.diffs)+len(v.text)+len(v.alarms)+len(v.unread) != 0 {
			t.Fatalf("the same export: %+v, %v", v, err)
		}
		for _, c := range []struct{ from, to, diff, alarm string }{
			{`<Routine Name="Seq" Type="SFC"><SFCContent><Step ID="1"/>`, `<Routine Name="Seq" Type="SFC"><SFCContent><Step ID="2"/>`, "routine P/Seq: SFC routine body differs", ""},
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

// The SDK encodes source-protected code anew at every export: another encoded
// text is no difference, and the code is named as compared without it.
// Anything else of it that differs is one.
func TestVerifyComparesProtectedCodeByItsClearPart(t *testing.T) {
	const all = "aoi Locked, routine AOI:Open/Hidden, routine P/Secret, tag Hid"
	up := strings.Replace(verifyUp, `Name="Locked" Revision="1.0" EncryptionConfig="8">AAAA`,
		`Name="Locked" Revision="1.0" EditedDate="2026-01-01T00:00:00.000Z" EncryptionConfig="8"><Parameters><Parameter Name="Lvl" DataType="DINT" Usage="Input"/></Parameters>AAAA`, 1)
	again := strings.NewReplacer("AAAA<", "ZAAA<", "BBBB<", "ZBBB<", "CCCC<", "ZCCC<", "EEEE<", "ZEEE<").Replace(up)
	for _, c := range []struct{ name, from, to, diff, resized string }{
		{"encoded anew", "", "", "", ""},
		{"another length", "ZBBB<", "ZBBBZBBB<", "", "routine P/Secret"},
		{"broken into lines", "ZBBB<", "\nZB\nBB\n<", "", ""},
		{"no encoded text left", "ZBBB<", "<", "routine P/Secret: source-protected, and its encoded text is there on one side only", ""},
		{"a block with no encoded text left", "ZAAA<", "<", "aoi Locked: source-protected, and its encoded text is there on one side only", ""},
		{"a block edited", `EditedDate="2026-01-01T00`, `EditedDate="2026-01-02T00`, "aoi Locked: source-protected, and what can be read of it", ""},
		{"another revision", `Name="Locked" Revision="1.0"`, `Name="Locked" Revision="1.1"`, "aoi Locked: source-protected, and what can be read of it", ""},
		{"another parameter", `Name="Lvl" DataType="DINT"`, `Name="Lvl" DataType="REAL"`, "aoi Locked: source-protected, and what can be read of it", ""},
		{"another kind of routine", `Name="Secret" Type="RLL"`, `Name="Secret" Type="ST"`, "routine P/Secret: source-protected, and what can be read of it", ""},
		{"a block's routine", `Name="Hidden" Type="RLL"`, `Name="Hidden" Type="ST"`, "routine AOI:Open/Hidden: source-protected, and what can be read of it", ""},
		{"a tag", `Name="Hid" EncryptionConfig="8"`, `Name="Hid" EncryptionConfig="9"`, "tag Hid: source-protected, and what can be read of it", ""},
		{"no longer protected", `<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="8">ZBBB</EncodedData>`,
			`<Routine Name="Secret" Type="RLL"><RLLContent/></Routine>`, "routine P/Secret", ""},
		{"no longer protected, nor readable", `<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="8">ZBBB</EncodedData>`,
			`<Routine Name="Secret" Type="SFC"><SFCContent><Step ID="1"/></SFCContent></Routine>`, "routine P/Secret", ""},
		{"one more", `<Routine Name="Seq"`, `<EncodedData EncodedType="Routine" Name="More" Type="RLL" EncryptionConfig="8">DDDD</EncodedData><Routine Name="Seq"`, "routine P/More", ""},
	} {
		after := again
		if c.from != "" {
			if after = strings.Replace(again, c.from, c.to, 1); after == again {
				t.Fatalf("%s: no %q", c.name, c.from)
			}
		}
		v, err := differsFrom([]byte(up), []byte(after))
		if err != nil {
			t.Fatal(err)
		}
		if resized := strings.Join(v.resized, ", "); resized != c.resized {
			t.Errorf("%s: another length of %q, want %q", c.name, resized, c.resized)
		}
		if c.diff == "" {
			slices.Sort(v.protected)
			if len(v.diffs)+len(v.unread) != 0 || strings.Join(v.protected, ", ") != all {
				t.Errorf("%s: %+v, want %s compared by their clear part", c.name, v, all)
			}
			continue
		}
		if len(v.diffs) != 1 || !strings.HasPrefix(v.diffs[0], c.diff) {
			t.Errorf("%s: differences %q, want %q", c.name, v.diffs, c.diff)
		}
	}
}

// Two protected items of one name are compared both.
func TestVerifyComparesBothOfOneProtectedName(t *testing.T) {
	secret := `<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="8">BBBB</EncodedData>`
	other := strings.Replace(secret, `Type="RLL"`, `Type="ST"`, 1)
	up := strings.Replace(verifyUp, secret, secret+other, 1)
	for after, diffs := range map[string]int{up: 0, strings.Replace(up, secret+other, other+other, 1): 1, strings.Replace(up, secret+other, secret+strings.Replace(other, "BBBB", "", 1), 1): 1} {
		if v, err := differsFrom([]byte(up), []byte(after)); err != nil || len(v.diffs) != diffs {
			t.Errorf("%+v, %v, want %d difference(s)", v, err, diffs)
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

// Code that cannot be read and is not protected goes by its bytes.
func TestVerifyComparesConnectorsByTheirBytes(t *testing.T) {
	up := strings.Replace(verifyUp, `<Routine Name="Seq"`, `<Routine Name="Con" Type="FBD"><FBDContent><Sheet Number="1"><ICon ID="0" X="1" Y="1" Name="c"/></Sheet></FBDContent></Routine><Routine Name="Seq"`, 1)
	v, err := differsFrom([]byte(up), []byte(strings.Replace(up, `X="1"`, `X="2"`, 1)))
	if err != nil || len(v.diffs) != 1 || !strings.HasPrefix(v.diffs[0], "routine P/Con: naut cannot read its code") {
		t.Errorf("%+v, %v", v, err)
	}
}

// Protected code of a kind naut has no name for is compared the same way.
func TestVerifyNamesProtectedCodeOfAnotherKind(t *testing.T) {
	up := strings.Replace(verifyUp, "<DataTypes/>", `<DataTypes/><EncodedData EncodedType="Trend" Name="Odd" EncryptionConfig="8">DDDD</EncodedData>`, 1)
	v, err := differsFrom([]byte(up), []byte(up))
	if err != nil || len(v.diffs) != 0 || !slices.Contains(v.protected, "encoded Odd") {
		t.Errorf("%+v, %v", v, err)
	}
}
