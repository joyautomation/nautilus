package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
	"github.com/joyautomation/nautilus/omron/cxp"
)

func TestOmronLadderNew4(t *testing.T) {
	data, err := os.ReadFile("../../omron/commission/testdata/cj1m-new4/source.cxp")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := cxp.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	model, err := omronLadderModel(doc, "Resource[0]")
	if err != nil {
		t.Fatal(err)
	}
	var sections []string
	for _, comment := range model.Comments {
		sections = append(sections, comment.Text)
	}
	want := []string{
		"TK0 · MotorDrive_LIFT_1 · POWER", "TK0 · MotorDrive_LIFT_1 · UP",
		"TK0 · MotorDrive_LIFT_1 · DOWN", "TK0 · MotorDrive_LIFT_1 · END",
		"TK1 · NewProgram1 · HM", "TK1 · NewProgram1 · Doors", "TK1 · NewProgram1 · END",
	}
	if !slices.Equal(sections, want) || len(model.Rungs) != 51 {
		t.Fatalf("got %d rows and sections %q", len(model.Rungs), sections)
	}
	rung := func(name string) ld.Rung {
		t.Helper()
		for _, row := range model.Rungs {
			if row.Name == name && row.Line > 0 {
				return row
			}
		}
		t.Fatalf("missing %s", name)
		return ld.Rung{}
	}
	power := rung("TK0 · POWER · R2")
	if len(power.Elements) != 4 || !power.Elements[0].Neg ||
		power.Elements[1].Kind != "branch" || len(power.Elements[1].Legs) != 2 ||
		power.Elements[1].Legs[0][0].Ref != "L1_DOWN" || power.Elements[1].Legs[1][0].Ref != "L1_UP" ||
		power.Elements[3].Text != "UP(521)" || len(power.Coils) != 1 || power.Coils[0].Mode != "S" {
		t.Fatalf("unexpected power rung: %+v", power)
	}
	fb := rung("TK0 · POWER · R4")
	if len(fb.Elements) != 2 || fb.Elements[0].Ref != "ON" || fb.Elements[1].Inst != "BLINK_L1" ||
		fb.Elements[1].Args != "PV := #100, PN := #100, IN := L1_RBR, OUT => W1.01" {
		t.Fatalf("unexpected FB call: %+v", fb)
	}
	saved, restored := rung("TK0 · UP · R3.1"), rung("TK0 · UP · R3.2")
	if saved.EndLine >= restored.Line || len(saved.Elements) != 6 ||
		saved.Elements[1].Ref != "TR0" || saved.Elements[1].Mode != "TR" ||
		saved.Elements[3].Ref != "TR1" || saved.Elements[3].Mode != "TR" ||
		len(restored.Elements) != 1 || len(restored.Elements[0].Legs) != 2 ||
		restored.Elements[0].Legs[0][0].Ref != "TR1" || restored.Elements[0].Legs[1][0].Ref != "TR0" {
		t.Fatalf("unexpected temporary relay sequence: %+v, %+v", saved, restored)
	}
	if empty := rung("TK1 · HM · R0"); len(empty.Elements) != 0 || len(empty.Coils) != 0 {
		t.Fatalf("expected an empty rung: %+v", empty)
	}

	modified, err := cxp.Read([]byte(strings.Replace(string(doc.Source), "UP(521)", "UNKNOWN(999)", 1)))
	if err != nil {
		t.Fatal(err)
	}
	model, err = omronLadderModel(modified, "Resource[0]")
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Rungs) != 50 || len(model.Comments) != 8 ||
		!strings.Contains(model.Comments[1].Text, "diagram unavailable") ||
		!strings.Contains(model.Comments[1].Text, "SET ON") {
		t.Fatalf("unsupported rung should show its source in place: %+v", model.Comments)
	}
}

