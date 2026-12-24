package runtime

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Image is one copy of this controller's state for a redundant pair's
// standby (the state stream, #710 S1, design §4.1): what a hot takeover
// would continue from.
//
//   - Retain is the retain section: retain.State as JSON, the same state
//     this controller's retain saver writes (RetainImage). The standby
//     persists the part a pair carries (retain.Carry) to its own store,
//     by name, whatever its build.
//   - Tasks are the program frames, one per task (the main program
//     first): every variable, function-block internals (timers, counters,
//     edges), SFC steps (an SFC lowers to ST, so its steps are frame
//     slots), flattened by ir.FlattenInto. A standby applies one only to a
//     program of the same Layout.
//
// Each task's frame is copied between two of that task's own scans: at the
// end of one, or, for a task that scans seldom, while it waits for its next
// (CopyIdleTasks). So the frames of two tasks are not of one instant, as
// their scans never are.
//
// Experimental: Image, TaskImage, Shadow and the functions that make and
// read them serve the pair's state stream while redundancy is
// experimental, and are not part of the stable API (CONTRIBUTING.md, "Go
// API") until it is not.
type Image struct {
	// Term is the leadership the image belongs to; a standby applies an
	// image only of the term its own voter knows the leader holds.
	Term uint64
	// Seq is the image's number in this process's stream: it only grows
	// (an online edit resets a program's scan count, never this), so
	// (Term, Seq) orders the images of one leadership.
	Seq uint64
	// Build names the leader's nautilus build, for the status and for S2.
	Build  string
	Retain []byte
	Tasks  []TaskImage
	// Format is the wire format the image was decoded from (DecodeImage),
	// or is to be encoded in (EncodeImageFormat): 1 carries no tags and no
	// sources, so a standby never takes over hot on it (#710 S2).
	Format byte
	// TagsLayout is the leader's carried tags' ir.TagsLayout: a standby
	// applies the tag sections only when its own is the same.
	TagsLayout string
	// Tags are the carried tags no program writes (an operator's, a
	// client's), copied from the store when the image is taken, at the
	// store's time base TagsNowMs. The tags a program writes are in its
	// task's TaskImage.Tags, copied at the end of its scan with its frame.
	TagsNowMs int64
	Tags      TagValues
	// Holding says the leader's takeover hold held when the image was
	// taken, HoldAge for how long (#710 (b2)): a hot takeover from it
	// inherits the hold, age and all. Format 3 on.
	Holding bool
	HoldAge time.Duration
	// EdgeSession is the leader's edge node session as its standby must
	// know it (#798): the bdSeq of its Sparkplug session plus one, 0 when
	// it has none. A standby that takes over starts its own session with
	// another bdSeq, so a late will of this one is never taken for its
	// death. Set by the stream, not by the runtime. Format 4 on.
	EdgeSession uint64
	// retained are the retained tags' values as the store held them when
	// the image was taken, by name: ImageRetain's. Not on the wire.
	retained map[string]ir.Value
}

// TaskImage is one task's program frame. Experimental, like Image.
type TaskImage struct {
	Task string
	// Layout is ir.Program.Layout of the program the frame belongs to.
	Layout string
	// NowMs is the time base the program's timers counted from at the copy
	// (Tags.NowMs: the leader's wall clock in milliseconds). A timer's
	// internals are absolute on that base, so a takeover that continues
	// them rebases them by the image's age (S2).
	NowMs int64
	// Scans is how many scans the program had completed before the one the
	// copy ends: for reading only (an online edit resets it), never for
	// ordering, which is Image.Seq's.
	Scans  uint64
	Leaves []ir.Leaf
	// Source is the hash of the program source the task ran at the copy
	// (Program.Hash's form): the layout leaves bodies out, and a hot
	// takeover needs the same running source too (#710 S2).
	Source string
	// Tags are the carried tags this task's program writes, as the store
	// held them right after the scan the frame was copied at.
	Tags TagValues
	// prog is the program the frame is of, frame a frame of frameOf that
	// ImageRetain reads its VAR RETAIN locals through. Not on the wire.
	prog, frameOf *ir.Program
	frame         *ir.Frame
}

