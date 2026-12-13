package main

// More `naut logix` verbs, each against the fake agent or a public fixture:
// what the CLI itself promises, with the agent's half faked.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// LGX-003: --scope '*' brings program-scope tags in beside the
// controller-scope ones; the default leaves them out.
func TestLogixImportScopeStarTakesProgramTags(t *testing.T) {
	read := func(args ...string) string {
		dir := t.TempDir()
		if code := runLogixImport(append([]string{"--out", dir}, append(args, varietyL5X)...)); code != 0 {
			t.Fatalf("import %v exited %d", args, code)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "tags", "logix.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	all := read("--scope", "*")
	for _, want := range []string{"name: MainProgram_Scratch", "name: StartPB"} {
		if !strings.Contains(all, want) {
			t.Errorf("--scope '*' tag file is missing %q:\n%s", want, all)
		}
	}
	if def := read(); strings.Contains(def, "MainProgram_Scratch") {
		t.Errorf("the default scope took a program tag, so the flag proves nothing:\n%s", def)
	}
}

// LGX-021: drift compares what the controller holds with the repo file and
// exits 1 on a mismatch, 0 on a match: a CI gate.
func TestLogixDriftExitsOneOnAMismatch(t *testing.T) {
	repo := filepath.Join("..", "..", "lang", "l5x", "testdata", "demoline.L5X")
	same, err := os.ReadFile(repo)
	if err != nil {
		t.Fatal(err)
	}
	// The same project with one setpoint changed (85.0 -> 80.0).
	changed, err := os.ReadFile(filepath.Join("..", "..", "lang", "l5x", "testdata", "demoline.v80.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, controller string
		code             int
		says             string
	}{
		{"controller matches the repo", string(same), 0, "no drift"},
		{"controller differs from the repo", string(changed), 1, "DRIFT"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X = c.controller
			var code int
			out := captureStdout(t, func() int {
				code = runLogixDrift([]string{"--agent", url, "--comm-path", `AB_ETH-1\10.0.0.5\Backplane\0`, repo})
				return code
			})
			if code != c.code || !strings.Contains(out, c.says) {
				t.Errorf("drift exit %d, want %d, saying %q:\n%s", code, c.code, c.says, out)
			}
			// What it compared is what it uploaded from that controller.
			if got, _ := f.uploadToNew["commPath"].(string); got != `AB_ETH-1\10.0.0.5\Backplane\0` {
				t.Errorf("uploaded from %q (body %v)", got, f.uploadToNew)
			}
		})
	}
}

// linxFixture is the committed FT Linx configuration as the agent sends it:
// read as text (UTF-16 with a BOM on disk), sent as a JSON string. It saves
// an emulator (product 288, serial 1612697999) at 10.0.0.5 with the
// controller DemoLine in slot 0.
func linxFixture(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "logix", "logixd", "testdata", "RSLinxNG.xml"))
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, 0, len(raw)/2)
	for i := 2; i+1 < len(raw); i += 2 {
		u = append(u, uint16(raw[i])|uint16(raw[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

// listIdentityReply is a device's whole ListIdentity reply (vendor 1, a
// controller).
func listIdentityReply(product uint16, serial uint32, name string) []byte {
	le := binary.LittleEndian
	item := le.AppendUint16(nil, 1)
	item = append(item, make([]byte, 16)...)
	item = le.AppendUint16(item, 1)
	item = le.AppendUint16(item, 14)
	item = le.AppendUint16(item, product)
	item = append(item, 38, 11)
	item = le.AppendUint16(item, 0)
	item = le.AppendUint32(item, serial)
	item = append(item, byte(len(name)))
	item = append(append(item, name...), 3)
	body := le.AppendUint16(nil, 1)
	body = le.AppendUint16(body, 0x000C)
	body = le.AppendUint16(body, uint16(len(item)))
	body = append(body, item...)
	h := make([]byte, 24)
	le.PutUint16(h, 0x0063)
	le.PutUint16(h[2:], uint16(len(body)))
	return append(h, body...)
}

// LGX-022: browse lists the controllers in the FT Linx configuration the
// agent hands back (path, controller name, catalog number) and checks each
// with one ListIdentity to the address in the path, through the agent. It
// scans nothing: the only address it asks is the one FT Linx saved.
func TestLogixBrowseListsWhatFTLinxDiscovered(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.linxXML = linxFixture(t)
	f.identity = map[string][]byte{"10.0.0.5": listIdentityReply(288, 1612697999, "Emulate 5580 Controller")}
	var asked []string
	f.hook = func(r *http.Request) {
		if r.URL.Path == "/v1/list-identity" {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			asked = append(asked, string(raw))
		}
	}

	var code int
	out := captureStdout(t, func() int { code = runLogixBrowse([]string{"--agent", url}); return code })
	if code != 0 {
		t.Fatalf("browse exit %d:\n%s", code, out)
	}
	line := lineStarting(out, `AB_ETH-1\10.0.0.5\Backplane\0`)
	for _, want := range []string{" live ", "DemoLine", "(9310-WED300ENT)", "FT Linx", "agent: reads only"} {
		if !strings.Contains(line, want) {
			t.Errorf("want %q on the path's line:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "as FactoryTalk Linx saved them") || !strings.Contains(out, "not the controller in a slot") {
		t.Errorf("output does not say what the check proves:\n%s", out)
	}
	want := []string{"GET /v1/health", "GET /v1/linx-config", "POST /v1/list-identity"}
	if strings.Join(f.seen, ",") != strings.Join(want, ",") {
		t.Errorf("browse asked the agent for %v, want %v", f.seen, want)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], `"10.0.0.5"`) {
		t.Errorf("list-identity bodies = %q, want the saved address once", asked)
	}
}

// A device chooses its own product name. One carrying a newline and a
// terminal escape must not forge a row or reach the terminal raw.
func TestLogixBrowseShowsADevicesNameSafely(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.linxXML = linxFixture(t)
	f.identity = map[string][]byte{"10.0.0.5": listIdentityReply(260, 7, "X\nAB_ETH-1\\9.9.9.9  live\x1b[2J")}
	var code int
	out := captureStdout(t, func() int { code = runLogixBrowse([]string{"--agent", url}); return code })
	if code != 0 {
		t.Fatalf("browse exit %d:\n%s", code, out)
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Errorf("an escape from the device reached the output: %q", out)
	}
	if lineStarting(out, `AB_ETH-1\9.9.9.9`) != "" {
		t.Errorf("the device's name forged a row:\n%s", out)
	}
}

func lineStarting(out, prefix string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// LGX-035: a path FT Linx saved is marked STALE when a different device
// answers at its address now, and a chassis-less path from the agent's
// allowlist (which FT Linx never lists) is a row of its own.
func TestLogixBrowseMarksAStaleSavedPath(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.linxXML = linxFixture(t)
	f.commAllow = []string{`AB_ETH-1\10.0.0.5`}
	f.identity = map[string][]byte{"10.0.0.5": listIdentityReply(260, 1612690000, "Emulate 5380 Controller")}

	var code int
	out := captureStdout(t, func() int { code = runLogixBrowse([]string{"--agent", url}); return code })
	if code != 0 {
		t.Fatalf("browse exit %d:\n%s", code, out)
	}
	direct := lineStarting(out, `AB_ETH-1\10.0.0.5 `)
	if !strings.Contains(direct, " live ") || !strings.Contains(direct, "allowlist; agent: reads + writes") {
		t.Errorf("allowlist path line = %q:\n%s", direct, out)
	}
	old := lineStarting(out, `AB_ETH-1\10.0.0.5\Backplane\0`)
	if !strings.Contains(old, "STALE") || !strings.Contains(old, "DemoLine") || !strings.Contains(old, "agent refuses this path") {
		t.Errorf("FT Linx path line = %q:\n%s", old, out)
	}
	if !strings.Contains(out, "serial 1612697999 at 10.0.0.5; Emulate 5380 Controller, serial 1612690000 answers there now") {
		t.Errorf("the STALE row does not say what was saved and what answers:\n%s", out)
	}

	f.seen = nil
	out = captureStdout(t, func() int { code = runLogixBrowse([]string{"--agent", url, "--json"}); return code })
	var b logixd.Browsed
	if err := json.Unmarshal([]byte(out), &b); err != nil || code != 0 {
		t.Fatalf("--json: exit %d, %v:\n%s", code, err, out)
	}
	if len(b.Rows) != 2 || b.Rows[1].Status != logixd.StatusStale || b.Rows[1].Answer == nil || b.Rows[1].Saved == nil ||
		b.Rows[0].Access != logixd.AccessReadWrite || b.Rows[1].Access != logixd.AccessRefused {
		t.Errorf("--json rows = %+v", b.Rows)
	}
}

// LGX-018: a wrong token is answered the way logixd answers it (HTTP 401,
// {"error":"unauthorized"}), and the CLI says so in the words the Logix
// guide quotes, naming the agent and where the token comes from.
func TestLogixAgentReportsAWrongToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized"})
	}))
	defer srv.Close()
	out, code := captureStderr(t, func() int { return runLogixAgent([]string{"--agent", srv.URL, "--token", "wrong"}) })
	if code == 0 {
		t.Error("a refused token should be an error")
	}
	want := "logixd: unauthorized: " + srv.URL + " refused the token; check --token-file (or NAUTILUS_LOGIXD_TOKEN) against " +
		`%ProgramData%\logixd\logixd.token on the agent's machine`
	if !strings.Contains(out, want) {
		t.Errorf("stderr missing %q:\n%s", want, out)
	}
}

// LGA-032: `naut logix mode` reads the controller's mode, and with --yes
// changes it, through a project uploaded from that controller.
func TestLogixModeReadsAndChangesTheMode(t *testing.T) {
	const path = `AB_ETH-1\10.0.0.5\Backplane\0`
	t.Run("read", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Program"
		var code int
		out := captureStdout(t, func() int {
			code = runLogixMode([]string{"--agent", url, "--comm-path", path})
			return code
		})
		if code != 0 || !strings.Contains(out, path+" is Program") {
			t.Errorf("mode read exit %d:\n%s", code, out)
		}
		if got, _ := f.uploadToNew["commPath"].(string); got != path {
			t.Errorf("uploaded from %q, want the controller named", got)
		}
		for _, s := range f.seen {
			if strings.HasPrefix(s, "POST") && strings.HasSuffix(s, "/mode") {
				t.Errorf("a read changed the mode: %v", f.seen)
			}
		}
	})
	t.Run("change", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		var code int
		out := captureStdout(t, func() int {
			code = runLogixMode([]string{"--agent", url, "--comm-path", path, "--project", writesProject(t, path, "allowed", ""), "--yes", "program"})
			return code
		})
		if code != 0 || !strings.Contains(out, path+": Run → Program") {
			t.Errorf("mode change exit %d:\n%s", code, out)
		}
		if f.mode != "Program" {
			t.Errorf("controller mode = %q, want Program", f.mode)
		}
	})
}
