package alarm

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// FileJournal appends events as JSONL and rotates at a size cap, keeping
// one previous generation. Two files, not n, on purpose: this is the sink
// for a box with no database, where the point is that the last few days
// survive a restart — anything wanting real retention wants Postgres.
//
// Append only queues: it is called in the scan, under the engine's lock,
// and a disk that stops answering would hang both (#2098). A goroutine
// writes the rows as they come, so what a killed process loses is what it
// had queued and not yet written: nothing to speak of on a disk that
// works. Rows the disk refuses are kept and tried again; what no longer
// fits in the queue is dropped, counted (Health) and, once the file can be
// written again, said in it.
type FileJournal struct {
	path     string
	maxBytes int64
	wake     chan struct{} // rows to write; room for one
	stop     chan struct{} // closed by Close
	done     chan struct{} // closed when the writer has ended

	// The writer's own; no lock is held over a file operation.
	f     *os.File // nil after a failed rotation, until it is opened again
	size  int64
	torn  bool // the file does not end with a newline
	write func(*os.File, []byte) (int, error)

	mu      sync.Mutex
	q       []Event       // appended and not yet written, oldest first
	since   time.Time     // when the writer last got on, or had nothing to do
	slow    time.Time     // when the first of the slow writes began; zero after a quick one
	stalled time.Duration // fileStalled, but in tests
	written uint64        // rows that left q for the file
	moved   chan struct{} // closed, and made anew, as written grows
	err     error         // the last write's
	errAt   time.Time
	dropped uint64 // since the journal was opened
	lost    uint64 // of those, not yet said in the file
	lostAt  int64  // the first of them, epoch ms
	closed  bool
}

// DefaultFileBytes is the rotation threshold NewFile uses.
const DefaultFileBytes = 8 << 20 // 8 MiB

const (
	// fileQueue bounds the rows waiting for the disk; as pgjournal's.
	fileQueue = 4096
	// fileBatch is how many rows one write takes at most.
	fileBatch = 256
	// fileRetry is the pause after a write that failed.
	fileRetry = time.Second
	// fileQueryWait is how long a query waits for the rows before it to be
	// written.
	fileQueryWait = time.Second
	// fileStalled is how long a write takes before Health calls it failing.
	fileStalled = 5 * time.Second
	// fileCloseWait is how long Close waits for the queue: a stop must not
	// hang on the disk either.
	fileCloseWait = 2 * time.Second
)

// NewFile opens (creating it if needed) an append-only JSONL journal.
func NewFile(path string) (*FileJournal, error) { return NewFileSize(path, DefaultFileBytes) }

// NewFileSize is NewFile with an explicit rotation threshold; maxBytes <= 0
// uses DefaultFileBytes.
func NewFileSize(path string, maxBytes int64) (*FileJournal, error) {
	return newFile(path, maxBytes, (*os.File).Write)
}

func newFile(path string, maxBytes int64, write func(*os.File, []byte) (int, error)) (*FileJournal, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultFileBytes
	}
	j := &FileJournal{path: path, maxBytes: maxBytes, write: write, stalled: fileStalled,
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), moved: make(chan struct{})}
	if err := j.open(); err != nil {
		return nil, err
	}
	go j.run()
	return j, nil
}

// Append queues e. It never waits and never fails: a row that does not
// fit is dropped and counted (Health). After Close it does nothing.
func (j *FileJournal) Append(e Event) error {
	if mutAlarm("file_journal_inline") {
		_, err := j.writeRows([]Event{e})
		return err
	}
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return nil
	}
	if len(j.q) >= fileQueue {
		first := j.lost == 0
		if first {
			j.lostAt = e.TS
		}
		if !mutAlarm("file_journal_drops_unsaid") {
			j.dropped++
			j.lost++
		}
		j.mu.Unlock()
		if first {
			slog.Warn("alarm journal: its file cannot be written and the queue is full; new rows are lost", "path", j.path, "waiting", fileQueue)
		}
		return nil
	}
	j.pushLocked(e)
	j.mu.Unlock()
	select {
	case j.wake <- struct{}{}:
	default:
	}
	return nil
}

