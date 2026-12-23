package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
)

// outsideTree is a project whose screen names the file at path.
func outsideTree(t *testing.T, path string) (proj, shared string) {
	t.Helper()
	box := t.TempDir()
	simTree(t, box, map[string]string{"proj/nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "proj/p.st": simST, "shared/x.txt": simMarker,
		"proj/hmi/src/routes/+page.svelte": "<script>import x from '" + path + "' with { type: 'text' }; console.log(x)</script>\n"})
	return filepath.Join(box, "proj"), filepath.Join(box, "shared")
}

const outsideImport = "../../../../shared/x.txt"

// Each command that builds the screens refuses a file outside the project,
// names it as the page does and shows nothing of it; with its directory shared
// by the person who starts naut, each builds.
func TestScreensUseOnlyTheProjectsFiles(t *testing.T) {
	dir, shared := outsideTree(t, outsideImport)
	bin := filepath.Join(t.TempDir(), "controller")
	for _, args := range [][]string{
		{"check", "--json", "--render=false", "."},
		{"hmi", "build", "."},
		{"build", "-o", bin, "."},
	} {
		r := nautIn(t, dir, []string{hmiSharedEnv + "="}, args...)
		all := r.out + r.errOut
		if r.code != 1 || !strings.Contains(all, outsideImport) || !strings.Contains(all, "outside the project") || !strings.Contains(all, hmiSharedEnv) {
			t.Errorf("%v: exit %d\n%s", args, r.code, all)
		}
		if strings.Contains(all, simMarker) {
			t.Errorf("%v shows the file:\n%s", args, all)
		}
		if args[0] == "check" && r.ids("error") != "hmi/outside-project" {
			t.Errorf("check: errors %q", r.ids("error"))
		}
		if args[0] == "build" {
			if _, err := os.Stat(bin); err == nil {
				t.Error("naut build made a controller")
			}
		}
		if r := nautIn(t, dir, []string{hmiSharedEnv + "=" + shared}, args...); r.code != 0 {
			t.Errorf("%v, shared: exit %d\n%s%s", args, r.code, r.out, r.errOut)
		}
		// relative to where naut is started, and one of a list
		if r := nautIn(t, dir, []string{hmiSharedEnv + "=" + string(os.PathListSeparator) + "../shared"}, args...); r.code != 0 {
			t.Errorf("%v, shared by a relative path: exit %d\n%s%s", args, r.code, r.out, r.errOut)
		}
		if r := nautIn(t, dir, []string{hmiSharedEnv + "=../gone"}, args...); r.code != 1 || !strings.Contains(r.out+r.errOut, "../gone is not a directory") {
			t.Errorf("%v, a shared directory that is not there: exit %d\n%s%s", args, r.code, r.out, r.errOut)
		}
	}
	// sim-only takes no notice of the variable, not even of a bad one
	for _, v := range []string{shared, "../gone"} {
		if r := nautIn(t, dir, []string{hmiSharedEnv + "=" + v}, "check", "--json", "--sim-only", "."); r.code != 1 || r.ids("error") != project.SimOutsideProject {
			t.Errorf("sim-only took %s: exit %d, errors %q\n%s", v, r.code, r.ids("error"), r.out)
		}
	}
}

// A system file is outside the project too.
func TestScreensUseNoSystemFile(t *testing.T) {
	const system = "/proc/self/environ"
	if _, err := os.Stat(system); err != nil {
		t.Skip("no such file here:", err)
	}
	dir, _ := outsideTree(t, system)
	r := nautIn(t, dir, []string{"NAUT_TEST_MARK=" + simMarker}, "check", "--json", "--render=false", ".")
	if all := r.out + r.errOut; r.code != 1 || r.ids("error") != "hmi/outside-project" || !strings.Contains(all, system) || strings.Contains(all, simMarker) {
		t.Errorf("exit %d, errors %q\n%s", r.code, r.ids("error"), all)
	}
}

// The app's icon is a file of the screens like any other.
func TestScreensUseOnlyTheProjectsIcon(t *testing.T) {
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewGray(image.Rect(0, 0, 512, 512))); err != nil {
		t.Fatal(err)
	}
	box := t.TempDir()
	simTree(t, box, map[string]string{"proj/nautilus.yaml": simYAML + "server: {hmi: hmi}\npwa: {icon: icon.png}\n", "proj/p.st": simST,
		"proj/hmi/src/routes/+page.svelte": "<b>x</b>\n", "out/icon.png": icon.String(), "proj/icon.png": "-> ../out/icon.png"})
	r := nautIn(t, filepath.Join(box, "proj"), []string{hmiSharedEnv + "="}, "check", "--json", "--render=false", ".")
	if r.code != 1 || r.ids("error") != "hmi/outside-project" || !strings.Contains(r.out, "icon.png") {
		t.Errorf("exit %d, errors %q\n%s%s", r.code, r.ids("error"), r.out, r.errOut)
	}
}

