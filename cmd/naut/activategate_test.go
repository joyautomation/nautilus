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

const gateManifest = "name: g\ntag-files: [tags/plant.yaml]\ntasks:\n  - program: main.st\n    scan: 20ms\n  - name: aux\n    program: aux.ld\n    scan: 1s\n"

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
	b := &bootTree{manifest: "", files: map[string]string{}, state: stateFiles(fsys, "", "")}
	for p, body := range files {
		b.files[p] = vcs.BlobID([]byte(body), "")
	}
	var err error
	if b.logic, err = project.LogicFiles(fsys, ""); err != nil {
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
// file): from a clean build they are no commit's, so they do not count;
// from a dirty one nothing says so, and they do.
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
		_, err := activateSources(func() *server.ProgramHistory { return h }, boot, "", nil)(commit.Sha)
		var r *server.ActivateRefusal
		refused := errors.As(err, &r)
		if refused != dirty || (dirty && (len(r.Files) != 1 || r.Files[0].Path != "hmi/build/index.html" || r.Files[0].Change != "removed")) {
			t.Errorf("dirty build %v: %v (%+v), want refused %v", dirty, err, r, dirty)
		}
	}
	// What the build leaves out of the archive (requirements, vendor/) is
	// the built commit's still: a clean build activates its own commit.
	withOut := maps.Clone(gateBoot)
	withOut["requirements.yaml"] = "- id: R1\n"
	withOut["vendor/x/y.st"] = "FUNCTION_BLOCK Y\nEND_FUNCTION_BLOCK\n"
	hb, cb := gateCommit(withOut)
	hb.Built = cb.Sha
	if _, err := activateSources(func() *server.ProgramHistory { return hb }, &bootTree{archive: archive}, "", nil)(cb.Sha); err != nil {
		t.Errorf("a clean build, its own commit with files the archive leaves out: %v, want it to activate", err)
	}
	// A clean build still sees a change to a file its commit holds.
	files := maps.Clone(gateBoot)
	files["tags/plant.yaml"] += "- { name: X, role: setpoint, init: 1 }\n"
	h2, _ := gateCommit(files)
	h2.Commits = append(h2.Commits, h.Commits[0])
	maps.Copy(h2.Blobs, h.Blobs)
	h2.Built = h.Commits[0].Sha
	h2.Commits[0].Sha, h2.Commits[0].Short = "dddd111122223333dddd111122223333dddd1111", "dddd111"
	_, err := activateSources(func() *server.ProgramHistory { return h2 }, &bootTree{archive: archive}, "", nil)("dddd111")
	var r *server.ActivateRefusal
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
	git("config", "core.autocrlf", "true")
	manifest := "name: g\r\nretain: {file: retain.json}\r\ntag-files: [tags/plant.yaml]\r\ntasks:\r\n  - program: main.st\r\n"
	simTree(t, dir, map[string]string{"nautilus.yaml": manifest, "main.st": "PROGRAM Main\r\nEND_PROGRAM\r\n",
		"tags/plant.yaml": "- { name: SP, role: setpoint, init: 5.0 }\r\n"})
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
