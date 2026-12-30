package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/oplog"
)

// stopRig is a runProject in this process, stopped with a SIGTERM as a
// service manager would.
type stopRig struct {
	t                   *testing.T
	api, state, journal string
	exit                chan int
}

// newStopRig prepares the state directory with a users file for names, and
// the environment.
func newStopRig(t *testing.T, env map[string]string, names ...string) *stopRig {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("SIGTERM")
	}
	cheapHashes(t)
	prevLog := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevLog) })
	// Caught here too, so one that arrives when naut run no longer listens
	// never ends the test binary.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(sigs) })
	r := &stopRig{t: t, api: freeAddr(t), state: t.TempDir(), journal: filepath.Join(t.TempDir(), "audit"), exit: make(chan int, 1)}
	os.Chmod(r.state, 0o700)
	f := users.New()
	for _, n := range names {
		if err := f.Add(n, "password-"+n); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Save(filepath.Join(r.state, users.FileName), "opsadmin"); err != nil {
		t.Fatal(err)
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	t.Setenv("STATE_DIRECTORY", r.state)
	t.Setenv("NAUTILUS_ADDR", r.api)
	t.Setenv("NAUTILUS_TOKEN", "api-secret")
	return r
}

// start runs the project until its tag API answers.
func (r *stopRig) start(files fstest.MapFS) {
	r.t.Helper()
	go func() { r.exit <- runProject(files, "nautilus.yaml", "", "") }()
	pairWait(r.t, "the tag API", 30*time.Second, func() bool {
		select {
		case c := <-r.exit:
			r.t.Fatalf("naut run exited %d before serving", c)
		default:
		}
		resp, err := http.Get("http://" + r.api + "/api/state")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return true
	})
}

// stop sends the SIGTERM, waits for the exit and returns the journal's
// entries, "action target".
func (r *stopRig) stop() []string {
	r.t.Helper()
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		r.t.Fatal(err)
	}
	if err := self.Signal(syscall.SIGTERM); err != nil {
		r.t.Fatal(err)
	}
	select {
	case c := <-r.exit:
		if c != 0 {
			r.t.Errorf("naut run exited %d", c)
		}
	case <-time.After(30 * time.Second):
		r.t.Fatal("the stop hangs")
	}
	var got []string
	if err := audit.Scan(r.journal, time.Time{}, func(e audit.Entry) bool {
		got = append(got, e.Action+" "+e.Target)
		return true
	}); err != nil {
		r.t.Fatal(err)
	}
	return got
}

// post posts body with the session cookie ("" for none), wants code and
// returns the response.
func (r *stopRig) post(path, cookie, body string, code int) (string, *http.Response) {
	r.t.Helper()
	req, err := http.NewRequest("POST", "http://"+r.api+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+r.api)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != code {
		r.t.Fatalf("POST %s: %d %s, want %d", path, resp.StatusCode, b, code)
	}
	return string(b), resp
}

// A controller on its own that stops with a checkout force standing lets it
// go after the last scan: that end is in the journal too.
func TestAStopJournalsTheCheckoutForceItLetsGo(t *testing.T) {
	r := newStopRig(t, nil, "akhan")
	r.start(fstest.MapFS{
		"nautilus.yaml": &fstest.MapFile{Data: []byte(`name: ckstop
tasks:
  - program: main.st
    scan: 20ms
tags:
  - { name: Out, role: output, init: 0.0 }
  - { name: OutHigh, role: state, init: false }
alarms:
  defs:
    - { id: HiOut, tag: OutHigh, equipment: P-1 }
auth:
  users:
    akhan: [engineer]
checkout: {}
audit:
  path: ` + r.journal + "\n")},
		"main.st":       &fstest.MapFile{Data: []byte("PROGRAM Main\nVAR_EXTERNAL Out : REAL; END_VAR\nOut := 1.0;\nEND_PROGRAM\n")},
		"checkout.yaml": &fstest.MapFile{Data: []byte("title: T\npoints:\n  - {id: OUT, tag: Out, kind: AO, method: force, equipment: P-1}\n")},
	})
	_, resp := r.post("/api/signin", "", `{"name":"akhan","password":"password-akhan"}`, http.StatusOK)
	var cookies []string
	for _, c := range resp.Cookies() {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	cookie := strings.Join(cookies, "; ")
	body, _ := r.post("/api/checkout/runs", cookie, `{"rehearsal":true}`, http.StatusCreated)
	var run struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &run); err != nil || run.ID == "" {
		t.Fatalf("the run: %v %s", err, body)
	}
	r.post("/api/alarms/out-of-service", cookie, `{"equipment":"P-1","seconds":600,"reason":"I/O checkout"}`, http.StatusOK)
	r.post("/api/checkout/runs/"+run.ID+"/force", cookie, `{"point":"OUT","value":5.5,"seconds":60,"confirm":"OUT"}`, http.StatusCreated)
	if got := r.stop(); !slices.Contains(got, "checkout.force-end Out") {
		t.Errorf("the journal holds %q, not the end of the force the stop let go", got)
	}
}

