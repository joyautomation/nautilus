package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/reqs"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/logix/writer"
	swriter "github.com/joyautomation/nautilus/siemens/writer"
)

// silencedRoute is one way one warning is switched off: the project as it
// warns, and the same project with the warning off.
type silencedRoute struct {
	name, id, target string
	files            map[string]string
	off              map[string]string // files that differ, once it is off
	reason           string
}

func silencedRoutes() []silencedRoute {
	main := "tasks:\n  - program: program.st\n"
	disable := func(id string) string { return "check: { disable: [" + id + "] }\n" }
	var out []silencedRoute
	// both returns the disable and @allow routes of a rule: pragma is put
	// into file in place of mark.
	both := func(id, target string, files map[string]string, file, mark string) {
		out = append(out,
			silencedRoute{name: id + " disable", id: id, target: target, files: files,
				off: map[string]string{"nautilus.yaml": files["nautilus.yaml"] + disable(id)}},
			silencedRoute{name: id + " @allow", id: id, target: target, files: files, reason: "the vendor's, kept",
				off: map[string]string{file: strings.Replace(files[file], mark, "(* @allow "+id+": the vendor's, kept *) "+mark, 1)}})
	}
	only := func(id, target string, files map[string]string) {
		out = append(out, silencedRoute{name: id + " disable", id: id, target: target, files: files,
			off: map[string]string{"nautilus.yaml": files["nautilus.yaml"] + disable(id)}})
	}

	ladder := map[string]string{
		"nautilus.yaml": "tasks:\n  - program: main.ld\ntags:\n  - { name: a, role: input, type: BOOL }\n  - { name: x, role: output, type: BOOL }\n",
		"main.ld":       "PROGRAM Main\nVAR_EXTERNAL a : BOOL; x : BOOL; END_VAR\nLD\n  RUNG r1\n    a ( x )\nEND_LD\nEND_PROGRAM\n",
	}
	both("LD005", "", ladder, "main.ld", "VAR_EXTERNAL")

	tags := map[string]string{
		"program.st":    "PROGRAM Main\nOut := 1.0;\nEND_PROGRAM\n",
		"nautilus.yaml": main + "tags:\n  - { name: Out, role: output, type: REAL }\n  - { name: Spare, role: state, init: 0.0 }\n",
	}
	only("tags/declared-unbound", "", tags)
	out = append(out, silencedRoute{name: "tags/declared-unbound entry @allow", id: "tags/declared-unbound", files: tags, reason: "a spare",
		off: map[string]string{"nautilus.yaml": strings.Replace(tags["nautilus.yaml"], "init: 0.0 }", "init: 0.0 } # (* @allow tags/declared-unbound: a spare *)", 1)}})
	bare := map[string]string{
		"program.st":    "PROGRAM Main\nVAR_EXTERNAL T1 : TIME; END_VAR\nVAR x : TIME; END_VAR\nx := T1;\nEND_PROGRAM\n",
		"nautilus.yaml": main + "tags:\n  - { name: T1, role: setpoint, type: TIME, init: 5 }\n",
	}
	only("tags/time-bare-number", "", bare)
	out = append(out, silencedRoute{name: "tags/time-bare-number entry @allow", id: "tags/time-bare-number", files: bare, reason: "milliseconds",
		off: map[string]string{"nautilus.yaml": strings.Replace(bare["nautilus.yaml"], "init: 5 }", "init: 5 } # (* @allow tags/time-bare-number: milliseconds *)", 1)}})

	unread := map[string]string{
		"nautilus.yaml": main + "driver: { type: sparkplug-host, broker: \"tcp://mqtt.invalid:1883\", group-id: G, host-id: h1, manifest: sparkplug_manifest.yaml }\ntags:\n  - { name: W1_Pump1_SpeedSP, role: output, init: 0.0 }\n",
		"sparkplug_manifest.yaml": "group: G\nnodes:\n  - { edgenode: W1, prefix: W1 }\ntypes:\n  - { name: Pump, fields: [{ name: SpeedSP, type: Double }] }\n" +
			"tags:\n  - { name: W1_Pump1_SpeedSP, node: W1, metric: Pump1, member: SpeedSP, type: Pump, writable: true }\n",
		"program.st": "PROGRAM Main\nVAR_EXTERNAL W1_Pump1_SpeedSP : LREAL; END_VAR\nW1_Pump1_SpeedSP := 1.0;\nEND_PROGRAM\n",
	}
	only(unreadMemberRule, "", unread)
	out = append(out, silencedRoute{name: unreadMemberRule + " entry @allow", id: unreadMemberRule, files: unread, reason: "never reported",
		off: map[string]string{"nautilus.yaml": strings.Replace(unread["nautilus.yaml"], "init: 0.0 }", "init: 0.0 } # (* @allow sparkplug/member-unread: never reported *)", 1)}})

	only("diagram/empty-chart", "", map[string]string{"nautilus.yaml": main, "program.st": "PROGRAM Main\nEND_PROGRAM\n", "blank.sfc": ""})
	only("lint/allow-no-reason", "", map[string]string{"nautilus.yaml": main, "program.st": "PROGRAM Main\n(* @allow LD005 *)\nEND_PROGRAM\n"})

	retain := map[string]string{"nautilus.yaml": main, "program.st": "PROGRAM Main\nVAR RETAIN n : DINT; END_VAR\nn := n + 1;\nEND_PROGRAM\n"}
	both("retain/unkept", "", retain, "program.st", "VAR RETAIN")

	pair := map[string]string{
		"nautilus.yaml": main,
		"program.st":    "PROGRAM Main\nVAR x : BOOL; END_VAR\nx := PEER_READY();\nEND_PROGRAM\n",
	}
	both(writer.PairStateRule, "logix", pair, "program.st", "VAR x")

	verbatim := map[string]string{
		"nautilus.yaml": "tasks:\n  - program: main.ld\ntags:\n  - { name: a, role: input, type: BOOL }\n  - { name: x, role: output, type: BOOL }\n",
		"main.ld": "PROGRAM Main\nVAR_EXTERNAL a : BOOL; x : BOOL; END_VAR\nLD\n  RUNG keep (* " +
			ld.Verbatim{Vendor: "logix", Text: "XIC(a)OTE(x);", Operands: []string{"a", "x"}, Reason: "kept for the test"}.Pragma() + " *)\nEND_LD\nEND_PROGRAM\n",
	}
	both("logix/verbatim-rung", "logix", verbatim, "main.ld", "VAR_EXTERNAL")

	siemens := map[string]string{
		"nautilus.yaml": goodSiemensManifest,
		"main.st":       "PROGRAM main\nVAR x : DINT; END_VAR\nx := REAL_TO_DINT(Level);\nEND_PROGRAM\n",
	}
	both(swriter.ConversionRangeRule, "siemens", siemens, "main.st", "VAR x")

	io := map[string]string{
		"nautilus.yaml": main + "plant: plant.yaml\nio-list: { file: io.yaml, bind: false }\n",
		"plant.yaml":    "areas: [{ id: Area1 }]\nequipment:\n  - { id: Line, area: Area1 }\n",
		"program.st":    "PROGRAM Main\nVAR x : BOOL; END_VAR\nx := StartPB;\nEND_PROGRAM\n",
		"io.yaml":       "modules:\n  - { id: DI1, part: 1756-IB16, slot: 1, kind: DI, channels: 16, alias: \"Local:1:I.Data.{ch}\" }\nsignals:\n  - { signal: Line.StartPB, at: DI1.0, tag: StartPB, unverified: true }\n",
	}
	only("IO012", "", io)
	out = append(out, silencedRoute{name: "IO012 row allow", id: "IO012", files: io, reason: "drawing due",
		off: map[string]string{"io.yaml": strings.Replace(io["io.yaml"], "unverified: true", `unverified: true, allow: { IO012: "drawing due" }`, 1)}})

	req := map[string]string{
		"nautilus.yaml":     main + "requirements: requirements.yaml\n",
		"program.st":        "PROGRAM Main\nEND_PROGRAM\n",
		"requirements.yaml": "requirements:\n  - { id: R1, title: Start, text: It starts., unverified: true, verify: fat, how: watch it }\n",
	}
	only("REQ006", "", req)
	out = append(out, silencedRoute{name: "REQ006 row allow", id: "REQ006", files: req, reason: "client to confirm",
		off: map[string]string{"requirements.yaml": strings.Replace(req["requirements.yaml"], "unverified: true", `unverified: true, allow: { REQ006: "client to confirm" }`, 1)}})
	uncovered := map[string]string{
		"nautilus.yaml":     main + "requirements: requirements.yaml\n",
		"program.st":        "PROGRAM Main\nEND_PROGRAM\n",
		"requirements.yaml": "requirements:\n  - { id: R1, title: Start, text: It starts. }\n",
	}
	out = append(out, silencedRoute{name: "REQ005 row allow", id: "REQ005", files: uncovered, reason: "tested at FAT",
		off: map[string]string{"requirements.yaml": strings.Replace(uncovered["requirements.yaml"], "It starts.", `It starts., allow: { REQ005: "tested at FAT" }`, 1)}})

	only(project.DocsIntroRule, "", map[string]string{
		"nautilus.yaml": main + "docs: { intro: intro.md }\n",
		"program.st":    "PROGRAM Main\nEND_PROGRAM\n",
		"intro.md":      "| a | b |\n|---|---|\n| 1 | 2 |\n",
	})
	return out
}