// naut run goes on without the screens it refused: it says what was refused
// and what to do, and the page an operator then gets says it is not theirs.
func TestRunSaysTheScreensWereRefused(t *testing.T) {
	dir, shared := outsideTree(t, outsideImport)
	run := func(env string) (stderr, page string) {
		t.Helper()
		stderr, pages := runAndGet(t, dir, env, "/")
		return stderr, pages[0]
	}
	const says = "screens are not shown"
	out, page := run("")
	if !strings.Contains(out, outsideImport) || !strings.Contains(out, hmiSharedEnv) || strings.Contains(out, simMarker) {
		t.Errorf("naut run says: %s", out)
	}
	if !strings.Contains(page, says) || strings.Contains(page, outsideImport) || strings.Contains(page, simMarker) {
		t.Error("the page does not say the screens were refused, or says what is outside")
	}
	if out, page := run(shared); strings.Contains(out, "didn't build") || strings.Contains(page, says) {
		t.Errorf("shared: %s", out)
	}
}

// runAndGet has naut run serve dir and gets the paths, each as its status and
// body, and what naut printed.
func runAndGet(t *testing.T, dir, env string, paths ...string) (stderr string, pages []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyChild$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), simArgsEnv+`=["run","."]`, "NAUTILUS_ADDR="+addr, hmiSharedEnv+"="+env)
	var errOut bytes.Buffer // read once the process has ended
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	stop := func() { _ = cmd.Process.Kill(); <-exited }
	defer stop()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get("http://" + addr + "/"); err == nil {
			_, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err == nil && resp.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case <-exited:
			t.Fatalf("naut run ended:\n%s", errOut.String())
		default:
		}
		if time.Now().After(deadline) {
			stop()
			t.Fatalf("naut run never answered:\n%s", errOut.String())
		}
	}
	for _, p := range paths {
		resp, err := http.Get("http://" + addr + p)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, fmt.Sprintf("%d %s", resp.StatusCode, b))
	}
	stop()
	return errOut.String(), pages
}

// A finished build is served as files of the project: a link that leads out of
// it is not there, and is named once.
func TestRunServesAFinishedBuildOfTheProjectsFiles(t *testing.T) {
	for _, in := range []string{"build", project.BuiltHMIDir} {
		box := t.TempDir()
		up := strings.Repeat("../", strings.Count(in, "/")+2)
		tree := map[string]string{"proj/nautilus.yaml": simYAML, "proj/p.st": simST, "shared/x.txt": simMarker,
			"proj/" + in + "/index.html": "<b>mine</b>", "proj/" + in + "/a.js": "own", "proj/static/y.txt": "static", "proj/" + in + "/y.txt": "-> " + strings.TrimPrefix(up, "../") + "static/y.txt", "proj/" + in + "/x.txt": "-> " + up + "shared/x.txt"}
		if in == "build" {
			tree["proj/nautilus.yaml"] += "server: {hmi: build}\n"
		}
		simTree(t, box, tree)
		dir := filepath.Join(box, "proj")
		out, got := runAndGet(t, dir, "", "/", "/a.js", "/x.txt", "/x.txt", "/page", "/y.txt")
		if got[0] != "200 <b>mine</b>" || got[1] != "200 own" || got[4] != "200 <b>mine</b>" || got[5] != "200 static" {
			t.Errorf("%s: its own files: %q", in, got)
		}
		for _, x := range got[2:4] {
			if !strings.HasPrefix(x, "404 ") || strings.Contains(x, simMarker) {
				t.Errorf("%s: the link: %q", in, x)
			}
		}
		if strings.Count(out, in+"/x.txt is not served") != 1 || !strings.Contains(out, hmiSharedEnv) {
			t.Errorf("%s: naut run says: %s", in, out)
		}
		if out, got := runAndGet(t, dir, filepath.Join(box, "shared"), "/x.txt"); got[0] != "200 "+simMarker || strings.Contains(out, "not served") {
			t.Errorf("%s, shared: %q\n%s", in, got, out)
		}
	}
}

// A finished build that is a link out of the project is not served at all, and
// the page and the banner say what is.
func TestRunServesNoBuildOutsideTheProject(t *testing.T) {
	box := t.TempDir()
	simTree(t, box, map[string]string{"proj/nautilus.yaml": simYAML + "server: {hmi: build}\n", "proj/p.st": simST,
		"away/index.html": simMarker, "proj/build": "-> ../away"})
	dir := filepath.Join(box, "proj")
	out, got := runAndGet(t, dir, "", "/")
	if !strings.HasPrefix(got[0], "200 ") || strings.Contains(got[0], simMarker) || !strings.Contains(got[0], "screens are not shown") {
		t.Errorf("the page: %.300q", got[0])
	}
	if strings.Count(out, "build is not served: it leads out of the project") != 1 {
		t.Errorf("naut run says: %s", out)
	}
	if _, got := runAndGet(t, dir, filepath.Join(box, "away"), "/"); got[0] != "200 "+simMarker {
		t.Errorf("shared: %.300q", got[0])
	}
}

