package main

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/vcs"
	"github.com/joyautomation/nautilus/server"
)

// The activation gate, kind by kind: a commit activates only when
// every file it changes against the boot is a program or a library; any
// other file refuses it, a kind nobody listed included.

const gateManifest = "name: g\nretain: {file: retain.json}\nserver: {hmi: hmi/build}\ntag-files: [tags/plant.yaml]\ntasks:\n  - program: main.st\n    scan: 20ms\n  - name: aux\n    program: aux.ld\n    scan: 1s\n"

var gateBoot = map[string]string{
	"nautilus.yaml":               gateManifest,
	"main.st":                     "PROGRAM Main\nEND_PROGRAM\n",
	"aux.ld":                      "PROGRAM Aux\nEND_PROGRAM\n",
	"lib/pump.st":                 "FUNCTION_BLOCK Pump\nEND_FUNCTION_BLOCK\n",
	"blocks.st":                   "FUNCTION_BLOCK B\nEND_FUNCTION_BLOCK\n",
	"tags/plant.yaml":             "- { name: SP, role: setpoint, init: 5.0 }\n",
	"alarms.yaml":                 "- { id: hi, tag: SP }\n",
	"io.yaml":                     "rows: []\n",
	"plant.yaml":                  "areas: []\n",
	"station.mimic.json":          "{}\n",
	"hmi/src/routes/+page.svelte": "<h1>a</h1>\n",
	"asset-types/pump.yaml":       "name: pump\n",
	"README.md":                   "# g\n",
	"logo.png":                    "\x89PNG",
}

// gateCommit is a commit holding files: their ids, and their content
// unless it is binary (which Capture keeps by id alone).
func gateCommit(files map[string]string) (*server.ProgramHistory, *server.ProgramCommit) {
	h := &server.ProgramHistory{Blobs: map[string]string{}}
	c := server.ProgramCommit{Sha: "cccc111122223333cccc111122223333cccc1111", Short: "cccc111", Files: map[string]string{}}
	for p, body := range files {
		id := vcs.BlobID([]byte(body), "")
		c.Files[p] = id
		if !strings.HasSuffix(p, ".png") {
			h.Blobs[id] = body
		}
	}
	h.Commits = []server.ProgramCommit{c}
	return h, &h.Commits[0]
}

