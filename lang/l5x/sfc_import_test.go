package l5x

import (
	"errors"
	"strings"
	"testing"
)

// The docs say vendor SFC import is not supported (SFC-045): a Logix SFC
// routine is kept verbatim in the parse, never converted, and the ladder
// import names it as skipped rather than quietly dropping it.
func TestVendorSFCRoutineIsRefused(t *testing.T) {
	const src = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="Seq" TargetType="Program" ContainsContext="true">
<Controller Use="Context" Name="Plant">
<Programs Use="Context">
<Program Use="Target" Name="Seq" MainRoutineName="Chart">
<Routines>
<Routine Name="Chart" Type="SFC">
<SFCContent>
<Step ID="0" X="100" Y="100" Name="Step_000" InitialStep="true"/>
</SFCContent>
</Routine>
</Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Ladder(f, LadderOptions{})
	if err == nil {
		t.Fatal("Ladder accepted an export holding only an SFC routine")
	}
	for _, want := range []string{"no ladder routines to draw", "Seq/Chart (SFC)", "Logix outline"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q is missing %q", err, want)
		}
	}
}

// An export with the controller and its modules and no routine at all is a
// hardware configuration, and the error says so, with what it does hold.
func TestLadderNamesAHardwareOnlyExport(t *testing.T) {
	src := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Rig" TargetType="Controller">
<Controller Use="Target" Name="Rig" ProcessorType="1756-L83E" MajorRev="38" MinorRev="11">
<Modules>
<Module Name="Local" CatalogNumber="1756-L83E" ParentModule="Local" ParentModPortId="1"/>
<Module Name="DI1" CatalogNumber="1756-IB16" ParentModule="Local" ParentModPortId="1"/>
<Module Name="DO2" CatalogNumber="1756-OB16E" ParentModule="Local" ParentModPortId="1"/>
</Modules>
</Controller>
</RSLogix5000Content>
`
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Ladder(f, LadderOptions{AOIs: true})
	var nl *NoLadderError
	if !errors.As(err, &nl) {
		t.Fatalf("err = %v, want a NoLadderError", err)
	}
	if nl.Modules != 2 || len(nl.Routines) != 0 {
		t.Errorf("modules %d routines %v, want 2 and none (Local is the controller)", nl.Modules, nl.Routines)
	}
	if want := "no routines to draw: this export is a hardware configuration (controller Rig (1756-L83E), 2 modules)"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q, want %q", err, want)
	}
}
