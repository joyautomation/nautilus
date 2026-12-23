//go:build unix

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/server"
)

// The alarm journal's disk stops answering (here a full pipe, whose writes
// block as a dead disk's do): the scans go on, an alarm is raised and
// paged, the API answers with it, and the journal's own alarm and card say
// what is wrong. Once the disk answers the rows are written and that ends.
// The mutant file_journal_inline turns it red.
func TestAlarmsGoOnWhileTheJournalsDiskHangs(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // journal.path is relative to the project
	fifo := filepath.Join(dir, "alarms.jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	pipe, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0) // non-blocking, for the deadline below
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	if err := pipe.SetWriteDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for full := []byte(strings.Repeat("\n", 512)); ; {
		if _, err := pipe.Write(full); err != nil {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal(err)
			}
			break
		}
	}

	files := hungProject("")
	files["nautilus.yaml"].Data = append(files["nautilus.yaml"].Data, "  journal: { sink: file, path: alarms.jsonl }\n"...)
	h := &scanHang{hung: make(chan struct{}), gate: make(chan struct{})}
	rt, alarms := hungRig(t, files, h)
	web := httptest.NewServer(server.New(rt, server.Options{Alarms: alarms.Engine, AlarmJournal: alarms.FileJournal().Health}).Handler())
	defer web.Close()
	card := func() (d server.DriverStatus) {
		t.Helper()
		var st server.Frame
		res, err := (&http.Client{Timeout: 3 * time.Second}).Get(web.URL + "/api/state")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		for _, c := range st.Drivers {
			if c.Kind == "alarms" {
				d = c
			}
		}
		return d
	}

	if err := rt.Tags().WriteGlobal("Hot", ir.BoolVal(true)); err != nil {
		t.Fatal(err)
	}
	// From here on a query is answered by the ring (before, it would read the
	// pipe, which has no end).
	pairWait(t, "a row that waits for the disk", 10*time.Second, func() bool { return alarms.FileJournal().Health().Waiting > 0 })
	pairWait(t, "Hot's page", 10*time.Second, func() bool { return len(levels(t, alarms, "Hot")) == 1 })
	n := rt.Stats().Count
	pairWait(t, "the scans to go on", 5*time.Second, func() bool { return rt.Stats().Count > n+10 })
	active := func() bool { r, _ := alarms.Engine.Lookup(project.JournalAlarmID); return r.Cond }
	pairWait(t, "the journal's alarm", 15*time.Second, active)
	if d := card(); d.State != "error" || d.LastError == "" || d.SinceMs == 0 {
		t.Errorf("the journal's card: %+v", d)
	}
	if s := rt.StuckScans(0); s != nil {
		t.Errorf("stuck: %+v", s)
	}

	hot := make(chan struct{})
	go func() { // the disk answers again
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			var e alarm.Event
			if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID == "Hot" && e.Kind == alarm.KindActive {
				close(hot)
			}
		}
	}()
	select {
	case <-hot:
	case <-time.After(10 * time.Second):
		t.Error("the row that waited was not written")
	}
	pairWait(t, "the journal's alarm to end", 10*time.Second, func() bool { return !active() })
	if d := card(); d.Kind != "" {
		t.Errorf("a card with nothing to say: %+v", d)
	}
}
