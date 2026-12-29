//go:build !js

package runtime

import (
	"encoding/json"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// An image while a scan runs (pair-image-midscan).
//
// A frame is half written during a scan, so it is never read then. Each
// program keeps its last frame copy (keptCopy), and an image taken during a
// scan holds that copy with the store as it is now: the state as if the scan
// in progress had not begun, plus every outside write accepted since. That
// is a state a single controller could be in, had the write landed between
// its last two scans. What the program assigned so far is in its scan's view,
// not in the store (scanview.go), so no image can hold it.
//
// The tags the program writes are taken from the store with the kept frame
// only when the frame is of the scan just before the one in progress and
// that one has not committed. Both are read under the store's lock, which a
// commit needs, so an image never has the frame of one scan with the tags of
// the next. With an older kept frame those tags stay as they were copied
// with it: unless an image had that kept frame with the store's tags before.
// The tags copied with it would take back the writes that image carried, so
// the task's next own copy is waited for (frameCopy.live).

// longScan is the least a scan takes for its end to be copied unasked while
// a stream runs: such a scan can be the one an image is taken in the middle
// of, and the next image then needs its frame. At about 4 ns a variable the
// copy is nothing beside it. A shorter scan is copied at its end if an image
// was taken in the middle of it (imageCap.midway).
const longScan = 50 * time.Millisecond

// imageScanBegins returns when this scan began, zero while no stream runs.
func (p *Program) imageScanBegins() time.Time {
	if !p.img.keep.Load() {
		return time.Time{}
	}
	return time.Now()
}

// imageScanEnds copies the frame when an image asked for it, and after a long
// scan, or one an image was taken in the middle of, unasked. The caller holds p.mu, right after the commit.
func (p *Program) imageScanEnds(tags *Tags, began time.Time) {
	if p.img.want.Load() || p.img.midway.Load() || !began.IsZero() && time.Since(began) >= longScan {
		p.captureLocked(tags)
	}
}

// dropCopies makes every copy of the frame so far unusable for an image: the
// frame was reset, installed or migrated, or an operator changed it and no
// new copy was made (frameChangedLocked).
func (p *Program) dropCopies() {
	if mutRuntime("kept_copy_survives_reset") {
		return
	}
	p.img.mu.Lock()
	p.img.gen++
	p.img.mu.Unlock()
}

// frameChangedLocked makes the kept copy anew after an operator changed the
// frame between two scans (an SFC command), so an image taken during the next
// scan holds the change. With no stream asking, or before the first scan
// after a hot takeover, it makes no copy and drops the kept one, which lacks
// the change: the next image waits for a scan's end. The caller holds p.mu.
func (p *Program) frameChangedLocked() {
	if mutRuntime("sfc_command_not_kept") {
		return
	}
	if p.img.keep.Load() && p.ran && p.view != nil {
		p.captureLocked(p.view.store)
		return
	}
	p.dropCopies()
}

// refreshKept makes the newest copy the kept one and reports whether there
// is one of the frame that runs. The caller holds imgMu.
func (p *Program) refreshKept() bool {
	c := &p.img
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ready {
		c.moveKeptLocked()
	}
	return c.kept.prog != nil && c.kept.gen == c.gen
}

// keptStands reports whether the kept copy is still of the frame that runs.
// The caller holds imgMu.
func (p *Program) keptStands() bool {
	p.img.mu.Lock()
	defer p.img.mu.Unlock()
	return p.img.kept.gen == p.img.gen
}

// midScan reports whether a scan is between its snapshot and its commit, and
// with it whether the kept copy is of the scan before it. The caller holds
// imgMu and the store's lock (either mode), so no commit is under way.
func (p *Program) midScan() (running, current bool) {
	v := p.scanned.Load()
	if v == nil || !v.scanning.Load() {
		return false, false
	}
	return true, p.runs.Load() == p.img.kept.run+1
}

// KeepImagesMoving lets the round go on without the copy of a task that has
// made none for after since it was asked: a task in the middle of a scan
// goes into the image with its kept copy, and one that is between two scans
// (waiting for a slow driver, say) is copied now. It never waits for a scan.
// A task with no copy of the frame that runs (its first scan after a cold
// takeover or an online edit) is still waited for.
//
// Unlike CopyIdleTasks it does not ask that this runtime leads now, only
// that term is the one it took over in: a slow scan shuts the write gate,
// and the runtime stands down until the scan ends, with the leadership's
// state all the same. The caller asks the elector (StreamGate) before it
// sends. Experimental, like Image.
func (r *Runtime) KeepImagesMoving(term uint64, after time.Duration) {
	t, _ := r.LeadingTerm()
	if t != term || mutRuntime("image_waits_for_the_scan") {
		return
	}
	leads := func() bool {
		t, lead := r.LeadingTerm()
		return lead && t == term
	}
	r.imgMu.Lock()
	defer r.imgMu.Unlock()
	if r.imgRound == 0 || r.imgPhase > 1 || time.Since(r.imgAsked) < after {
		return
	}
	for i, np := range r.namedPrograms() {
		if r.imgMid[i] {
			continue
		}
		if _, ok := np.prog.imageReady(r.imageStampOf(i)); ok || np.prog.copyIdle(r.tags, leads) {
			continue
		}
		v := np.prog.scanned.Load()
		if v == nil || !v.scanning.Load() || !np.prog.refreshKept() {
			continue
		}
		// The next image may be in the middle of the scan after this one,
		// and then needs this one's end.
		np.prog.img.midway.Store(!mutRuntime("mid_scan_end_not_kept"))
		r.imgMid[i] = true
	}
}

// copyRetainedLocked copies the retained tags' values into the image, all
// under the store lock its other tags are copied under: no commit and no
// write lands between two of them. The caller holds t.mu.
func (r *Runtime) copyRetainedLocked(img *Image) {
	if img.retained == nil {
		img.retained = map[string]ir.Value{}
	}
	clear(img.retained)
	read := func(name string) {
		if tv, key, ok := r.tags.lookupLocked(name); ok {
			img.retained[name] = r.tags.liveLocked(key, tv)
		}
	}
	for _, name := range r.retainTags {
		read(name)
	}
	for _, in := range r.tags.instList {
		if len(in.retained) > 0 {
			read(in.name)
		}
	}
}

// ImageRetain is the retain section of an image TakeImage filled. The
// retained tags are as the store held them when the image was taken, and the
// VAR RETAIN locals are the image's own frames', so it takes no program's
// lock and waits for no scan. That replaces #710 S1b ruling 8, under which
// the stream read them with RetainImage: with scans back to back that waited
// for one or two more scans to end, and read the locals of a later scan than
// the image's frame. Experimental, like Image.
func (r *Runtime) ImageRetain(img *Image) ([]byte, error) {
	if mutRuntime("image_retain_waits_for_the_scan") {
		return r.RetainImage()
	}
	return json.Marshal(r.imageRetainState(img))
}

func (r *Runtime) imageRetainState(img *Image) retain.State {
	return r.retainStateFrom(true, retainRead{
		tag: func(name string) (ir.Value, error) {
			if mutRuntime("image_retained_read_tag_by_tag") {
				return r.tags.readActual(name)
			}
			v, ok := img.retained[name]
			if !ok {
				return ir.Value{}, &UndefinedTagError{name}
			}
			return v, nil
		},
		locals: func(task string, _ *Program) map[string]any {
			for i := range img.Tasks {
				if img.Tasks[i].Task == task {
					return img.Tasks[i].retainedLocals()
				}
			}
			return nil
		},
	})
}

// EndImages says no stream asks for images any more: the ends of long scans
// are not copied from now on. RequestImage starts it again, so a stream that
// ends after the next one began does no harm. Experimental, like Image.
func (r *Runtime) EndImages() {
	for _, np := range r.namedPrograms() {
		np.prog.img.keep.Store(false)
	}
}

// retainedLocals is Program.RetainedLocals of the image's frame.
func (t *TaskImage) retainedLocals() map[string]any {
	if t.prog == nil || !hasRetainedLocals(t.prog) {
		return nil
	}
	if t.frameOf != t.prog {
		t.frame, t.frameOf = ir.NewFrame(t.prog), t.prog
	}
	if err := ir.ApplyLeaves(t.frame, t.Leaves); err != nil {
		t.frameOf = nil // cannot be: the leaves are this program's own
		return nil
	}
	return retainedLocalsOf(t.prog, t.frame)
}

func hasRetainedLocals(prog *ir.Program) bool {
	for i := range prog.Slots {
		s := &prog.Slots[i]
		if retainedSlot(s) || s.Kind == ir.VarLocal && !s.Temp && !s.Constant && keepsPart(s.Type) {
			return true
		}
	}
	return false
}

// keepInstalled keeps a copy of every frame a hot takeover installed, so an
// image can be taken during the first scan too: the state goes on, and
// FIRST_SCAN() is spent. Under leadMu; no program scans yet.
func (r *Runtime) keepInstalled() {
	if mutRuntime("hot_first_scan_not_kept") {
		return
	}
	r.imgMu.Lock()
	defer r.imgMu.Unlock()
	for _, np := range r.namedPrograms() {
		np.prog.mu.Lock()
		if np.prog.ran {
			np.prog.captureLocked(r.tags)
			np.prog.refreshKept()
		}
		np.prog.mu.Unlock()
	}
}