// frameCopy is one copy of a program's frame and of the carried tags it
// writes.
type frameCopy struct {
	leaves []ir.Leaf
	prog   *ir.Program
	nowMs  int64
	scans  uint64
	src    string    // the program's source at the copy (hashed by the stream)
	tags   TagValues // the carried tags the program writes, after its commit
	idx    []int     // their places in the carried set
	run    uint64    // Program.runs at the copy: the scan it followed
	gen    uint64    // imageCap.gen at the copy
	// live: the kept copy went into an image with the store's tags, writes
	// made after the copy included. It can then never go out with the tags
	// copied with it: that would take those writes back (takeTags).
	live bool
}

// imageCap is one program's frame copy: requested by the stream, taken by
// the scan at its end (captureLocked, a copy of values and nothing else) or
// by the stream while the task waits for its next scan (CopyIdleTasks),
// collected by the stream (takeImage). The stream keeps the last copy it
// collected (kept, imagekeep.go) and copies it into its Image, so the two
// buffers ping-pong and after the first copies neither side allocates.
type imageCap struct {
	want atomic.Bool
	// reqStamp is the stamp the next copy carries (imageStamp), stored
	// before want, so a scan that sees want sees a stamp at least as new.
	reqStamp atomic.Uint64

	// keep says a stream runs: the end of a long scan is copied unasked.
	keep atomic.Bool
	// midway asks the scan in progress for a copy at its end, however short
	// it is: an image has it in the middle (KeepImagesMoving). It is not a
	// round's request, so taking that image leaves it standing.
	midway atomic.Bool

	mu    sync.Mutex
	ready bool
	stamp uint64    // the request the copy served (imageStamp)
	order uint64    // when the copy was made, among all copies (imageCopyOrder)
	next  frameCopy // the copy, once ready
	gen   uint64    // copies of an earlier gen are of a frame that is gone (dropCopies)

	// The stream's, under the runtime's imgMu: the last copy it collected.
	kept frameCopy
	// layout and source cache layoutOf.Layout() and the source's hash:
	// hashed once per compile, by the stream, never by the scan.
	layoutOf *ir.Program
	sourceOf string
	layout   string
	source   string
}

// imageStamp names one request: the round (RequestImage starts one) and
// the phase within it, 0 for the first copies and 1 for the re-copy of the
// faster tasks. A copy carries the stamp of the request it served, so an
// image takes only copies made for its own request, never one left over
// from a round whose image was not taken.
func imageStamp(round uint64, phase int) uint64 { return round<<1 | uint64(phase) }

// imageCopyOrder numbers the copies in the order they are made, across
// programs, so TakeImage can tell which task's copy came last. Only a scan
// that copies touches it.
var imageCopyOrder atomic.Uint64

// stampCurrent reports whether a copy of stamp is the one wanted.
func stampCurrent(stamp, want uint64) bool {
	if mutRuntime("copy_from_older_round") {
		// An older round's copy of the same phase passes.
		return stamp&1 == want&1 && stamp>>1 <= want>>1
	}
	return stamp == want
}

