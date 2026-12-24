package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/sfc"
	"github.com/joyautomation/nautilus/lang/st"
)

// Program is a compiled IEC 61131-3 program plus its retained frame (the
// plain VAR state that persists between scans, like a PID integral).
// Recompiling swaps both atomically; a failed compile leaves the running
// program untouched. Safe for concurrent Run/Swap.
type Program struct {
	mu         sync.Mutex
	source     string
	prog       *ir.Program
	frame      *ir.Frame
	compiledAt time.Time
	scans      uint64
	lastErr    string
	// ran: the program has scanned since its last cold start (Compile,
	// Swap or a takeover's ResetFrame, which reset its state). FIRST_SCAN()
	// is its negation. A warm
	// swap and a rollback keep it, as Logix's S:FS does across an online
	// edit: the state carried over is not a start.
	ran bool
	// tookOver, tookOverHot: the next scan is this program's first after
	// a takeover (a hot one): TAKEOVER_SCAN() and HOT_TAKEOVER() for that
	// scan only (#710 (b)). A swap (an online edit, a deploy) clears them.
	tookOver, tookOverHot bool
	// switching is its runtime's Tags.switching (nil for a program no
	// runtime runs): an online edit is refused while a planned switchover
	// is under way (ErrSwitching), read under mu.
	switching *atomic.Bool

	// bootSource is what Compile was first given — the program the deployed
	// binary embeds. A running source that differs is an online edit in
	// progress (Dirty), ephemeral by design: restarts revert to boot.
	bootSource string

	// One-step undo for online edits: the previous program AND its frame,
	// kept by SwapWarm so Rollback is instant and stateful.
	prevSource string
	prevProg   *ir.Program
	prevFrame  *ir.Frame

	// view is the scan's private window onto the tag store (see scanview.go)
	// and exts the VAR_EXTERNAL names it copies in — derived from prog, and
	// re-derived when a swap replaces it (extsFor is the prog they belong to).
	view    *scanView
	exts    []string
	extsFor *ir.Program
	// pushed: the main task's program, whose scan is followed by the output
	// push (heldBack, outside.go). Set by New.
	pushed bool
	// callsFor is the prog the view's called global instances belong to.
	callsFor *ir.Program

	// written is, by ir.NameKey, every global prog writes
	// (GlobalUses().Written), built whenever prog is set (Swap, SwapWarm,
	// Rollback). Atomic and outside mu: Quality reads it from the server's
	// goroutine, and mu is held through every scan's logic.
	written atomic.Pointer[map[string]bool]
	// carried is what this program's own image section carries
	// (carriedOf): written, and the global instances it calls. Set with
	// written.
	carried atomic.Pointer[map[string]bool]

	// carry is the runtime's carried tags (imagetags.go), set by New;
	// carryIdx their places this program writes (written ∩ carry), kept
	// with prog under mu: what the end of a scan copies for the state
	// stream.
	carry    *carrySet
	carryIdx []int

	// What the API reads without mu (programreads.go): the installed
	// program, the scan count and the last error, and the locals' last
	// copy. runs counts Run calls begun; valuesAt, under mu, is when the
	// frame's values were left as they are; localsWant asks the scan in
	// progress for a copy; waitedOut is the run a reader gave up on.
	facts      atomic.Pointer[progFacts]
	pubScans   atomic.Uint64
	pubErr     atomic.Pointer[string]
	runs       atomic.Uint64
	valuesAt   time.Time
	lastLocals atomic.Pointer[localsCopy]
	localsWant atomic.Bool
	waitedOut  atomic.Uint64

	// img is the frame copy a pair's state stream asks for (image.go):
	// taken at the end of a scan, outside of it encoded.
	img imageCap
	// scanned is view, for the stream, which never waits for mu.
	scanned atomic.Pointer[scanView]

	// swapCheck, set by New, refuses a Rollback that would break a global
	// block instance's rules across programs (instanceSwapCheck); an edit
	// is checked by its group (swapgroup.go). swapMu, shared by a
	// runtime's programs, holds every check and install, so two programs
	// changed at once cannot each add a caller the other's check did not
	// see.
	swapCheck func(next *ir.Program) error
	swapMu    *sync.Mutex
	// group, set by New, makes Swap, SwapWarm and PreviewWarm a group of
	// one (swapgroup.go): its own install of src, cold or warm, or a
	// preview of it.
	group func(src string, warm, dry bool) (SwapReport, error)

	// opts is the compile context every (re)compile of this program uses:
	// the project's tags, visible without a VAR_EXTERNAL (see TagScope).
	// An online edit compiles against the same tag table the boot did.
	opts st.LowerOpts

	// ex is the main task's expression stage (exprstage.go), nil for any
	// other program and for one with no expr: members; its compiled stage
	// follows this program's source through every install, under mu, and
	// store is the tags it compiles against (set with ex by New).
	ex    *exprSet
	store *Tags
}

