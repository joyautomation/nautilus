package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A controller-scoped Add-On Instruction instance one routine calls and
// others read is a global instance; anything that could give it a second
// caller keeps it refused.

type sharedRoutine struct {
	name, typ string // "Program/Routine", "RLL" | "ST" | "FBD"
	body      []string
}

func sharedGlobalExport(routines ...sharedRoutine) []byte {
	var progs []string
	byProg := map[string]string{}
	for _, r := range routines {
		prog, name, _ := strings.Cut(r.name, "/")
		if _, ok := byProg[prog]; !ok {
			progs = append(progs, prog)
		}
		var body strings.Builder
		for i, line := range r.body {
			switch r.typ {
			case "RLL":
				fmt.Fprintf(&body, "<Rung Number=\"%d\" Type=\"N\">\n<Text>\n<![CDATA[%s]]>\n</Text>\n</Rung>\n", i, line)
			case "ST":
				fmt.Fprintf(&body, "<Line Number=\"%d\">\n<![CDATA[%s]]>\n</Line>\n", i, line)
			default:
				body.WriteString(line + "\n")
			}
		}
		open, end := "<RLLContent>", "</RLLContent>"
		switch r.typ {
		case "ST":
			open, end = "<STContent>", "</STContent>"
		case "FBD":
			open, end = `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">`+"\n<Sheet Number=\"1\">", "</Sheet>\n</FBDContent>"
		}
		byProg[prog] += fmt.Sprintf("<Routine Name=%q Type=%q>\n%s\n%s%s\n</Routine>\n", name, r.typ, open, body.String(), end)
	}
	var programs, scheduled strings.Builder
	for _, p := range progs {
		fmt.Fprintf(&programs, "<Program Name=%q TestEdits=\"false\" Disabled=\"false\" UseAsFolder=\"false\">\n<Tags/>\n<Routines>\n%s</Routines>\n</Program>\n", p, byProg[p])
		fmt.Fprintf(&scheduled, "<ScheduledProgram Name=%q/>\n", p)
	}
	head, _, _ := strings.Cut(sharedAOIExport, "<Tags>\n<Tag Name=\"Lamp\"")
	head = strings.Replace(head, "</AddOnInstructionDefinitions>", `<AddOnInstructionDefinition Name="Put" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="O" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[OTE(O);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>`, 1)
	head = strings.Replace(head, `<Parameter Name="Q"`, `<Parameter Name="In" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>`+"\n"+`<Parameter Name="Q"`, 1)
	return []byte(head + `<Tags>
<Tag Name="Lamp" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Beat" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Copy" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Putter" TagType="Base" DataType="Put" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
` + programs.String() + `</Programs>
<Tasks>
<Task Name="MainTask" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500">
<ScheduledPrograms>
` + scheduled.String() + `</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`)
}

func sharedRLL(name string, rungs ...string) sharedRoutine { return sharedRoutine{name, "RLL", rungs} }
func sharedST(name string, lines ...string) sharedRoutine {
	return sharedRoutine{name, "ST", lines}
}

// sharedText is the imported text of each routine, whether Beat is
// declared VAR_EXTERNAL or VAR in it, and what was refused.
func sharedText(p *Project) string {
	var b strings.Builder
	for name, src := range p.Files {
		if !strings.HasPrefix(name, "lib/") {
			fmt.Fprintf(&b, "== %s\n%s", name, src)
		}
	}
	for _, n := range p.Notes {
		fmt.Fprintf(&b, "note %s %s: %s %s\n", n.Owner, n.Reason, n.Text, n.Why)
	}
	return b.String()
}