// captureLocked copies the frame the stream asked for. The caller holds
// p.mu and no scan is halfway: Run, at the end of one, or copyIdle, between
// two.
func (p *Program) captureLocked(tags *Tags) {
	if mutRuntime("image_copy_in_scan_encodes") {
		_ = p.prog.Layout() // the hash inside the scan, which guard (a) forbids
	}
	c := &p.img
	// Clear the request before reading its stamp: a request that comes in
	// meanwhile sets want again and the next scan serves it, and one that
	// came before is the stamp this copy carries.
	c.want.Store(false)
	c.midway.Store(false)
	c.mu.Lock()
	c.stamp, c.order = c.reqStamp.Load(), imageCopyOrder.Add(1)
	n := &c.next
	n.leaves = ir.FlattenInto(n.leaves, p.frame)
	n.prog, n.nowMs, n.scans, n.src, c.ready = p.prog, tags.NowMs(), p.scans, p.source, true
	n.run, n.gen, n.idx, n.live = p.runs.Load(), c.gen, p.carryIdx, false
	// The tags the program writes, as its commit just left them: one
	// instant with the frame, so a latch in the frame and the state tag it
	// set never come from two different scans.
	n.tags.reset()
	if p.carry != nil && !mutRuntime("image_tags_at_take") {
		tags.mu.RLock()
		tags.copyTagsLocked(p.carry, p.carryIdx, &n.tags)
		tags.mu.RUnlock()
	}
	c.mu.Unlock()
}

// moveKeptLocked makes the waiting copy the kept one. The caller holds the
// runtime's imgMu, which guards kept, and c.mu.
func (c *imageCap) moveKeptLocked() {
	c.next, c.kept = c.kept, c.next
	c.ready = false
}

// requestImage asks for a copy at the end of the next scan, stamped so.
func (p *Program) requestImage(stamp uint64) {
	p.img.keep.Store(!mutRuntime("long_scan_end_not_kept"))
	p.img.reqStamp.Store(stamp)
	p.img.want.Store(true)
}

// copyIdle makes the copy the stream asked for now, between two scans, if
// the request still stands and the program has scanned since its state last
// started over. A program in a scan is left alone: that scan makes the
// copy at its end, and nothing here ever waits for it. leads is asked with
// p.mu held.
func (p *Program) copyIdle(tags *Tags, leads func() bool) bool {
	if !p.img.want.Load() {
		return false
	}
	if mutRuntime("idle_copy_waits_for_the_scan") {
		p.mu.Lock()
		defer p.mu.Unlock()
	} else if p.mu.TryLock() {
		defer p.mu.Unlock()
	} else if !mutRuntime("idle_copy_mid_scan") {
		return false
	}
	if !p.img.want.Load() || !leads() {
		return false
	}
	// Before its first scan a frame holds initial values, no state yet: a
	// takeover from it would go on without a FIRST_SCAN() ever TRUE.
	if !p.ran && !mutRuntime("idle_copy_before_first_scan") {
		return false
	}
	p.captureLocked(tags)
	return true
}

// imageReady reports whether a copy of this stamp waits to be taken, and
// when it was made (imageCopyOrder).
func (p *Program) imageReady(stamp uint64) (order uint64, ok bool) {
	p.img.mu.Lock()
	defer p.img.mu.Unlock()
	return p.img.order, p.img.ready && stampCurrent(p.img.stamp, stamp)
}

// takeImage makes the waiting copy the kept one and copies it into dst.
// False when there is none. The caller holds imgMu.
func (p *Program) takeImage(task string, dst *TaskImage, stamp uint64) bool {
	c := &p.img
	c.mu.Lock()
	if !c.ready || !stampCurrent(c.stamp, stamp) {
		c.mu.Unlock()
		return false
	}
	c.moveKeptLocked()
	c.mu.Unlock()
	p.fillKept(task, dst)
	dst.Tags.copyFrom(&c.kept.tags)
	return true
}

// fillKept copies the kept frame into dst, all but its tags. No scan waits
// for it: only the stream touches kept. The caller holds imgMu.
func (p *Program) fillKept(task string, dst *TaskImage) {
	c := &p.img
	k := &c.kept
	if c.layoutOf != k.prog || c.sourceOf != k.src {
		c.layoutOf, c.layout = k.prog, k.prog.Layout()
		c.sourceOf, c.source = k.src, sourceHash(k.src)
	}
	dst.Task, dst.Layout, dst.NowMs, dst.Scans, dst.Source, dst.prog = task, c.layout, k.nowMs, k.scans, c.source, k.prog
	if mutRuntime("image_source_unhashed") {
		dst.Source = ""
	}
	dst.Leaves = append(dst.Leaves[:0], k.leaves...)
}

