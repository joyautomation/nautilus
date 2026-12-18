package diff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// alarm is an Add-On Instruction laid out as the reference upload's: BOOL
// parameters among the others, an InOut that holds no data, BOOL locals
// after the timers.
func alarm() *l5x.AddOnInstruction {
	return &l5x.AddOnInstruction{
		Name: "Alarm",
		Parameters: []l5x.Parameter{
			{Name: "EnableIn", DataType: "BOOL", Usage: "Input", TagType: "Base"},
			{Name: "EnableOut", DataType: "BOOL", Usage: "Output", TagType: "Base"},
			{Name: "Value", DataType: "REAL", Usage: "Input", TagType: "Base"},
			{Name: "Enable", DataType: "BOOL", Usage: "Input", TagType: "Base"},
			{Name: "Limit", DataType: "REAL", Usage: "Input", TagType: "Base"},
			{Name: "Ref", DataType: "Recipe", Usage: "InOut", TagType: "Base"},
			{Name: "Delay", DataType: "INT", Usage: "Input", TagType: "Base"},
			{Name: "Mask", DataType: "DINT", Usage: "Input", TagType: "Base"},
			{Name: "High", DataType: "BOOL", Usage: "Output", TagType: "Base"},
		},
		LocalTags: []*l5x.Tag{
			{Name: "hiTimer", DataType: "TIMER"},
			{Name: "count", DataType: "COUNTER"},
			{Name: "seen", DataType: "BOOL"},
		},
	}
}

// alarmData is an instance's <Data> elements: host bits EnableIn (0),
// EnableOut (1), Enable (2), High (3), seen (4); then Value, Limit, Delay,
// Mask; then hiTimer and count.
func alarmData(host, value, mask, hi, count string) string {
	return `<Data Format="L5K">
<![CDATA[[` + host + `,` + value + `,9.00000000e+001,30,` + mask + `
		,` + hi + `,` + count + `]]]>
</Data>
<Data Format="Decorated">
<Structure DataType="Alarm">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/>
<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="12.5"/>
<DataValueMember Name="Enable" DataType="BOOL" Value="1"/>
<DataValueMember Name="Limit" DataType="REAL" Radix="Float" Value="90.0"/>
<DataValueMember Name="Delay" DataType="INT" Radix="Decimal" Value="30"/>
<DataValueMember Name="Mask" DataType="DINT" Radix="Hex" Value="16#FFFF_FFFF"/>
<DataValueMember Name="High" DataType="BOOL" Value="0"/>
</Structure>
</Data>`
}