func gateTree(t *testing.T, files map[string]string) *bootTree {
	t.Helper()
	fsys := fstest.MapFS{}
	for p, body := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(body)}
	}
	b := &bootTree{manifest: "", files: map[string]string{}, state: stateFiles(fsys, "", "", nil), hmiOut: hmiOutDir(fsys, "")}
	for p, body := range files {
		b.files[p] = vcs.BlobID([]byte(body), "")
	}
	var err error
	if b.logic, err = project.LogicFiles(fsys, ""); err != nil {
		t.Fatal(err)
	}
	if b.globals, err = project.FileGlobals(fsys); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestActivateGateByKind(t *testing.T) {
	for _, c := range []struct {
		name   string
		edit   func(m map[string]string)
		refuse string // the file named, "" when it activates
	}{
		{"nothing changed", func(map[string]string) {}, ""},
		{"a task's ST program", func(m map[string]string) { m["main.st"] = "PROGRAM Main\nVAR x : INT; END_VAR\nEND_PROGRAM\n" }, ""},
		{"a task's ladder program", func(m map[string]string) { m["aux.ld"] = "PROGRAM Aux\n(* *)\nEND_PROGRAM\n" }, ""},
		{"a library under lib/", func(m map[string]string) { m["lib/pump.st"] += "(* v2 *)\n" }, ""},
		{"a library in the root", func(m map[string]string) { m["blocks.st"] += "(* v2 *)\n" }, ""},
		{"a new library", func(m map[string]string) { m["lib/valve.st"] = "FUNCTION_BLOCK Valve\nEND_FUNCTION_BLOCK\n" }, ""},
		{"docs", func(m map[string]string) { m["README.md"] = "# g, v2\n" }, ""},
		{"the audit journal", func(m map[string]string) { m["audit/audit-20261223.jsonl"] = "{}\n" }, ""},
		{"the retained values' file", func(m map[string]string) { m["retain.json"] = "{}\n" }, ""},
		{"the manifest (a scan rate)", func(m map[string]string) { m["nautilus.yaml"] = strings.Replace(gateManifest, "20ms", "50ms", 1) }, "nautilus.yaml"},
		{"a tag file", func(m map[string]string) { m["tags/plant.yaml"] += "- { name: Gain, role: setpoint, init: 3.0 }\n" }, "tags/plant.yaml"},
		{"an alarm file", func(m map[string]string) { m["alarms.yaml"] = "[]\n" }, "alarms.yaml"},
		{"the I/O list", func(m map[string]string) { m["io.yaml"] = "rows: [x]\n" }, "io.yaml"},
		{"the plant", func(m map[string]string) { m["plant.yaml"] = "areas: [a]\n" }, "plant.yaml"},
		{"a mimic", func(m map[string]string) { m["station.mimic.json"] = "{\"a\":1}\n" }, "station.mimic.json"},
		{"an HMI page", func(m map[string]string) { m["hmi/src/routes/+page.svelte"] = "<h1>b</h1>\n" }, "hmi/src/routes/+page.svelte"},
		{"a new HMI page", func(m map[string]string) { m["hmi/src/routes/x/+page.svelte"] = "<h1>x</h1>\n" }, "hmi/src/routes/x/+page.svelte"},
		{"an asset type", func(m map[string]string) { m["asset-types/pump.yaml"] = "name: pump2\n" }, "asset-types/pump.yaml"},
		{"a binary file", func(m map[string]string) { m["logo.png"] = "\x89PNG2" }, "logo.png"},
		{"a file no one listed", func(m map[string]string) { m["sites/b.yaml"] = "x: 1\n" }, "sites/b.yaml"},
		{"a removed file", func(m map[string]string) { delete(m, "alarms.yaml") }, "alarms.yaml"},
		{"a removed library", func(m map[string]string) { delete(m, "lib/pump.st") }, ""},
		{"a program file that is a library now", func(m map[string]string) { m["main.st"] = "FUNCTION F : INT\nF := 1;\nEND_FUNCTION\n" }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := maps.Clone(gateBoot)
			c.edit(files)
			h, commit := gateCommit(files)
			boot := gateTree(t, gateBoot)
			_, err := activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)(commit.Sha)
			var r *server.ActivateRefusal
			refused := errors.As(err, &r)
			if c.refuse == "" {
				if refused {
					t.Fatalf("refused (%s), want it to activate", r.Message)
				}
				return
			}
			if !refused || r.ID != server.ActivateNotLogic || len(r.Files) != 1 || r.Files[0].Path != c.refuse || !strings.Contains(r.Message, c.refuse) {
				t.Fatalf("got %v (%+v), want activate/not-logic naming only %s", err, r, c.refuse)
			}
			want := "changed"
			if _, was := gateBoot[c.refuse]; !was {
				want = "added"
			} else if _, is := files[c.refuse]; !is {
				want = "removed"
			}
			if r.Files[0].Change != want {
				t.Errorf("change = %q, want %q", r.Files[0].Change, want)
			}
		})
	}
}

// While a live I/O apply runs, no commit says what runs: refused.
func TestActivateGateRefusesWhileIOIsLive(t *testing.T) {
	h, commit := gateCommit(gateBoot)
	boot := gateTree(t, gateBoot)
	for _, n := range []int{0, 1} {
		_, err := activateSources(func() *server.ProgramHistory { return h }, boot, "", func() int { return n })(commit.Sha)
		var r *server.ActivateRefusal
		if got := errors.As(err, &r) && r.ID == server.ActivateIOLive; got != (n > 0) {
			t.Errorf("%d unit(s) live: refused io-live %v (%v), want %v", n, got, err, n > 0)
		}
	}
}

