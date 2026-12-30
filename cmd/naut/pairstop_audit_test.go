package main

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/oplog"
)

// A pair's log applies live role changes until pair.Close, the last thing
// a stop does to the pair: one that lands as it closes is still journalled,
// through naut run's own teardown, and the stop does not hang on it.
func TestAPairsStopJournalsAChangeAppliedAsItCloses(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("SIGTERM")
	}
	cheapHashes(t)
	prevLog := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevLog) })
	// naut run stops on SIGTERM; caught here too, so one that arrives when
	// naut run no longer listens never ends the test binary.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(sigs) })

	free := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return ln.Addr().String()
	}
	a, b, w, api := free(), free(), free(), free()
	state, journal := t.TempDir(), filepath.Join(t.TempDir(), "audit")
	os.Chmod(state, 0o700)
	f := users.New()
	if err := f.Add("jsmith", "password-jsmith"); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(filepath.Join(state, users.FileName), "opsadmin"); err != nil {
		t.Fatal(err)
	}
	env := pairGoodEnv(t)
	env["STATE_DIRECTORY"], env["NAUTILUS_ADDR"], env["NAUTILUS_TOKEN"] = state, api, "api-secret"
	for k, v := range env {
		t.Setenv(k, v)
	}
	files := pairProject(a, b, w)
	files["nautilus.yaml"] = &fstest.MapFile{Data: append(files["nautilus.yaml"].Data,
		[]byte(fmt.Sprintf("auth:\n  users:\n    jsmith: [operator]\naudit:\n  path: %s\n", journal))...)}

	closing := 0
	testPairClosing = func(m *pairMember) {
		closing++
		done, err := m.grants.Apply(oplog.Entry{Seq: 1, Term: 1, Kind: oplog.KindGrants, By: "token",
			Origin: "http://" + b, Value: []byte(`{"v":1,"name":"jsmith","by":"token"}`)})
		if !done || err != nil {
			t.Errorf("the change did not apply: %v, %v", done, err)
		}
	}
	t.Cleanup(func() { testPairClosing = nil })

	exit := make(chan int, 1)
	go func() { exit <- runProject(files, "nautilus.yaml", "", "") }()
	pairWait(t, "the tag API", 30*time.Second, func() bool {
		select {
		case c := <-exit:
			t.Fatalf("naut run exited %d before serving", c)
		default:
		}
		resp, err := http.Get("http://" + api + "/api/state")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return true
	})
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-exit:
		if c != 0 {
			t.Errorf("naut run exited %d", c)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the stop hangs on a change applied as the pair closes")
	}
	// its file is written apart from the apply: before the directory goes
	pairWait(t, "the live grants file", 5*time.Second, func() bool {
		_, err := os.Stat(users.LiveGrantsPath(filepath.Join(state, users.FileName)))
		return err == nil
	})
	if closing != 1 {
		t.Fatalf("the pair closed %d times", closing)
	}
	var got []string
	if err := audit.Scan(journal, time.Time{}, func(e audit.Entry) bool {
		got = append(got, e.Action+" "+e.Target)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "auth.grants-applied user:jsmith") {
		t.Errorf("the journal holds %q, not the change applied as the pair closed", got)
	}
}