// namedPrograms is every task's program, the main one first, as an Image
// lists them.
func (r *Runtime) namedPrograms() []namedProgram {
	out := make([]namedProgram, 0, 1+len(r.tasks))
	out = append(out, namedProgram{MainTaskName, r.prog})
	for _, tr := range r.tasks {
		out = append(out, namedProgram{tr.name, tr.prog})
	}
	return out
}

// imageSeqs numbers the images TakeImage makes (Image.Seq).
type imageSeqs = atomic.Uint64

type namedProgram struct {
	name string
	prog *Program
}

// CopyIdleTasks makes the copies still asked for (RequestImage) of the
// tasks that scan less often than every slower and are between two scans
// now, and returns how many it made. Without it an image waits for the
// slowest task's next scan: with a period of seconds, longer than a standby
// waits for a stream (#2093).
//
// It copies only while this runtime leads in term, its takeover done: a
// step-down that ends the term, or a takeover still loading, leaves frames
// and tags that are no leadership's state (after a gate that shut and may
// open again in the same term they are still that term's, but this runtime
// cannot tell the two apart). That is as this runtime knows it: a caller that
// sends the copies also asks the elector, as a term lost and won again between
// two scans is not seen here until the next. A copy holds the task's own lock, for about 4 ns a
// variable, so a scan that comes due meanwhile starts that much later; a
// task at or under slower never pays that. Experimental, like Image.
func (r *Runtime) CopyIdleTasks(term uint64, slower time.Duration) int {
	leads := func() bool {
		t, lead := r.LeadingTerm()
		return lead && t == term || mutRuntime("idle_copy_not_leading")
	}
	n := 0
	copyOne := func(p *Program, period time.Duration) {
		if (period > slower || mutRuntime("idle_copy_of_fast_tasks")) && p.copyIdle(r.tags, leads) {
			n++
		}
	}
	copyOne(r.prog, r.scan)
	for _, tr := range r.tasks {
		copyOne(tr.prog, tr.scan)
	}
	return n
}

// RequestImage starts a round: it asks every task's program to copy its
// frame at the end of its next scan (or before it: CopyIdleTasks). The copy is values only
// (ir.FlattenInto into a buffer it reuses); the hashing and encoding happen
// in TakeImage and EncodeImage, on the caller's goroutine.
//
// A new round supersedes the last: a copy made for an earlier round, whose
// image was never taken, is not taken into this one.
func (r *Runtime) RequestImage() {
	r.imgMu.Lock()
	defer r.imgMu.Unlock()
	r.requestImageLocked()
}

func (r *Runtime) requestImageLocked() {
	r.imgRound++
	r.imgPhase = 0
	r.imgAsked = time.Now()
	r.imgMid = append(r.imgMid[:0], make([]bool, 1+len(r.tasks))...)
	st := imageStamp(r.imgRound, 0)
	r.imgStamps = r.imgStamps[:0]
	for range r.imgMid {
		r.imgStamps = append(r.imgStamps, st)
	}
	r.prog.requestImage(st)
	for _, tr := range r.tasks {
		tr.prog.requestImage(st)
	}
}

// imageStampOf is the stamp of the copy the round wants of task i: the one
// it was last asked with. A task that was in the middle of its scan when the
// others were asked again was not, so the copy at that scan's end is of the
// round's first request, and is taken. The caller holds imgMu.
func (r *Runtime) imageStampOf(i int) uint64 {
	if mutRuntime("mid_scan_stamp_by_phase") && r.imgPhase == 1 && !r.imgMid[i] {
		return imageStamp(r.imgRound, 1)
	}
	return r.imgStamps[i]
}

