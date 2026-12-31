package runtime

import (
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A pair's hot takeover (#710 S2b, design §4.2): the new leader goes on
// from its standby's copy of the old leader's state (Shadow) instead of
// resetting every frame. The pair's takeover flush hands the runtime one
// candidate (Shadow.Take, SetTakeoverFlush); the takeover installs it, or
// goes cold exactly as before and says why (LastTakeover).
//
// Hot only when ALL of these hold:
//   - an image exists, its every task's frame and its tags applied;
//   - the image is of this build (the pair checks, HotImage.Cold);
//   - its oldest task's frame was at most MaxAge old at the election
//     (hot-max-age; 0 = never);
//   - the flush ended in time, and kept the image in the retain file or
//     found this controller's own store unreadable (ErrRetainUnreadable);
//   - after the retain load (which may swap in a carried online edit),
//     every task this controller runs has the image's layout and source.
//
// All tasks hot or none: tags the tasks share make a mix unsafe.
//
// Experimental, like Image.

// HotImage is a candidate for a hot takeover: one image as a standby's
// shadow held it (Shadow.Take). Experimental, like Image.
type HotImage struct {
	Term, Seq uint64
	// Build is the image's Image.Build.
	Build string
	// Age is how old the image was when the takeover took it, on this
	// controller's clock: the time since it arrived.
	Age time.Duration
	// SinceElection is how long before that this controller's gate opened:
	// the takeover is loaded at the first scan slot after it, up to the
	// fastest task's period later. MaxAge is judged at the election (Age
	// less this): nothing scanned or took a write since, so nothing the
	// image lacks happened since. The pair sets it (#2093).
	SinceElection time.Duration
	// MaxAge is the oldest image that goes hot (redundancy.hot-max-age);
	// 0 means never hot. The pair sets it.
	MaxAge time.Duration
	// Retain is the image's retain section (retain.State as JSON): the
	// takeover loads it in memory when this controller's own retain store
	// cannot be read (#710 S2 Q3). The pair sets it.
	Retain []byte
	// Cold, when set, says why this image cannot go hot.
	Cold string
	// SourceDiffers is the image's ShadowReport.SourceDiffers: the pair
	// names them in the reason of a takeover the voters already made cold.
	SourceDiffers []string

	// holding: the leader's takeover hold held at the image, holdAge for
	// how long (on the leader's clock, when it took the image).
	holding bool
	holdAge time.Duration

	arrived time.Time // on the runtime's clock, monotonic in production
	refMs   int64     // the latest leader time in the image (Shadow.refMs)
	tasks   map[string]hotTask
	tags    *shadowTags
}

// electionAge is how old the image was when this controller was elected.
func (h *HotImage) electionAge() time.Duration { return max(h.Age-h.SinceElection, 0) }

// frameLag is how much older than the image its oldest task's frame is, on
// the leader's clock: an image taken during a scan holds the frame of the
// scan before (imagekeep.go).
func (h *HotImage) frameLag() time.Duration {
	lag := int64(0)
	for _, t := range h.tasks {
		lag = max(lag, h.refMs-t.nowMs)
	}
	if h.refMs == 0 || mutRuntime("hot_resent_frame_fresh") {
		return 0
	}
	return time.Duration(lag) * time.Millisecond
}

// hotTask is one task's frame in a candidate, by value.
type hotTask struct {
	layout string
	source string
	nowMs  int64
	leaves []ir.Leaf
}

// TakeoverReport is what a pair's takeover did (LastTakeover).
// Experimental, like Image.
type TakeoverReport struct {
	Term uint64
	At   time.Time
	// Hot: the takeover went on from the image. Otherwise Reason says
	// why it was cold, and Image whether there was an image at all (a
	// plain first start has none, and is no fault).
	Hot    bool
	Reason string
	Image  bool
	// ImageAge is the image's age at the election, -1 without one.
	// hot-max-age judges it plus how much older the image's oldest frame
	// is (frameLag). OldestFrameAge is, on a hot takeover, how old
	// the oldest task's frame was at the install, on the leader's clock
	// carried over (the tasks copy their frames one after another, and an
	// image taken during a scan holds the frame of the scan before).
	ImageAge       time.Duration
	OldestFrameAge time.Duration
	// RetainFromImage: this controller's own retain store could not be
	// read, so its retained values are the image's, held only in memory
	// until a save succeeds (RetainOnlyInMemory).
	RetainFromImage bool
	// RetainFromSelf: this controller took over again after its own
	// leadership with its retain file holding its own last save, written
	// by nothing since, so its retained values are its own memory's, not
	// the file's older copy (#1801): only in memory until the saver's next
	// write (RetainOnlyInMemory).
	RetainFromSelf bool
	// InstancesReset names, on a hot takeover, each global block instance
	// the image held no copy of (it gained a caller while the image was
	// taken), and what it went back to: its declaration, or its retained
	// value. An operator who sees a count go to 0 has the reason (#1661).
	InstancesReset []string
	// ElectedAt is when this controller's gate first saw the lease for
	// this takeover (it was elected), zero when it did not wait at an edge
	// (a start without a coordinator). Between it and LedAt the edge waited
	// (Waits): the flush of the newest state and the I/O restore's read
	// (Prepare), the drivers' live inputs (Inputs), and the operator-intent
	// log's catch-up beyond that (Log). Time.Now clocks, as LedAt.
	ElectedAt time.Time
	Waits     TakeoverWaits
	// LedAt is when the takeover was done, everything this controller
	// does before its first scan as leader included (frames installed or
	// reset, global instances, retained values, the hold): the moment it
	// leads. On this process's clock (time.Now), so a pair can measure
	// from when it last heard from the old leader.
	LedAt time.Time
	// NoHandBack is, on a cold takeover whose own retain store could not
	// be read, why the lead was not handed to the peer (#710 S2c-3), ""
	// when the hand-back was not asked.
	NoHandBack string
}

// LastTakeover is the report of this runtime's last takeover with a
// takeover flush registered (a pair's); the zero report before one.
func (r *Runtime) LastTakeover() TakeoverReport {
	r.strm.reportMu.Lock()
	defer r.strm.reportMu.Unlock()
	return r.strm.report
}

// SetTakeoverReport registers f, called (on its own goroutine) with each
// takeover's report once the takeover is done: the pair journals it.
// Call it before Run.
func (r *Runtime) SetTakeoverReport(f func(TakeoverReport)) {
	if f == nil {
		r.strm.onTakeover.Store(nil)
		return
	}
	r.strm.onTakeover.Store(&f)
}

// RetainOnlyInMemory reports whether this controller's retained values
// are held only in memory: its takeover went hot over a retain store it
// could not read (RetainFromImage), or went on from its own memory
// (RetainFromSelf, #1801), and no save has succeeded since. A power cycle
// now loses them.
func (r *Runtime) RetainOnlyInMemory() bool { return r.strm.memOnly.Load() }

// reportTakeover notes the report hotTakeover left, stamped LedAt: the
// last thing takeover() does. Under leadMu.
func (r *Runtime) reportTakeover() {
	rep := r.strm.pending
	r.strm.pending = nil
	if rep == nil {
		return
	}
	rep.LedAt = time.Now()
	if mutRuntime("takeover_led_at_start") {
		rep.LedAt = rep.At
	}
	rep.ElectedAt, rep.Waits = r.edge.report(rep.LedAt)
	r.noteTakeover(*rep)
}

// noteTakeover records a pair's takeover report and hands it to the hook.
func (r *Runtime) noteTakeover(rep TakeoverReport) {
	r.strm.reportMu.Lock()
	r.strm.report = rep
	r.strm.reportMu.Unlock()
	if f := r.strm.onTakeover.Load(); f != nil {
		go (*f)(rep)
	}
}
