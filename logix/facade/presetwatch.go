package facade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/eip"
)

// The watch of the controller's presets: a timer's or counter's preset is a
// tag value, so the change counters (codewatch.go) do not move when an
// operator sets one from an HMI, or somebody types one in Studio 5000. Serve
// already polls the tags, presets included, so the watch reads them from the
// tags it serves, every few seconds, and reads nothing more from the
// controller. A preset the project's source states that the controller
// holds at another value, and that the controller did not hold so when
// logix-base.json last recorded it, puts a PresetChange on the driver's
// status; the editor shows it quietly and offers the same pull as Read
// Controller into Project. Nothing is written here.

// Preset is one preset the project's source states (logix/deploy Stated): a
// timer's or counter's literal preset.
type Preset struct {
	// Name is how the plan and logix-base.json name it: "Line.T1.PRE",
	// "T1[3].PRE" for a controller tag's element.
	Name string
	// Scope is the program, "" for a controller tag; Tag the controller's
	// name for the tag; Element the array element ("[3]"), "" for none.
	Scope, Tag, Element string
	// Project is the source's value: milliseconds or counts.
	Project string
	// Held are the values logix-base.json says the controller held of it
	// (what the last write sent, what the import or a pull found): a
	// controller still at one of them was not changed there, so a
	// difference is the project's (an edit not deployed yet).
	Held []string
}

// PresetDiff is one preset the two sides hold at other values.
type PresetDiff struct {
	Name       string `json:"name"`
	Controller string `json:"controller"`
	Project    string `json:"project"`
}

// PresetChange says the controller holds presets the project's source
// states at other values, changed on the controller.
type PresetChange struct {
	// ID is of the controller's values: the same values have the same ID
	// however often they are told, and other values another.
	ID   string `json:"id"`
	AtMs int64  `json:"atMs"`
	// Controller is the project's name for the controller, "" without one.
	Controller string       `json:"controller,omitempty"`
	Presets    []PresetDiff `json:"presets"`
}

func (f *Facade) presetChange() *PresetChange {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.presets
}

func (f *Facade) setPresetChange(c *PresetChange) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presets = c
}

// presetState is the change told and whether the last compare found no
// preset that differs, read together. Before the first compare (serve just
// started, the driver not primed) agree is false: nothing is known, so a Not
// now in the editor stands.
func (f *Facade) presetState() (c *PresetChange, agree bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.presets, f.presetsAgree
}

func (f *Facade) setPresetsAgree(agree bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presetsAgree = agree
}

// presetsAgreeNow says the two sides agree: the change goes with it, under
// one lock, so no status carries both.
func (f *Facade) presetsAgreeNow() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presets, f.presetsAgree = nil, true
}

// watchPresets compares the presets until ctx ends.
func (f *Facade) watchPresets(ctx context.Context) {
	w := &presetWatcher{f: f, unwatched: map[string]bool{}}
	last := -1
	for sleep(ctx, f.codeEvery) {
		deploys, ok := f.noDeploy(ctx)
		if !ok {
			return
		}
		// A deploy clears logix-base.json's presets before it sends and
		// records them once it verified (presetGuard): what was seen before
		// it, or while a terminal's runs, is not judged.
		if deploys != last || f.terminalDeploying() {
			last, w.pending = deploys, ""
			w.pollsFrom()
			continue
		}
		want, err := f.opts.CodeWatch.Presets()
		if err != nil {
			// A source being edited may not read: the last word stands.
			if msg := err.Error(); msg != w.failed {
				w.failed = msg
				f.log.Info("logix serve: the project's presets do not read; not compared until they do", "error", err)
			}
			continue
		}
		w.failed = ""
		diffs, read := w.diffs(want)
		switch {
		case f.deployBegan(deploys):
			w.pending = "" // what was read may be half of it
		case read:
			w.judge(diffs)
			f.presetCompares.Add(1)
		}
	}
}

// terminalDeploying says a terminal's deploy of the project runs, or ended
// less than two compares ago.
func (f *Facade) terminalDeploying() bool {
	if f.opts.CodeWatch.Sent == nil {
		return false
	}
	for _, d := range f.opts.CodeWatch.Sent() {
		if d.Ended.IsZero() && time.Since(d.At) <= f.sentLimit || !d.Ended.IsZero() && time.Since(d.Ended) < 2*f.codeEvery {
			return true
		}
	}
	return false
}

