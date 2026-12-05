package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// rackProject imports the IOLine export (a 1756-IB16 in slot 1, a
// 1756-OB16E in slot 2, a 1734 adapter) and moves its rack tags into an
// io.yaml of two cards, as a project authored in nautilus would carry
// them. FlowSw keeps its hand-written alias in the tag file.
func rackProject(t *testing.T, list string) string {
	t.Helper()
	dir := t.TempDir()
	var code int
	captureStdout(t, func() int {
		code = runLogixImport([]string{"--project", dir, filepath.Join("..", "..", "lang", "l5x", "testdata", "ioline.L5X")})
		return code
	})
	if code != 0 {
		t.Fatalf("import: exit %d", code)
	}
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tags/logix.yaml", "- { name: FlowAlm, role: output, init: false }\n- { name: FlowSw, role: input, type: BOOL, alias: \"Remote1:1:I.Data.0\" }\n")
	write("plant.yaml", "areas: [{ id: Area1 }]\nequipment:\n  - { id: Line, area: Area1 }\n")
	write("io.yaml", list)
	man, err := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	write("nautilus.yaml", string(man)+"plant: plant.yaml\nio-list: io.yaml\n")
	return dir
}

const rackIOList = `modules:
  - { id: DI1, part: 1756-IB16, slot: 1, kind: DI, channels: 16, alias: "Local:1:I.Data.{ch}" }
  - { id: DO2, part: 1756-OB16E, slot: 2, kind: DO, channels: 16, alias: "Local:2:O.Data.{ch}" }
signals:
  - { signal: Line.StartPB, at: DI1.0, tag: StartPB }
  - { signal: Line.StopPB, at: DI1.1, tag: StopPB }
  - { signal: Line.RunCmd, at: DO2.0, tag: RunCmd, fail: off, allow: { IO020: "DO2 fault mode off, module properties" } }
  - { at: DI1.2, spare: true }
`

// The L5X a Logix build writes carries each rack row's tag as an alias of
// its card's channel, from io.yaml alone, and naut check --target logix
// passes the project the write accepts.
func TestIOListRackAliasesReachTheL5X(t *testing.T) {
	dir := rackProject(t, rackIOList)
	if code := runCheck([]string{"-render=false", "--target", "logix", dir}); code != 0 {
		t.Fatalf("naut check --target logix exit %d", code)
	}
	out := filepath.Join(t.TempDir(), "out.L5X")
	msg, code := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "MainProgram.ld")}) })
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, msg)
	}
	doc, err := l5x.ParseFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tg := range doc.Controller.Tags {
		got[tg.Name] = tg.AliasFor
	}
	for name, want := range map[string]string{"StartPB": "Local:1:I.Data.0", "StopPB": "Local:1:I.Data.1", "RunCmd": "Local:2:O.Data.0", "FlowSw": "Remote1:1:I.Data.0"} {
		if got[name] != want {
			t.Errorf("%s aliases %q, want %q", name, got[name], want)
		}
	}
}

