package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	slive "github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/siemens/webapi"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

// importFakeCPU is a CPU with two tag-table tags, a global DB with a
// nested struct, an empty instance DB, and an array the import skips.
func importFakeCPU(t *testing.T) (*webapitest.Server, string, string) {
	t.Helper()
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value", "read_diagnostics"}}
	put := func(sym string, v webapitest.Var) { s.Put(sym, &v) }
	put(`"Start"`, webapitest.Var{Datatype: "bool", Value: true, Area: "I", Address: "%I0.0"})
	put(`"Speed"`, webapitest.Var{Datatype: "real", Value: 12.5, Area: "M", Address: "%MD4"})
	put(`"Plant"`, webapitest.Var{Datatype: "struct", DBNumber: 1})
	put(`"Plant".Level`, webapitest.Var{Datatype: "real", Value: 3.25})
	put(`"Plant".Pump`, webapitest.Var{Datatype: "struct"})
	put(`"Plant".Pump.Count`, webapitest.Var{Datatype: "dint", Value: 42})
	put(`"Plant".Hist`, webapitest.Var{Datatype: "real", Dims: []int{8}})
	put(`"Main_DB"`, webapitest.Var{Datatype: "struct", DBNumber: 2})
	url, cert := s.Start(t)
	return s, url, cert
}