func checkSilencedJSON(t *testing.T, target string, files map[string]string) (checkReport, string) {
	t.Helper()
	dir := t.TempDir()
	writeProjectFiles(t, dir, files)
	args := []string{"--json", "-render=false"}
	if target != "" {
		args = append(args, "--target", target)
	}
	out := captureStdout(t, func() int { return runCheck(append(args, dir)) })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return r, filepath.ToSlash(dir)
}

// Each warning switched off is listed once, at the place and under the ID
// it would have been said, with the reason as written (cuttle-ask-34).
func TestCheckListsEverySilencedWarning(t *testing.T) {
	for _, c := range silencedRoutes() {
		t.Run(c.name, func(t *testing.T) {
			place := func(dir, file string, line int) string {
				return strings.TrimPrefix(file, dir+"/") + ":" + strconv.Itoa(line)
			}
			plain, dir := checkSilencedJSON(t, c.target, c.files)
			var want []string
			for _, d := range plain.Diagnostics {
				// A tag's place is written into file.
				file, line := d.File, d.Line
				if m := reFileAt.FindStringSubmatch(file); m != nil {
					file, line = m[1], 0
					line, _ = strconv.Atoi(m[2])
				}
				switch {
				case d.ID == c.id:
					want = append(want, place(dir, file, line))
				case d.ID == "siemens/output-warning" && strings.Contains(d.Message, "["+c.id+"]"):
					// The Siemens target's summary names neither; each
					// silenced site does.
					want = append(want, "main.st:3")
				}
			}
			if len(want) != 1 {
				t.Fatalf("unsilenced: want one %s, got %v of %+v", c.id, want, plain.Diagnostics)
			}
			for _, s := range plain.Silenced {
				if s.ID == c.id {
					t.Fatalf("listed as silenced while it warns: %+v", s)
				}
			}
			files := map[string]string{}
			maps.Copy(files, c.files)
			for k, v := range c.off {
				if v == files[k] {
					t.Fatalf("the off variant of %s changes nothing", k)
				}
				files[k] = v
			}
			quiet, dir := checkSilencedJSON(t, c.target, files)
			for _, d := range quiet.Diagnostics {
				if d.ID == c.id || strings.Contains(d.Message, "["+c.id+"]") || d.Severity == sevError {
					t.Errorf("still said: %+v", d)
				}
			}
			if quiet.Warnings != plain.Warnings-1 {
				t.Errorf("warnings %d, want %d: %+v", quiet.Warnings, plain.Warnings-1, quiet.Diagnostics)
			}
			var got []checkSilenced
			for _, s := range quiet.Silenced {
				if s.ID == c.id {
					got = append(got, s)
				}
			}
			if len(got) != 1 || place(dir, got[0].File, got[0].Line) != want[0] || got[0].Reason != c.reason {
				t.Errorf("silenced = %+v, want one at %s with reason %q", got, want[0], c.reason)
			}
		})
	}
}

