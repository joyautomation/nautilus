//go:build !js

package project

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/joyautomation/nautilus/camera"
	"github.com/joyautomation/nautilus/internal/stproject"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/wirebind"
)

// Sim-only, acted on: simonly.go has the decisions, this file applies them.
//
// It is a setting of the process and not a parameter. A manifest is read in
// many places, at run time too, and one that forgot to pass the parameter on
// would be a way around it. EnterSimOnly is called once, before anything of
// the project is read, and nothing turns it back.

// simMode is the mode, nil when it is off.
var simMode atomic.Pointer[simRoot]

// simRoot is the one directory the project may be read from.
type simRoot struct {
	dir  string // absolute, links resolved
	root *os.Root
}

// SimOnly reports whether this process runs in sim-only.
func SimOnly() bool { return simMode.Load() != nil }

// SimError is something sim-only refuses. ID is naut check's diagnostic ID.
// File is the entry of the project it is about, a slash path from its root, ""
// when Msg says it.
type SimError struct{ ID, Msg, File string }

func (e *SimError) Error() string { return e.Msg }

// The diagnostic IDs of a SimError.
const (
	SimOutsideProject  = "sim/outside-project"
	SimUndecidedKey    = "sim/undecided-key"
	SimUndecidedDriver = "sim/undecided-driver"
)

func simOutside(format string, a ...any) *SimError {
	return &SimError{ID: SimOutsideProject, Msg: fmt.Sprintf(format, a...)}
}

// SimReplaced is one thing of the project that does something else in
// sim-only. Key is its place in the manifest ("tasks[0].cpu"); for a driver
// or a channel it is the section, and Name and Type say which one.
type SimReplaced struct {
	Key    string `json:"key"`
	Name   string `json:"name,omitempty"`
	Type   string `json:"type,omitempty"`
	Action string `json:"action"`

	cameras    []server.CameraOff // of the key "cameras": SimCameras
	retainFile string             // of the key "retain": SimRetainFile
}

// What SimReplaced.Action says.
const (
	SimActionOff       = "off"       // the key has no effect
	SimActionState     = "state-dir" // kept where the person who starts naut says
	SimActionSimulated = "simulated" // a simulated driver takes its place
	SimActionOffline   = "offline"   // the channel reaches no peer, the driver no device
)

// String says it for a person.
func (r SimReplaced) String() string {
	switch r.Action {
	case SimActionSimulated:
		return fmt.Sprintf("driver %q (%s) is simulated: its inputs hold their init: values and its __Online tags read TRUE; its own settings are not checked here", r.Name, r.Type)
	case SimActionOffline:
		if r.Key == "drivers" {
			return fmt.Sprintf("driver %q (%s) is not connected: its inputs hold their init: values and read as not connected, and its __Online tags read FALSE; its own settings are not checked here", r.Name, r.Type)
		}
		return fmt.Sprintf("channel %q (%s) reaches no peer: its READ and WRITE blocks report STATUS -2", r.Name, r.Type)
	case SimActionState:
		return r.Key + ": the path is not used: naut keeps this only where the person who starts it says"
	}
	return r.Key + " has no effect"
}

// EnterSimOnly puts this process in sim-only for the project in dir. Nothing
// turns it back. The problems are what it found in the tree that could lead a
// read outside it; with any, the project must not be used.
func EnterSimOnly(dir string) ([]*SimError, error) {
	s, problems, err := newSimRoot(dir)
	if err != nil {
		return nil, err
	}
	if !simMode.CompareAndSwap(nil, s) {
		s.root.Close()
		return nil, errors.New("sim-only is on already")
	}
	stproject.StopAt(s.dir)
	return problems, nil
}

func newSimRoot(dir string) (*simRoot, []*SimError, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, nil, err
	}
	s := &simRoot{dir: abs, root: root}
	return s, s.walk(), nil
}

// simUnwalked is a directory the walk does not look into, because nothing but
// the HMI build reads it (and that judges each file itself,
// hmibuild.Options.Confined): a package manager links node_modules to other
// places, and .git is git's. The name is exact, as it is for every other walk
// of a project: what those look into, this one must too.
func simUnwalked(name string) bool { return name == "node_modules" || name == ".git" }

