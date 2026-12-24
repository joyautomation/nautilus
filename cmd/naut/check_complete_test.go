package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

const completeST = "PROGRAM main\nVAR x : REAL; END_VAR\nx := Level;\nEND_PROGRAM\n"

const completeManifest = "tasks:\n  - program: main.st\ntags:\n  - { name: Level, role: input, type: REAL }\n"

const completeLoose = "PROGRAM main\nVAR x : BOOL; END_VAR\nx := TRUE;\nEND_PROGRAM\n"

// completeReport runs check --json on a tree; args come before the paths,
// and a path is under the tree ("" none: the tree itself).
func completeReport(t *testing.T, files map[string]string, args []string, paths ...string) checkReport {
	t.Helper()
	dir := t.TempDir()
	writeProjectFiles(t, dir, files)
	return completeRun(t, dir, args, paths...)
}

func completeRun(t *testing.T, dir string, args []string, paths ...string) checkReport {
	t.Helper()
	all := append([]string{"--json"}, args...)
	if !slices.Contains(args, "--sim-only") {
		all = append(all, "--render=false")
	}
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, p := range paths {
		all = append(all, filepath.Join(dir, p))
	}
	out := captureStdout(t, func() int { return runCheck(all) })
	var raw map[string]any
	var r checkReport
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out)
	}
	if _, ok := raw["complete"]; !ok {
		t.Fatalf("no complete field:\n%s", out)
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckJSONComplete(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"clean project":           {"nautilus.yaml": completeManifest, "main.st": completeST},
		"loose file, no manifest": {"main.st": completeLoose},
		"nothing at all":          {},
		"warnings only": {"main.st": completeST,
			"nautilus.yaml": completeManifest + "  - { name: Spare, role: setpoint, type: REAL }\n"},
		// An error the cross-checks find is not a stop.
		"cross-check error": {"nautilus.yaml": "tasks:\n  - program: main.st\n",
			"main.st": "PROGRAM main\nVAR_EXTERNAL Level : REAL; END_VAR\nVAR x : REAL; END_VAR\nx := Level;\nEND_PROGRAM\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if r := completeReport(t, files, nil); !r.Complete {
				t.Errorf("complete = false: %+v", r.Diagnostics)
			}
		})
	}
}

// With -m, the manifest named and one beside it are the same project.
func TestCheckJSONCompleteNamedManifest(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"beside nautilus.yaml": {"nautilus.yaml": completeManifest, "sim.yaml": completeManifest, "main.st": completeST},
		"in a directory":       {"cfg/sim.yaml": completeManifest, "main.st": completeST},
	} {
		t.Run(name, func(t *testing.T) {
			m := "sim.yaml"
			if files["cfg/sim.yaml"] != "" {
				m = "cfg/sim.yaml"
			}
			if r := completeReport(t, files, []string{"-m", m}); !r.Complete {
				t.Errorf("complete = false: %+v", r.Diagnostics)
			}
		})
	}
}