// Every warning rule there is, through the one place its family is switched
// off and on into the report: a new rule is covered by being registered.
func TestEveryRuleSilencedIsListed(t *testing.T) {
	listed := func(t *testing.T, id string, say func()) {
		t.Helper()
		saved := *chk
		defer func() { *chk = saved }()
		*chk = checkSink{json: true}
		say()
		if len(chk.diags) != 0 || len(chk.silenced) != 1 || chk.silenced[0].ID != id {
			t.Errorf("%s: said %+v, silenced %+v", id, chk.diags, chk.silenced)
		}
	}
	// Warnings about the project: check: disable:, at emit.
	for id := range project.ManifestWarnings {
		listed(t, id, func() {
			chk.off = (&project.CheckConfig{Disable: []string{id}}).WarningsDisabled()
			emit(Diag{File: "nautilus.yaml", Sev: sevWarning, ID: id, Msg: "m"})
		})
	}
	// Structure rules: check: disable: and @allow, in lint.Split.
	for _, r := range lint.Rules {
		for _, route := range []struct {
			src string
			cfg lint.Config
		}{
			{"PROGRAM P\nx\nEND_PROGRAM\n", lint.Config{Disabled: map[string]bool{r.ID: true}}},
			{"PROGRAM P (* @allow " + r.ID + ": why *)\nx\nEND_PROGRAM\n", lint.Defaults()},
		} {
			kept, silenced := lint.Split(route.src, route.cfg, []lint.Finding{{Rule: r.ID, Line: 2}})
			if len(kept) != 0 || len(silenced) != 1 {
				t.Errorf("%s: kept %v, silenced %v", r.ID, kept, silenced)
				continue
			}
			listed(t, r.ID, func() { off(Diag{File: "p.ld", Line: 2, ID: r.ID}, silenced[0].Reason) })
		}
	}
	// The I/O list's and the requirements' warnings, and the targets': their
	// libraries hand back what they drop, and off lists it.
	ids := slices.Concat(iobind.Disableable, []string{"IO020"}, reqs.Disableable, []string{"REQ005"}, writer.WarningRules(), swriter.WarningRules())
	for _, id := range ids {
		listed(t, id, func() { off(Diag{File: "f", ID: id}, "") })
	}
	for _, r := range reqs.Rules {
		if reqs.IsWarning(r.ID) && !slices.Contains(ids, r.ID) {
			t.Errorf("%s: a requirements warning with no route here", r.ID)
		}
	}
	quiet := map[string]bool{}
	for _, id := range swriter.WarningRules() {
		quiet[id] = true
		kept, dropped := withoutQuiet([]swriter.Diag{{Rule: id}}, quiet)
		if len(kept) != 0 || len(dropped) != 1 {
			t.Errorf("%s: kept %v, dropped %v", id, kept, dropped)
		}
	}
}

