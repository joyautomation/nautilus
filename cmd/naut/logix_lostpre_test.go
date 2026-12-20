package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lostTimerEl(typ string, pre, acc int) string {
	if typ == "TIMER" {
		return fmt.Sprintf(`<Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="%d"/><DataValueMember Name="EN" DataType="BOOL" Value="0"/><DataValueMember Name="TT" DataType="BOOL" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/></Structure>`, pre, acc)
	}
	return fmt.Sprintf(`<Structure DataType="COUNTER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="%d"/><DataValueMember Name="CU" DataType="BOOL" Value="0"/><DataValueMember Name="CD" DataType="BOOL" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/><DataValueMember Name="OV" DataType="BOOL" Value="0"/><DataValueMember Name="UN" DataType="BOOL" Value="0"/></Structure>`, pre, acc)
}

func lostArrTag(name, typ string, dim int, pres []int, acc int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<Tag Name="%s" TagType="Base" DataType="%s" Dimensions="%d" Constant="false" ExternalAccess="Read/Write">%s<Data Format="Decorated"><Array DataType="%s" Dimensions="%d">`, name, typ, dim, lostL5K(pres, acc, dim), typ, dim)
	for i := 0; i < dim; i++ {
		fmt.Fprintf(&b, `<Element Index="[%d]">%s</Element>`, i, lostTimerEl(typ, pres[i], acc))
	}
	b.WriteString(`</Array></Data></Tag>` + "\n")
	return b.String()
}

func lostPlain(name, typ string, pre, acc int) string {
	return fmt.Sprintf(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write"><Data Format="L5K"><![CDATA[[0,%d,%d]]]></Data><Data Format="Decorated">%s</Data></Tag>`+"\n", name, typ, pre, acc, lostTimerEl(typ, pre, acc))
}

const lostBool = `<Tag Name="%s" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data></Tag>` + "\n"
const lostDint = `<Tag Name="%s" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data></Tag>` + "\n"

