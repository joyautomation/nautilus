package deploy

import (
	"fmt"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The settings that differ, each once, at both values; what is no setting of
// a tag of the program's own, or of a tag the upload lacks, is not one.
func TestSettingDiffs(t *testing.T) {
	timer := func(name, pre string) string {
		return `<Tag Name="` + name + `" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + pre + `"/></Structure></Data></Tag>`
	}
	uf, err := l5x.Parse([]byte(`<RSLogix5000Content TargetType="Controller"><Controller Use="Target" Name="C"><Tags>` +
		timer("Same", "5000") + timer("Moved", "6000") + timer("t1", "1") +
		`<Tag Name="Bare" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"/>` +
		`<Tag Name="Other" TagType="Alias" AliasFor="Same" ExternalAccess="Read/Write"/>` +
		`</Tags></Controller></RSLogix5000Content>`))
	if err != nil {
		t.Fatal(err)
	}
	pre := func(routine, tag, aoi, value string) Setting {
		return Setting{Routine: routine, CodeValue: writer.CodeValue{Tag: tag, AOI: aoi, Member: "PRE", Value: value, Kind: "TIMER"}}
	}
	got := SettingDiffs(uf, []Setting{
		pre("P/A", "Same", "", "5000"),
		pre("P/B", "Moved", "", "5000"),
		pre("P/A", "MOVED", "", "5000"), // another routine states the same
		pre("P/A", "Bare", "", "5000"),
		pre("P/A", "Other", "", "5000"),
		pre("P/A", "Gone", "", "5000"),
		pre("P/A", "t1", "Block", "5000"), // a block's own local tag
	})
	want := "[{Bare.PRE P/A  5000} {Moved.PRE P/B 6000 5000}]"
	if s := fmt.Sprint(got); s != want {
		t.Errorf("got  %s\nwant %s", s, want)
	}
}