// emit is the only thing that lists a silenced warning, and addWarning the
// only thing that records a Logix writer's: a new rule cannot be dropped
// past them.
func TestSilencedHasOneDoor(t *testing.T) {
	for _, c := range []struct {
		dir, what string
		want      int
	}{
		{".", "chk.silence(", 1},
		{"../../logix/writer", "warns = append(*warns,", 1},
		{"../../logix/writer", ".warns = append(", 0},
		{"../../logix/writer", "opts.Quiet[", 1},
	} {
		files, err := filepath.Glob(filepath.Join(c.dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			n += strings.Count(string(src), c.what)
		}
		if n != c.want {
			t.Errorf("%s: %q appears %d times, want %d: switch a warning off through emit (cmd/naut) or addWarning (logix/writer), so naut check lists it", c.dir, c.what, n, c.want)
		}
	}
}

// A screen's own allow carries its reason to the list, with the route as
// page; check: disable: has none.
func TestScreenSilencedCarriesItsReason(t *testing.T) {
	saved := *chk
	defer func() { *chk = saved }()
	*chk = checkSink{json: true}
	page := filepath.Join(t.TempDir(), "+page.svelte")
	if err := os.WriteFile(page, []byte("<!-- (* @allow render/sideways: a wide table *) -->\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	allowed, _ := pageAllows(map[string]string{"/": page}, []hmicheck.Page{{ID: "/"}})
	renderWarning("nautilus.yaml", hmicheck.Finding{Page: "/", Rule: hmicheck.RuleSideways, Text: "t"}, allowed)
	want := checkSilenced{ID: hmicheck.RuleSideways, Page: "/", File: "nautilus.yaml", Reason: "a wide table"}
	if len(chk.silenced) != 1 || chk.silenced[0] != want {
		t.Errorf("silenced = %+v, want %+v", chk.silenced, want)
	}
}