// A built binary's archive holds files git ignored (a built HMI, a retain
// file): from a clean build they are no commit's, so they do not count. A
// dirty build is compared by the archive's bytes: its built HMI (server.hmi)
// does not count either, what the build leaves out is the commit's, and a
// file the dirty tree deleted did not boot.
func TestActivateGateArchive(t *testing.T) {
	archive := fstest.MapFS{}
	for p, body := range gateBoot {
		archive[p] = &fstest.MapFile{Data: []byte(body)}
	}
	archive["hmi/build/index.html"] = &fstest.MapFile{Data: []byte("<html>")}
	h, commit := gateCommit(gateBoot)
	h.Built = commit.Sha
	for _, dirty := range []bool{false, true} {
		h.BuiltDirty = dirty
		boot := &bootTree{archive: archive}
		if _, err := activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)(commit.Sha); err != nil {
			t.Errorf("dirty build %v, its own commit with a built HMI packed: %v, want it to activate", dirty, err)
		}
	}
	// A file the dirty tree deleted did not boot: a commit that has it
	// adds it.
	gone := maps.Clone(archive)
	delete(gone, "alarms.yaml")
	h.BuiltDirty = true
	_, err := activateSources(func() *server.ProgramHistory { return h }, &bootTree{archive: gone}, "", nil)(commit.Sha)
	var r *server.ActivateRefusal
	if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != "alarms.yaml" || r.Files[0].Change != "added" {
		t.Errorf("dirty build without alarms.yaml, a commit that has it: %v (%+v), want it refused, alarms.yaml added", err, r)
	}
	h.BuiltDirty = false
	// What the build leaves out of the archive (requirements, vendor/) is
	// the built commit's still: a clean build activates its own commit.
	withOut := maps.Clone(gateBoot)
	withOut["nautilus.yaml"] = gateManifest + "requirements: requirements.yaml\n"
	withOut["requirements.yaml"] = "- id: R1\n"
	withOut["vendor/x/y.st"] = "FUNCTION_BLOCK Y\nEND_FUNCTION_BLOCK\n"
	withOut["virtual-devices.yaml"] = "devices: []\n"
	hb, cb := gateCommit(withOut)
	hb.Built = cb.Sha
	packed := maps.Clone(archive)
	packed["nautilus.yaml"] = &fstest.MapFile{Data: []byte(withOut["nautilus.yaml"])}
	for _, dirty := range []bool{false, true} {
		hb.BuiltDirty = dirty
		if _, err := activateSources(func() *server.ProgramHistory { return hb }, &bootTree{archive: packed}, "", nil)(cb.Sha); err != nil {
			t.Errorf("dirty build %v, its own commit with files the archive leaves out: %v, want it to activate", dirty, err)
		}
	}
	// A clean build still sees a change to a file its commit holds.
	files := maps.Clone(gateBoot)
	files["tags/plant.yaml"] += "- { name: X, role: setpoint, init: 1 }\n"
	h2, _ := gateCommit(files)
	h2.Commits = append(h2.Commits, h.Commits[0])
	maps.Copy(h2.Blobs, h.Blobs)
	h2.Built = h.Commits[0].Sha
	h2.Commits[0].Sha, h2.Commits[0].Short = "dddd111122223333dddd111122223333dddd1111", "dddd111"
	_, err = activateSources(func() *server.ProgramHistory { return h2 }, &bootTree{archive: archive}, "", nil)("dddd111")
	if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != "tags/plant.yaml" {
		t.Errorf("clean build, a commit with a changed tag file: %v (%+v), want it refused naming tags/plant.yaml", err, r)
	}
}