// simSkipped is a name no path may go through, whatever its case: some file
// systems have only one.
func simSkipped(name string) bool {
	return strings.EqualFold(name, "node_modules") || strings.EqualFold(name, ".git")
}

// walk looks at every entry of the tree: only directories, regular files and
// links that stay inside it are allowed. After it, a path below the root that
// goes through no skipped directory and has no ".." is inside the project.
func (s *simRoot) walk() []*SimError {
	var out []*SimError
	add := func(rel, format string, a ...any) {
		e := simOutside(format, a...)
		e.File = rel
		out = append(out, e)
	}
	_ = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(s.dir, p)
		rel = filepath.ToSlash(rel)
		if err != nil {
			add(rel, "cannot be read, so it cannot be checked (%v)", errors.Unwrap(err))
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if why := s.link(p); why != "" {
				add(rel, "is a link %s: sim-only reads nothing from outside the project", why)
			}
			return nil
		}
		if d.IsDir() {
			if p != s.dir && simUnwalked(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			add(rel, "is not a regular file or a directory")
		}
		return nil
	})
	return out
}

// link says what is wrong with a link, "" for nothing.
func (s *simRoot) link(p string) string {
	if simUnwalked(filepath.Base(p)) {
		return ""
	}
	const outside = "to a place outside it" // the same whether or not anything is there
	to, err := filepath.EvalSymlinks(p)
	if err != nil && s.leadsOut(p, 40) {
		return outside
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "" // nothing is there to read
	}
	if err != nil {
		return "that cannot be followed"
	}
	rel, ok := s.rel(to)
	if !ok {
		return outside
	}
	if simSkips(rel) {
		return "into node_modules or .git"
	}
	if st, err := os.Stat(to); err != nil || !st.IsDir() && !st.Mode().IsRegular() {
		return "to what is not a regular file"
	}
	return ""
}

// leadsOut reports whether a path that cannot be opened goes out of the
// project, from the text of the links on the way. hops ends a loop of links.
func (s *simRoot) leadsOut(p string, hops int) bool {
	if _, ok := s.rel(p); !ok {
		return true
	}
	if p == s.dir || hops == 0 {
		return false
	}
	if s.leadsOut(filepath.Dir(p), hops-1) {
		return true
	}
	to, err := os.Readlink(p)
	if err != nil {
		return false // not a link, or not there
	}
	if !filepath.IsAbs(to) {
		dir := filepath.Dir(p)
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		to = filepath.Join(dir, to)
	}
	return s.leadsOut(to, hops-1)
}

// rel is a place in the project as a slash path from its root.
func (s *simRoot) rel(p string) (string, bool) {
	rel, err := filepath.Rel(s.dir, p)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	return rel, fs.ValidPath(rel)
}

func simSkips(rel string) bool { return slices.ContainsFunc(strings.Split(rel, "/"), simSkipped) }

// SimSkips reports whether name, a path inside the project, is in a directory
// that sim-only does not read: SimPath refuses that too.
func SimSkips(name string) bool { return simSkips(path.Clean(filepath.ToSlash(name))) }

// SimPath checks a path a file of the project names, relative to the
// directory dir of the project: nil when it stays inside, and always nil
// outside sim-only.
func SimPath(dir, name string) error {
	s := simMode.Load()
	if s == nil {
		return nil
	}
	p := filepath.FromSlash(name)
	if filepath.IsAbs(p) || path.IsAbs(name) || filepath.VolumeName(p) != "" {
		return simOutside("%q is an absolute path: sim-only reads only files of the project", name)
	}
	at, err := s.at(dir)
	if err != nil {
		return err
	}
	full := path.Join(at, filepath.ToSlash(p))
	switch {
	case !fs.ValidPath(full):
		return simOutside("%q is outside the project: sim-only reads only files of the project", name)
	case simSkips(full):
		return simOutside("%q is in node_modules or .git, which sim-only does not read", name)
	}
	return nil
}

