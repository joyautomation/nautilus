package alarm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testDisk is the journal's file on a disk that can hang, refuse, or take
// only part of a write.
type testDisk struct {
	hang atomic.Pointer[chan struct{}]
	fail atomic.Bool
	part atomic.Int64 // with fail: the bytes that still go in
	slow atomic.Int64 // how long each write takes, ns
}

func (d *testDisk) write(f *os.File, b []byte) (int, error) {
	if c := d.hang.Load(); c != nil {
		<-*c
	}
	time.Sleep(time.Duration(d.slow.Load()))
	if d.fail.Load() {
		n, _ := f.Write(b[:min(int(d.part.Swap(0)), len(b))])
		return n, errors.New("no space left on device")
	}
	return f.Write(b)
}

// stop hangs the disk until the function it returns is called.
func (d *testDisk) stop() func() {
	c := make(chan struct{})
	d.hang.Store(&c)
	return func() {
		if d.hang.CompareAndSwap(&c, nil) {
			close(c)
		}
	}
}

func diskJournal(t *testing.T) (*FileJournal, *testDisk, string) {
	t.Helper()
	d := &testDisk{}
	path := filepath.Join(t.TempDir(), "alarms.jsonl")
	j, err := newFile(path, 0, d.write)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j, d, path
}

func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// A disk that hangs costs the scan nothing: rows queue, then drop, counted.
// Once it answers the file has every row that fitted, in order, and says
// how many it lacks. The mutants file_journal_inline and
// file_journal_drops_unsaid turn it red.
func TestFileJournalAppendNeverWaitsForTheDisk(t *testing.T) {
	j, d, path := diskJournal(t)
	resume := d.stop()
	defer resume()
	const over = 10
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range fileQueue + over {
			if err := j.Append(ev(int64(i), fmt.Sprint("A", i), KindActive)); err != nil {
				t.Errorf("append %d: %v", i, err)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Append waits for the disk")
	}
	if h := j.Health(); h.Waiting != fileQueue || h.Dropped != over {
		t.Errorf("health %+v, want %d waiting and %d dropped", h, fileQueue, over)
	}
	j.mu.Lock()
	j.since = time.Now().Add(-fileStalled - time.Second) // the write has taken that long
	j.mu.Unlock()
	if h := j.Health(); !h.Failing || h.Err != nil {
		t.Errorf("a write that does not end: %+v, want failing", h)
	}

	resume()
	soon(t, "the queue to be written", func() bool { h := j.Health(); return h.Waiting == 0 && !h.Failing })
	got, err := ReadFileJournal(path)
	if err != nil || len(got) != fileQueue+1 {
		t.Fatalf("%d rows in the file, %v; want %d and one that says what is missing", len(got), err, fileQueue)
	}
	for i, e := range got[:fileQueue] {
		if e.ID != fmt.Sprint("A", i) {
			t.Fatalf("row %d is %s: out of order", i, e.ID)
		}
	}
	if last := got[fileQueue]; last.Kind != "system" || last.TS != fileQueue || !strings.HasPrefix(last.Name, fmt.Sprintf("%d alarm journal rows are missing", over)) {
		t.Errorf("the gap's row: %+v", last)
	}
}

// On a disk whose every write is too slow the journal's alarm raises once
// and stays, although its own rows are written in the end; a quick write
// clears it. The mutant file_journal_slow_forgotten turns it red.
func TestFileJournalSlowWritesRaiseOnce(t *testing.T) {
	j, d, _ := diskJournal(t)
	const stalled = 100 * time.Millisecond
	j.mu.Lock()
	j.stalled = stalled
	j.mu.Unlock()
	d.slow.Store(int64(5 * stalled / 2))

	// The engine's part: each change of the alarm is a row of its own.
	raised, cleared, up := 0, 0, false
	scan := func() {
		if f := j.Health().Failing; f != up {
			if up = f; up {
				raised++
				j.Append(ev(2, "journal", KindActive))
			} else {
				cleared++
				j.Append(ev(3, "journal", KindRTN))
			}
		}
		time.Sleep(time.Millisecond)
	}
	j.Append(ev(1, "plant", KindActive))
	for end := time.Now().Add(20 * stalled); time.Now().Before(end); {
		scan()
	}
	if raised != 1 || cleared != 0 {
		t.Errorf("raised %d times and cleared %d times, want raised once and still up", raised, cleared)
	}
	if h := j.Health(); h.Waiting != 0 || h.Err != nil {
		t.Errorf("%+v, want every row written", h)
	}

	d.slow.Store(0)
	soon(t, "a quick write to clear it", func() bool {
		j.Append(ev(4, "plant", KindActive))
		scan()
		return !up
	})
}

// A query answers the rows appended before it; while the disk hangs it
// fails soon, for the ring to answer, and while the disk is full it adds
// the rows that wait. The mutant file_journal_query_behind turns it red.
func TestFileJournalQueryAnswersWhatIsQueued(t *testing.T) {
	j, d, _ := diskJournal(t)
	ring := NewRing(100)
	m := NewMulti(ring, j)
	ids := func(what, want string) {
		t.Helper()
		got, err := m.Query(time.Time{}, time.Time{}, Filter{})
		var s []string
		for _, e := range got {
			s = append(s, e.ID)
		}
		if strings.Join(s, " ") != want || err != nil {
			t.Errorf("%s: %v, %v; want %s", what, s, err, want)
		}
	}
	resume := d.stop()
	m.Append(ev(1, "A", KindActive))
	time.AfterFunc(100*time.Millisecond, resume)
	if got, err := j.Query(time.Time{}, time.Time{}, Filter{}); len(got) != 1 || err != nil {
		t.Errorf("a slow write: %v, %v; want the row", got, err)
	}

	resume = d.stop()
	m.Append(ev(2, "B", KindActive))
	began := time.Now()
	if _, err := j.Query(time.Time{}, time.Time{}, Filter{}); !errors.Is(err, errJournalBehind) || time.Since(began) > 3*time.Second {
		t.Errorf("a disk that hangs: %v after %v", err, time.Since(began))
	}
	ids("a disk that hangs", "B A")
	resume()
	soon(t, "the row to be written", func() bool { return j.Flush() == nil })

	d.fail.Store(true)
	m.Append(ev(3, "C", KindActive))
	soon(t, "the write to fail", func() bool { return j.Health().Err != nil })
	if h := j.Health(); !h.Failing || h.Dropped != 0 || h.Waiting != 1 {
		t.Errorf("a full disk: %+v", h)
	}
	if got, err := j.Query(time.Time{}, time.Time{}, Filter{}); len(got) != 3 || err != nil {
		t.Errorf("a full disk: %d rows, %v; want the file's two and the one that waits", len(got), err)
	}
}

// A write that failed part of the way goes on behind the last whole row:
// none is lost, none is there twice. So does a journal whose process died
// in the middle of a row.
func TestFileJournalGoesOnAfterAPartialWrite(t *testing.T) {
	j, d, path := diskJournal(t)
	resume := d.stop()
	j.Append(ev(1, "A", KindActive)) // the write in progress takes this one, and the next the others
	soon(t, "the writer", func() bool { return len(j.wake) == 0 })
	j.Append(ev(2, "B", KindActive))
	j.Append(ev(3, "C", KindActive))
	d.part.Store(150) // a row is 60 to 140 bytes
	d.fail.Store(true)
	resume()
	soon(t, "the write to fail", func() bool { return j.Health().Err != nil })
	d.fail.Store(false)
	soon(t, "the retry", func() bool { return j.Health().Waiting == 0 })
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		got, err := ReadFileJournal(path)
		s := ""
		for _, e := range got {
			s += e.ID
		}
		if s != want || err != nil {
			b, _ := os.ReadFile(path)
			t.Fatalf("rows %q, %v; want %q in\n%s", s, err, want, b)
		}
	}
	check("ABC")

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"ts":4,"id":"torn`)
	f.Close()
	j2, err := NewFile(path)
	if err != nil {
		t.Fatal(err)
	}
	j2.Append(ev(5, "D", KindActive))
	if err := j2.Close(); err != nil {
		t.Fatal(err)
	}
	check("ABCD")
}

// Close writes what is queued; on a disk that hangs it gives up, and says
// what is lost. An append after it is no crash.
func TestFileJournalCloseIsBounded(t *testing.T) {
	j, d, path := diskJournal(t)
	for i := range 1000 {
		j.Append(ev(int64(i), "A", KindActive))
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j.Append(ev(1, "late", KindActive))
	if got, _ := ReadFileJournal(path); len(got) != 1000 {
		t.Errorf("%d rows after Close, want 1000", len(got))
	}

	j, d, _ = diskJournal(t)
	defer d.stop()()
	j.Append(ev(1, "A", KindActive))
	began := time.Now()
	err := j.Close()
	if err == nil || !strings.Contains(err.Error(), "1 rows not written") || time.Since(began) > fileCloseWait+2*time.Second {
		t.Errorf("Close on a hung disk: %v after %v", err, time.Since(began))
	}
}