func (j *FileJournal) pushLocked(e Event) {
	if len(j.q) == 0 {
		j.since = time.Now()
	}
	j.q = append(j.q, e)
}

// JournalHealth is how a journal that writes behind the scan is doing.
type JournalHealth struct {
	Path string
	// Failing: a write failed and none has succeeded since, or one has
	// been in progress for 5 s, or the last one took that long; Since is
	// from when, Err the failure, nil for a write that is only slow.
	Failing bool
	Since   time.Time
	Err     error
	Waiting int    // rows queued
	Dropped uint64 // rows lost since the journal was opened
}

// Health says whether rows reach the file. It waits for no write.
func (j *FileJournal) Health() JournalHealth {
	j.mu.Lock()
	defer j.mu.Unlock()
	h := JournalHealth{Path: j.path, Err: j.err, Waiting: len(j.q), Dropped: j.dropped}
	switch {
	case j.err != nil:
		h.Failing, h.Since = true, j.errAt
	case !j.slow.IsZero():
		h.Failing, h.Since = true, j.slow
	case len(j.q) > 0 && time.Since(j.since) > j.stalled:
		h.Failing, h.Since = true, j.since
	}
	return h
}

// run writes the queue until Close, and then what is left of it, once.
func (j *FileJournal) run() {
	defer close(j.done)
	for {
		stopping := false
		select {
		case <-j.wake:
		case <-j.stop:
			stopping = true
		}
		for {
			more, err := j.writeSome()
			if err != nil && !stopping {
				select {
				case <-time.After(fileRetry):
					continue
				case <-j.stop:
					stopping = true
					continue // one last try
				}
			}
			if err != nil || !more {
				break
			}
		}
		if stopping {
			if j.f != nil {
				j.f.Close()
			}
			return
		}
	}
}

// writeSome writes the oldest rows waiting, and says whether more are.
func (j *FileJournal) writeSome() (more bool, err error) {
	j.mu.Lock()
	rows := append([]Event(nil), j.q[:min(len(j.q), fileBatch)]...)
	j.mu.Unlock()
	if len(rows) == 0 {
		return false, nil
	}
	began := time.Now()
	n, err := j.writeRows(rows)
	took := time.Since(began)

	j.mu.Lock()
	clear(j.q[:n])
	j.q = j.q[n:]
	if n > 0 {
		j.written += uint64(n)
		j.since = time.Now()
		close(j.moved)
		j.moved = make(chan struct{})
	}
	// A slow write's end is no recovery: the alarm raised on Health would
	// clear, and its own two rows, written as slowly, would raise it again,
	// for ever.
	if took <= j.stalled || mutAlarm("file_journal_slow_forgotten") {
		j.slow = time.Time{}
	} else if j.slow.IsZero() {
		j.slow = began
	}
	failed, again, lost := err != nil && j.err == nil, err == nil && j.err != nil, j.lost
	if failed {
		j.errAt = time.Now()
	}
	j.err = err
	if err == nil && j.lost > 0 {
		// Right behind the last row that fitted: where the gap is.
		j.pushLocked(Event{TS: j.lostAt, ID: SystemAlarmsID, Kind: "system", By: "system",
			Name: fmt.Sprintf("%d alarm journal rows are missing from here: the journal's file could not be written", j.lost)})
		j.lost = 0
	}
	more = len(j.q) > 0
	j.mu.Unlock()

	// Not under the lock: a log that is not read must not hold the scan.
	switch {
	case failed:
		slog.Warn("alarm journal: its file cannot be written; rows are kept in memory and tried again", "path", j.path, "err", err)
	case again:
		slog.Info("alarm journal: its file can be written again", "path", j.path, "lost", lost)
	}
	return more, err
}