func TestSharedAOIInstanceBecomesGlobal(t *testing.T) {
	caller := sharedRLL("Fill/Caller", "Pulse(Beat);")
	file := func(p *Project, prefix string) string {
		for name, src := range p.Files {
			if strings.HasPrefix(name, prefix) {
				return string(src)
			}
		}
		t.Fatalf("no file %s: %s", prefix, sharedText(p))
		return ""
	}
	declared := func(src string) bool {
		return strings.Contains(src, "VAR_EXTERNAL") && strings.Contains(src, "Beat : Pulse;")
	}
	beatType := func(p *Project) string {
		for _, line := range strings.Split(string(p.Files["tags/logix.yaml"]), "\n") {
			if strings.Contains(line, "name: Beat,") {
				return line
			}
		}
		return ""
	}

	t.Run("two programs", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(caller, sharedRLL("Drain/Reader", "XIC(Beat.Q)OTE(Lamp);", "XIC(Lamp)OTE(Beat.In);")))
		for _, f := range []string{"Fill", "Drain"} {
			if src := file(p, f); !declared(src) || strings.Contains(src, "not imported") {
				t.Errorf("%s: %s", f, src)
			}
		}
		if got := beatType(p); !strings.Contains(got, "role: state, type: Pulse") {
			t.Errorf("tag entry %q", got)
		}
	})

	t.Run("two callers", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(caller, sharedRLL("Drain/Main", "Pulse(Beat);"), sharedRLL("Show/Reader", "XIC(Beat.Q)OTE(Lamp);")))
		out := sharedText(p)
		const why = "Beat is an Add-On Instruction instance routines Fill/Caller and Drain/Main both call; a nautilus instance has one caller"
		for _, f := range []string{"Fill", "Drain", "Show"} {
			if src := file(p, f); declared(src) || !strings.Contains(src, why) {
				t.Errorf("%s should be refused, naming the callers:\n%s", f, out)
			}
		}
	})

	t.Run("reader writes an output", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(caller, sharedRLL("Drain/Reader", "XIC(Lamp)OTE(Beat.Q);", "XIC(Beat.Q)OTE(Lamp);", "COP(Beat,Copy,1);")))
		src := file(p, "Drain")
		if !declared(src) || !strings.Contains(src, "Beat.Q writes what is not an input of Beat; only routine Fill/Caller, which calls it, may") ||
			!strings.Contains(src, "Beat is used whole outside the routine that calls it") || !strings.Contains(src, "( Lamp )") {
			t.Errorf("only the write of Q and the whole-instance rung are left out:\n%s", src)
		}
		// A kept rung would name the block tag as a value, which naut
		// check refuses.
		if strings.Contains(src, "@logix verbatim") {
			t.Errorf("rungs naming a global instance are not kept as Logix text:\n%s", src)
		}
		if strings.Contains(file(p, "Fill"), "not imported") {
			t.Errorf("the caller is carried:\n%s", file(p, "Fill"))
		}
	})

	t.Run("whole instance handed to a block", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(caller, sharedRLL("Drain/Reader", "Pulse(Copy,Beat);", "XIC(Beat.Q)OTE(Lamp);")))
		if src := file(p, "Fill"); declared(src) || !strings.Contains(src, "shared-instance") {
			t.Errorf("a block may call what it is handed:\n%s", sharedText(p))
		}
	})

	t.Run("ST", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(sharedST("Fill/Caller", "Pulse(Beat);"),
			sharedST("Drain/Reader", "Lamp := Beat.Q;", "Beat.In := Lamp;"),
			sharedST("Show/Writer", "Beat.Q := Lamp;")))
		for _, f := range []string{"Fill", "Drain"} {
			if src := file(p, f); !declared(src) || strings.Contains(src, "NOT deployable") {
				t.Errorf("%s:\n%s", f, sharedText(p))
			}
		}
		if src := file(p, "Show"); !strings.Contains(src, "NOT deployable") || !strings.Contains(sharedText(p), "Beat.Q writes what is not an input of Beat") {
			t.Errorf("the routine writing Q is incomplete:\n%s", sharedText(p))
		}
	})

	t.Run("ST output operand", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(sharedST("Fill/Caller", "Pulse(Beat);"), sharedST("Drain/Writer", "Put(Putter, Beat.Q);")))
		if out := sharedText(p); !strings.Contains(out, "Beat.Q writes what is not an input of Beat") {
			t.Errorf("a call's Output operand writes it:\n%s", out)
		}
	})

	t.Run("FBD reader", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(caller, sharedRoutine{"Drain/Sheet", "FBD", []string{
			`<IRef ID="0" X="20" Y="20" Operand="Beat.Q" HideDesc="false"/>`,
			`<ORef ID="1" X="300" Y="20" Operand="Lamp" HideDesc="false"/>`,
			`<Wire FromID="0" ToID="1"/>`,
		}}))
		if src := file(p, "Drain"); !declared(src) || !strings.Contains(src, "Beat.Q") {
			t.Errorf("FBD reader:\n%s", sharedText(p))
		}
	})

	t.Run("FBD writes an output", func(t *testing.T) {
		p := mustImport(t, sharedGlobalExport(caller, sharedRoutine{"Drain/Sheet", "FBD", []string{
			`<IRef ID="0" X="20" Y="20" Operand="Lamp" HideDesc="false"/>`,
			`<ORef ID="1" X="300" Y="20" Operand="Beat.Q" HideDesc="false"/>`,
			`<Wire FromID="0" ToID="1"/>`,
		}}))
		if out := sharedText(p); !strings.Contains(out, "Beat.Q writes what is not an input of Beat") {
			t.Errorf("FBD writer:\n%s", out)
		}
	})

	t.Run("no caller", func(t *testing.T) {
		doc := sharedGlobalExport(sharedRLL("Fill/One", "XIC(Beat.Q)OTE(Lamp);"), sharedRLL("Drain/Two", "XIC(Beat.Q)OTE(Lamp);"))
		p := mustImport(t, doc)
		if !declared(file(p, "Fill")) || !declared(file(p, "Drain")) {
			t.Errorf("no caller is seen, and none is hidden:\n%s", sharedText(p))
		}
		// A source-protected routine may be the caller, or a second one.
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		f.Controller.Programs[0].EncodedRoutines = []*l5x.EncodedRoutine{{Name: "Secret", Type: "RLL"}}
		p, err = Import(f, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if declared(file(p, "Fill")) || !strings.Contains(sharedText(p), "shared-instance") {
			t.Errorf("a hidden caller is possible:\n%s", sharedText(p))
		}
		f, err = l5x.Parse(sharedGlobalExport(caller, sharedRLL("Drain/Reader", "XIC(Beat.Q)OTE(Lamp);")))
		if err != nil {
			t.Fatal(err)
		}
		f.Controller.Programs[1].EncodedRoutines = []*l5x.EncodedRoutine{{Name: "Secret", Type: "RLL"}}
		p, err = Import(f, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if declared(file(p, "Fill")) || !strings.Contains(sharedText(p), "shared-instance") {
			t.Errorf("a hidden second caller is possible:\n%s", sharedText(p))
		}
	})
}