func TestOmronLadderEditStarter(t *testing.T) {
	const program = "Resource[0].Programs.Program[0]"
	const rung = program + ".Sections.Sec[0].ProgramData.R[0]"
	source := string(omronStarterSource)
	doc, err := cxp.Read([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := omronLadderModel(doc, "Resource[0]")
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Rungs) != 1 || graph.CXT[graph.Rungs[0].Line].Path != rung {
		t.Fatalf("starter END rung has no editing target: %+v", graph.CXT)
	}

	const text = "LD W0.00\nANDNOT W0.02\nSET W0.01\nEND"
	edit, err := omronLadderTextEdit(omronLadderEditRequest{Source: source, Path: rung, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	got := applyLdEdits(source, []ld.TextEdit{edit})
	want := strings.Replace(source, `SL:="END"`, `SL:="`+text+`"`, 1)
	if got != want {
		t.Fatalf("edit changed source outside the target mnemonic field:\n%s", got)
	}
	doc, err = cxp.Read([]byte(got))
	if err != nil {
		t.Fatal(err)
	}
	graph, err = omronLadderModel(doc, "Resource[0]")
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Rungs) != 2 || graph.Rungs[1].Elements[0].Fn != "END" {
		t.Fatalf("expected logic followed by the terminal instruction: %+v", graph.Rungs)
	}
	form := graph.CXT[graph.Rungs[0].Line]
	if !form.Editable || form.Path != rung {
		t.Fatalf("unexpected graphical edit metadata: %+v", form)
	}
	body, err := compiler.CompileCXPProgramBody(codec.Profile{Model: codec.CJ1MCPU21, TimerCounterMode: codec.TimerModeBCD}, doc, program)
	if err != nil || !body.HasEnd || len(body.Spans) != 4 {
		t.Fatalf("compiler did not accept the edited rung: %+v, %v", body, err)
	}

	for _, invalid := range []string{"LD W0.00\nOUT W0.01", "END\nLD W0.00\nOUT W0.01\nEND", "LD W0.00\nEND"} {
		if _, err := omronLadderTextEdit(omronLadderEditRequest{Source: got, Path: rung, Text: invalid}); err == nil {
			t.Errorf("accepted invalid edit %q", invalid)
		}
	}
}

func TestOmronLadderEditPreservesRawFieldAndLineEndings(t *testing.T) {
	const rung = "Resource[0].Programs.Program[0].Sections.Sec[0].ProgramData.R[0]"
	const oldPayload = "LD W0.00\nOUT W0.01\nEND"
	const newPayload = "LDNOT W0.00\nOUT W0.01\nEND"
	source := strings.Replace(string(omronStarterSource), `SL:="END";`,
		"Com:=\"Rung note\";\n              SL:=\n              $?St$Bk?_#[0]\n"+oldPayload+"\n              $?St$Bk?_#[0]", 1)
	source = strings.ReplaceAll(source, "\n", "\r\n")
	edit, err := omronLadderTextEdit(omronLadderEditRequest{Source: source, Path: rung, Text: newPayload})
	if err != nil {
		t.Fatal(err)
	}
	got := applyLdEdits(source, []ld.TextEdit{edit})
	want := strings.Replace(source, "LD W0.00", "LDNOT W0.00", 1)
	if got != want {
		t.Fatalf("edit changed CXT layout or other fields:\n%s", got)
	}
}

func TestOmronLadderNativeOperations(t *testing.T) {
	const program = "Resource[0].Programs.Program[0]"
	const firstRung = program + ".Sections.Sec[0].ProgramData.R[0]"
	original := strings.ReplaceAll(string(omronStarterSource), "\n", "\r\n")
	source := original
	apply := func(op ld.EditOp) {
		t.Helper()
		edit, err := omronLadderTextEdit(omronLadderEditRequest{Source: source, Path: firstRung, Op: &op})
		if err != nil {
			t.Fatalf("%s: %v", op.Type, err)
		}
		if edit.Line == 0 {
			t.Fatalf("%s returned no source edit", op.Type)
		}
		source = applyLdEdits(source, []ld.TextEdit{edit})
	}
	apply(ld.EditOp{Type: "addRung"})
	if !strings.Contains(source, "RC:=2;") || !strings.Contains(source, "R[1]:=") ||
		!strings.Contains(source, "SL:=\"LD _\r\nOUT _\"") {
		t.Fatalf("native add did not create a draft rung before END:\n%s", source)
	}
	apply(ld.EditOp{Type: "setRef", Path: []int{0}, Ref: "W0.00"})
	coil := 0
	apply(ld.EditOp{Type: "setRef", Coil: &coil, Ref: "W0.03"})
	apply(ld.EditOp{Type: "wrapBranch", Path: []int{0}})
	apply(ld.EditOp{Type: "setRef", Path: []int{0, 1, 0}, Ref: "/W0.01"})
	apply(ld.EditOp{Type: "insert", Kind: "contact", Index: 1})
	apply(ld.EditOp{Type: "setRef", Path: []int{1}, Ref: "W0.02"})
	apply(ld.EditOp{Type: "setCoilMode", Coil: &coil, Mode: "S"})
	want := "LD W0.00\r\nLDNOT W0.01\r\nORLD\r\nAND W0.02\r\nSET W0.03"
	if !strings.Contains(source, want) || strings.Contains(strings.ReplaceAll(source, "\r\n", ""), "\n") {
		t.Fatalf("native operations did not preserve CXT line endings or branch shape:\n%s", source)
	}
	doc, err := cxp.Read([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	body, err := compiler.CompileCXPProgramBody(codec.Profile{Model: codec.CJ1MCPU21, TimerCounterMode: codec.TimerModeBCD}, doc, program)
	if err != nil || !body.HasEnd || len(body.Spans) != 6 {
		t.Fatalf("compiler did not accept the edited CXT: %+v, %v", body, err)
	}
	apply(ld.EditOp{Type: "deleteRung"})
	if source != original {
		t.Fatalf("add/edit/delete altered the original CXT outside its new rung:\n%s", source)
	}
}

func TestOmronLadderDeleteReadOnlyRung(t *testing.T) {
	const firstRung = "Resource[0].Programs.Program[0].Sections.Sec[0].ProgramData.R[0]"
	original := string(omronStarterSource)
	add, err := omronLadderTextEdit(omronLadderEditRequest{
		Source: original, Path: firstRung, Op: &ld.EditOp{Type: "addRung"},
	})
	if err != nil {
		t.Fatal(err)
	}
	starter := applyLdEdits(original, []ld.TextEdit{add})
	tests := []struct {
		name, body string
		deletable  bool
	}{
		{"native timer", "SL:=\"LD W0.00\nTIM 0 #0010\";", true},
		{"source fallback", "SL:=\"NOP\";", true},
		{"graphical fallback", `[0]:="Synthetic";`, true},
		{"contains END", "SL:=\"LD W0.00\nEND(001)\nOUT W0.01\";", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(starter, "SL:=\"LD _\nOUT _\";", tc.body, 1)
			doc, err := cxp.Read([]byte(source))
			if err != nil {
				t.Fatal(err)
			}
			model, err := omronLadderModel(doc, "Resource[0]")
			if err != nil {
				t.Fatal(err)
			}
			var metadata omronCXTRung
			for _, rung := range model.CXT {
				if rung.Path == firstRung {
					metadata = rung
				}
			}
			if metadata.Path != firstRung || metadata.Editable || metadata.Deletable != tc.deletable {
				t.Fatalf("wrong delete capability: %+v", metadata)
			}
			edit, err := omronLadderTextEdit(omronLadderEditRequest{
				Source: source, Path: firstRung, Op: &ld.EditOp{Type: "deleteRung"},
			})
			if !tc.deletable {
				if err == nil || !strings.Contains(err.Error(), "END is protected") {
					t.Fatalf("END rung was not protected: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := applyLdEdits(source, []ld.TextEdit{edit}); got != original {
				t.Fatalf("deletion changed the surrounding CXT:\n%s", got)
			}
		})
	}
}