// A pair's log applies live role changes until pair.Close, the last thing
// a stop does to the pair: one that lands as it closes is still journalled,
// through naut run's own teardown, and the stop does not hang on it.
func TestAPairsStopJournalsAChangeAppliedAsItCloses(t *testing.T) {
	if got := stopAPairThatApplies(t, false); !slices.Contains(got, "auth.grants-applied user:jsmith") {
		t.Errorf("the journal holds %q, not the change applied as the pair closed", got)
	}
}

// The same change reaches the live grants file when the journal could not
// be opened.
func TestAPairsStopSavesTheLiveGrantsWithoutAJournal(t *testing.T) { stopAPairThatApplies(t, true) }

// stopAPairThatApplies stops a pair's controller that applies a live role
// change as it closes, checks that the change is in the live grants file as
// naut run returns, and returns the journal's entries.
func stopAPairThatApplies(t *testing.T, noJournal bool) []string {
	t.Helper()
	r := newStopRig(t, pairGoodEnv(t), "jsmith")
	if noJournal {
		// a directory under a file cannot be made
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r.journal = filepath.Join(file, "audit")
	}
	a, b, w := freeAddr(t), freeAddr(t), freeAddr(t)
	files := pairProject(a, b, w)
	files["nautilus.yaml"] = &fstest.MapFile{Data: append(files["nautilus.yaml"].Data,
		[]byte("auth:\n  users:\n    jsmith: [operator]\naudit:\n  path: "+r.journal+"\n")...)}
	closing := 0
	testPairClosing = func(m *pairMember) {
		closing++
		// The file's save waits on the users lock, as behind a naut users
		// command: the stop waits for it.
		held, unheld := make(chan struct{}), make(chan error, 1)
		go func() {
			unheld <- users.UpdatePins(users.PinsPath(filepath.Join(r.state, users.FileName)), "", func(*users.Pins) error {
				close(held)
				time.Sleep(time.Second)
				return errors.New("nothing to change")
			})
		}()
		select {
		case <-held:
		case err := <-unheld:
			t.Errorf("the users lock was not taken: %v", err)
		}
		done, err := m.grants.Apply(oplog.Entry{Seq: 1, Term: 1, Kind: oplog.KindGrants, By: "token",
			Origin: "http://" + b, Value: []byte(`{"v":1,"name":"jsmith","by":"token"}`)})
		if !done || err != nil {
			t.Errorf("the change did not apply: %v, %v", done, err)
		}
	}
	t.Cleanup(func() { testPairClosing = nil })
	r.start(files)
	if noJournal {
		r.journal = t.TempDir() // none to read
	}
	got := r.stop()
	if closing != 1 {
		t.Fatalf("the pair closed %d times", closing)
	}
	// its file, written apart from the apply, is there as naut run returns
	if f, err := users.LoadLiveGrants(users.LiveGrantsPath(filepath.Join(r.state, users.FileName))); err != nil {
		t.Error(err)
	} else if _, ok := f.Users["jsmith"]; !ok {
		t.Error("the stop left the live grants file without the change")
	}
	return got
}
