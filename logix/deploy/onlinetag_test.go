package deploy

import (
	"errors"
	"strings"
	"testing"
)

const madePartial = `<RSLogix5000Content><Controller Name="C">
<Tags Use="Context">
<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs Use="Context"><Program Use="Context" Name="Line">
<Tags Use="Context">
<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Old" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
</Program></Programs></Controller></RSLogix5000Content>`

const madeExtra = `<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="500"/>
</Data>
</Tag>`

// The tag the plan makes goes into the partial whole, in its program and
// nowhere else; a tag the plan makes and the partial lacks, or data on any
// other tag, sends nothing.
func TestSpliceMade(t *testing.T) {
	got, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(madeExtra)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `<Program Use="Context" Name="Line">
<Tags Use="Context">
`+madeExtra+"\n<Tag Name=\"Old\"") || strings.Count(string(got), "<Data ") != 1 {
		t.Errorf("the program's Extra is not the plan's element:\n%s", got)
	}
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/other": []byte(madeExtra)}); err == nil || !strings.Contains(err.Error(), "the plan makes tag line.other, and the online edit does not name it") {
		t.Errorf("a made tag the partial lacks: %v", err)
	}
	// An element that carries another tag along is refused by that tag's name.
	two := madeExtra + "\n" + strings.Replace(madeExtra, `Name="Extra"`, `Name="Old"`, 1)
	var de *OnlineDataError
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(two)}); !errors.As(err, &de) || strings.Join(de.Tags, ",") != "Old" {
		t.Errorf("data on a tag the plan does not make: %v", err)
	}
}