// A checkout as naut run finds it on a second start: files git turns from
// CRLF on commit (core.autocrlf), and, untracked, the retained values, a
// certificate store and a controller `naut build` left. None of that is a
// change: the commit it booted from activates. A changed tag file still
// refuses.
func TestActivateGateCheckoutAsItBoots(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	t.Chdir(dir) // naut run's working directory: where the certificate store goes
	git := gitCheckout(t, dir)
	git("config", "core.autocrlf", "true")
	manifest := "name: g\r\nretain: {file: retain.json}\r\nopcua: {pki: pki}\r\ntag-files: [tags/plant.yaml]\r\ntasks:\r\n  - program: main.st\r\n"
	simTree(t, dir, map[string]string{"nautilus.yaml": manifest, "main.st": "PROGRAM Main\r\nEND_PROGRAM\r\n",
		"tags/plant.yaml": "- { name: SP, role: setpoint, init: 5.0 }\r\n", "docs/pläne.txt": "plan\r\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	var footer [16]byte
	copy(footer[8:], embedMagic[:])
	simTree(t, dir, map[string]string{"retain.json": "{}\n", "pki/own/private/key.pem": "k\n", "pki/own/certs/cert.pem": "c\n",
		"g": "\x7fELF....." + string(footer[:])})
	boot, head, ok := checkoutBootTree(os.DirFS(dir), dir, "")
	if !ok || boot.err != nil || head != git("rev-parse", "HEAD") {
		t.Fatalf("boot tree: ok %v, err %v, head %q", ok, boot.err, head)
	}
	h, err := vcs.Capture(dir, 0)
	if err != nil || h == nil {
		t.Fatal(err)
	}
	gate := activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)
	if _, err := gate(head); err != nil {
		t.Errorf("the commit it booted from: %v, want it to activate", err)
	}
	simTree(t, dir, map[string]string{"tags/plant.yaml": "- { name: SP, role: setpoint, init: 6.0 }\r\n"})
	git("add", "tags/plant.yaml")
	git("commit", "-q", "-m", "two")
	if h, err = vcs.Capture(dir, 0); err != nil {
		t.Fatal(err)
	}
	_, err = gate(git("rev-parse", "HEAD"))
	var r *server.ActivateRefusal
	if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != "tags/plant.yaml" {
		t.Errorf("a commit that changes the tag file: %v, want it refused naming tags/plant.yaml", err)
	}
}

// gitCheckout is a git checkout at dir, with a git runner, isolated from
// the machine's git config.
func gitCheckout(t *testing.T, dir string) func(...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
		"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "t@example.com", "GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "t@example.com"} {
		t.Setenv(k, v)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	return git
}

// What naut run writes in a project is passed over where the manifest
// puts it, and only there: the retained values and the file a save writes
// first, the audit journal, the OPC UA certificate store. Left untracked
// at boot, none of it refuses the commit the controller booted from. A
// directory shaped like a certificate store anywhere else hides nothing:
// a commit that adds tags/own/private/x and changes the tag file is
// refused, naming both.
func TestActivateGateStateIsWhereNautWritesIt(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // naut run's working directory: where retain, audit and pki go
	git := gitCheckout(t, dir)
	manifest := "name: g\nretain: {file: retain.json}\nopcua: {pki: pki}\ntag-files: [tags/plant.yaml]\ntasks:\n  - program: main.st\n"
	simTree(t, dir, map[string]string{"nautilus.yaml": manifest, "main.st": "PROGRAM Main\nEND_PROGRAM\n",
		"tags/plant.yaml": "- { name: SP, role: setpoint, init: 5.0 }\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	simTree(t, dir, map[string]string{"retain.json": "{}\n", "retain.json.tmp": "{\n", "audit/audit-20261223.jsonl": "{}\n",
		"pki/own/private/key.pem": "k\n", "pki/own/certs/cert.pem": "c\n"})
	boot, head, ok := checkoutBootTree(os.DirFS(dir), dir, "")
	if !ok || boot.err != nil {
		t.Fatalf("boot tree: ok %v, err %v", ok, boot.err)
	}
	var h *server.ProgramHistory
	gate := activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)
	capture := func() {
		t.Helper()
		var err error
		if h, err = vcs.Capture(dir, 0); err != nil || h == nil {
			t.Fatal(err)
		}
	}
	capture()
	if _, err := gate(head); err != nil {
		t.Errorf("the commit it booted from, with naut's own files beside it: %v, want it to activate", err)
	}
	simTree(t, dir, map[string]string{"tags/plant.yaml": "- { name: SP, role: setpoint, init: 6.0 }\n", "tags/own/private/x": "x\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "two")
	capture()
	_, err := gate(git("rev-parse", "HEAD"))
	var r *server.ActivateRefusal
	if !errors.As(err, &r) || len(r.Files) != 2 || r.Files[0].Path != "tags/own/private/x" || r.Files[1].Path != "tags/plant.yaml" {
		t.Errorf("a commit that changes the tag file beside a fake certificate store: %v (%+v), want it refused naming both", err, r)
	}
}

// The state files are the manifest's, not names that look like them: with
// no retain: section a retain.json is the project's, and a journal's name
// outside the journal's directory is too.
func TestActivateGateStateIsWhatTheManifestNames(t *testing.T) {
	plain := maps.Clone(gateBoot)
	plain["nautilus.yaml"] = strings.Replace(gateManifest, "retain: {file: retain.json}\n", "", 1)
	for _, c := range []struct {
		name, path string
		refused    bool
	}{
		{"retain.json with no retain: section", "retain.json", true},
		{"a journal's name outside the journal's directory", "tags/audit-20261223.jsonl", true},
		{"the journal", "audit/audit-20261223.jsonl", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := maps.Clone(plain)
			files[c.path] = "{}\n"
			h, commit := gateCommit(files)
			_, err := activateSources(func() *server.ProgramHistory { return h }, gateTree(t, plain), "", nil)(commit.Sha)
			var r *server.ActivateRefusal
			if got := errors.As(err, &r) && len(r.Files) == 1 && r.Files[0].Path == c.path; got != c.refused {
				t.Errorf("%s added: %v (%+v), want refused %v", c.path, err, r, c.refused)
			}
		})
	}
}

// A clean build of a HEAD that is no listed commit (a merge git log -- .
// passes over, a commit to another directory) compares with the newest
// listed commit, which holds the project as HEAD does: what the build left
// out of the archive, and a built HMI packed in it, do not refuse it, and
// an older commit with another tag file is still refused.
func TestActivateGateCleanBuildOfAnUnlistedHead(t *testing.T) {
	archive := fstest.MapFS{"hmi/build/index.html": &fstest.MapFile{Data: []byte("<html>")}}
	for p, body := range gateBoot {
		archive[p] = &fstest.MapFile{Data: []byte(body)}
	}
	// The commits hold what the build leaves out (vendor/): the archive
	// does not, so only the commit compares it.
	head := maps.Clone(gateBoot)
	head["vendor/x/y.st"] = "FUNCTION_BLOCK Y\nEND_FUNCTION_BLOCK\n"
	older := maps.Clone(head)
	older["tags/plant.yaml"] = "- { name: SP, role: setpoint, init: 4.0 }\n"
	h, newest := gateCommit(head)
	ho, old := gateCommit(older)
	old.Sha, old.Short = "dddd111122223333dddd111122223333dddd1111", "dddd111"
	h.Commits = append(h.Commits, *old)
	maps.Copy(h.Blobs, ho.Blobs)
	h.Built = "eeee111122223333eeee111122223333eeee1111" // the merge
	gate := activateSources(func() *server.ProgramHistory { return h }, &bootTree{archive: archive}, "", nil)
	if _, err := gate(newest.Sha); err != nil {
		t.Errorf("the newest commit, HEAD's project: %v, want it to activate", err)
	}
	_, err := gate("dddd111")
	var r *server.ActivateRefusal
	if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != "tags/plant.yaml" {
		t.Errorf("an older commit with another tag file: %v (%+v), want it refused naming tags/plant.yaml", err, r)
	}
}

// A certificate store git tracks is the project's: a commit that changes
// it is refused. A client driver's pki-dir is a store as opcua.pki is. And
// naut run resolves these paths against its working directory: run from
// the project's parent, a pki named through the project's directory is
// the project's pki/, and a plain "pki" is not in the project at all.
func TestActivateGateStoresAsNautRunFindsThem(t *testing.T) {
	for _, c := range []struct {
		name, pki  string
		fromParent bool
		track      bool // the store's files are committed
		refused    string
	}{
		{"opcua.pki, untracked", "opcua: {pki: pki}", false, false, ""},
		{"opcua.pki, tracked", "opcua: {pki: pki}", false, true, "pki/own/certs/cert.pem"},
		{"a client driver's pki-dir", "drivers: [{name: c, type: opcua-client, endpoint: \"opc.tcp://192.0.2.1:4840\", pki-dir: pki}]", false, false, ""},
		{"run from the parent, through the project's name", "opcua: {pki: PROJ/pki}", true, false, ""},
		{"run from the parent, a plain pki", "opcua: {pki: pki}", true, false, "pki/own/certs/cert.pem"},
	} {
		t.Run(c.name, func(t *testing.T) {
			parent := t.TempDir()
			dir := parent + string(os.PathSeparator) + "proj"
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if c.fromParent {
				t.Chdir(parent)
			} else {
				t.Chdir(dir)
			}
			git := gitCheckout(t, dir)
			manifest := "name: g\n" + strings.ReplaceAll(c.pki, "PROJ", "proj") + "\ntag-files: [tags/plant.yaml]\ntasks:\n  - program: main.st\n"
			simTree(t, dir, map[string]string{"nautilus.yaml": manifest, "main.st": "PROGRAM Main\nEND_PROGRAM\n",
				"tags/plant.yaml": "- { name: SP, role: setpoint, init: 5.0 }\n", "pki/own/certs/cert.pem": "c\n"})
			if !c.track {
				simTree(t, dir, map[string]string{".gitignore": "pki/\n"})
			}
			git("add", "-A")
			git("commit", "-q", "-m", "one")
			if !c.track {
				if err := os.Remove(dir + "/.gitignore"); err != nil {
					t.Fatal(err)
				}
				git("rm", "-q", "--cached", ".gitignore")
				git("commit", "-q", "-m", "store untracked, not ignored")
			}
			boot, head, ok := checkoutBootTree(os.DirFS(dir), dir, "")
			if !ok || boot.err != nil {
				t.Fatalf("boot tree: ok %v, err %v", ok, boot.err)
			}
			h, err := vcs.Capture(dir, 0)
			if err != nil || h == nil {
				t.Fatal(err)
			}
			gate := activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)
			if c.track {
				simTree(t, dir, map[string]string{"pki/own/certs/cert.pem": "c2\n"})
				git("commit", "-q", "-am", "a new certificate")
				if h, err = vcs.Capture(dir, 0); err != nil {
					t.Fatal(err)
				}
				head = git("rev-parse", "HEAD")
			}
			_, err = gate(head)
			var r *server.ActivateRefusal
			if c.refused == "" {
				if err != nil {
					t.Errorf("%v, want it to activate", err)
				}
				return
			}
			if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != c.refused {
				t.Errorf("%v (%+v), want it refused naming %s", err, r, c.refused)
			}
		})
	}
}

// A history read again after HEAD moved keeps the commits it held: after a
// branch switch the commit the controller booted from, and one it
// activated, are still found.
func TestHistoryReadAgainKeepsWhatItHeld(t *testing.T) {
	dir := t.TempDir()
	git := gitCheckout(t, dir)
	simTree(t, dir, map[string]string{"nautilus.yaml": "name: g\ntasks:\n  - program: main.st\n", "main.st": "PROGRAM Main\nEND_PROGRAM\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	one := git("rev-parse", "HEAD")
	simTree(t, dir, map[string]string{"main.st": "PROGRAM Main\n(* two *)\nEND_PROGRAM\n"})
	git("commit", "-q", "-am", "two")
	two := git("rev-parse", "HEAD")
	p := newProgHistory(os.DirFS(dir), dir, two)
	if p.get().Find(two) == nil {
		t.Fatal("the first read does not hold two")
	}
	git("checkout", "-q", "-b", "other", one)
	simTree(t, dir, map[string]string{"main.st": "PROGRAM Main\n(* three *)\nEND_PROGRAM\n"})
	git("commit", "-q", "-am", "three")
	three := git("rev-parse", "HEAD")
	p.refresh()
	h := p.get()
	for name, c := range map[string]struct{ sha, mark string }{"one": {one, "PROGRAM Main\nEND"}, "two (the other branch)": {two, "two"}, "three": {three, "three"}} {
		snap, ok := vcs.SnapshotFS(h, c.sha)
		if f := snap["main.st"]; !ok || f == nil || !strings.Contains(string(f.Data), c.mark) {
			t.Errorf("after a branch switch, %s is not held with its files", name)
		}
	}
	if h.Built != two {
		t.Errorf("built %q, want the boot's %s", h.Built, two)
	}
}

// A library's file-level VAR_GLOBAL declares tags, made at load only: a
// commit that adds one, drops one or changes its type or RETAIN would run
// against tags the controller never made (one program writes the new
// global, another reads it and faults every scan until the write comes).
// Refused, naming the file. Moving a global to another file, a constant,
// or any other edit of the file activates.
func TestActivateGateRefusesChangedLibraryGlobals(t *testing.T) {
	boot := maps.Clone(gateBoot)
	boot["lib/globals.st"] = "VAR_GLOBAL\n  Old : INT;\nEND_VAR\n"
	for _, c := range []struct {
		name    string
		edit    func(m map[string]string)
		refuse  string
		changed string
	}{
		{"a new global", func(m map[string]string) { m["lib/globals.st"] = "VAR_GLOBAL\n  Old : INT;\n  Mode : INT;\nEND_VAR\n" }, "lib/globals.st", "changed"},
		{"a new global in a new file", func(m map[string]string) { m["lib/more.st"] = "VAR_GLOBAL\n  Mode : INT;\nEND_VAR\n" }, "lib/more.st", "added"},
		{"a dropped global", func(m map[string]string) { m["lib/globals.st"] = "FUNCTION_BLOCK G\nEND_FUNCTION_BLOCK\n" }, "lib/globals.st", "changed"},
		{"a changed type", func(m map[string]string) { m["lib/globals.st"] = "VAR_GLOBAL\n  Old : REAL;\nEND_VAR\n" }, "lib/globals.st", "changed"},
		{"RETAIN added", func(m map[string]string) { m["lib/globals.st"] = "VAR_GLOBAL RETAIN\n  Old : INT;\nEND_VAR\n" }, "lib/globals.st", "changed"},
		{"moved to another file", func(m map[string]string) {
			m["lib/globals.st"] = "FUNCTION_BLOCK G\nEND_FUNCTION_BLOCK\n"
			m["lib/more.st"] = "VAR_GLOBAL\n  Old : INT;\nEND_VAR\n"
		}, "", ""},
		{"a constant", func(m map[string]string) { m["lib/globals.st"] += "VAR_GLOBAL CONSTANT\n  Max : INT := 9;\nEND_VAR\n" }, "", ""},
		{"a block beside the globals", func(m map[string]string) { m["lib/globals.st"] += "FUNCTION_BLOCK G\nEND_FUNCTION_BLOCK\n" }, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := maps.Clone(boot)
			c.edit(files)
			h, commit := gateCommit(files)
			_, err := activateSources(func() *server.ProgramHistory { return h }, gateTree(t, boot), "", nil)(commit.Sha)
			var r *server.ActivateRefusal
			refused := errors.As(err, &r)
			if c.refuse == "" {
				if refused || err != nil {
					t.Fatalf("%v, want it to activate", err)
				}
				return
			}
			if !refused || r.ID != server.ActivateNotLogic || len(r.Files) != 1 || r.Files[0].Path != c.refuse || r.Files[0].Change != c.changed {
				t.Fatalf("%v (%+v), want activate/not-logic naming %s %s", err, r, c.refuse, c.changed)
			}
		})
	}
}

// A path naut writes, or a built HMI, is excused only while git does not
// track it: a commit that changes a tracked file there is the project's
// change, in a checkout (the index at boot) and in an archive (the built
// commit's files).
func TestActivateGateExcusesOnlyUntracked(t *testing.T) {
	t.Run("checkout", func(t *testing.T) {
		for _, c := range []struct {
			name, manifest string
			files          map[string]string
			edit           map[string]string // "" deletes
			refuse         string
		}{
			{"a tracked HMI file deleted", "server: {hmi: hmi}", map[string]string{"hmi/index.html": "<html>", "hmi/app.js": "1"}, map[string]string{"hmi/app.js": ""}, "hmi/app.js"},
			{"retain.file names a tracked tag file", "retain: {file: tags/plant.yaml}", nil, map[string]string{"tags/plant.yaml": "- { name: SP, role: setpoint, init: 6.0 }\n"}, "tags/plant.yaml"},
		} {
			t.Run(c.name, func(t *testing.T) {
				dir := t.TempDir()
				t.Chdir(dir)
				git := gitCheckout(t, dir)
				files := map[string]string{"nautilus.yaml": "name: g\n" + c.manifest + "\ntag-files: [tags/plant.yaml]\ntasks:\n  - program: main.st\n",
					"main.st": "PROGRAM Main\nEND_PROGRAM\n", "tags/plant.yaml": "- { name: SP, role: setpoint, init: 5.0 }\n"}
				maps.Copy(files, c.files)
				simTree(t, dir, files)
				git("add", "-A")
				git("commit", "-q", "-m", "one")
				boot, _, ok := checkoutBootTree(os.DirFS(dir), dir, "")
				if !ok || boot.err != nil {
					t.Fatalf("boot tree: ok %v, err %v", ok, boot.err)
				}
				for p, body := range c.edit {
					if body == "" {
						git("rm", "-q", p)
						continue
					}
					simTree(t, dir, map[string]string{p: body})
					git("add", p)
				}
				git("commit", "-q", "-m", "two")
				h, err := vcs.Capture(dir, 0)
				if err != nil || h == nil {
					t.Fatal(err)
				}
				_, err = activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)(git("rev-parse", "HEAD"))
				var r *server.ActivateRefusal
				if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != c.refuse {
					t.Errorf("%v (%+v), want it refused naming %s", err, r, c.refuse)
				}
			})
		}
	})
	t.Run("archive, a committed certificate store", func(t *testing.T) {
		built := maps.Clone(gateBoot)
		built["nautilus.yaml"] = gateManifest + "opcua: {}\n"
		built["pki/trusted/certs/a.der"] = "a"
		archive := fstest.MapFS{}
		for p, body := range built {
			if !strings.HasPrefix(p, "pki/") { // naut build leaves a store out
				archive[p] = &fstest.MapFile{Data: []byte(body)}
			}
		}
		next := maps.Clone(built)
		next["pki/trusted/certs/a.der"] = "a2"
		h, b := gateCommit(built)
		hn, n := gateCommit(next)
		n.Sha, n.Short = "dddd111122223333dddd111122223333dddd1111", "dddd111"
		h.Built = b.Sha
		h.Commits = append([]server.ProgramCommit{*n}, h.Commits...)
		maps.Copy(h.Blobs, hn.Blobs)
		gate := activateSources(func() *server.ProgramHistory { return h }, &bootTree{archive: archive}, "", nil)
		if _, err := gate(b.Sha); err != nil {
			t.Errorf("the built commit: %v, want it to activate", err)
		}
		_, err := gate("dddd111")
		var r *server.ActivateRefusal
		if !errors.As(err, &r) || len(r.Files) != 1 || r.Files[0].Path != "pki/trusted/certs/a.der" {
			t.Errorf("a commit that changes a committed certificate: %v (%+v), want it refused naming it", err, r)
		}
	})
}