// TakeImage moves the frame copies into img once every task has made one
// for the current round, and reports whether it did. It fills Tasks, Seq
// and the tags; Term, Build and Retain (ImageRetain) are the caller's. A
// caller that keeps one Image allocates nothing for the frames after the
// first rounds. Callers loop on it until it is true.
//
// With more than one task, the first complete set of copies is not taken:
// a fast task copied right after the request and has run on until the
// slowest task's copy, up to that task's period. TakeImage asks every task
// but the one that copied last to copy again, and takes the image when they
// have. Each task's state is then at most one of its own scan periods older
// than the image, and the re-copies are all from after the slowest copy. A
// runtime with one task does no second round.
//
// A task in the middle of a long scan goes in with its kept copy
// (KeepImagesMoving, imagekeep.go) and counts as the slowest.
func (r *Runtime) TakeImage(img *Image) bool {
	r.imgMu.Lock()
	defer r.imgMu.Unlock()
	if r.imgRound == 0 || r.imgPhase > 1 {
		return false // not asked for, or already taken
	}
	progs := r.namedPrograms()
	var last uint64
	slowest, mids := -1, 0
	for i, np := range progs {
		order, ok := np.prog.imageReady(r.imageStampOf(i))
		if ok {
			r.imgMid[i] = false // the scan ended: its own copy goes in
		}
		switch {
		case r.imgMid[i] && !np.prog.keptStands():
			r.imgMid[i] = false // its frame was reset meanwhile
			return false
		case r.imgMid[i]:
			mids++
		case !ok:
			return false
		case order >= last:
			last, slowest = order, i
		}
	}
	if mids > 0 {
		slowest = -1 // the tasks still in a scan are the slowest
	}
	if r.imgPhase == 0 && len(progs) > 1 && mids < len(progs) && !mutRuntime("copy_first_scan_only") {
		// Every task has copied, the slowest last: ask the others again.
		r.imgPhase, r.imgAsked = 1, time.Now()
		st := imageStamp(r.imgRound, 1)
		for i, np := range progs {
			if i != slowest && !r.imgMid[i] {
				r.imgStamps[i] = st
				np.prog.requestImage(st)
			}
		}
		return false
	}
	if cap(img.Tasks) < len(progs) {
		img.Tasks = append(img.Tasks[:cap(img.Tasks)], make([]TaskImage, len(progs)-cap(img.Tasks))...)
	}
	img.Tasks = img.Tasks[:len(progs)]
	if !r.takeTags(img, progs) {
		return false // a scan ended just now: its own copy is waited for
	}
	for i, np := range progs {
		if r.imgMid[i] {
			np.prog.fillKept(np.name, &img.Tasks[i])
			continue
		}
		if !np.prog.takeImage(np.name, &img.Tasks[i], r.imageStampOf(i)) {
			// A swap replaced a program's copy between the check and the
			// take: the tasks taken so far are spent, so start a new round
			// rather than mix two rounds in one image.
			r.requestImageLocked()
			return false
		}
	}
	// The round is done: nothing is still asked for.
	for _, np := range progs {
		np.prog.img.want.Store(false)
	}
	r.imgPhase = 2
	img.Seq = r.imageSeq.Add(1)
	if mutRuntime("image_seq_from_scans") {
		img.Seq = img.Tasks[0].Scans
	}
	return true
}