// writeRows writes rows, rotating as they reach the size cap, and returns
// how many are in the file.
func (j *FileJournal) writeRows(rows []Event) (int, error) {
	done := 0
	for done < len(rows) {
		if j.f == nil {
			if err := j.open(); err != nil {
				return done, err
			}
		}
		// One write takes the rows up to the cap, and at least one.
		var buf []byte
		var ends []int // where each row's newline goes
		if j.torn {
			buf = append(buf, '\n') // ends the torn line, which readers skip
		}
		full := false
		for _, e := range rows[done:] {
			b, err := json.Marshal(e)
			if err != nil {
				b = nil // an empty line, which readers skip: never the end of the journal
			}
			if at := j.size + int64(len(buf)); at > 0 && at+int64(len(b))+1 > j.maxBytes {
				full = true
				break
			}
			buf = append(append(buf, b...), '\n')
			ends = append(ends, len(buf)-1)
		}
		if len(ends) > 0 {
			n, err := j.write(j.f, buf)
			j.size += int64(n)
			if n > 0 {
				j.torn = buf[n-1] != '\n'
			}
			for _, end := range ends {
				if end <= n { // all but its newline is enough: torn adds that
					done++
				}
			}
			if err != nil {
				return done, err
			}
		}
		if full {
			if err := j.rotate(); err != nil {
				return done, err
			}
		}
	}
	return done, nil
}

func (j *FileJournal) open() error {
	f, err := os.OpenFile(j.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	j.f, j.size, j.torn = f, st.Size(), false
	if j.size > 0 {
		// A process that died mid-write left half a line: the next row must
		// not be joined to it.
		if r, err := os.Open(j.path); err == nil {
			var last [1]byte
			if _, err := r.ReadAt(last[:], j.size-1); err == nil {
				j.torn = last[0] != '\n'
			}
			r.Close()
		}
	}
	return nil
}

// rotate moves the current file aside to <path>.1, replacing any previous
// generation, and starts a fresh one.
func (j *FileJournal) rotate() error {
	err := j.f.Close()
	j.f = nil // opened again by the next write, whatever fails here
	if err != nil {
		return err
	}
	if err := os.Rename(j.path, j.path+".1"); err != nil {
		return err
	}
	return j.open()
}

// errJournalBehind is Query's while the disk does not answer.
var errJournalBehind = errors.New("alarm: the journal's file is not being written: its newest rows are only in memory")

// Flush waits until every row appended so far is written, for a second at
// most; it returns why they are not. While writes fail it does not wait.
func (j *FileJournal) Flush() error { return j.flush(fileQueryWait) }

func (j *FileJournal) flush(wait time.Duration) error {
	j.mu.Lock()
	upTo := j.written + uint64(len(j.q)) // rows leave the queue in order
	j.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		j.mu.Lock()
		done, moved, err, late := j.written >= upTo, j.moved, j.err, time.Since(j.since) > wait
		j.mu.Unlock()
		switch {
		case done:
			return nil
		case err != nil:
			return err
		case late:
			return errJournalBehind
		}
		select {
		case <-moved:
		case <-t.C:
			return errJournalBehind
		}
	}
}

// Query reads the rotated generation and then the live one, so results
// span a rotation rather than silently losing everything before it. It
// answers every row appended before it; while the disk does not answer it
// fails instead, and MultiJournal asks the ring.
func (j *FileJournal) Query(from, to time.Time, f Filter) ([]Event, error) {
	var waiting []Event
	if !mutAlarm("file_journal_query_behind") {
		if err := j.flush(fileQueryWait); errors.Is(err, errJournalBehind) {
			return nil, err
		} else if err != nil {
			// A full disk still reads: its rows, and those that wait.
			j.mu.Lock()
			waiting = append(waiting, j.q...)
			j.mu.Unlock()
		}
	}
	var events []Event
	for _, p := range []string{j.path + ".1", j.path} {
		got, err := readJSONL(p)
		if err != nil {
			return nil, err
		}
		events = append(events, got...)
	}
	return selectEvents(append(events, waiting...), from, to, f), nil
}

// Close writes what is queued and closes the file. It waits for the disk
// for two seconds at most, and then says how many rows are lost.
func (j *FileJournal) Close() error {
	j.mu.Lock()
	if !j.closed {
		j.closed = true
		close(j.stop)
	}
	j.mu.Unlock()
	t := time.NewTimer(fileCloseWait)
	defer t.Stop()
	select {
	case <-j.done:
	case <-t.C:
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.q) == 0 {
		return nil
	}
	err := j.err
	if err == nil {
		err = errJournalBehind
	}
	return fmt.Errorf("alarm journal: %d rows not written at the stop: %w", len(j.q), err)
}