// fbdBlockRe detects a Function Block Diagram netlist in program source: an
// FBD keyword alone on its line, the same line-based convention lang/fbd's
// splitter uses.
var fbdBlockRe = regexp.MustCompile(`(?mi)^\s*FBD\s*$`)

// Language reports a program source's language: "ld" for a Ladder Diagram
// rung block, "fbd" for an FBD netlist block, "sfc" for a Sequential
// Function Chart block, else "st". The runtime accepts all four everywhere
// a program is given (boot, online edit); graphical/chart languages
// transpile on the way in — LD to the FBD netlist, FBD to ST, SFC directly
// to ST (a sibling front-end, not a stage in the LD/FBD chain — see
// docs/design/sfc.md §3) — and the ORIGINAL source is what Source/Hash/
// Dirty describe, so a workspace .ld/.fbd/.sfc file compares 1:1 with what
// the controller reports.
func Language(src string) string {
	if ld.HasBlock(src) {
		return "ld"
	}
	if fbdBlockRe.MatchString(src) {
		return "fbd"
	}
	if sfc.HasBlock(src) {
		return "sfc"
	}
	return "st"
}

// lowerSource compiles original program source — ST, or ST with an FBD,
// LD, or SFC program body — down to the IR.
func lowerSource(src string, opts st.LowerOpts) (*ir.Program, error) {
	ast, err := parseSource(src)
	if err != nil {
		return nil, err
	}
	return st.LowerWithOpts(ast, opts)
}

// parseSource takes program source in any of the four languages to the
// ST AST: the front half of lowerSource.
func parseSource(src string) (*st.Program, error) {
	return parseSourceLibs(src)
}

// parseSourceLibs is parseSource with the project's library sources in
// scope for a ladder file's user blocks (see PeerOf).
func parseSourceLibs(src string, libs ...string) (*st.Program, error) {
	// Only a transpiler's mark hides a variable from the watch (#2112).
	src = st.DropGeneratedMarks(src)
	switch Language(src) {
	case "ld":
		// Ladder goes through FBD, read by the ladder entry: a rung runs in
		// the order it is written (fbd.TranspileLadder).
		fbdSrc, err := ld.Transpile(src, libs...)
		if err != nil {
			return nil, err
		}
		stSrc, err := fbd.TranspileLadder(fbdSrc)
		if err != nil {
			return nil, err
		}
		src = stSrc
	case "fbd":
		stSrc, err := fbd.Transpile(src)
		if err != nil {
			return nil, err
		}
		src = stSrc
	}
	if Language(src) == "sfc" {
		// SFC transpiles directly to ST — not implemented yet (see
		// lang/sfc/sfc.go); this errors cleanly until that lands.
		stSrc, err := sfc.Transpile(src)
		if err != nil {
			return nil, err
		}
		src = stSrc
	}
	return st.Parse(src)
}

// PeerOf describes program source in any of the four languages as an
// st.PeerProgram run by task — what another program's undeclared
// identifier is checked against (#327). libs are the project's library
// sources, which a ladder rung needs for a user block's pins; ok is false
// for a library or a source that does not parse.
func PeerOf(src, task string, libs ...string) (st.PeerProgram, bool) {
	ast, err := parseSourceLibs(src, libs...)
	if err != nil {
		return st.PeerProgram{}, false
	}
	p, ok := st.PeerOf(ast)
	p.Task = task
	return p, ok
}

// Compile parses and lowers program source (ST or FBD) into a runnable
// program.
func Compile(src string) (*Program, error) {
	return CompileWith(src, st.LowerOpts{})
}

