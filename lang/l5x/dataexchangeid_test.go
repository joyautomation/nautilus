package l5x

import "testing"

// An alias tag's DataExchangeId is read and carried; a base tag's is read
// but never carried, since Logix Designer drops it on import (so a write
// would lose it anyway).
func TestDataExchangeIDOnAnAliasTagOnly(t *testing.T) {
	f, err := Parse([]byte(`<RSLogix5000Content><Controller Name="C"><Tags>` +
		`<Tag Name="A" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.0" ExternalAccess="Read/Write" DataExchangeId="{0A1B2C3D-1111-4222-8333-444455556666}"/>` +
		`<Tag Name="B" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write" DataExchangeId="{9F8E7D6C-7777-4888-9999-AAAABBBBCCCC}"/>` +
		`</Tags></Controller></RSLogix5000Content>`))
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]*Tag{}
	for _, tg := range f.Controller.Tags {
		tags[tg.Name] = tg
	}
	if a := LogixAttrsOf(tags["A"]); a == nil || a.DataExchangeID != "{0A1B2C3D-1111-4222-8333-444455556666}" {
		t.Errorf("alias tag A: %+v", a)
	}
	if tags["B"].DataExchangeID != "{9F8E7D6C-7777-4888-9999-AAAABBBBCCCC}" {
		t.Errorf("base tag B read %q", tags["B"].DataExchangeID)
	}
	if b := LogixAttrsOf(tags["B"]); b != nil {
		t.Errorf("base tag B carries %+v", b)
	}
}