// importProject is a project directory whose siemens driver points at the
// fake; its program reads what the import generates.
func importProject(t *testing.T, url, cert string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nautilus.yaml", `name: s7
tasks:
  - program: program.st
    scan: 50ms
tag-files: [tags/siemens.yaml]
tags:
  - { name: Seen, role: output, init: false }
driver:
  type: siemens
  name: cpu1
  host: `+url+`
  username: naut
  cert-sha256: `+cert+`
  manifest: siemens_manifest.yaml
  scan-rate: 200ms
`)
	write("program.st", `PROGRAM Main
VAR_EXTERNAL Start : BOOL; Speed : REAL; Plant_Level : REAL; Plant_Pump_Count : DINT; cpu1__Online : BOOL; cpu1__Run : BOOL; Seen : BOOL; END_VAR
Seen := cpu1__Online AND cpu1__Run AND Start AND Speed > 12.0 AND Plant_Level > 3.0 AND Plant_Pump_Count = 42;
END_PROGRAM`)
	return dir
}

// runImport resolves and imports as `naut siemens import` does.
func runImport(t *testing.T, f siemensImportFlags, getenv func(string) string) (int, string) {
	t.Helper()
	if f.outDir == "" {
		f.outDir = "."
	}
	if f.tagsOut == "" {
		f.tagsOut = "tags/siemens.yaml"
	}
	conn, err := resolveSiemensImport(f, os.DirFS(f.outDir), getenv)
	if err != nil {
		t.Fatal(err)
	}
	c, err := webapi.New(conn.host, webapi.Options{User: conn.user, Password: conn.password, CertSHA256: conn.pin})
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := siemensImport(context.Background(), f, conn, c, &out, &errb)
	return code, out.String() + errb.String()
}

// The anchor: import from the CPU, load the project from the generated
// files, and the driver reads the same CPU with every tag Good and the
// program seeing the values.
func TestSiemensImportLoadsAndReads(t *testing.T) {
	s, url, cert := importFakeCPU(t)
	dir := importProject(t, url, cert)
	getenv := env(map[string]string{"NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT": "pw"})
	code, log := runImport(t, siemensImportFlags{outDir: dir, roots: dbList{"Plant"}}, getenv)
	if code != 0 {
		t.Fatalf("import failed (%d):\n%s", code, log)
	}
	for _, want := range []string{
		"found 2 tag-table tags and 2 data blocks; 4 bindings",
		"skipped: Plant.Hist: arrays are not imported yet",
		"Main_DB  DB2  0        not imported",
		"--root <name> (repeatable), or --all-dbs",
		"companions: cpu1__Online, cpu1__Run",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("output lacks %q:\n%s", want, log)
		}
	}
	if s.Sessions() != 0 {
		t.Errorf("%d web sessions left open after the import: it must log out", s.Sessions())
	}

	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "pw")
	p, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatalf("the generated files do not load: %v", err)
	}
	drv := p.Runtime.Driver.(*slive.Driver)
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatalf("the generated files do not compile: %v", err)
	}
	drv.Start(context.Background())
	defer drv.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rt.Scan()
		if rt.Tags().Snapshot()["Seen"].B {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the program never saw the CPU's values: %v", rt.Tags().Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, n := range []string{"Start", "Speed", "Plant_Level", "Plant_Pump_Count"} {
		if q := rt.TagQuality(n); q != nio.Good {
			t.Errorf("%s quality %v, want Good", n, q)
		}
	}
}

// A re-run against an unchanged CPU writes the same bytes, whatever
// address it reached the CPU at.
func TestSiemensImportIsByteIdentical(t *testing.T) {
	_, url, cert := importFakeCPU(t)
	dir := importProject(t, url, cert)
	getenv := env(map[string]string{"NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT": "pw"})
	f := siemensImportFlags{outDir: dir, roots: dbList{"Plant"}}
	read := func() (string, string) {
		m, _ := os.ReadFile(filepath.Join(dir, "siemens_manifest.yaml"))
		tg, _ := os.ReadFile(filepath.Join(dir, "tags/siemens.yaml"))
		return string(m), string(tg)
	}
	if code, log := runImport(t, f, getenv); code != 0 {
		t.Fatal(log)
	}
	m1, t1 := read()
	f.host = strings.Replace(url, "127.0.0.1", "localhost", 1)
	if code, log := runImport(t, f, getenv); code != 0 {
		t.Fatal(log)
	}
	m2, t2 := read()
	if m1 != m2 || t1 != t2 {
		t.Fatalf("a re-run changed the files:\n%s\n---\n%s\n===\n%s\n---\n%s", m1, m2, t1, t2)
	}
	if !strings.HasPrefix(m1, "# Generated by `naut siemens import --root Plant` from the CPU's variables.\n") {
		t.Errorf("manifest header:\n%s", m1)
	}
	for _, want := range []string{"name: cpu1__Online", "name: cpu1__Run", "type: DINT", `desc: "\"Plant\".Pump.Count"`, `desc: "PLC tag %I0.0"`} {
		if !strings.Contains(t1, want) {
			t.Errorf("tag file lacks %q:\n%s", want, t1)
		}
	}
	// naut siemens tags re-derives the same rows from the manifest.
	d, err := project.SiemensDriverFor(os.DirFS(dir), "", "", "siemens_manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := slive.ParseManifest([]byte(m1))
	again, err := siemensTagsYAML(m, "naut siemens import --root Plant", d, nil)
	if err != nil || string(again) != t1 {
		t.Fatalf("tags from the manifest differ (%v):\n%s\n---\n%s", err, again, t1)
	}
}

// Any failure writes nothing: an existing manifest is left as it was.
func TestSiemensImportFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*webapitest.Server)
		flags siemensImportFlags
		want  string
	}{
		{"nested browse fails", func(s *webapitest.Server) { s.FailBrowseOf(`"Plant".Pump`, webapi.CodePermissionDenied) },
			siemensImportFlags{roots: dbList{"Plant"}}, `browse "Plant".Pump`},
		{"named block refuses", func(s *webapitest.Server) { s.FailBrowseOf(`"Plant"`, webapi.CodePermissionDenied) },
			siemensImportFlags{roots: dbList{"Plant"}}, "browse data block Plant"},
		{"nothing selected", func(*webapitest.Server) {},
			siemensImportFlags{tags: "Nope*"}, "nothing to import"},
		{"stale tags-skip", func(*webapitest.Server) {},
			siemensImportFlags{tagsSkip: "Gone*"}, "stale exclusion"},
		{"bad tags-skip glob", func(*webapitest.Server) {},
			siemensImportFlags{tagsSkip: "[x"}, "skip pattern"},
		{"tag file cannot be written", func(*webapitest.Server) {},
			siemensImportFlags{tagsOut: "program.st/siemens.yaml"}, "nothing was written"},
		// Fails at the second rename, after the manifest's.
		{"tag file is a directory", func(*webapitest.Server) {},
			siemensImportFlags{tagsOut: "taken"}, "nothing was written"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, url, cert := importFakeCPU(t)
			dir := importProject(t, url, cert)
			old := []byte("tags: []\n")
			os.WriteFile(filepath.Join(dir, "siemens_manifest.yaml"), old, 0o644)
			tc.setup(s)
			if tc.flags.tagsOut == "taken" {
				os.Mkdir(filepath.Join(dir, "taken"), 0o755)
			}
			tc.flags.outDir = dir
			if tc.flags.tagsOut == "" {
				tc.flags.tagsOut = "tags/siemens.yaml"
			}
			code, log := runImport(t, tc.flags, env(map[string]string{"NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT": "pw"}))
			if code == 0 || !strings.Contains(log, tc.want) {
				t.Fatalf("code %d, want a failure naming %q:\n%s", code, tc.want, log)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "siemens_manifest.yaml")); !bytes.Equal(got, old) {
				t.Errorf("the manifest was rewritten on a failed import:\n%s", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "tags/siemens.yaml")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a tag file was written on a failed import (%v)", err)
			}
			if s.Sessions() != 0 {
				t.Errorf("%d web sessions left open after a failed import", s.Sessions())
			}
		})
	}
}

// With no manifest before, a failed second rename leaves none, and no
// staged file either.
func TestWriteGeneratedPairRemovesANewFirstFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "taken"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := writeGeneratedPair(filepath.Join(dir, "first"), []byte("a"), filepath.Join(dir, "taken"), []byte("b"))
	if err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err = %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

// --tags-out that names the manifest, however it is spelled, is refused
// before anything is written.
func TestWriteGeneratedPairRefusesOneFile(t *testing.T) {
	for name, tc := range map[string]struct {
		exists      bool
		link        func(dir string) error
		first, then string
		relative    bool // first is given relative to the working directory
	}{
		"same name":             {first: "m", then: "m"},
		"dot segments":          {first: "m", then: "sub/.././m"},
		"link to it":            {exists: true, first: "m", then: "l", link: func(d string) error { return os.Symlink("m", filepath.Join(d, "l")) }},
		"link before it is":     {first: "m", then: "l", link: func(d string) error { return os.Symlink("m", filepath.Join(d, "l")) }},
		"linked directory":      {first: "m", then: "d/m", link: func(d string) error { return os.Symlink(".", filepath.Join(d, "d")) }},
		"manifest is a link":    {first: "l", then: "m", link: func(d string) error { return os.Symlink("m", filepath.Join(d, "l")) }},
		"relative and absolute": {first: "m", then: "m", relative: true},
		"case only":             {first: "m", then: "M"},
		".. after a link": {first: "x/m", then: "d/../m", link: func(d string) error {
			return errors.Join(os.MkdirAll(filepath.Join(d, "x/y"), 0o755), os.Symlink("x/y", filepath.Join(d, "d")))
		}},
		"link to a directory to be made": {first: "real/m", then: "d/m", link: func(d string) error { return os.Symlink("real", filepath.Join(d, "d")) }},
		"hard link":                      {exists: true, first: "m", then: "h", link: func(d string) error { return os.Link(filepath.Join(d, "m"), filepath.Join(d, "h")) }},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.exists {
				os.WriteFile(filepath.Join(dir, "m"), []byte("old"), 0o644)
			}
			if tc.link != nil {
				if err := tc.link(dir); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadDir(dir)
			// Not filepath.Join, which would clean the spelling away.
			first := dir + "/" + tc.first
			if tc.relative {
				t.Chdir(dir)
				first = tc.first
			}
			err := writeGeneratedPair(first, []byte("a"), dir+"/"+tc.then, []byte("b"))
			if err == nil || !strings.Contains(err.Error(), "are the same file") {
				t.Fatalf("err = %v", err)
			}
			if after, _ := os.ReadDir(dir); len(after) != len(before) {
				t.Errorf("entries %v, were %v", after, before)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "m")); tc.exists && string(got) != "old" {
				t.Errorf("the file was written: %q", got)
			}
		})
	}
}

// A symlinked target keeps its link and the file it points at is written,
// whether or not that file is there yet, and a failure puts it back.
func TestWriteGeneratedPairWritesThroughLinks(t *testing.T) {
	for name, exists := range map[string]bool{"existing": true, "dangling": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			os.Mkdir(filepath.Join(dir, "real"), 0o755)
			os.Mkdir(filepath.Join(dir, "taken"), 0o755)
			target, link := filepath.Join(dir, "real/m"), filepath.Join(dir, "m")
			if exists {
				os.WriteFile(target, []byte("old"), 0o644)
			}
			if err := os.Symlink("real/m", link); err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				if dest, err := os.Readlink(link); dest != "real/m" {
					t.Errorf("the link is gone: %q, %v", dest, err)
				}
				got, err := os.ReadFile(target)
				if want == "" && !errors.Is(err, os.ErrNotExist) || want != "" && string(got) != want {
					t.Errorf("target = %q, %v; want %q", got, err, want)
				}
			}
			before := ""
			if exists {
				before = "old"
			}
			if err := writeGeneratedPair(link, []byte("a"), filepath.Join(dir, "taken"), []byte("b")); err == nil {
				t.Fatal("no error")
			}
			check(before)
			if err := writeGeneratedPair(link, []byte("a"), filepath.Join(dir, "t"), []byte("b")); err != nil {
				t.Fatal(err)
			}
			check("a")
		})
	}
}

func TestWriteGeneratedPairWritesThroughALinkedTagFile(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "tags")
	if err := os.Symlink("real", link); err != nil {
		t.Fatal(err)
	}
	if err := writeGeneratedPair(filepath.Join(dir, "m"), []byte("a"), link, []byte("b")); err != nil {
		t.Fatal(err)
	}
	if dest, err := os.Readlink(link); dest != "real" {
		t.Errorf("the link is gone: %q, %v", dest, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "real")); string(got) != "b" {
		t.Errorf("target = %q, %v", got, err)
	}
}

// The floor note uses the driver's own check: a scan-rate the generated
// tags cannot meet is warned about before naut check refuses it.
func TestSiemensImportWarnsAboutTheFloor(t *testing.T) {
	var b bytes.Buffer
	m := slive.Manifest{Tags: []slive.Tag{{Name: "A", Symbol: `"T".a`, Type: "BOOL"}}}
	cfg := project.DriverConfig{ScanRate: project.Duration(50 * time.Millisecond)}
	siemensFloorNote(&b, m, siemensConn{host: "cpu", user: "naut", pin: strings.Repeat("ab", 32), driver: project.SiemensDriver{Config: &cfg}})
	if !strings.Contains(b.String(), "about 4.8ms per round for 1 tags in one scan class (0 data block members, 1 tag-table tags") || !strings.Contains(b.String(), "warning: with the driver's scan settings, naut check will refuse this manifest: siemens driver siemens: scan class default every 50ms is faster than 100ms") {
		t.Errorf("note:\n%s", b.String())
	}
	b.Reset()
	db := slive.Manifest{Tags: []slive.Tag{{Name: "A", Symbol: `"T".a`, Type: "BOOL", Area: "DB"}}}
	siemensFloorNote(&b, db, siemensConn{host: "cpu", user: "naut", pin: strings.Repeat("ab", 32)})
	if !strings.Contains(b.String(), "about 3.1ms per round for 1 tags in one scan class (1 data block members, 0 tag-table tags") || strings.Contains(b.String(), "warning") {
		t.Errorf("a data block member's note:\n%s", b.String())
	}
	b.Reset()
	cfg.ScanRate = project.Duration(time.Second)
	siemensFloorNote(&b, m, siemensConn{host: "cpu", user: "naut", pin: strings.Repeat("ab", 32), driver: project.SiemensDriver{Config: &cfg}})
	if strings.Contains(b.String(), "warning") {
		t.Errorf("a scan-rate the tags meet was warned about:\n%s", b.String())
	}
}

func TestResolveSiemensImport(t *testing.T) {
	proj := func(driver string) fstest.MapFS {
		return fstest.MapFS{"nautilus.yaml": &fstest.MapFile{Data: []byte("name: x\n" + driver)}}
	}
	one := proj("driver:\n  type: siemens\n  name: cpu1\n  host: 192.0.2.10\n  username: naut\n  cert-sha256: aa\n  password-env: CPU1_PW\n")
	two := proj("drivers:\n  - { type: siemens, name: a, host: 192.0.2.10, username: naut, cert-sha256: aa }\n  - { type: siemens, name: b, host: 192.0.2.11, username: naut, cert-sha256: bb }\n")
	for _, tc := range []struct {
		name    string
		fs      fstest.MapFS
		f       siemensImportFlags
		env     map[string]string
		want    siemensConn
		wantErr string
	}{
		{name: "the driver's settings and password route", fs: one, env: map[string]string{"CPU1_PW": "p1"},
			want: siemensConn{host: "192.0.2.10", user: "naut", pin: "aa", password: "p1"}},
		{name: "flags first", fs: one, f: siemensImportFlags{host: "192.0.2.10", pin: "cc"}, env: map[string]string{"CPU1_PW": "p1"},
			want: siemensConn{host: "192.0.2.10", user: "naut", pin: "cc", password: "p1"}},
		{name: "a flag host the driver does not have", fs: one, f: siemensImportFlags{host: "192.0.2.20"}, env: map[string]string{"CPU1_PW": "p1"},
			want: siemensConn{host: "192.0.2.20", user: "naut", pin: "aa", password: "p1"}},
		{name: "the CLI's variable last", fs: one, env: map[string]string{"NAUTILUS_SIEMENS_PASSWORD": "p2"},
			want: siemensConn{host: "192.0.2.10", user: "naut", pin: "aa", password: "p2"}},
		{name: "another user takes that user's variable", fs: one, f: siemensImportFlags{user: "ops"},
			env:  map[string]string{"CPU1_PW": "p1", "NAUTILUS_SIEMENS_WEB_PASSWORD_OPS": "p3"},
			want: siemensConn{host: "192.0.2.10", user: "ops", pin: "aa", password: "p3"}},
		{name: "no password names every route", fs: one, wantErr: "password-env: CPU1_PW is unset here (or set NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT (or NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT_FILE), or name a variable with password-env: or a file with password-file:); or set NAUTILUS_SIEMENS_PASSWORD (or NAUTILUS_SIEMENS_PASSWORD_FILE)"},
		{name: "no project", fs: fstest.MapFS{}, f: siemensImportFlags{host: "h", user: "naut", pin: "aa"},
			env:  map[string]string{"NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT": "p4"},
			want: siemensConn{host: "h", user: "naut", pin: "aa", password: "p4"}},
		{name: "no project, no flags", fs: fstest.MapFS{}, wantErr: "no --host (or the siemens driver's host:), no --user (or the siemens driver's username:), no --cert-sha256"},
		{name: "by host among several", fs: two, f: siemensImportFlags{host: "192.0.2.11"}, env: map[string]string{"NAUTILUS_SIEMENS_PASSWORD": "p"},
			want: siemensConn{host: "192.0.2.11", user: "naut", pin: "bb", password: "p"}},
		{name: "by host:port among several", fs: two, f: siemensImportFlags{host: "192.0.2.11:443"}, env: map[string]string{"NAUTILUS_SIEMENS_PASSWORD": "p"},
			want: siemensConn{host: "192.0.2.11:443", user: "naut", pin: "bb", password: "p"}},
		{name: "several and no match", fs: two, f: siemensImportFlags{host: "192.0.2.99"}, wantErr: "pass --name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveSiemensImport(tc.f, tc.fs, env(tc.env))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got.driver = project.SiemensDriver{}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	// --name names the companions, whatever the project holds.
	got, err := resolveSiemensImport(siemensImportFlags{name: "plc 7", host: "h", user: "u", pin: "p"}, two, env(map[string]string{"NAUTILUS_SIEMENS_PASSWORD": "p"}))
	if err != nil || got.driver.Online != "plc_7__Online" || got.driver.Run != "plc_7__Run" {
		t.Errorf("--name: %+v %v", got.driver, err)
	}
}
