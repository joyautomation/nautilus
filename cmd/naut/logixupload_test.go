package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const uploadedL5X = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Line"/></RSLogix5000Content>`

// deletes lists the agent files a run deleted.
func (f *fakeLogixd) deletes() []string {
	var out []string
	for _, s := range f.seen {
		if p, ok := strings.CutPrefix(s, "DELETE /v1/files/"); ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// upload -o writes what the controller holds, uploaded from the comm path
// it was given, and leaves nothing on the agent.
func TestLogixUploadWritesTheControllersL5X(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	out := filepath.Join(t.TempDir(), "line.L5X")
	_, code := captureStderr(t, func() int {
		return runLogixUpload([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "-o", out})
	})
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	raw, err := os.ReadFile(out)
	if err != nil || string(raw) != uploadedL5X {
		t.Fatalf("wrote %q (%v)", raw, err)
	}
	if got := f.uploadToNew["commPath"]; got != `AB_ETH-1\192.0.2.10` {
		t.Errorf("uploaded from %v", got)
	}
	if got, _ := f.convert["detailedL5x"].(bool); got {
		t.Error("asked for a detailed export without --detailed")
	}
	if d := f.deletes(); len(d) != 2 || !strings.HasSuffix(d[0], "/controller.ACD") || !strings.HasSuffix(d[1], "/controller.L5X") {
		t.Errorf("deleted %v on the agent, want the run's ACD and L5X", d)
	}
}

// Without -o the L5X goes to stdout, and nothing else does: a pipe gets
// the file and only the file.
func TestLogixUploadWritesStdoutByDefault(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	var code int
	got := captureStdout(t, func() int {
		_, code = captureStderr(t, func() int {
			return runLogixUpload([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "--detailed"})
		})
		return code
	})
	if code != 0 || got != uploadedL5X {
		t.Fatalf("exit %d, stdout %q", code, got)
	}
	if got, _ := f.convert["detailedL5x"].(bool); !got {
		t.Error("--detailed did not ask for a detailed export")
	}
}

// With no controller named, upload refuses before asking the agent
// anything; given a project, it uses the project's comm path and refuses
// a --comm-path that names another controller.
func TestLogixUploadNamesItsController(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X

	if _, code := captureStderr(t, func() int { return runLogixUpload([]string{"--agent", url}) }); code != 2 {
		t.Errorf("no --comm-path: exit %d, want 2", code)
	}
	if len(f.seen) != 0 {
		t.Errorf("asked the agent %v with no controller named", f.seen)
	}

	// A project that names no controller is told which key is missing, on one
	// line (the VS Code compare shows the last line only), not the usage.
	bare := t.TempDir()
	if err := os.WriteFile(filepath.Join(bare, "nautilus.yaml"), []byte(fillManifest(url, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bare, "Fill.ld"), []byte(fillLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, code := captureStderr(t, func() int { return runLogixUpload([]string{bare}) })
	if code != 2 || !strings.Contains(msg, "target.logix.comm-path") || strings.Contains(msg, "usage:") {
		t.Errorf("a project without comm-path: exit %d, %q", code, msg)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(fillManifest(url, "    comm-path: AB_ETH-1\\192.0.2.10\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Fill.ld"), []byte(fillLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, code = captureStderr(t, func() int {
		return runLogixUpload([]string{"--comm-path", `AB_ETH-1\192.0.2.99`, dir})
	})
	if code != 2 || !strings.Contains(msg, "not the project's") {
		t.Errorf("a --comm-path the project does not name: exit %d, %q", code, msg)
	}
	if len(f.seen) != 0 {
		t.Errorf("asked the agent %v for a refused upload", f.seen)
	}

	out := filepath.Join(t.TempDir(), "line.L5X")
	// No --agent: the project's target.logix.agent is the fake.
	if _, code := captureStderr(t, func() int { return runLogixUpload([]string{"-o", out, dir}) }); code != 0 {
		t.Fatalf("upload of the project's controller: exit %d", code)
	}
	if got := f.uploadToNew["commPath"]; got != `AB_ETH-1\192.0.2.10` {
		t.Errorf("uploaded from %v, want the project's comm path", got)
	}

	// Flags may follow the directory, as the guide and the project tasks
	// have written it.
	after := filepath.Join(t.TempDir(), "after.L5X")
	msg, code = captureStderr(t, func() int { return runLogixUpload([]string{dir, "-o", after, "--keep-acd"}) })
	if code != 0 {
		t.Fatalf("flags after the directory: exit %d, %q", code, msg)
	}
	if raw, err := os.ReadFile(after); err != nil || string(raw) != uploadedL5X {
		t.Errorf("flags after the directory wrote %q (%v)", raw, err)
	}
}

// getL5X polls GET /api/logix/l5x until the upload behind it is done.
func getL5X(t *testing.T, base string) (int, string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := http.Get(base + "/api/logix/l5x")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusServiceUnavailable || time.Now().After(deadline) {
			return res.StatusCode, string(b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// `naut logix serve --comm-path` with no project serves the controller's
// project, uploaded through the agent, and still deploys nothing.
func TestLogixServeUploadsWithoutAProject(t *testing.T) {
	host, port, _ := emulateSpec(t, moduleIOController())
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("NAUTILUS_TOKEN", "")
	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms",
		"--comm-path", `AB_ETH-1\192.0.2.10`, "--agent", agent)
	defer stopServers(t)

	if code, body := getL5X(t, base); code != 200 || body != uploadedL5X {
		t.Fatalf("GET /api/logix/l5x: %d %q", code, body)
	}
	raw, _ := json.Marshal(map[string]any{"mode": "online", "source": fillLadder})
	res, err := http.Post(base+"/api/logix/deploy", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode == 200 || !strings.Contains(string(b), "--project") {
		t.Errorf("a deploy on an upload-only serve: %d %s", res.StatusCode, b)
	}
}

// With --project, the upload is from the project's controller; a
// --comm-path naming another is refused before anything is reached.
func TestLogixServeUploadsFromTheProjectsController(t *testing.T) {
	host, port, _ := emulateSpec(t, moduleIOController())
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("NAUTILUS_TOKEN", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(fillManifest(agent, "    comm-path: AB_ETH-1\\192.0.2.10\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Fill.ld"), []byte(fillLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, code := captureStderr(t, func() int {
		return runLogixServe([]string{"--host", host, "--port", port, "--project", dir, "--comm-path", `AB_ETH-1\192.0.2.99`})
	})
	if code != 2 || !strings.Contains(msg, "not the project's") {
		t.Errorf("a --comm-path the project does not name: exit %d, %q", code, msg)
	}

	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms", "--project", dir)
	defer stopServers(t)
	if code, body := getL5X(t, base); code != 200 || body != uploadedL5X {
		t.Fatalf("GET /api/logix/l5x: %d %q", code, body)
	}
	if got := f.uploadToNew["commPath"]; got != `AB_ETH-1\192.0.2.10` {
		t.Errorf("uploaded from %v, want the project's comm path", got)
	}
}

// `naut logix serve`'s page is the facade's gateway page: it never shows
// the runtime dashboard's logic-execute or scan figures, which here would
// describe this machine and not the controller.
func TestLogixServePageMakesNoScanClaims(t *testing.T) {
	host, port, _ := emulateSpec(t, moduleIOController())
	t.Setenv("NAUTILUS_TOKEN", "")
	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms")
	defer stopServers(t)
	res, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	page := strings.ToLower(string(b))
	if !strings.Contains(page, "logix gateway") || strings.Contains(page, "logic execute") || strings.Contains(page, "scan diagnostics") {
		t.Errorf("GET /: %d, gateway=%v, logic execute=%v", res.StatusCode, strings.Contains(page, "logix gateway"), strings.Contains(page, "logic execute"))
	}
}

// An upload only reads, so a project directory of a recorded Logix program
// (several tasks, target.logix.programs) still names the controller.
func TestLogixUploadReadsARecordedProject(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	proj := importOf(t, splitUpload(t))
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return strings.Replace(s, "    controller: Mini\n", "    controller: Mini\n    comm-path: 'AB_ETH-1\\192.0.2.10'\n", 1)
	})
	out := filepath.Join(t.TempDir(), "line.L5X")
	e, code := captureStderr(t, func() int {
		return runLogixUpload([]string{"--agent", url, "-o", out, proj})
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, e)
	}
	if got := f.uploadToNew["commPath"]; got != `AB_ETH-1\192.0.2.10` {
		t.Errorf("uploaded from %v", got)
	}
}

// --keep-acd brings the uploaded ACD back beside the L5X, whole, replacing
// an older one; the agent is still left empty.
func TestLogixUploadKeepACD(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	dir := t.TempDir()
	out := filepath.Join(dir, "line.L5X")
	if err := os.WriteFile(filepath.Join(dir, "line.ACD"), []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, code := captureStderr(t, func() int {
		return runLogixUpload([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "-o", out, "--keep-acd"})
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	acd, err := os.ReadFile(filepath.Join(dir, "line.ACD"))
	if err != nil || string(acd) != "UPLOADED-FROM-CONTROLLER" {
		t.Fatalf("ACD = %q (%v)", acd, err)
	}
	if d := f.deletes(); len(d) != 2 {
		t.Errorf("deleted %v on the agent, want the run's ACD and L5X", d)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 2 {
		t.Errorf("dir holds %d entries, want the L5X and the ACD only", len(ents))
	}
}

// Without the flag no ACD is written; with it and no -o, nothing is sent.
func TestLogixUploadKeepACDIsOptIn(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	dir := t.TempDir()
	out := filepath.Join(dir, "line.L5X")
	if _, code := captureStderr(t, func() int {
		return runLogixUpload([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "-o", out})
	}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "line.ACD")); err == nil {
		t.Error("an ACD was written without --keep-acd")
	}
	n := len(f.seen)
	if _, code := captureStderr(t, func() int {
		return runLogixUpload([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "--keep-acd"})
	}); code != 2 || len(f.seen) != n {
		t.Errorf("--keep-acd to stdout: exit %d, agent asked %v", code, f.seen[n:])
	}
}

// A fetch that fails after the L5X is written exits non-zero, says so,
// leaves no ACD (and no temp file), keeps an older ACD, and still cleans
// the agent.
func TestLogixUploadKeepACDFetchFails(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X
	f.failACDGet = true
	dir := t.TempDir()
	out := filepath.Join(dir, "line.L5X")
	if err := os.WriteFile(filepath.Join(dir, "line.ACD"), []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, code := captureStderr(t, func() int {
		return runLogixUpload([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "-o", out, "--keep-acd"})
	})
	if code != 1 || !strings.Contains(msg, "ACD was NOT kept") {
		t.Fatalf("exit %d, stderr %q", code, msg)
	}
	if raw, _ := os.ReadFile(out); string(raw) != uploadedL5X {
		t.Errorf("L5X = %q, want it written", raw)
	}
	if acd, _ := os.ReadFile(filepath.Join(dir, "line.ACD")); string(acd) != "OLD" {
		t.Errorf("older ACD = %q, want it untouched", acd)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 2 {
		t.Errorf("dir holds %d entries, want the L5X and the old ACD only", len(ents))
	}
	if d := f.deletes(); len(d) != 2 {
		t.Errorf("deleted %v on the agent, want both", d)
	}
}