// Check refuses exactly what the write refuses (logix/io-module), with a
// hardware configuration and without one: an I/O list row at its io.yaml
// row, a hand-written alias at the manifest. Before #1706 slice 3b check
// ran no hardware rule, and passed an alias the write refused.
func TestCheckAndWriteAgreeOnAliases(t *testing.T) {
	moved := strings.Replace(strings.Replace(rackIOList, "slot: 2, kind: DO", "slot: 5, kind: DO", 1), "Local:2:O.Data.{ch}", "Local:5:O.Data.{ch}", 1)
	for _, c := range []struct {
		name string
		list string
		tags string // the tag file, "" to keep rackProject's
		noHW bool
		// noTarget drops target.logix: a project's program is still
		// written with its aliases, and no hardware configuration.
		noTarget bool
		at       string // where check reports it
		want     string
		rule     string // "" for logix/io-module
	}{
		{name: "list row, slot the rack lacks", list: moved, at: "io.yaml:7:1:", want: "RunCmd is an alias of Local:5:O.Data.0, and hardware.L5X has no module in slot 5 of the controller's chassis (Local)"},
		{name: "hand-written alias, slot the rack lacks", list: rackIOList, tags: "- { name: FlowAlm, role: output, init: false }\n- { name: FlowSw, role: input, type: BOOL, alias: \"Local:9:I.Data.0\" }\n", at: "nautilus.yaml:", want: "FlowSw is an alias of Local:9:I.Data.0, and hardware.L5X has no module in slot 9"},
		{name: "no hardware", list: rackIOList, noHW: true, at: "io.yaml:5:1:", want: "StartPB is an alias of Local:1:I.Data.0, a point of the module in slot 1 of the controller's chassis (Local), and the project has no hardware configuration to carry it"},
		{name: "no target.logix", list: "modules: []\nsignals: []\n", tags: "- { name: FlowAlm, role: output, init: false }\n- { name: FlowSw, role: input, type: BOOL }\n- { name: RunCmd, role: output, type: BOOL }\n- { name: StartPB, role: input, type: BOOL, alias: \"Local:1:I.Data.0\" }\n- { name: StopPB, role: input, type: BOOL }\n", noTarget: true, at: "nautilus.yaml:", want: "StartPB is an alias of Local:1:I.Data.0, a point of the module in slot 1 of the controller's chassis (Local), and the project has no hardware configuration to carry it"},
		{name: "two hand-written aliases on one output point", list: rackIOList, tags: "- { name: FlowAlm, role: output, type: BOOL, alias: \"Local:2:O.Data.5\" }\n- { name: FlowSw, role: input, type: BOOL, alias: \"Remote1:1:I.Data.0\" }\n- { name: Horn, role: output, type: BOOL, alias: \"local:2:O.Data.5\" }\n", at: "nautilus.yaml:", want: "FlowAlm and Horn are both aliases of the output point local:2:O.Data.5: two tags would drive one output", rule: "logix/alias-shared"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := rackProject(t, c.list)
			if c.tags != "" {
				if err := os.WriteFile(filepath.Join(dir, "tags", "logix.yaml"), []byte(c.tags), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.noTarget {
				man, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
				m := string(man)
				i := strings.Index(m, "target:\n")
				m = m[:i] + m[i+strings.Index(m[i:], "\nplant:")+1:]
				if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(m), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.noHW {
				man, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
				if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(strings.Replace(string(man), "    hardware: hardware.L5X\n", "", 1)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var code int
			stdout := captureStdout(t, func() int {
				code = runCheck([]string{"-render=false", "--target", "logix", dir})
				return code
			})
			line := ""
			for _, l := range strings.Split(stdout, "\n") {
				if strings.Contains(l, c.want) {
					line = l
				}
			}
			rule := "[logix/io-module]"
			if c.rule != "" {
				rule = "[" + c.rule + "]"
			}
			if code != 1 || line == "" || !strings.Contains(line, rule) || !strings.Contains(line, string(filepath.Separator)+c.at) {
				t.Errorf("check: exit %d, want the io-module line at %s\n%s", code, c.at, stdout)
			}
			var wcode int
			wout := captureStdout(t, func() int {
				_, wcode = captureStderr(t, func() int {
					return runLogixWrite([]string{"-o", filepath.Join(t.TempDir(), "o.L5X"), filepath.Join(dir, "MainProgram.ld")})
				})
				return wcode
			})
			if wcode == 0 || !strings.Contains(wout, c.want) || !strings.Contains(wout, rule) {
				t.Errorf("write: exit %d, want the same io-module refusal\n%s", wcode, wout)
			}
		})
	}
}

// A list's Modbus module on a Logix target: nothing on the controller
// would fill its tags, so check refuses it as it refuses a wired instance.
func TestCheckRefusesListModbusModuleOnLogix(t *testing.T) {
	list := rackIOList + "  - { signal: Line.Speed, kind: AI, at: VFD, table: holding, address: 10, format: float32 }\n"
	list = strings.Replace(list, "signals:\n", "  - { id: VFD, driver: modbus, endpoint: 10.0.0.9, unit-id: 1 }\nsignals:\n", 1)
	dir := rackProject(t, list)
	var code int
	stdout := captureStdout(t, func() int {
		code = runCheck([]string{"-render=false", "--target", "logix", dir})
		return code
	})
	if code != 1 || !strings.Contains(stdout, "module VFD of the I/O list (io.yaml) is bound to driver modbus; the Logix writer does not carry driver bindings") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
}

// iolist.RackSlot is writer.RackPoint (iolist is a leaf and imports no
// writer), so a card's slot is checked as the hardware rule reads it.
func TestRackSlotIsRackPoint(t *testing.T) {
	for _, a := range []string{"Local:3:I.Data.{ch}", "Local:3:I.Data.2", "Remote1:2:O.Data.{ch}", "Drive1:I.Ch{ch}", "Local:5:I.Ch{ch}Data", "Program:Main.X", "Tag", "Inputs[{ch}]", "Local::I.Data.0", ":3:I", "A:x:I.Data", "Local:3:I", "A[1]:3:I"} {
		p1, s1, ok1 := iolist.RackSlot(a)
		p2, s2, ok2 := writer.RackPoint(a)
		if p1 != p2 || s1 != s2 || ok1 != ok2 {
			t.Errorf("%s: RackSlot %q %q %v, RackPoint %q %q %v", a, p1, s1, ok1, p2, s2, ok2)
		}
	}
}

// A hardware file that does not read stops check as it stops the write.
func TestCheckRefusesUnreadableHardware(t *testing.T) {
	dir := rackProject(t, rackIOList)
	if err := os.WriteFile(filepath.Join(dir, "hardware.L5X"), []byte("<RSLogix5000Content><Controller Name=\"X\"/></RSLogix5000Content>"), 0o644); err != nil {
		t.Fatal(err)
	}
	var code int
	stdout := captureStdout(t, func() int {
		code = runCheck([]string{"-render=false", "--target", "logix", dir})
		return code
	})
	if code != 1 || !strings.Contains(stdout, "hardware.L5X: no <Modules> section") || !strings.Contains(stdout, "[logix/hardware]") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
}

// naut io render lists each rack row's alias, says the card's fail: is
// its module configuration's, and adds no Modbus bindings for a card.
func TestIORenderRackAliases(t *testing.T) {
	dir := rackProject(t, rackIOList)
	var out, errb strings.Builder
	if code := ioMain([]string{"render", "--project", dir}, &out, &errb); code != 0 {
		t.Fatalf("exit %d\n%s", code, errb.String())
	}
	got := out.String()
	for _, want := range []string{
		"aliases (rack cards: the Logix target writes each tag as an alias of the card's channel):",
		"StartPB  Local:1:I.Data.0  Line.StartPB",
		"RunCmd   Local:2:O.Data.0  Line.RunCmd",
		"recorded, not enforced (rack card DO2's module configuration); where: DO2 fault mode off, module properties",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "bindings:") {
		t.Errorf("a list of cards has no driver bindings:\n%s", got)
	}
}

// Every program of a project carries the project's aliases, not only the
// task's: a second program written without them would carry each rack
// row and hand-written alias as a plain tag.
func TestLogixWriteSecondProgramCarriesAliases(t *testing.T) {
	dir := rackProject(t, rackIOList)
	// A processor that is not the write's default, in the hardware and the
	// target alike: a second program takes the target's processor and
	// revision with its hardware, or its Local module would not match.
	for name, from := range map[string][2]string{
		"hardware.L5X":  {`<Module Name="Local" CatalogNumber="1756-L85E" Vendor="1" ProductType="14" ProductCode="168" Major="38" Minor="11"`, `<Module Name="Local" CatalogNumber="1756-L83E" Vendor="1" ProductType="14" ProductCode="168" Major="36" Minor="11"`},
		"nautilus.yaml": {"    processor: 1756-L85E\n    revision: \"38.11\"\n", "    processor: 1756-L83E\n    revision: \"36.11\"\n"},
	} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !strings.Contains(string(raw), from[0]) {
			t.Fatalf("%s: %v, or no %q", name, err, from[0])
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Replace(string(raw), from[0], from[1], 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src, err := os.ReadFile(filepath.Join(dir, "MainProgram.ld"))
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "Other.ld")
	if err := os.WriteFile(other, []byte(strings.ReplaceAll(string(src), "MainProgram", "Other")), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "other.L5X")
	if msg, code := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, other}) }); code != 0 {
		t.Fatalf("write: exit %d\n%s", code, msg)
	}
	doc, err := l5x.ParseFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tg := range doc.Controller.Tags {
		got[tg.Name] = tg.AliasFor
	}
	for name, want := range map[string]string{"StartPB": "Local:1:I.Data.0", "RunCmd": "Local:2:O.Data.0", "FlowSw": "Remote1:1:I.Data.0"} {
		if got[name] != want {
			t.Errorf("%s aliases %q, want %q", name, got[name], want)
		}
	}
}

// The bench's manifest (bindings off, no target.logix) carries no
// aliases, so a Logix build of it is refused by check and by the write:
// its rack rows would be plain tags no card fills.
func TestBenchManifestRefusedOnLogix(t *testing.T) {
	dir := rackProject(t, rackIOList)
	man, err := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	bench := string(man)
	if i := strings.Index(bench, "target:\n"); i >= 0 {
		end := strings.Index(bench[i:], "\nplant:")
		bench = bench[:i] + bench[i+end+1:]
	}
	bench = strings.Replace(bench, "io-list: io.yaml\n", "io-list: { file: io.yaml, bind: false }\n", 1)
	if strings.Contains(bench, "logix:") {
		t.Fatalf("target still in the bench manifest:\n%s", bench)
	}
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(bench), 0o644); err != nil {
		t.Fatal(err)
	}
	const want = "the I/O list (io.yaml) has rack rows and bindings off (io-list: bind: false), so it carries no aliases"
	var code int
	stdout := captureStdout(t, func() int {
		code = runCheck([]string{"-render=false", "--target", "logix", dir})
		return code
	})
	if code != 1 || !strings.Contains(stdout, want) {
		t.Errorf("check: exit %d\n%s", code, stdout)
	}
	msg, wcode := captureStderr(t, func() int {
		return runLogixWrite([]string{"-o", filepath.Join(t.TempDir(), "o.L5X"), filepath.Join(dir, "MainProgram.ld")})
	})
	if wcode == 0 || !strings.Contains(msg, want) {
		t.Errorf("write: exit %d\n%s", wcode, msg)
	}
}