// at is a directory of the project as a slash path from the root.
func (s *simRoot) at(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return "", err
	}
	rel, ok := s.rel(abs)
	if !ok {
		return "", simOutside("%s is outside the project: sim-only reads only files of the project", dir)
	}
	return rel, nil
}

// DirFS is os.DirFS for a project's directory. In sim-only it opens nothing
// outside the project, whatever a path or a link in it says.
func DirFS(dir string) fs.FS {
	s := simMode.Load()
	if s == nil {
		return os.DirFS(dir)
	}
	at, err := s.at(dir)
	if err != nil {
		return simFS{err: err}
	}
	return simFS{fsys: s.root.FS(), at: at}
}

// simFS is a directory of the project under os.Root, which refuses what
// leaves the root, without the directories simSkipped names.
type simFS struct {
	fsys fs.FS
	at   string
	err  error
}

func (f simFS) path(op, name string) (string, error) {
	if !fs.ValidPath(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	if f.err != nil {
		return "", &fs.PathError{Op: op, Path: name, Err: f.err}
	}
	full := path.Join(f.at, name)
	if simSkips(full) {
		return "", &fs.PathError{Op: op, Path: name, Err: simOutside("in node_modules or .git, which sim-only does not read")}
	}
	// The walk at the start let in directories and regular files only; naut
	// run reads for longer, and opening a named pipe would not return.
	if st, err := fs.Stat(f.fsys, full); err == nil && !st.IsDir() && !st.Mode().IsRegular() {
		return "", &fs.PathError{Op: op, Path: name, Err: simOutside("not a regular file")}
	}
	return full, nil
}

func (f simFS) Open(name string) (fs.File, error) {
	p, err := f.path("open", name)
	if err != nil {
		return nil, err
	}
	return f.fsys.Open(p)
}

func (f simFS) ReadFile(name string) ([]byte, error) {
	p, err := f.path("open", name)
	if err != nil {
		return nil, err
	}
	return fs.ReadFile(f.fsys, p)
}

func (f simFS) Stat(name string) (fs.FileInfo, error) {
	p, err := f.path("stat", name)
	if err != nil {
		return nil, err
	}
	return fs.Stat(f.fsys, p)
}

func (f simFS) ReadDir(name string) ([]fs.DirEntry, error) {
	p, err := f.path("open", name)
	if err != nil {
		return nil, err
	}
	list, err := fs.ReadDir(f.fsys, p)
	return slices.DeleteFunc(list, func(d fs.DirEntry) bool { return simSkipped(d.Name()) }), err
}

// simManifest applies simKeys to a manifest, so that whatever is built from
// it never sees the rest: a key that is off is unset, and one nobody has
// decided on is an error. Drivers and channels stay; buildDriver and
// buildChannel decide those, after devices, instances and the I/O list have
// become drivers. It runs again once the files a manifest names are folded in.
func simManifest(m *Manifest, name string) error {
	if simMode.Load() == nil {
		return nil
	}
	w := simWalk{seen: map[string]bool{}}
	for _, r := range m.sim {
		w.seen[r.Key] = true
	}
	cameras, retainFile := simCameras(m.Cameras), "" // before the walk unsets them
	if m.Retain != nil {
		retainFile = m.Retain.File
	}
	if err := w.value(reflect.ValueOf(m).Elem(), "", "", nil); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for i := range w.out {
		switch w.out[i].Key {
		case "cameras":
			w.out[i].cameras = cameras
		case "retain":
			w.out[i].retainFile = retainFile
		}
	}
	m.sim = append(m.sim, w.out...)
	return nil
}

// SimSwitchedOff is what the API says of a camera and of the Sparkplug node.
const SimSwitchedOff = "switched off in sim-only"

// simCameras is what may be said of the manifest's cameras, though the key is
// off: that they are there, by id, label and equipment, and nothing of where
// they are or how to sign in. A row with no usable id, a repeated one or no
// asset is left out: the id is a part of the API's paths.
func simCameras(rows CameraRows) []server.CameraOff {
	var out []server.CameraOff
	seen := map[string]bool{}
	for _, c := range rows {
		bare := camera.Camera{ID: c.ID, Asset: c.Asset, Kind: camera.KindVirtual}
		if seen[c.ID] || len(camera.Validate([]camera.Camera{bare})) > 0 {
			continue
		}
		seen[c.ID] = true
		out = append(out, server.CameraOff{ID: c.ID, Label: c.Label, Asset: c.Asset})
	}
	return out
}

// SimCameras is the project's cameras that sim-only switched off.
func (p *Project) SimCameras() []server.CameraOff {
	for _, r := range p.SimReplaced {
		if r.Key == "cameras" {
			return r.cameras
		}
	}
	return nil
}

// SimRetainFile is the file that the manifest keeps its retained values in,
// as it is written there, though sim-only keeps them elsewhere. ok is false
// for a project that has no retain: section.
func (p *Project) SimRetainFile() (name string, ok bool) {
	for _, r := range p.SimReplaced {
		if r.Key == "retain" {
			return cmp.Or(r.retainFile, "retain.json"), true
		}
	}
	return "", false
}

type simWalk struct {
	out  []SimReplaced
	seen map[string]bool
}

// value walks what may hold keys. at is the place in simKeys, shown the same
// with list positions, in the types it is inside of (a type that holds itself
// is decided where it first appears, as the table's test has it).
func (w *simWalk) value(v reflect.Value, at, shown string, in []reflect.Type) error {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return w.value(v.Elem(), at, shown, in)
	case reflect.Slice:
		kept := 0
		for i := range v.Len() {
			e := v.Index(i)
			was := e.IsZero()
			if err := w.value(e, at, fmt.Sprintf("%s[%d]", shown, i), in); err != nil {
				return err
			}
			if e.IsZero() && !was {
				continue // all it said is off (a webhook): the entry goes too
			}
			if kept != i {
				v.Index(kept).Set(e)
			}
			kept++
		}
		if kept < v.Len() {
			v.SetLen(kept)
		}
	case reflect.Map:
		if simPlainMap(v.Type()) && v.Len() > 0 && !slices.Contains(strings.Fields(simFreeValues), at) {
			return simUndecided(shown)
		}
		names := v.MapKeys()
		slices.SortFunc(names, func(a, b reflect.Value) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		for _, k := range names { // in order: what is reported, and refused first, is
			e := reflect.New(v.Type().Elem()).Elem() // a map's value cannot be set in place
			e.Set(v.MapIndex(k))
			if err := w.value(e, at, fmt.Sprintf("%s.%v", shown, k), in); err != nil {
				return err
			}
			v.SetMapIndex(k, e)
		}
	case reflect.Interface, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		// What is in it cannot be told apart into keys.
		if !v.IsNil() && !slices.Contains(strings.Fields(simFreeValues), at) {
			return simUndecided(shown)
		}
	case reflect.Struct:
		if slices.Contains(in, v.Type()) {
			return nil
		}
		in = append(slices.Clone(in), v.Type())
		for i := range v.NumField() {
			if err := w.field(v.Type().Field(i), v.Field(i), at, shown, in); err != nil {
				return err
			}
		}
	}
	return nil
}

// simPlainMap reports a mapping whose values hold no keys of their own, so
// that its names are keys the project makes up and no row decides.
func simPlainMap(t reflect.Type) bool {
	if t.Kind() != reflect.Map {
		return false
	}
	e := t.Elem()
	for e.Kind() == reflect.Pointer || e.Kind() == reflect.Slice {
		e = e.Elem()
	}
	return e.Kind() != reflect.Struct && e.Kind() != reflect.Interface && e.Kind() != reflect.Map
}

func (w *simWalk) field(f reflect.StructField, v reflect.Value, at, shown string, in []reflect.Type) error {
	if v.IsZero() {
		return nil
	}
	typ := in[len(in)-1]
	keys, inline := simFieldKeys(typ, f)
	if inline {
		return w.value(v, at, shown, in)
	}
	below := func(s, name string) string { return strings.TrimPrefix(s+"."+name, ".") }
	if len(keys) == 0 {
		if _, ok := simHandKeys[typ.String()][f.Name]; ok || slices.Contains(strings.Fields(simNoKey[typ.String()]), f.Name) {
			return nil
		}
		return simUndecided(below(shown, f.Name))
	}
	// A field that several keys set is what the strictest of them allows.
	name, do := keys[0], simKeep
	for _, k := range keys {
		d, ok := simRowKey(at, k)
		if !ok {
			return simUndecided(below(shown, k))
		}
		if d != simKeep {
			name, do = k, d
		}
	}
	switch do {
	case simKeep:
		return w.value(v, below(at, name), below(shown, name), in)
	case simDriver, simChannel:
	case simState:
		// The section stays, so the project still has what it asks for; the
		// paths in it go.
		if v.Kind() == reflect.Pointer {
			v.Set(reflect.New(v.Type().Elem()))
		} else {
			v.SetZero()
		}
		w.add(below(shown, name), SimActionState)
	default:
		v.SetZero()
		w.add(below(shown, name), SimActionOff)
	}
	return nil
}

func simUndecided(key string) error {
	return &SimError{ID: SimUndecidedKey, Msg: fmt.Sprintf("%s: nobody has decided yet what this key may do in sim-only, so it is refused there", key)}
}

func (w *simWalk) add(key, action string) {
	if !w.seen[key] {
		w.seen[key] = true
		w.out = append(w.out, SimReplaced{Key: key, Action: action})
	}
}

// simBuildDriver is buildDriver in sim-only, after its checks of the entry
// itself: handled is false for a driver that runs as it is.
func simBuildDriver(d DriverConfig) (drv nio.Driver, handled bool, err error) {
	if simMode.Load() == nil {
		return nil, false, nil
	}
	do, ok := simDriverFor(d.Type)
	switch {
	case !ok:
		return nil, true, &SimError{ID: SimUndecidedDriver, Msg: fmt.Sprintf("driver type %q: nobody has decided yet what it may do in sim-only, so it is refused there", d.Type)}
	case do == simRun:
		return nil, false, nil
	}
	return newSimulated(d), true, nil
}

// simOffline is what stands in for the simulated drivers of a project whose
// person wants them not connected (SimDriversOffline): one driver that never
// reached its devices. It delivers the companions a real one owns, and says of
// every other tag that nothing has arrived. What the program writes goes
// nowhere: there is no device to read it back from.
type simOffline struct {
	in  []string
	own nio.Values
	q   map[string]nio.Quality
}

func (d *simOffline) ReadInputs() (nio.Values, error) { return maps.Clone(d.own), nil }
func (d *simOffline) WriteOutputs(nio.Values) error   { return nil }
func (d *simOffline) Quality() map[string]nio.Quality { return d.q }
func (d *simOffline) InputNames() []string            { return d.in }

// simMembers gives the simulated driver of a set every key of the instances'
// members, which no driver that runs as it is has. The runtime refuses an
// instance with a key that no driver has, and a driver with one that is no key
// (runtime's instanceKeysClaimed).
func simMembers(s *simulatedBeside, wired *wirebind.Set) {
	in, out := wired.DriverKeys()
	s.inputs = append(s.inputs, in...)
	s.outputs = append(s.outputs, out...)
}

// simOfflineBeside is simOffline in a set that has others too, as
// simulatedBeside is simulated.
type simOfflineBeside struct {
	*simOffline
	outputs []string
}

func (d *simOfflineBeside) OutputNames() []string { return d.outputs }

// simOwn is what a driver that never reached its device delivers of itself,
// by the end of a companion's name. The driver's own manifest can give one
// another name, and nobody reads that here: such a tag is an input like any.
var simOwn = map[string]any{
	"__Online":        false,
	"__Outages":       int64(0),
	"__WatchdogTrips": int64(0),
	"__LastPollMs":    int64(0),
	"__LastBirthMs":   int64(0),
	"__ReportedGood":  false,
}

// SimDriversOffline turns a loaded project's simulated drivers over, from
// devices that answer to devices that were never reached. It is for the person
// who starts naut to choose, and nothing in the project can.
func (p *Project) SimDriversOffline() error {
	d := &simOffline{own: nio.Values{}, q: map[string]nio.Quality{}}
	running := map[string]bool{}
	// The first one stands in for them all: oneSimulated and simulateDrivers
	// give it every input that no other driver has, so its inputs are all there are.
	var sim *simulated
	for _, n := range p.drivers {
		if s, ok := n.Driver.(*simulated); ok {
			if sim == nil {
				sim = s
			}
			for _, r := range s.running {
				running[r] = true
			}
		}
	}
	if sim == nil {
		return nil
	}
	d.in = sim.inputs
	// The keys of the instances' members are in these lists too, beside others.
	// The runtime itself says that nothing has arrived for one, and one that
	// ends in __Online is the device's, not a companion.
	member := map[string]bool{}
	in, out := p.wired.DriverKeys()
	for _, key := range slices.Concat(in, out) {
		member[key] = true
	}
	for _, name := range d.in {
		if member[name] {
			continue
		}
		if running[name] {
			d.own[name] = false
		} else if v, ok := simOwn[name[max(strings.LastIndex(name, "__"), 0):]]; ok {
			d.own[name] = v
		} else {
			d.q[name] = nio.NotConnected
		}
	}
	if multi, ok := p.Runtime.Driver.(*nio.Multi); ok {
		for _, c := range multi.Children() {
			if b, ok := c.Driver.(*simulatedBeside); ok {
				for _, name := range b.outputs {
					if !member[name] {
						d.q[name] = nio.NotConnected
					}
				}
				if _, err := multi.Replace(c.Name, &simOfflineBeside{d, b.outputs}); err != nil {
					return err
				}
			}
		}
	} else {
		for _, def := range p.Runtime.Tags {
			if def.Role == runtime.RoleOutput {
				d.q[def.Name] = nio.NotConnected
			}
		}
		p.Runtime.Driver = d
	}
	for i, r := range p.SimReplaced {
		if r.Key == "drivers" {
			p.SimReplaced[i].Action = SimActionOffline
		}
	}
	return nil
}

// simOfflineRows is a status row for each driver SimDriversOffline turned over,
// and one for a Sparkplug node, which is always off. A driver's has the kind and
// the name, and nothing of its own settings; the node's has nothing of the
// project at all.
func simOfflineRows(list []SimReplaced) []func() server.DriverStatus {
	var out []func() server.DriverStatus
	for _, r := range list {
		if r.Key != "drivers" || r.Action != SimActionOffline {
			continue
		}
		s := server.DriverStatus{Kind: r.Type, Name: r.Name, State: "offline", Message: "not connected: sim-only"}
		if s.Kind == "eip" {
			s.Kind = "ethernet-ip" // as eipStatus has it
		}
		out = append(out, func() server.DriverStatus { return s })
	}
	if slices.ContainsFunc(list, func(r SimReplaced) bool { return r.Key == "sparkplug" }) {
		out = append(out, func() server.DriverStatus {
			return server.DriverStatus{Kind: "sparkplug", Name: "sparkplug", State: "offline", Message: SimSwitchedOff}
		})
	}
	return out
}

// errSimLiveIO: a live I/O change reads the manifest's drivers anew, as they
// are in the file, and connects to them.
var errSimLiveIO = errors.New("sim-only has no real I/O to change")

// simReplaced is everything of the project that is something else now.
func simReplaced(m *Manifest, drivers []nio.NamedDriver) []SimReplaced {
	if simMode.Load() == nil {
		return nil
	}
	out := slices.Clone(m.sim)
	for _, d := range drivers {
		if s, ok := d.Driver.(*simulated); ok {
			out = append(out, SimReplaced{Key: "drivers", Name: d.Name, Type: s.typ, Action: SimActionSimulated})
		}
	}
	for _, c := range m.Channels {
		out = append(out, SimReplaced{Key: "channels", Name: c.Name, Type: strings.ToLower(c.Type), Action: SimActionOffline})
	}
	return out
}