// takeTags fills the image's tag sections that are not a scan's: the
// carried tags no program writes, from the store now, those of each task the
// round takes in the middle of its scan (imgMid), and the retained tags'
// values, all under one store lock. False when such a task's kept copy may not
// go in: its scan has just ended, or its next one runs already and an image
// had this copy with the store's tags. The round then waits for the task's
// own copy. The caller holds imgMu; progs is nil for an
// image not of a round (ImageNow). (Under the mutation image_tags_at_take,
// every task's tags too, from the store now rather than at its scan's end.)
func (r *Runtime) takeTags(img *Image, progs []namedProgram) bool {
	img.Format, img.TagsLayout, img.TagsNowMs = imageFormat, "", 0
	img.Tags.reset()
	age := r.holdAge()
	img.Holding, img.HoldAge = age >= 0, max(age, 0)
	rest := r.restIdx()
	if r.carried != nil {
		img.TagsLayout = r.carried.layout()
	}
	var idxs [][]int // read before the store's lock: a scan takes p.mu, then it
	if mutRuntime("image_tags_at_take") {
		for _, np := range progs {
			np.prog.mu.Lock()
			idxs = append(idxs, np.prog.carryIdx)
			np.prog.mu.Unlock()
		}
	}
	r.tags.mu.RLock()
	defer r.tags.mu.RUnlock()
	for i, np := range progs {
		if !r.imgMid[i] {
			continue
		}
		k, dst := &np.prog.img.kept, &img.Tasks[i].Tags
		running, current := np.prog.midScan()
		if !running && !mutRuntime("kept_frame_with_later_tags") {
			return false
		}
		if mutRuntime("kept_frame_with_later_tags") {
			current = true
		}
		if !current && k.live && !mutRuntime("mid_scan_image_goes_back") {
			r.imgMid[i] = false
			return false
		}
		if r.carried == nil || !current || mutRuntime("mid_scan_tags_not_refreshed") {
			dst.copyFrom(&k.tags)
			continue
		}
		// Set even if the image is not taken after all: that costs at most
		// a wait for the end of a scan.
		k.live = true
		dst.reset()
		r.tags.copyTagsLocked(r.carried, k.idx, dst)
	}
	r.copyRetainedLocked(img)
	if r.carried == nil {
		return true
	}
	img.TagsNowMs = r.tags.NowMs()
	r.tags.copyTagsLocked(r.carried, rest, &img.Tags)
	for i, idx := range idxs {
		img.Tasks[i].Tags.reset()
		r.tags.copyTagsLocked(r.carried, idx, &img.Tasks[i].Tags)
	}
	return true
}

// RetainImage is the state this controller's saver writes, as JSON, read
// live: it waits for each program's scan. The stream uses ImageRetain.
func (r *Runtime) RetainImage() ([]byte, error) {
	return json.Marshal(r.retainState())
}

// ImageNow is an Image of every task's frame as it stands, copied without
// a scan, with the retain section: what naut check sizes a pair's state
// stream by. Term and Seq are zero. Not for a running runtime's stream,
// whose copies are asked for (RequestImage, CopyIdleTasks, TakeImage),
// except a switchover's final image, taken once the scans have stopped
// (FinalImage, switch.go).
func (r *Runtime) ImageNow() (*Image, error) {
	img := &Image{}
	// All of a group of edits or none of it (installMu). Not held over
	// RetainImage below, which takes it itself: a read lock taken twice
	// waits on a group swap queued between.
	r.installMu.RLock()
	for _, np := range r.namedPrograms() {
		p := np.prog
		p.mu.Lock()
		ti := TaskImage{Task: np.name, Leaves: ir.FlattenInto(nil, p.frame), Scans: p.scans, Source: sourceHash(p.source), NowMs: r.tags.NowMs()}
		prog, idx := p.prog, p.carryIdx
		p.mu.Unlock()
		ti.Layout = prog.Layout()
		if r.carried != nil {
			r.tags.mu.RLock()
			r.tags.copyTagsLocked(r.carried, idx, &ti.Tags)
			r.tags.mu.RUnlock()
		}
		img.Tasks = append(img.Tasks, ti)
	}
	r.installMu.RUnlock()
	r.takeTags(img, nil)
	ret, err := r.RetainImage()
	if err != nil {
		return nil, err
	}
	img.Retain = ret
	return img, nil
}
