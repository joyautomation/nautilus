package logixd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// uploadAgent is a fake agent for UploadL5X: it keeps a work directory,
// so a test can see what an upload left behind.
type uploadAgent struct {
	mu    sync.Mutex
	files map[string][]byte
	seen  []string
	// failConvert makes the convert fail after the upload wrote its ACD.
	failConvert bool
	// onConvert, when set, runs as the convert starts; the convert then
	// waits for its caller to go away and answers nothing.
	onConvert func()
}

func (a *uploadAgent) start(t *testing.T) *Client {
	t.Helper()
	a.files = map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.seen = append(a.seen, r.Method+" "+r.URL.Path)
		a.mu.Unlock()
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		ok := func(data any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data,
				"events": []Event{{Kind: "status", Message: r.URL.Path + " done"}}})
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		switch {
		case r.URL.Path == "/v1/upload-to-new":
			a.files[body["output"].(string)] = []byte("ACD")
			ok(map[string]any{})
		case r.URL.Path == "/v1/convert":
			if a.onConvert != nil {
				a.mu.Unlock()
				a.onConvert()
				<-r.Context().Done()
				a.mu.Lock()
				return
			}
			if a.failConvert {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false,
					"error": map[string]any{"kind": "sdk", "message": "convert failed"}})
				return
			}
			a.files[body["output"].(string)] = []byte("<RSLogix5000Content/>")
			ok(map[string]any{})
		case strings.HasPrefix(r.URL.Path, "/v1/files/"):
			name := strings.TrimPrefix(r.URL.Path, "/v1/files/")
			switch r.Method {
			case http.MethodGet:
				b, found := a.files[name]
				if !found {
					w.WriteHeader(http.StatusNotFound)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false,
						"error": map[string]any{"kind": "not_found", "message": name}})
					return
				}
				_, _ = w.Write(b)
			case http.MethodDelete:
				delete(a.files, name)
				ok(map[string]any{"deleted": name})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "tok")
}

func (a *uploadAgent) left() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for k := range a.files {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// UploadL5X is upload, convert, fetch, and then nothing left on the
// agent: a view that refreshes after every edit would otherwise leave
// two files of about 4 MB on the agent's disk each time.
func TestUploadL5XFetchesAndCleansUp(t *testing.T) {
	a := &uploadAgent{}
	c := a.start(t)
	raw, evs, err := c.UploadL5X(context.Background(), `AB_ETH-1\192.0.2.10`, "run-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "<RSLogix5000Content/>" {
		t.Errorf("got %q", raw)
	}
	if len(evs) != 2 {
		t.Errorf("events = %v, want the upload's and the convert's", evs)
	}
	want := []string{"POST /v1/upload-to-new", "POST /v1/convert", "GET /v1/files/run-1/controller.L5X"}
	if got := a.seen[:3]; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v first", a.seen, want)
	}
	if left := a.left(); len(left) != 0 {
		t.Errorf("left on the agent: %v", left)
	}
}

// A failed convert still leaves nothing behind: the ACD the upload wrote
// is deleted too.
func TestUploadL5XCleansUpAfterAFailure(t *testing.T) {
	a := &uploadAgent{failConvert: true}
	c := a.start(t)
	_, _, err := c.UploadL5X(context.Background(), `AB_ETH-1\192.0.2.10`, "run-2", false)
	if err == nil || !strings.Contains(err.Error(), "convert failed") {
		t.Fatalf("err = %v, want the convert's", err)
	}
	if left := a.left(); len(left) != 0 {
		t.Errorf("left on the agent: %v", left)
	}
}

// A request that goes away mid-upload (a stopping serve) still cleans up:
// the deletes run on their own time.
func TestUploadL5XCleansUpPastACancelledContext(t *testing.T) {
	a := &uploadAgent{}
	ctx, cancel := context.WithCancel(context.Background())
	a.onConvert = cancel
	c := a.start(t)
	if _, _, err := c.UploadL5X(ctx, `AB_ETH-1\192.0.2.10`, "run-3", false); err == nil {
		t.Fatal("a cancelled upload reported success")
	}
	if left := a.left(); len(left) != 0 {
		t.Errorf("left on the agent: %v", left)
	}
}

// UploadL5XKeepACD streams the ACD to a file whole and still leaves
// nothing on the agent; a destination that cannot be written reports an
// *ACDKeepError beside the L5X, and leaves no temp file.
func TestUploadL5XKeepACD(t *testing.T) {
	a := &uploadAgent{}
	c := a.start(t)
	dst := filepath.Join(t.TempDir(), "x.ACD")
	raw, _, err := c.UploadL5XKeepACD(context.Background(), `AB_ETH-1\192.0.2.10`, "run-4", false, dst, nil)
	if err != nil || string(raw) != "<RSLogix5000Content/>" {
		t.Fatalf("raw %q err %v", raw, err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("ACD mode %v (%v), want 0644 like the L5X", fi.Mode().Perm(), err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "ACD" {
		t.Errorf("ACD = %q", got)
	}
	if left := a.left(); len(left) != 0 {
		t.Errorf("left on the agent: %v", left)
	}

	bad := filepath.Join(t.TempDir(), "missing-dir", "x.ACD")
	raw, _, err = c.UploadL5XKeepACD(context.Background(), `AB_ETH-1\192.0.2.10`, "run-5", false, bad, nil)
	var ke *ACDKeepError
	if !errors.As(err, &ke) || string(raw) != "<RSLogix5000Content/>" {
		t.Fatalf("raw %q err %v, want the L5X and an ACDKeepError", raw, err)
	}
	if left := a.left(); len(left) != 0 {
		t.Errorf("left on the agent after a failed keep: %v", left)
	}
}

// A failed L5X write puts no ACD in place: the ACD is renamed only after
// the L5X is stored.
func TestUploadL5XKeepACDWaitsForTheL5X(t *testing.T) {
	a := &uploadAgent{}
	c := a.start(t)
	dir := t.TempDir()
	dst := filepath.Join(dir, "x.ACD")
	boom := errors.New("disk full")
	_, _, err := c.UploadL5XKeepACD(context.Background(), `AB_ETH-1\192.0.2.10`, "run-6", false, dst,
		func([]byte) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the L5X write's", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("left %d entries beside a failed L5X write", len(ents))
	}
}
