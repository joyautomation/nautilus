package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
)

// outsideTree is a project whose screen uses the file at path, as text.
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

// What the system keeps about naut's own process is outside the project too.
func TestScreensUseNothingOfNautsProcess(t *testing.T) {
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
				b, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err == nil && resp.StatusCode == http.StatusOK {
					page = string(b)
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
		stop()
		return errOut.String(), page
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