func TestAOITimersReadsThePackedPresets(t *testing.T) {
	l, err := LayoutOf(alarm())
	if err != nil {
		t.Fatal(err)
	}
	// host 23 = bits 0, 1, 2 and 4: seen is set, a local, never compared.
	got, err := AOITimers(alarmData("23", "1.25000000e+001", "-1", "[-1610612736,30000,1200]", "[0,7,3]"), l)
	if err != nil {
		t.Fatal(err)
	}
	want := []PackedTimer{{"hiTimer", "TIMER", 30000}, {"count", "COUNTER", 7}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Each proof the layout rests on refuses on its own.
func TestAOITimersRefusesWhatItCannotProve(t *testing.T) {
	l, err := LayoutOf(alarm())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, data, why string }{
		{"a BOOL parameter's bit", alarmData("19", "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), "parameter Enable is 1 in its Decorated data and 0"},
		{"a BOOL output's bit", alarmData("31", "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), "parameter High is 0 in its Decorated data and 1"},
		{"a REAL's place", alarmData("23", "1.20000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), "parameter Value is 12.5"},
		{"a hex DINT", alarmData("23", "1.25000000e+001", "4294967295", "[0,30000,0]", "[0,7,3]"), "parameter Mask is 16#FFFF_FFFF"},
		{"the element count", strings.Replace(alarmData("23", "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), ",[0,7,3]", "", 1), "not the 7 elements"},
		{"a timer's shape", alarmData("23", "1.25000000e+001", "-1", "[0,30000]", "[0,7,3]"), "local hiTimer is not the 3 elements of a TIMER"},
		{"a timer that is a scalar", alarmData("23", "1.25000000e+001", "-1", "0", "[0,7,3]"), "local hiTimer is not the 3 elements of a TIMER"},
		{"no L5K form", "<Data Format=\"Decorated\"><Structure DataType=\"Alarm\"/></Data>", "no L5K form"},
		{"a member the layout lacks", strings.Replace(alarmData("23", "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), "</Structure>", `<DataValueMember Name="Extra" DataType="BOOL" Value="0"/>`+"\n</Structure>", 1), "states Extra"},
		// 23 is bits 0-2 and 4: the 5 BOOLs; bit 8 is no BOOL of Alarm.
		{"a host bit above the BOOLs", alarmData("279", "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), "its BOOL host 279 sets a bit above the 5 BOOLs"},
		{"a parameter the Decorated form lacks", strings.Replace(alarmData("23", "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), `<DataValueMember Name="Limit" DataType="REAL" Radix="Float" Value="90.0"/>`, "", 1), "does not state parameter Limit"},
	} {
		if _, err := AOITimers(c.data, l); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.why)
		}
	}
}

// A layout that is not measured is refused by name, never guessed.
func TestLayoutOfRefusesWhatIsNotMeasured(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(a *l5x.AddOnInstruction)
		why  string
	}{
		{"33 BOOLs", func(a *l5x.AddOnInstruction) {
			for i := range 28 {
				a.LocalTags = append(a.LocalTags, &l5x.Tag{Name: fmt.Sprintf("b%d", i), DataType: "BOOL"})
			}
		}, "more than 32 BOOLs"},
		{"an alias parameter", func(a *l5x.AddOnInstruction) { a.Parameters[2].TagType = "Alias" }, "Value is an Alias parameter"},
		{"an array parameter", func(a *l5x.AddOnInstruction) { a.Parameters[2].Dimension = 4 }, "Value is an array"},
		{"an array local", func(a *l5x.AddOnInstruction) { a.LocalTags[0].Dimensions = "4" }, "hiTimer is an array"},
		{"a CONTROL", func(a *l5x.AddOnInstruction) { a.LocalTags[1].DataType = "CONTROL" }, "count is a CONTROL"},
		{"a UDT local", func(a *l5x.AddOnInstruction) { a.LocalTags[1].DataType = "Recipe" }, "count is a Recipe"},
		{"a STRING local", func(a *l5x.AddOnInstruction) { a.LocalTags[1].DataType = "STRING" }, "count is a STRING"},
		{"a TIMER parameter", func(a *l5x.AddOnInstruction) { a.Parameters[2].DataType = "TIMER" }, "Value is a TIMER"},
	} {
		a := alarm()
		c.edit(a)
		if _, err := LayoutOf(a); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.why)
		}
	}
	a := alarm()
	for i := range 27 {
		a.LocalTags = append(a.LocalTags, &l5x.Tag{Name: fmt.Sprintf("b%d", i), DataType: "BOOL"})
	}
	if _, err := LayoutOf(a); err != nil {
		t.Errorf("32 BOOLs: %v", err)
	}
}

// Two definitions lay an instance out alike when every name has the same
// place: the order a BOOL local is declared in moves nothing, the order
// of two timers does.
func TestAOILayoutEqual(t *testing.T) {
	base, _ := LayoutOf(alarm())
	moved := alarm()
	moved.LocalTags = []*l5x.Tag{moved.LocalTags[2], moved.LocalTags[0], moved.LocalTags[1]}
	if l, _ := LayoutOf(moved); !base.Equal(l) {
		t.Errorf("a BOOL local declared first moves the layout")
	}
	swapped := alarm()
	swapped.LocalTags = []*l5x.Tag{swapped.LocalTags[1], swapped.LocalTags[0], swapped.LocalTags[2]}
	if l, _ := LayoutOf(swapped); base.Equal(l) {
		t.Errorf("two timers swapped read as the same layout")
	}
	retyped := alarm()
	retyped.Parameters[6].DataType = "DINT"
	if l, _ := LayoutOf(retyped); base.Equal(l) {
		t.Errorf("a retyped parameter reads as the same layout")
	}
	if base.Equal(nil) {
		t.Errorf("no layout reads as the same")
	}
}

func fbdTimer(l5k, pre string) string {
	return `<Data Format="L5K">
<![CDATA[` + l5k + `]]>
</Data>
<Data Format="Decorated">
<Structure DataType="FBD_TIMER">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + pre + `"/>
</Structure>
</Data>`
}

func TestFBDTimerPreset(t *testing.T) {
	if got, err := FBDTimerPreset(fbdTimer("[1,1,2000,0,0,1,77,5632,88,0,0,1]", "2000")); err != nil || got != 2000 {
		t.Errorf("got %d, %v", got, err)
	}
	for _, c := range []struct{ name, data, why string }{
		{"the two forms disagree", fbdTimer("[1,1,2500,0,0,1,77,5632,88,0,0,1]", "2000"), "2000 in its Decorated data and 2500 in its L5K form"},
		{"another element count", fbdTimer("[1,1,2000,0]", "2000"), "not the 12 elements"},
		{"no Decorated PRE", strings.Replace(fbdTimer("[1,1,2000,0,0,1,77,5632,88,0,0,1]", "2000"), `Name="PRE"`, `Name="ACC"`, 1), "states no PRE"},
	} {
		if _, err := FBDTimerPreset(c.data); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.why)
		}
	}
}

func TestIntOfReadsEachRadix(t *testing.T) {
	for _, c := range []struct {
		v, radix string
		w        int
		signed   bool
		want     int64
		ok       bool
	}{
		{"30", "Decimal", 16, true, 30, true},
		{"16#FFFF_FFFF", "Hex", 32, true, -1, true},
		{"16#FF", "Hex", 8, false, 255, true},
		{"8#17", "Octal", 16, true, 15, true},
		{"2#1000_0000", "Binary", 8, true, -128, true},
		{"'$00'", "ASCII", 8, true, 0, false},
		{"70000", "Decimal", 16, true, 0, false},
		{"12", "ASCII", 8, true, 0, false},
	} {
		got, ok := intOf(c.v, c.radix, c.w, c.signed)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("intOf(%q, %s, %d) = %d %v, want %d %v", c.v, c.radix, c.w, got, ok, c.want, c.ok)
		}
	}
}

// Positions take any member type, an array or a structure one element;
// two definitions that move members read given data alike only when the
// moved members hold equal values there.
func TestPositionsAndReadsAlike(t *testing.T) {
	a := alarm()
	a.LocalTags = append(a.LocalTags, &l5x.Tag{Name: "hist", DataType: "DINT", Dimensions: "3"}, &l5x.Tag{Name: "rec", DataType: "Recipe"}, &l5x.Tag{Name: "late", DataType: "BOOL"})
	up, err := PositionsOf(a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LayoutOf(a); err == nil {
		t.Errorf("LayoutOf reads a block with an array local")
	}
	// The project declares late before seen, and rec before hist.
	b := alarm()
	b.LocalTags = []*l5x.Tag{b.LocalTags[0], b.LocalTags[1], {Name: "late", DataType: "BOOL"}, b.LocalTags[2], {Name: "rec", DataType: "Recipe"}, {Name: "hist", DataType: "DINT", Dimensions: "3"}}
	moved, err := PositionsOf(b)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Equal(up) {
		t.Fatalf("moved members read as the same positions")
	}
	data := func(host, hist, rec string) string {
		return strings.Replace(alarmData(host, "1.25000000e+001", "-1", "[0,30000,0]", "[0,7,3]"), "[0,7,3]", "[0,7,3],"+hist+","+rec, 1)
	}
	for _, c := range []struct {
		name, data string
		alike      bool
	}{
		{"seen and late both clear, hist and rec equal", data("7", "[1,2,3]", "[1,2,3]"), true},
		{"seen and late both set", data("55", "[1,2,3]", "[1, 2,3]"), true},
		{"seen set, late clear", data("23", "[1,2,3]", "[1,2,3]"), false},
		{"hist and rec differ", data("7", "[1,2,3]", "[1,2,4]"), false},
		{"another element count", data("7", "[1,2,3]", "[1,2,3],0"), false},
		// 6 BOOLs: bit 6 is none of them, so neither layout is the data's.
		{"a host bit above the BOOLs", data("71", "[1,2,3]", "[1,2,3]"), false},
	} {
		if got := moved.ReadsAlike(up, c.data); got != c.alike {
			t.Errorf("%s: ReadsAlike = %v, want %v", c.name, got, c.alike)
		}
	}
	if !up.ReadsAlike(up, data("23", "[1,2,3]", "[9]")) {
		t.Errorf("a layout does not read its own data alike")
	}
}

// One input is set in both forms, and nothing else of the instance moves;
// data without the L5K form takes it in the Decorated one.
func TestSetInputSetsOneParameter(t *testing.T) {
	data := alarmData("23", "1.25000000e+001", "-1", "[-1610612736,30000,1200]", "[0,7,3]")
	for _, c := range []struct{ name, value, l5kWas, l5k, decWas, dec string }{
		{"Enable", "0", "[[23,", "[[19,", `Name="Enable" DataType="BOOL" Value="1"`, `Name="Enable" DataType="BOOL" Value="0"`},
		{"limit", "-2.5", "9.00000000e+001", "-2.50000000e+000", `Value="90.0"`, `Value="-2.5"`},
		{"Delay", "-7", ",30,", ",-7,", `Value="30"`, `Value="-7"`},
	} {
		want := strings.Replace(strings.Replace(data, c.l5kWas, c.l5k, 1), c.decWas, c.dec, 1)
		if got, err := SetInput(data, alarm(), c.name, c.value); err != nil || got != want {
			t.Errorf("%s: err = %v\n%s", c.name, err, got)
		}
		_, only, _ := strings.Cut(data, "</Data>\n")
		if got, err := SetInput(only, alarm(), c.name, c.value); err != nil || got != strings.Replace(only, c.decWas, c.dec, 1) {
			t.Errorf("%s, Decorated alone: err = %v\n%s", c.name, err, got)
		}
	}
	long := alarm()
	long.Parameters[4].DataType = "LREAL"
	for _, c := range []struct {
		a               *l5x.AddOnInstruction
		name, data, why string
	}{
		{alarm(), "Mask", data, "shown in Hex"},
		{alarm(), "Gone", data, "does not state Gone"},
		{alarm(), "Enable", strings.Replace(data, "[[23,", "[[279,", 1), "BOOL host"},
		{alarm(), "Enable", strings.Replace(data, "[[23,", "[[19,", 1), "Enable is 1 in its Decorated data and 0"},
		{alarm(), "Delay", strings.Replace(data, ",[0,7,3]", "", 1), "not the 7 elements"},
		{long, "Limit", strings.Replace(data, `Name="Limit" DataType="REAL"`, `Name="Limit" DataType="LREAL"`, 1), "an LREAL"},
		// Another parameter than the one to set does not bear the layout out.
		{alarm(), "Delay", strings.Replace(data, `Value="90.0"`, `Value="91.0"`, 1), "parameter Limit is 91.0 in its Decorated data"},
		// An L5K form that is there and does not read is not left as it is.
		{alarm(), "Delay", strings.NewReplacer("<![CDATA[", "", "]]></Data>", "</Data>", "]]>", "").Replace(data), "L5K data does not read"},
		{alarm(), "Delay", strings.Replace(data, `<Data Format="L5K">`, `<Data Format="L5K" Use="x">`, 1), "L5K data does not read"},
	} {
		if got, err := SetInput(c.data, c.a, c.name, "1"); err == nil || got != "" || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.why)
		}
	}
}
