package writer_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// stRoundTripDoc is a one-program export whose ST routine body is body.
func stRoundTripDoc(body string) string {
	var lines strings.Builder
	for i, l := range strings.Split(body, "\n") {
		fmt.Fprintf(&lines, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, strings.ReplaceAll(l, "]]>", "]]]]><![CDATA[>"))
	}
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Cmt" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Cmt" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<Programs>
<Program Name="Line" TestEdits="false" MainRoutineName="Calc" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Shared" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Level" TagType="Base" DataType="REAL" Radix="Float" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Out" TagType="Base" DataType="REAL" Radix="Float" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Alarm" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="n" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="i" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Calc" Type="ST">
<STContent>
` + lines.String() + `</STContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Line"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`
}

// importThenWrite imports the export and writes its ST routine back, and
// returns the routine's text on both sides.
func importThenWrite(t *testing.T, body string) (in, out string) {
	t.Helper()
	f, err := l5x.Parse([]byte(stRoundTripDoc(body)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range p.RoutineResults {
		if r.Language != "st" {
			continue
		}
		if !r.Complete {
			t.Fatalf("import incomplete: %v", r.Reasons)
		}
		doc, diags, err := writer.WriteRoutine(r.File, string(p.Files[r.File]), writer.Options{Controller: "Cmt", Program: r.Program, Routine: r.Routine})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%v %v\n%s", err, diags, p.Files[r.File])
		}
		w, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		return f.Controller.Programs[0].Routines[0].Text, w.Controller.Programs[0].Routines[0].Text
	}
	t.Fatal("no ST routine imported")
	return
}

// An untouched Studio routine goes back as Studio had it: its comments of
// every form, its blank lines and indentation, `Shared + 1` with no added
// parentheses (logix-st-comments, logix-diff-st-parens).
func TestUntouchedSTRoutineGoesBackByteForByte(t *testing.T) {
	bodies := map[string]string{
		"comments and layout": `// Calc: the line's counter
Shared := Shared + 1;   // one more

(* block comment
   over two lines *)
if Level > 80.0 and Alarm = 0 then
	/* inside the branch */
	Alarm := 1;
	Out := Level * 2.5 + 1.0;   (* scaled *)
else // the other way
	Alarm := 0;
end_if;
for i := 1 to 3 do
	n := n + i;
end_for;
// the last word`,
		"parentheses as written": "Out := (Level + 1.0) * 2.0;\nOut := ((Level));\nAlarm := (Level > 1.0);\nn := (Shared + 1) * (n - 1);",
		"comments only":          "// nothing yet\n(* really nothing *)",
		"non-ASCII and ]]>":      "// Füllstand ≥ 80 %, 温度\nOut := Level; (* a ]]> inside *)",
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			in, out := importThenWrite(t, body)
			if in != out {
				t.Errorf("not byte for byte:\n--- in\n%s\n--- out\n%s", in, out)
			}
		})
	}
}