func lostL5X(progScope bool, tag, rungs string) string {
	base := fmt.Sprintf(lostBool, "Go") + fmt.Sprintf(lostBool, "Out") + fmt.Sprintf(lostBool, "Out2") + fmt.Sprintf(lostDint, "Ix")
	ctrl, prog := base, ""
	if progScope {
		prog = tag
	} else {
		ctrl += tag
	}
	var rl strings.Builder
	for i, r := range lostRungs(rungs) {
		fmt.Fprintf(&rl, `<Rung Number="%d" Type="N"><Text><![CDATA[%s]]></Text></Rung>`+"\n", i, r)
	}
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<Tags>
` + ctrl + `</Tags>
<Programs>
<Program Name="Main" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags>
` + prog + `</Tags>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
` + rl.String() + `</RLLContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500">
<ScheduledPrograms><ScheduledProgram Name="Main"/></ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`
}

func lostRungs(s string) []string { return strings.Split(s, "|") }

func lostL5K(pres []int, acc, dim int) string {
	var e []string
	for i := 0; i < dim; i++ {
		e = append(e, fmt.Sprintf("[0,%d,%d]", pres[i], acc))
	}
	return `<Data Format="L5K"><![CDATA[[` + strings.Join(e, ",") + `]]]></Data>`
}

// lostNote is the text of the import's note for a tag whose PRE or ACC has no
// carrier.
const lostNote = "is not carried, so a write gives the controller 0"

// A TIMER or COUNTER tag's PRE is carried by the call that runs it, so an
// element no call runs loses its PRE (a program's tag starts at zero) and a
// counter's ACC is carried by nothing. The import says so, once per tag,
// naming the elements; where nothing is lost it says nothing.
func TestLogixImportNotesTheTimerPresetsNothingCarries(t *testing.T) {
	type row struct {
		name  string
		pres  []int // an array's elements' PRE; one value is a plain tag
		acc   int
		rungs string
		want  []string // the note's text; none: no such note
	}
	for _, scope := range []string{"prog", "ctrl"} {
		for _, typ := range []string{"TIMER", "COUNTER"} {
			call := map[string]string{"TIMER": "TON(%s,?,?)", "COUNTER": "CTU(%s,?,?)"}[typ]
			run := func(inst string) string { return "XIC(Go)" + fmt.Sprintf(call, inst) + ";" }
			rows := []row{
				{"every element run, PRE 2000/500", []int{2000, 500}, 0, run("Ts[0]") + "|" + run("Ts[1]"), nil},
				{"every element run, same PRE", []int{1000, 1000}, 0, run("Ts[0]") + "|" + run("Ts[1]"), nil},
				{"element 1 not run", []int{2000, 500}, 0, run("Ts[0]"), []string{"Ts (" + typ + "[2]): the export's PRE[1]=500 (no TON, TOF or CTU runs that element) " + lostNote}},
				{"element 1 only read (.DN)", []int{2000, 500}, 0, run("Ts[0]") + "|XIC(Ts[1].DN)OTE(Out);", []string{"PRE[1]=500 (no TON, TOF or CTU runs that element)"}},
				{"nothing runs, one element read", []int{2000, 500}, 0, "XIC(Ts[1].DN)OTE(Out);", []string{"PRE[0]=2000, [1]=500 (no TON, TOF or CTU runs those elements)"}},
				{"nothing runs, element's PRE read", []int{2000, 500}, 0, "XIC(Go)MOV(Ts[1].PRE,Ix);", []string{"PRE[0]=2000, [1]=500"}},
				{"element not run, its PRE zero", []int{2000, 0}, 0, run("Ts[0]"), nil},
				{"computed index (refused, loudly)", []int{2000, 500}, 0, run("Ts[Ix]"), nil},
				{"plain run", []int{2000}, 0, run("Ts"), nil},
			}
			if typ == "COUNTER" {
				rows = append(rows,
					row{"ACC non-zero, all run", []int{2000, 500}, 7, run("Ts[0]") + "|" + run("Ts[1]"), []string{"ACC[0]=7, [1]=7 (a counter's count is state no call carries)"}},
					row{"plain run, ACC non-zero", []int{2000}, 7, run("Ts"), []string{"Ts (COUNTER): the export's ACC=7 (a counter's count is state no call carries) " + lostNote}})
			} else {
				rows = append(rows,
					row{"TON ACC non-zero, all run (recomputed)", []int{2000, 500}, 7, run("Ts[0]") + "|" + run("Ts[1]"), nil})
			}
			if scope == "ctrl" {
				// A controller TIMER nothing runs is a TON with an init: (PT, ET);
				// a COUNTER is untyped, and said so.
				rows = append(rows, row{"plain not run", []int{2000}, 7, "XIC(Go)OTE(Out);", nil})
			}
			if scope == "prog" {
				rows = append(rows,
					row{"nothing names the array", []int{2000, 500}, 0, "XIC(Go)OTE(Out);", []string{"PRE[0]=2000, [1]=500"}},
					row{"plain not run", []int{2000}, 0, "XIC(Go)OTE(Out);", []string{"Ts (" + typ + "): the export's PRE=2000 (no TON, TOF or CTU runs it) " + lostNote}})
				if typ == "COUNTER" {
					rows = append(rows, row{"plain not run, ACC non-zero", []int{2000}, 7, "XIC(Go)OTE(Out);", []string{"PRE=2000 (no TON, TOF or CTU runs it); ACC=7"}})
				}
			}
			for _, r := range rows {
				r := r
				t.Run(scope+" "+typ+" "+r.name, func(t *testing.T) {
					tag := lostPlain("Ts", typ, r.pres[0], r.acc)
					if len(r.pres) > 1 {
						tag = lostArrTag("Ts", typ, len(r.pres), r.pres, r.acc)
					}
					dir := t.TempDir()
					up := filepath.Join(dir, "Mini.L5X")
					if err := os.WriteFile(up, []byte(lostL5X(scope == "prog", tag, r.rungs)), 0o644); err != nil {
						t.Fatal(err)
					}
					said, _ := capture(t, func() int { return runLogix([]string{"import", "--project", filepath.Join(dir, "mini"), up}) })
					if len(r.want) == 0 {
						if strings.Contains(said, lostNote) {
							t.Errorf("a note where nothing is lost:\n%s", said)
						}
						return
					}
					if n := strings.Count(said, lostNote); n != 1 {
						t.Errorf("%d notes, want one:\n%s", n, said)
					}
					for _, want := range r.want {
						if !strings.Contains(said, want) {
							t.Errorf("the import does not say %q:\n%s", want, said)
						}
					}
				})
			}
		}
	}
}

// A controller TIMER or COUNTER array no rung names is not created by a write,
// and the import says that (not the PRE note).
func TestLogixImportNeverRunControllerTimerArrayIsNotedAsNotCreated(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "Mini.L5X")
	if err := os.WriteFile(up, []byte(lostL5X(false, lostArrTag("Ts", "TIMER", 2, []int{2000, 500}, 0), "XIC(Go)OTE(Out);")), 0o644); err != nil {
		t.Fatal(err)
	}
	said, _ := capture(t, func() int { return runLogix([]string{"import", "--project", filepath.Join(dir, "mini"), up}) })
	if !strings.Contains(said, "Ts (TIMER[2]): no nautilus type") || strings.Contains(said, lostNote) {
		t.Errorf("want the not-created note alone:\n%s", said)
	}
}