// CompileWith is Compile in a project's context: opts carries the tags a
// program sees without declaring them (TagScope.LowerOpts). Every later
// Swap / SwapWarm / Check of the program reuses opts.
func CompileWith(src string, opts st.LowerOpts) (*Program, error) {
	p := &Program{bootSource: src, opts: opts}
	if err := p.Swap(src); err != nil {
		return nil, err
	}
	return p, nil
}

// Check compiles src in this program's context without running or
// swapping anything, and checks it as an edit of this program alone (in
// a runtime, against the other programs as they run: PreviewWarm's
// checks). An edit of several programs at once is checked together by
// Runtime.PreviewWarmGroup.
func (p *Program) Check(src string) error {
	if p.group != nil {
		if _, err := p.group(src, true, true); err != nil && !errors.Is(err, ErrSwitching) {
			return err
		}
		return nil
	}
	p.mu.Lock()
	opts := p.opts
	p.mu.Unlock()
	prog, err := lowerSource(src, opts)
	if err != nil {
		return err
	}
	if err := p.checkSwap(prog); err != nil {
		return err
	}
	_, err = p.compileExprs(src, opts)
	return err
}

// lockSwaps takes the runtime's swap lock, when New set one, and returns
// its release.
func (p *Program) lockSwaps() func() {
	if p.swapMu == nil {
		return func() {}
	}
	p.swapMu.Lock()
	return p.swapMu.Unlock
}

// checkSwap is swapCheck when New set one.
func (p *Program) checkSwap(next *ir.Program) error {
	if p.swapCheck == nil {
		return nil
	}
	return p.swapCheck(next)
}

// compileExprs is the expression stage for src, nil when this program has
// none. An install whose stage does not compile is refused whole (§6): the
// error names the member and says what to fix.
func (p *Program) compileExprs(src string, opts st.LowerOpts) (*exprStage, error) {
	if p.ex == nil {
		return nil, nil
	}
	s, err := p.ex.compile(src, opts, p.store)
	if err != nil {
		return nil, fmt.Errorf("%w; the expressions compile with the main program's FUNCTIONs and TYPEs, so an install that changes one must keep them compiling: fix the function or the expr:, then install again", err)
	}
	return s, nil
}

// switchingLocked is ErrSwitching while its runtime switches over (an
// online edit then would miss the final image), else nil. Under p.mu.
func (p *Program) switchingLocked() error {
	if p.switching != nil && p.switching.Load() && !mutRuntime("switch_writes_allowed") {
		return ErrSwitching
	}
	return nil
}

// Swap replaces the running program with newly-compiled source, resetting the
// retained frame. On a compile error the old program keeps running. In a
// runtime it is a group of one (Runtime.SwapWarmGroup): the global block
// instance rules are checked against the other programs as they run.
func (p *Program) Swap(src string) error {
	if p.group != nil {
		_, err := p.group(src, false, false)
		return err
	}
	unlock := p.lockSwaps()
	defer unlock()
	e, err := p.compileEdit(src)
	if err == nil {
		err = p.checkSwap(e.prog)
	}
	if err == nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err = p.switchingLocked(); err != nil {
			return err
		}
		p.installLocked(e, false)
		return nil
	}
	p.noteErr(err)
	return err
}

// edit is a source compiled for one program, ready to install: its
// program and its expression stage.
type edit struct {
	src     string
	prog    *ir.Program
	stage   *exprStage
	written *map[string]bool // writtenOf(prog), made outside the lock
}

// compileEdit compiles src in this program's context, outside its lock.
func (p *Program) compileEdit(src string) (edit, error) {
	p.mu.Lock()
	opts := p.opts
	p.mu.Unlock()
	prog, err := lowerSource(src, opts)
	if err != nil {
		return edit{}, err
	}
	stage, err := p.compileExprs(src, opts)
	if err != nil {
		return edit{}, err
	}
	return edit{src: src, prog: prog, stage: stage, written: writtenOf(prog)}, nil
}