// Two hand-written aliases of one INPUT point are legal on Logix and occur
// in imported controllers: a warning in check and in the write, which
// still writes, and check.disable switches it off.
func TestSharedInputAliasWarns(t *testing.T) {
	dir := rackProject(t, rackIOList)
	tags := "- { name: FlowAlm, role: output, init: false }\n- { name: FlowSw, role: input, type: BOOL, alias: \"Remote1:1:I.Data.0\" }\n- { name: FlowSw2, role: input, type: BOOL, alias: \"remote1:1:I.Data.0\" }\n"
	if err := os.WriteFile(filepath.Join(dir, "tags", "logix.yaml"), []byte(tags), 0o644); err != nil {
		t.Fatal(err)
	}
	const want = "FlowSw and FlowSw2 are both aliases of remote1:1:I.Data.0: Logix allows it"
	var code int
	stdout := captureStdout(t, func() int {
		code = runCheck([]string{"-render=false", "--target", "logix", dir})
		return code
	})
	if code != 0 || !strings.Contains(stdout, want) || !strings.Contains(stdout, "warning:") || !strings.Contains(stdout, "[logix/alias-shared-input]") {
		t.Errorf("check: exit %d\n%s", code, stdout)
	}
	out := filepath.Join(t.TempDir(), "o.L5X")
	msg, wcode := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "MainProgram.ld")}) })
	if wcode != 0 || !strings.Contains(msg, want) || !strings.Contains(msg, "[logix/alias-shared-input]") {
		t.Errorf("write: exit %d\n%s", wcode, msg)
	}

	man, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), append(man, []byte("check:\n  disable: [logix/alias-shared-input]\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout = captureStdout(t, func() int {
		code = runCheck([]string{"-render=false", "--target", "logix", dir})
		return code
	})
	if code != 0 || strings.Contains(stdout, "alias-shared-input") {
		t.Errorf("check with disable: exit %d\n%s", code, stdout)
	}
	msg, wcode = captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "MainProgram.ld")}) })
	if wcode != 0 || strings.Contains(msg, "alias-shared-input") {
		t.Errorf("write with disable: exit %d\n%s", wcode, msg)
	}
}