// presetWatcher judges the presets as they are compared.
type presetWatcher struct {
	f *Facade
	// pending is the ID of values seen once, not told yet: they count once
	// two compares in a row agree (an operator may still be typing).
	pending string
	// unwatched are the presets already said not to be polled.
	unwatched map[string]bool
	failed    string
	// polls and drv are the driver's poll count when a deploy was last
	// seen: a reading polled before it ended may be the old program's, so
	// only one polled after it is judged (CI's race run of #2182 told a
	// download's old preset as a change).
	polls uint64
	drv   *eip.Driver
}

// pollsFrom notes the poll count now: what is judged next is polled after.
func (w *presetWatcher) pollsFrom() {
	set := w.f.current()
	w.drv, w.polls = set.drv, set.drv.Health().Polls
}

// diffs are the presets of want the controller holds at another value than
// the project's and than any it held, by the tags served now. read is false
// when those are not the controller's yet (not connected, or not all read
// since the connection was made, or not yet in the tag store).
func (w *presetWatcher) diffs(want []Preset) (out []PresetDiff, read bool) {
	set := w.f.current()
	h := set.drv.Health()
	if !h.Connected || !h.Primed {
		return nil, false
	}
	// A cycle under way when the deploy was seen may have read part of the
	// controller before it: the one after it read all of it after. Another
	// driver (the tags bound again) is primed since it connected.
	if set.drv == w.drv && h.Polls < w.polls+2 {
		return nil, false
	}
	store := set.rt.Tags()
	quality := set.drv.Quality()
	for _, p := range want {
		served, ok := set.names.of(presetPath(p))
		v, got := store.ReadPath(served)
		_, bad := quality[served]
		_, stale := quality[rootOf(served)]
		if _, stored := store.ReadPath(rootOf(served)); ok && !stored && !stale {
			// The driver has it, the runtime has not scanned it in yet
			// (serve just started): leaving it out would say the two agree.
			return nil, false
		}
		if ok && got && (bad || stale) {
			continue // no reading: a refused member is a zero, a stale tag the last value
		}
		if !ok || !got {
			if !w.unwatched[p.Name] {
				w.unwatched[p.Name] = true
				w.f.log.Info("logix serve: a preset is not compared, its tag is not polled", "preset", p.Name)
			}
			continue
		}
		now := fmt.Sprint(v)
		if now == p.Project || slices.Contains(p.Held, now) {
			continue
		}
		out = append(out, PresetDiff{Name: p.Name, Controller: now, Project: p.Project})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, true
}

// rootOf is the tag a member path is of.
func rootOf(path string) string {
	if i := strings.IndexAny(path, ".["); i >= 0 {
		return path[:i]
	}
	return path
}

// presetPath is the preset by the project's name for its tag (as
// projectName spells it): names.of finds the served one.
func presetPath(p Preset) string {
	device := p.Tag
	if p.Scope != "" {
		device = "Program:" + p.Scope + "." + p.Tag
	}
	return projectName(device) + p.Element + ".PRE"
}

// judge takes one compare's differences.
func (w *presetWatcher) judge(diffs []PresetDiff) {
	if len(diffs) == 0 {
		w.pending = ""
		w.f.presetsAgreeNow()
		return
	}
	w.f.setPresetsAgree(false)
	id := presetID(diffs)
	if c := w.f.presetChange(); c != nil && c.ID == id {
		w.pending = ""
		return
	}
	if w.pending != id {
		w.pending = id
		return
	}
	w.pending = ""
	c := &PresetChange{ID: id, AtMs: time.Now().UnixMilli(), Presets: diffs}
	if p := w.f.opts.Program; p != nil {
		c.Controller = p.Controller
	}
	w.f.log.Info("logix serve: presets on the controller differ from the project; naut logix pull brings them in", "presets", len(diffs))
	w.f.setPresetChange(c)
}

// presetID is of the controller's values of diffs, which are sorted.
func presetID(diffs []PresetDiff) string {
	var b strings.Builder
	for _, d := range diffs {
		b.WriteString(strings.ToLower(d.Name) + "=" + d.Controller + "\n")
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}