// installLocked puts a compiled edit in: warm, the frame migrates by name
// and type and the old program is kept for one Rollback (SwapWarm); cold,
// the frame starts afresh (Swap). It returns the variables that could not
// carry over. The caller holds p.mu and checked switchingLocked.
func (p *Program) installLocked(e edit, warm bool) []string {
	var resets []string
	if warm {
		var frame *ir.Frame
		frame, resets = ir.MigrateFrame(e.prog, p.prog, p.frame)
		p.prevSource, p.prevProg, p.prevFrame = p.source, p.prog, p.frame
		p.prog, p.frame = e.prog, frame
		if p.ex != nil {
			p.ex.prev, p.ex.stage = p.ex.stage, e.stage
		}
	} else {
		p.prog, p.frame = e.prog, ir.NewFrame(e.prog)
		if p.ex != nil {
			// prev stays: it is the stage of prevProg, which a Swap keeps.
			p.ex.stage = e.stage
		}
		p.ran = false
	}
	p.setWrittenLocked(e.written)
	p.dropCopies()
	p.source, p.compiledAt, p.scans, p.lastErr = e.src, time.Now(), 0, ""
	p.tookOver, p.tookOverHot = false, false // an edit's first scan is not a takeover's
	p.lastLocals.Store(nil)                  // another program's
	p.publishLocked()
	return resets
}

// resetsLocked is what installLocked(e, true) would report, installing
// nothing: a preview's. The caller holds p.mu.
func (p *Program) resetsLocked(e edit) []string {
	_, resets := ir.MigrateFrame(e.prog, p.prog, p.frame)
	return resets
}

// noteErr records a failed edit as the program's last error.
func (p *Program) noteErr(err error) {
	p.mu.Lock()
	p.lastErr = err.Error()
	p.publishStatusLocked()
	p.mu.Unlock()
}

// POUOf extracts the `PROGRAM <Name>` POU name from IEC source, "" if none
// — how an incoming online edit names the program it targets. One
// definition for the whole toolchain (stproject.POU).
func POUOf(src string) string { return stproject.POU(src) }

// POU returns the program's IEC POU name (`PROGRAM <Name>`), "" if the
// source has none. Programs in a resource are addressed by this name for
// online edits — it's the identity that survives recomposition.
func (p *Program) POU() string {
	return POUOf(p.installed().source)
}

// Run executes one scan of the program against the tag store: the
// program's externals are snapshotted in, the VM runs against the copy,
// and what changed is committed back as one unit — see scanView. Calls on
// one Program serialise; different Programs run concurrently.
func (p *Program) Run(tags *Tags) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs.Add(1)
	keep := p.img.keep.Load()
	var began time.Time
	if keep {
		began = time.Now()
	}
	if p.view == nil || p.view.store != tags {
		if p.view != nil {
			p.view.store.dropView(p.view)
		}
		p.view = newScanView(tags)
		p.view.pushed = p.pushed
		p.scanned.Store(p.view)
		p.callsFor = nil
	}
	if p.extsFor != p.prog {
		p.exts = p.exts[:0]
		for name := range p.prog.GlobalsDeep() {
			p.exts = append(p.exts, name)
		}
		p.extsFor = p.prog
	}
	if p.callsFor != p.prog {
		p.view.setCalls(sortedCalls(p.prog), instanceDefs(p.prog))
		p.callsFor = p.prog
	}
	p.view.snapshot(p.exts)
	// The commit ends the scan for outside writes. One with nothing to land
	// returns early and a panic in the logic skips it, and a view left open
	// would collect marks for ever.
	defer func() {
		p.view.scanning.Store(false)
		p.valuesAt = time.Now()
		if p.localsWant.Load() {
			p.copyLocalsLocked()
		}
	}()
	p.view.firstScan = !p.ran
	p.view.latchRed(p.tookOver, p.tookOverHot)
	err := ir.Run(p.prog, p.frame, p.view)
	p.ran = true
	if !mutRuntime("takeover_flag_kept") {
		p.tookOver, p.tookOverHot = false, false
	}
	p.view.commit()
	if p.img.want.Load() || keep && time.Since(began) >= longScan {
		p.captureLocked(tags)
	}
	if err != nil {
		p.lastErr = err.Error()
		p.publishStatusLocked()
		return err
	}
	p.scans++
	p.publishStatusLocked()
	return nil
}