// Every way the check can end without having looked at everything. want is
// the finding that shows the case took the path it names.
func TestCheckJSONIncomplete(t *testing.T) {
	broken := "PROGRAM main\nVAR x : BOOL; END_VAR\nx := y;\nEND_PROGRAM\n"
	project := func(extra string) map[string]string {
		return map[string]string{"nautilus.yaml": completeManifest + extra, "main.st": completeST}
	}
	with := func(files map[string]string, name, body string) map[string]string {
		files[name] = body
		return files
	}
	cases := map[string]struct {
		files map[string]string
		args  []string
		paths []string
		want  string
	}{
		"compile error, no manifest": {files: map[string]string{"main.st": broken}, want: "st/compile"},
		"compile error":              {files: with(project(""), "main.st", broken), want: "st/compile"},
		"manifest does not load": {
			files: project("channels:\n  - { name: a, type: cip, host: 192.0.2.1 }\n  - { name: a, type: cip, host: 192.0.2.1 }\n"),
			want:  "manifest/load"},
		"no sources, manifest does not read": {files: map[string]string{"nautilus.yaml": "tasks: ["}, want: "manifest/load"},
		"no sources, named file missing":     {files: map[string]string{"nautilus.yaml": completeManifest}, want: "manifest/missing-file"},
		"virtual devices do not load":        {files: with(project(""), "virtual-devices.yaml", "nope: ["), want: "devices/virtual-load"},
		"tags/invalid": {
			files: with(map[string]string{"main.st": completeST,
				"nautilus.yaml": "tasks:\n  - program: main.st\n  - { name: main, program: o.st }\ntags:\n  - { name: Level, role: input, type: REAL }\n"},
				"o.st", strings.Replace(completeST, "PROGRAM main", "PROGRAM o", 1)),
			want: "tags/invalid"},
		"alarms/invalid": {
			files: project("driver:\n  type: memory\nalarms:\n  rules:\n    - { match: { tag: Bad }, id: nautilus.input-read }\n  \n"),
			want:  "alarms/invalid"},
		"requirements unreadable shape": {
			files: with(project("requirements: requirements.yaml\n"), "requirements.yaml", "requirements: 3\n"),
			want:  "REQ001"},
		"requirements file missing": {files: project("requirements: requirements.yaml\n"), want: "REQ001"},
		"logix hardware unreadable": {
			files: project("target:\n  logix:\n    processor: 1769-L16ER-BB1B\n    revision: \"38.11\"\n    hardware: hw.L5X\n"),
			want:  writer.HardwareRule},
		"logix definitions unreadable": {
			files: project("target:\n  logix:\n    processor: 1769-L16ER-BB1B\n    revision: \"38.11\"\n    definitions: { file: defs.L5X, sha256: \"00\" }\n"),
			want:  writer.DefinitionsRule},
		"-m, a project below": {
			files: map[string]string{"prod.yaml": completeManifest, "main.st": completeST,
				"sub/prod.yaml": completeManifest, "sub/main.st": completeST},
			args: []string{"-m", "prod.yaml"}},
		"-m, a project below under the usual name": {
			files: map[string]string{"prod.yaml": completeManifest, "main.st": completeST,
				"sub/nautilus.yaml": completeManifest, "sub/main.st": completeST},
			args: []string{"-m", "prod.yaml"}},
		"siemens writer input": {
			files: map[string]string{"nautilus.yaml": goodSiemensManifest + checkPumpWiring, "types.st": checkPumpTypes,
				"main.st": "PROGRAM main\nVAR r : BOOL; END_VAR\nr := P101.Running;\nEND_PROGRAM\n"},
			want: "siemens/input"},
		"a second project below": {
			files: with(with(project(""), "sub/nautilus.yaml", completeManifest), "sub/main.st", completeST)},
		"a project below, none above": {
			files: map[string]string{"sub/nautilus.yaml": completeManifest, "sub/main.st": completeST}},
		"two projects named": {
			files: map[string]string{"a/nautilus.yaml": completeManifest, "a/main.st": completeST,
				"b/nautilus.yaml": completeManifest, "b/main.st": completeST},
			paths: []string{"a", "b"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "alarms/invalid" {
				c.files["nautilus.yaml"] = strings.Replace(c.files["nautilus.yaml"], "tags:\n", "tags:\n  - { name: Bad, role: input, type: BOOL }\n", 1)
			}
			r := completeReport(t, c.files, c.args, c.paths...)
			if r.Complete {
				t.Errorf("complete = true: %+v", r.Diagnostics)
			}
			if c.want != "" && !slices.ContainsFunc(r.Diagnostics, func(d checkDiag) bool { return strings.HasPrefix(d.ID, c.want) }) {
				t.Errorf("no %s finding, so the case is not the one named: %+v", c.want, r.Diagnostics)
			}
		})
	}
}

// --sim-only refuses a tree that leads out of itself before reading it. A
// process of its own: sim-only is a setting nothing turns back.
func TestCheckJSONIncompleteSimOnlyRefusal(t *testing.T) {
	box := t.TempDir()
	writeProjectFiles(t, box, map[string]string{"proj/nautilus.yaml": completeManifest, "proj/main.st": completeST})
	if err := os.Symlink(t.TempDir(), filepath.Join(box, "proj", "out")); err != nil {
		t.Skip("no symlinks:", err)
	}
	run := nautIn(t, box, nil, "check", "--json", "--sim-only", "proj")
	var r checkReport
	if err := json.Unmarshal([]byte(run.out), &r); err != nil {
		t.Fatalf("not one JSON object: %v\n%s%s", err, run.out, run.errOut)
	}
	if r.Complete || r.Errors == 0 || r.Files != 0 {
		t.Errorf("complete = %v, files %d: %+v", r.Complete, r.Files, r.Diagnostics)
	}
}
