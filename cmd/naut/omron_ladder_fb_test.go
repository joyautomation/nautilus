package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
	"github.com/joyautomation/nautilus/omron/cxp"
)

func TestOmronLadderFBTools(t *testing.T) {
	const resource = "Resource[0]"
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, fixture := range []struct {
		name, source, settings, model string
		checkVersion                  string
	}{
		{"scalar", "../../omron/commission/testdata/cj1m-new4/source.cxp", "n1-example-settings.json", codec.CJ1MCPU21, ""},
		{"in-out-bool", "../../omron/compiler/testdata/cj1h-inout-v4.cxp", "n1-inout-v4-settings.json", codec.CJ1HCPU65, "4.0"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			doc, err := cxp.Read(read(fixture.source))
			if err != nil {
				t.Fatal(err)
			}
			doc.Encoding = "utf-8"
			raw, err := doc.MarshalCXT()
			if err != nil {
				t.Fatal(err)
			}
			source := string(raw)
			doc, err = cxp.Read(raw)
			if err != nil {
				t.Fatal(err)
			}
			graph, err := omronLadderModel(doc, resource)
			if err != nil {
				t.Fatal(err)
			}
			if graph.FBs == nil || graph.FBs.Issue != "" {
				t.Fatalf("missing FB catalog: %+v", graph.FBs)
			}
			var instances []string
			for _, definition := range graph.FBs.Definitions {
				inOutBOOL := len(definition.Ports) == 1 && definition.Ports[0].Usage == 4 && definition.Ports[0].Type == "BOOL"
				if inOutBOOL == (fixture.name == "in-out-bool") {
					instances = append(instances, definition.Instances...)
				}
			}
			var entry omronCXTRung
			for _, row := range graph.Rungs {
				if item := graph.CXT[row.Line]; item.FB != nil && slices.Contains(instances, item.FB.Instance) {
					entry = item
					break
				}
			}
			if entry.FB == nil {
				t.Fatalf("missing saved instances or graphical call for %s: %+v", fixture.name, graph.FBs)
			}
			program, _, _ := strings.Cut(entry.Path, ".Sections.")
			original, err := doc.PlanFBCall(program, entry.Path)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			writeManifest := func(timer, version string) {
				t.Helper()
				manifest, err := json.Marshal(omronProject{SchemaVersion: 1, Model: fixture.model, TimerMode: timer, Resource: resource, CheckVersion: version})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "cj1.json"), manifest, 0600); err != nil {
					t.Fatal(err)
				}
			}
			writeManifest("bcd", fixture.checkVersion)
			data := read("../../omron/compiler/testdata/" + fixture.settings)
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			settings, err := parseOmronImageSettings(data)
			if err != nil {
				t.Fatal(err)
			}
			profile := codec.Profile{Model: fixture.model, TimerCounterMode: codec.TimerModeBCD}
			compiled, err := compiler.CompileCXPImage(profile, doc, resource, settings)
			if err != nil {
				t.Fatal(err)
			}
			request := omronLadderEditRequest{Source: source, Path: entry.Path, FB: omronFBValues(original), ProjectDir: dir, Op: &ld.EditOp{Type: "rebindFBCall"}}
			request.FB.Enable = "W0.15"
			edit, err := omronLadderTextEdit(request)
			if err != nil {
				t.Fatal(err)
			}
			updated := applyLdEdits(source, []ld.TextEdit{edit})
			after, err := cxp.Read([]byte(updated))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := after.PlanFBCall(program, entry.Path)
			if err != nil || plan.Enable.Source != "W0.15" || plan.Instance != original.Instance {
				t.Fatalf("wrong native graphical call: %+v (%v)", plan, err)
			}
			request.FB.Enable = "D0"
			if _, err := omronLadderTextEdit(request); err == nil {
				t.Fatal("compiler accepted an invalid EN operand")
			}
			request.FB = omronFBValues(original)
			writeManifest("binary", "")
			if _, err := omronLadderTextEdit(request); err == nil {
				t.Fatal("binary profile accepted a graphical FB call")
			}
			writeManifest("bcd", "3.0")
			if fixture.name == "in-out-bool" {
				if _, err := omronLadderTextEdit(request); err == nil || !strings.Contains(err.Error(), "4.0") {
					t.Fatalf("a version 3.0 project accepted In Out BOOL: %v", err)
				}
			}
			writeManifest("bcd", fixture.checkVersion)
			removed, err := omronLadderTextEdit(omronLadderEditRequest{Source: source, Path: entry.Path, Op: &ld.EditOp{Type: "deleteRung"}})
			if err != nil {
				t.Fatal(err)
			}
			request.Source = applyLdEdits(source, []ld.TextEdit{removed})
			request.Op.Type = "insertFBCall"
			task, err := doc.SourceForProgram(program)
			if err != nil {
				t.Fatal(err)
			}
			for _, section := range task.Sections {
				for i, rung := range section.Rungs {
					if rung.Path == entry.Path && i > 0 {
						request.Path = section.Rungs[i-1].Path
					}
				}
			}
			inserted, err := omronLadderTextEdit(request)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := cxp.Read([]byte(applyLdEdits(request.Source, []ld.TextEdit{inserted})))
			if err != nil {
				t.Fatal(err)
			}
			image, err := compiler.CompileCXPImage(profile, restored, resource, settings)
			if err != nil || !bytes.Equal(image.Bytes(), compiled.Bytes()) {
				t.Fatalf("insertion did not reproduce the native call image: %v", err)
			}
		})
	}
}