// SwapReport describes what a warm swap did.
type SwapReport struct {
	Hash string `json:"hash"`
	// Resets are variables that could not carry over: new names, renamed
	// names, or changed types. They restarted at their declared initial
	// values.
	Resets []string `json:"resets,omitempty"`
	// InstanceResets are the global block instances (state tags holding
	// a block) the edit restarts at their declarations: the edit changed
	// the layout of their block, so their state could not carry over.
	InstanceResets []string `json:"instanceResets,omitempty"`
}

// SwapWarm replaces the running program like Swap, but migrates retained
// state by name and type — the online-edit transfer: a PID integral, timer,
// or counter survives the edit. The outgoing program and frame are kept for
// one Rollback. On a compile error the running program is untouched. In a
// runtime it is a group of one (Runtime.SwapWarmGroup): an edit that
// changes the layout of a block a global instance holds goes through only
// when no other program binds that instance, and the report names the
// instance in InstanceResets.
func (p *Program) SwapWarm(src string) (SwapReport, error) {
	if p.group != nil {
		return p.group(src, true, false)
	}
	unlock := p.lockSwaps()
	defer unlock()
	e, err := p.compileEdit(src)
	if err == nil {
		err = p.checkSwap(e.prog)
	}
	if err != nil {
		p.noteErr(err)
		return SwapReport{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.switchingLocked(); err != nil {
		return SwapReport{}, err
	}
	resets := p.installLocked(e, true)
	return SwapReport{Hash: sourceHash(src), Resets: resets}, nil
}

// PreviewWarm is what SwapWarm(src) would do, done to nothing: the same
// compile and checks, the same refusals, and the report SwapWarm would
// return (its Resets and InstanceResets), so a client can show them
// before the edit is made.
func (p *Program) PreviewWarm(src string) (SwapReport, error) {
	if p.group != nil {
		return p.group(src, true, true)
	}
	unlock := p.lockSwaps()
	defer unlock()
	e, err := p.compileEdit(src)
	if err == nil {
		err = p.checkSwap(e.prog)
	}
	if err != nil {
		return SwapReport{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.switchingLocked(); err != nil {
		return SwapReport{}, err
	}
	return SwapReport{Hash: sourceHash(src), Resets: p.resetsLocked(e)}, nil
}

// Rollback restores the program and frame exactly as they were before the
// last SwapWarm — a one-step, stateful undo. It errors when there is
// nothing to roll back to.
func (p *Program) Rollback() (SwapReport, error) {
	unlock := p.lockSwaps()
	defer unlock()
	p.mu.Lock()
	prev := p.prevProg
	var prevStage *exprStage
	if p.ex != nil {
		prevStage = p.ex.prev
	}
	p.mu.Unlock()
	if prev != nil {
		// The program it goes back to must still keep the global instance
		// rules with the others as they are now, and so must its expr:
		// members, compiled with its blocks.
		if err := p.checkSwap(prev); err != nil {
			return SwapReport{}, err
		}
		if prevStage != nil && len(prevStage.units) > 0 && !mutRuntime("group_expr_binding_unchecked") {
			if err := p.checkSwap(prevStage.units[0]); err != nil {
				return SwapReport{}, err
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.switchingLocked(); err != nil {
		return SwapReport{}, err
	}
	if p.prevProg == nil {
		return SwapReport{}, errors.New("runtime: nothing to roll back")
	}
	if p.ex != nil {
		// The stage compiled with the program it goes back to: SwapWarm
		// keeps it beside prevProg, and only Rollback clears both.
		p.ex.stage, p.ex.prev = p.ex.prev, nil
	}
	p.source, p.prog, p.frame = p.prevSource, p.prevProg, p.prevFrame
	p.setWrittenLocked(writtenOf(p.prog))
	p.dropCopies()
	p.prevSource, p.prevProg, p.prevFrame = "", nil, nil
	p.compiledAt, p.scans, p.lastErr = time.Now(), 0, ""
	p.tookOver, p.tookOverHot = false, false
	p.lastLocals.Store(nil)
	p.publishLocked()
	return SwapReport{Hash: sourceHash(p.source)}, nil
}

// Hash identifies the running source (first 12 hex chars of its SHA-256).
func (p *Program) Hash() string {
	return sourceHash(p.installed().source)
}

// Dirty reports whether the running source differs from what the binary
// booted with — an online edit is in progress.
func (p *Program) Dirty() bool {
	return p.installed().source != p.bootSource
}

// BootHash identifies the source the deployed binary embeds — the program
// an online edit was made against. The retain store keeps it beside an
// edited source, so a restart can tell a restart of the same build (swap
// the edit back in) from a deploy of a different one (the deploy wins).
func (p *Program) BootHash() string {
	return sourceHash(p.bootSource)
}

// CanRollback reports whether a previous program is available.
func (p *Program) CanRollback() bool {
	return p.installed().canRollback
}

func sourceHash(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:6])
}

// ResetFrame discards retained state — call on a redundancy takeover so the
// program warm-starts against live field values. A reset frame is a start:
// the next scan's FIRST_SCAN() is TRUE, on every cold takeover, also by a
// box that led before (#710). A hot takeover keeps the state going and
// FIRST_SCAN() FALSE (hot_install.go).
func (p *Program) ResetFrame() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frame = ir.NewFrame(p.prog)
	if !mutRuntime("takeover_keeps_first_scan") {
		p.ran = false
	}
	p.dropCopies()
	// A frame copy made before the reset is of the old frame: a pair's
	// stream must never send it as this leadership's (#710 S1b).
	if !mutRuntime("stream_stale_capture_sent") {
		p.img.mu.Lock()
		p.img.ready = false
		p.img.mu.Unlock()
	}
}

// watchedLocals is Locals without the variables a diagram transpiler named
// itself: what a watch surface lists.
func (p *Program) watchedLocals() map[string]any {
	out := p.Locals()
	prog := p.installed().prog
	if prog == nil {
		return out
	}
	for _, s := range prog.Slots {
		if s.Generated {
			delete(out, s.Name)
		}
	}
	return out
}

// Globals reports every PLC variable the program binds, with the type it
// was declared as — the VAR_EXTERNAL block as the compiler resolved it,
// diagram languages included (they transpile to ST before lowering), PLUS
// the VAR_EXTERNAL/VAR_GLOBAL block of every FUNCTION_BLOCK instance the
// program declares, nested FB-in-FB included. A library FB's VAR_EXTERNAL
// has no top-level declaration of its own to see here — the tag is bound
// through whichever program's instance steps it, exactly as a scan
// resolves it — so leaving those out would undercount what this program
// actually binds. The same goes for the VAR_EXTERNAL of every user
// FUNCTION the program or one of those blocks calls (nautilus#590). An FB
// type that exists but nothing here instantiates, or a FUNCTION nothing
// calls, contributes nothing.
//
// This is introspection for tooling, not a scan path. It answers a question
// the tag store cannot until something has run: an untyped output tag
// with no seed exists in no snapshot, yet the program declares its type and
// a test may well assert on it.
func (p *Program) Globals() map[string]*ir.Type {
	prog := p.installed().prog
	if prog == nil {
		return nil
	}
	return prog.GlobalsDeep()
}

// InstanceCalls lists the global block instances this program calls, by
// the name it calls them, sorted. One program calls each (checkBindings);
// the scan steps a private working copy of each (globalinst.go).
func (p *Program) InstanceCalls() []string {
	prog := p.installed().prog
	if prog == nil {
		return nil
	}
	return sortedCalls(prog)
}

// instanceDefs is the block each global instance the program calls is
// compiled as, by the name it calls it.
func instanceDefs(prog *ir.Program) map[string]*ir.FBDef {
	out := map[string]*ir.FBDef{}
	if len(prog.GlobalInstanceCalls) == 0 {
		return out
	}
	for name, t := range prog.Globals {
		if prog.GlobalInstanceCalls[name] && t != nil && t.Kind == ir.TypeFB {
			out[name] = t.FB
		}
	}
	return out
}

func sortedCalls(prog *ir.Program) []string {
	out := make([]string, 0, len(prog.GlobalInstanceCalls))
	for n := range prog.GlobalInstanceCalls {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// BindingConflicts reports each tag two of this program's POUs declare
// with different shapes — see ir.Program.BindingConflicts.
func (p *Program) BindingConflicts() []ir.BindingConflict {
	prog := p.installed().prog
	if prog == nil {
		return nil
	}
	return prog.BindingConflicts()
}

// Types reports every TYPE this program's sources declare, resolved. A
// manifest tag naming a UDT resolves against this.
func (p *Program) Types() map[string]*ir.Type {
	prog := p.installed().prog
	if prog == nil {
		return nil
	}
	out := make(map[string]*ir.Type, len(prog.Types))
	for name, t := range prog.Types {
		out[name] = t
	}
	return out
}

// GlobalUses reports which of this program's globals are read and which are
// written — the split `naut check` needs to tell a missing manifest entry
// that costs an HMI description from one that faults the scan. Like
// Globals, this includes reads/writes performed through an instantiated
// FUNCTION_BLOCK's own VAR_EXTERNAL, nested FB-in-FB included.
func (p *Program) GlobalUses() ir.GlobalUse {
	prog := p.installed().prog
	if prog == nil {
		return ir.GlobalUse{Read: map[string]bool{}, Written: map[string]bool{}}
	}
	return prog.GlobalUses()
}

// writtenKeys returns the ir.NameKey of every global this program writes
// (see written). No lock: it never waits on a running scan. The map is
// replaced, never changed: the caller reads it and must not write.
func (p *Program) writtenKeys() map[string]bool {
	if w := p.written.Load(); w != nil {
		return *w
	}
	return nil
}

// setWrittenLocked sets the written and carried sets of the program now
// in p.prog, and its carried places. Under mu.
func (p *Program) setWrittenLocked(written *map[string]bool) {
	p.written.Store(written)
	p.carried.Store(carriedOf(p.prog, *written))
	p.carryIdx = p.carry.idxOf(p.carriedKeys())
}

// carriedKeys is carried (see there); nil before New sets it.
func (p *Program) carriedKeys() map[string]bool {
	if c := p.carried.Load(); c != nil {
		return *c
	}
	return nil
}

// carriedOf is what prog's own image section carries: every global it
// writes, and every global block instance it calls (a call is no write of
// the tag in the program, but it changes the instance), but not an
// instance it only writes an input of. An instance goes with the frame of
// the program that steps it, its edge memory and timer of one instant
// with that frame: a non-caller that copied later would carry it as of a
// scan of the caller after the caller's own copy (Fable on #1661 PR2).
// One that no program calls goes with the store's tags (restIdx).
func carriedOf(prog *ir.Program, written map[string]bool) *map[string]bool {
	c := make(map[string]bool, len(written)+len(prog.GlobalInstanceCalls))
	for k := range written {
		c[k] = true
	}
	if !mutRuntime("image_instance_any_writer") {
		for name, t := range prog.Globals {
			if t != nil && t.Kind == ir.TypeFB {
				delete(c, ir.NameKey(name))
			}
		}
	}
	if !mutRuntime("image_instance_call_not_carried") {
		for name := range prog.GlobalInstanceCalls {
			c[ir.NameKey(name)] = true
		}
	}
	return &c
}

// writtenOf builds the written set for prog: an IR walk, paid once per
// compile, swap or rollback rather than on every Quality call.
func writtenOf(prog *ir.Program) *map[string]bool {
	w := map[string]bool{}
	for name := range prog.GlobalUses().Written {
		w[ir.NameKey(name)] = true
	}
	return &w
}

// ReadBeforeWrite lists the globals one scan of this program can read
// before it writes them itself (ir.Program.ReadBeforeWrite).
func (p *Program) ReadBeforeWrite() map[string]ir.ReadFirst {
	prog := p.installed().prog
	if prog == nil {
		return map[string]ir.ReadFirst{}
	}
	return prog.ReadBeforeWrite()
}

func (p *Program) Source() string {
	return p.installed().source
}

// Status describes the program for an HMI.
type Status struct {
	CompiledAt int64  `json:"compiledAt"`
	Scans      uint64 `json:"scans"`
	Error      string `json:"error,omitempty"`
}

func (p *Program) Status() Status {
	st := Status{CompiledAt: p.installed().compiledAt.UnixMilli(), Scans: p.pubScans.Load()}
	if e := p.pubErr.Load(); e != nil {
		st.Error = *e
	}
	return st
}