// naut build puts no file in the controller that naut run would not serve.
func TestBuildRefusesAFinishedBuildsLinksOut(t *testing.T) {
	box := t.TempDir()
	simTree(t, box, map[string]string{"proj/nautilus.yaml": simYAML + "server: {hmi: build}\n", "proj/p.st": simST, "shared/x.txt": simMarker,
		"proj/build/index.html": "<b>mine</b>", "proj/build/in.html": "-> index.html", "proj/static/y.txt": "static", "proj/build/y.txt": "-> ../static/y.txt", "proj/build/deep/x.txt": "-> ../../../shared/x.txt"})
	dir, bin := filepath.Join(box, "proj"), filepath.Join(t.TempDir(), "controller")
	r := nautIn(t, dir, []string{hmiSharedEnv + "="}, "build", "-o", bin, ".")
	if _, err := os.Stat(bin); r.code != 1 || err == nil || strings.Count(r.errOut, "is not served") != 1 || !strings.Contains(r.errOut, "build/deep/x.txt") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.errOut)
	}
	if r := nautIn(t, dir, []string{hmiSharedEnv + "=../shared"}, "build", "-o", bin, "."); r.code != 0 {
		t.Errorf("shared: exit %d\n%s%s", r.code, r.out, r.errOut)
	}
	if err := os.Remove(filepath.Join(dir, "build/deep/x.txt")); err != nil {
		t.Fatal(err)
	}
	if r := nautIn(t, dir, []string{hmiSharedEnv + "="}, "build", "-o", bin, "."); r.code != 0 {
		t.Errorf("without the link: exit %d\n%s%s", r.code, r.out, r.errOut)
	}
}

// What naut keeps for itself in a project is not served over a link, nor
// packed into a controller by one from anywhere.
func TestNautsOwnFilesAreNotServedOrPacked(t *testing.T) {
	key := "-----BEGIN PRIVATE KEY-----\n" + simMarker
	box := t.TempDir()
	simTree(t, box, map[string]string{"proj/nautilus.yaml": simYAML + "server: {hmi: build}\n", "proj/p.st": simST, "proj/build/index.html": "<b>mine</b>",
		"proj/pki/own/private/key.der": simMarker, "proj/pki/trusted/a.der": simMarker, "proj/keys/k.pem": key, "proj/audit/" + audit.LockName: simMarker,
		"proj/build/k.der": "-> ../pki/own/private/key.der", "proj/build/pki": "-> ../pki", "proj/build/k.pem": "-> ../keys/k.pem", "proj/build/log": "-> ../audit/" + audit.LockName,
		"proj/build/gone": "-> nowhere", "proj/build/store/own/private/x.der": simMarker, "proj/docs/k.der": "-> ../pki/own/private/key.der", "proj/docs/log": "-> ../audit/" + audit.LockName, "proj/docs/ok.txt": "-> ../p.st"})
	dir, bin := filepath.Join(box, "proj"), filepath.Join(t.TempDir(), "controller")
	links := []string{"k.der", "k.pem", "log", "pki"}
	out, got := runAndGet(t, dir, "", "/k.der", "/k.pem", "/log", "/pki/trusted/a.der", "/gone", "/")
	for i, g := range got[:5] {
		if !strings.HasPrefix(g, "404 ") {
			t.Errorf("%d: %q", i, g)
		}
	}
	if got[5] != "200 <b>mine</b>" {
		t.Errorf("/: %q", got[5])
	}
	r := nautIn(t, dir, []string{hmiSharedEnv + "="}, "build", "-o", bin, ".")
	if _, err := os.Stat(bin); r.code != 1 || err == nil {
		t.Errorf("naut build: exit %d", r.code)
	}
	for who, said := range map[string]string{"run": out, "build": r.errOut} {
		for _, l := range links {
			if !strings.Contains(said, "build/"+l+" is not served: it is one of naut's own") {
				t.Errorf("naut %s does not say why build/%s: %s", who, l, said)
			}
		}
		if !strings.Contains(said, "build/gone is not served: it is a link that leads to nothing") || strings.Contains(said, hmiSharedEnv) {
			t.Errorf("naut %s of the link to nothing: %s", who, said)
		}
	}

	for _, l := range append(links, "gone") {
		if err := os.Remove(filepath.Join(dir, "build", l)); err != nil {
			t.Fatal(err)
		}
	}
	if r := nautIn(t, dir, []string{hmiSharedEnv + "="}, "build", "-o", bin, "."); r.code != 0 {
		t.Fatalf("naut build: exit %d\n%s", r.code, r.errOut)
	}
	names := packedNames(t, bin)
	if !slices.Contains(names, "docs/ok.txt") || slices.Contains(names, "docs/k.der") || slices.Contains(names, "docs/log") || slices.Contains(names, "build/store/own/private/x.der") {
		t.Errorf("packed: %q", names)
	}
}

func packedNames(t *testing.T, bin string) (names []string) {
	t.Helper()
	f, err := os.Open(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	off, ok := embeddedOffset(f, st.Size())
	if !ok {
		t.Fatal("no embedded project")
	}
	zr, err := zip.NewReader(io.NewSectionReader(f, off, st.Size()-16-off), st.Size()-16-off)
	if err != nil {
		t.Fatal(err)
	}
	for _, z := range zr.File {
		names = append(names, z.Name)
	}
	return names
}
