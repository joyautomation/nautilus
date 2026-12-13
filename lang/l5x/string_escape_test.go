package l5x

import "testing"

// A STRING's ASCII DATA decodes its $ escapes as IEC 61131-3 does: $L is a
// line feed and $P a form feed (#1568: they read as a form feed and a
// vertical tab). $hh is the byte hh, as a live read of the tag gives it: a
// Logix STRING is SINTs (eip/logix decode.go keeps the raw bytes), so $80
// is one byte, not U+0080's two. $N is Logix's new line, a carriage
// return and a line feed: measured on an emulator, 'a$Nb' reads back
// LEN 4, "a\r\nb" (#1842).
func TestDecodeASCIIEscapesAsST(t *testing.T) {
	for in, want := range map[string]string{
		"'a$Lb'":    "a\nb",
		"'a$lb'":    "a\nb",
		"'a$Pb'":    "a\fb",
		"'a$Nb$Rc'": "a\r\nb\rc",
		"'a$nb'":    "a\r\nb",
		"'$80$FF'":  "\x80\xff",
		"'a$00b'":   "a\x00b",
		"'caf$E9'":  "caf\xe9",
		"'$41$$$''": "A$'",
		"'$T'":      "\t",
	} {
		if got := decodeASCII(in); got != want {
			t.Errorf("decodeASCII(%q) = %q, want %q", in, got, want)
		}
	}
}

// A string tag's value reads as its text: from Decorated data, whether
// the type is STRING or one of the project's own (whose DATA is a value
// of the structure's own type, ASCII radix), and from the String format a v38 export writes instead.
func TestStringValuesDecode(t *testing.T) {
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="C" TargetType="Controller" ContainsContext="false">
<Controller Name="C" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<Tags>
<Tag Name="A" TagType="Base" DataType="STRING12" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="STRING12">
<DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="2"/>
<DataValueMember Name="DATA" DataType="STRING12" Radix="ASCII"><![CDATA['hi']]></DataValueMember>
</Structure></Data>
</Tag>
<Tag Name="U" TagType="Base" DataType="Frame" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="Frame">
<DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="2"/>
<DataValueMember Name="DATA" DataType="SINT" Radix="ASCII" Value="'h'"/>
</Structure></Data>
</Tag>
<Tag Name="B" TagType="Base" DataType="STRING" ExternalAccess="Read/Write">
<Data Format="L5K"><![CDATA[[5,'it$'s!']]]></Data>
<Data Format="String" Length="5"><![CDATA['it$'s!']]></Data>
</Tag>
</Tags>
</Controller>
</RSLogix5000Content>`
	f, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, tg := range f.Controller.Tags {
		got[tg.Name] = tg.Value
	}
	if got["A"] != "hi" || got["B"] != "it's!" {
		t.Errorf("values %#v, want A \"hi\" and B \"it's!\"", got)
	}
	// A user type with a LEN and an ASCII DATA of its own element type
	// is a structure, not a string.
	if _, isMap := got["U"].(map[string]any); !isMap {
		t.Errorf("U = %#v, want a structure's members", got["U"])
	}
}
