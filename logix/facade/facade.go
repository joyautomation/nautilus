// Package facade makes a running Allen-Bradley Logix controller answer the
// nautilus runtime's HTTP API, so the VS Code extension, the dashboard and
// any HMI built on the hmi kit treat it as a nautilus controller: live
// values, hover, the Live Values panel, set-value, and the ladder preview's
// overlay on an .L5X routine — with no change on the client side.
//
// It is the online plane of docs/design/logix-target.md §4: everything goes
// over EtherNet/IP from pure Go, so no Rockwell software is involved and it
// runs anywhere `naut` does. The pieces are the ones `naut run` already
// uses — eip.Driver polling the controller, a runtime holding the tag
// store, the server package serving it — with three differences:
//
//   - The tag set is discovered, not configured. The controller is browsed
//     at startup and every user tag it can decode is bound (module I/O
//     only on request), named the way `naut eip import` names them. After
//     a deploy it is browsed again, and tags that changed are bound anew
//     without a restart (rebrowse.go).
//   - The runtime runs no logic. Its program is empty; it exists to carry
//     the polled values into the store the server reads.
//   - A write goes to the controller, not to the store (server.Options
//     TagWriter). The next poll brings it back, which is the proof it
//     landed. Only where Options.TagWrites lets it (#1894).
//
// The program endpoints answer with what is true of a Logix controller:
// there is no nautilus source to return and nothing to warm-swap, so GET
// /api/program is 404 and the edit endpoints are 403, each naming the
// command that does the Logix version of the job.
package facade

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/codegen"
	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// Options configure a facade over one controller.
type Options struct {
	Host string
	Slot int
	Port int // EtherNet/IP TCP port; 0 = 44818
	// Tags are path.Match globs against device tag names ("Motor*",
	// "Program:MainProgram.*"). Empty binds every user tag except module
	// I/O, which is how `naut eip import` selects.
	Tags []string
	// Poll is the controller poll rate (default 250ms, the eip driver's).
	Poll time.Duration
	// Meta is tag documentation to serve on /api/meta, keyed by nautilus
	// tag name. A CIP browse cannot recover descriptions; an L5X can.
	Meta map[string]runtime.TagMeta
	// Server is passed through to server.New. Its TagWriter is replaced.
	Server server.Options
	Log    *slog.Logger
	// Program, when set, answers the program endpoints for a ladder
	// program deployed to the controller (program.go): GET returns its
	// source, PUT deploys an online edit. Without it the endpoints say
	// the program lives in Logix Designer.
	Program *ProgramPlane
	// L5X, when set, answers GET /api/logix/l5x with the controller's
	// project uploaded through logixd (l5x.go). It needs no Program: a
	// controller with no nautilus project behind it can still be viewed.
	L5X *L5XSource
	// TagWrites decides every tag-value write (POST /api/tags, Write)
	// before anything is sent: nil lets the write go, an error refuses it
	// (answered 409 unless the error has its own HTTPStatus). Left nil,
	// every write is refused (TagWritesUnset): the gate fails closed, so a
	// caller that forgets it never writes to the controller (#1894).
	TagWrites func(TagWrite) error
	// TagWritten, when set, is told of every write TagWrites let go, once
	// the controller has answered (TagWrite.Err): the project's journal
	// entry. An error from it, for a write the controller took, is
	// answered 500 saying the write went through and its entry was not
	// written (TagWrittenNotJournalled).
	TagWritten func(TagWrite) error
	// CodeWatch, when set, watches for changes to the controller's code
	// that were not deployed here (codewatch.go).
	CodeWatch *CodeWatch
}

// TagWrite is one tag-value write, as Options.TagWrites and TagWritten
// see it.
type TagWrite struct {
	// Name is the tag or member, as served whichever of its names the write
	// used (Facade.Served), and Value what the write asked for.
	Name  string
	Value any
	// Before is the tag's value as last polled (nil when it has none).
	Before any
	// Requester is who asked, through POST /api/tags; zero for Write.
	Requester Requester
	// Source is the surface the request came through, in the journal's
	// words (hmi, ide, cli, api); "" for Write.
	Source string
	// Err is the controller's answer (TagWritten only): nil, it took it.
	Err error
}

// TagWritesUnset refuses a write through a facade whose caller did not
// say what decides tag writes (Options.TagWrites is nil): a caller's bug,
// never a person's. Nothing was sent.
type TagWritesUnset struct{ Name string }

func (e *TagWritesUnset) Error() string {
	return "refusing a write of " + e.Name + ": nothing decides tag writes on this server (facade.Options.TagWrites is unset); nothing sent"
}

// HTTPStatus is 409, as every refused write.
func (e *TagWritesUnset) HTTPStatus() int { return http.StatusConflict }

// TagWrittenNotJournalled is a write the controller took whose journal
// entry (Options.TagWritten) could not be written.
type TagWrittenNotJournalled struct {
	Name string
	Err  error
}

func (e *TagWrittenNotJournalled) Error() string {
	return "the write of " + e.Name + " went through (the controller took it), but its audit entry was not written: " + e.Err.Error()
}

func (e *TagWrittenNotJournalled) Unwrap() error { return e.Err }

// HTTPStatus is 500: the server could not do all it must.
func (e *TagWrittenNotJournalled) HTTPStatus() int { return http.StatusInternalServerError }

// refusedWrite is a write Options.TagWrites refused: 409 unless the
// refusal has its own status.
type refusedWrite struct{ err error }

func (e refusedWrite) Error() string { return e.err.Error() }
func (e refusedWrite) Unwrap() error { return e.err }
func (e refusedWrite) HTTPStatus() int {
	var hs interface{ HTTPStatus() int }
	if errors.As(e.err, &hs) {
		return hs.HTTPStatus()
	}
	return http.StatusConflict
}

// Facade is a running Logix-backed nautilus API.
type Facade struct {
	opts Options
	log  *slog.Logger
	w    *writer
	prog *programPlane
	l5x  *l5xCache
	ring *audit.Ring // the recent audit entries, kept from set to set
	// bg bounds the facade's own background work (an upload); stop ends it
	// when Run returns.
	bg   context.Context
	stop context.CancelFunc

	mu      sync.Mutex
	cur     *tagSet // what is served now (tagset.go)
	rebinds int     // how many times it was replaced
	note    string  // why the tags bound may not be the controller's
	code    codeState
	presets *PresetChange // presetwatch.go
	// presetsAgree says the last compare of the presets found none that
	// differ: the editor forgets a Not now on it (presetwatch.go).
	presetsAgree bool
	// presetCompares counts the presets' compares that read the tags.
	presetCompares atomic.Int64

	// wmu: a write holds it shared, a swap of the set exclusively.
	wmu sync.RWMutex

	// browse browses the controller again (rebrowse.go) when kick asks;
	// settle is how long before a browse that found other tags is
	// confirmed, and retry the longest wait after one that failed.
	browse        func(context.Context) (*logix.BrowseResult, error)
	kick          chan struct{}
	settle, retry time.Duration
	// slow is how often what is not worth retrying is tried all the same:
	// a browse that keeps missing the same types, a controller without
	// change counters.
	slow time.Duration
	// codeEvery is how often the change counters are read.
	codeEvery time.Duration
	// sentLimit is how long a terminal's deploy that has not said it ended
	// may account for a change: past it, it was killed.
	sentLimit time.Duration
}

// emptyProgram is the runtime's program: the controller runs the logic.
const emptyProgram = "PROGRAM Logix\nEND_PROGRAM\n"

// New browses the controller and builds the facade. It does not start
// polling; Run does. The browse is the one step that must reach the
// controller up front, because the tag set comes from it.
func New(ctx context.Context, o Options) (*Facade, error) {
	if o.Host == "" {
		return nil, errors.New("facade: a controller host is required")
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	br, err := browseController(ctx, o)
	if err != nil {
		return nil, err
	}
	gen, err := codegen.Generate(br, codegen.Options{Patterns: o.Tags, Host: o.Host, Slot: o.Slot})
	if err != nil {
		if !controllerHasNoTags(br, o, err) {
			if len(br.SkippedScopes) > 0 {
				return nil, fmt.Errorf("browse %s: %w, but the tag list of %s could not be read, so the controller may have tags there: check the connection and start serve again", o.Host, err, strings.Join(br.SkippedScopes, ", "))
			}
			return nil, fmt.Errorf("browse %s: %w", o.Host, err)
		}
		// A new or blank project has no tags yet (module I/O tags aside,
		// which serve binds only when --tags names them). Serve with a
		// project is how VS Code downloads, so it starts with none bound
		// (#2160); the browse after a deploy binds what it brought.
		o.Log.Info("logix serve: the controller has no tags yet; a download from the editor brings them", "host", o.Host)
		gen = codegen.Output{}
	}
	f := &Facade{opts: o, log: o.Log, ring: o.Server.AuditRing, kick: make(chan struct{}, 1), settle: 2 * time.Second, retry: 30 * time.Second, slow: 10 * time.Minute, codeEvery: codeEvery, sentLimit: 15 * time.Minute,
		browse: func(ctx context.Context) (*logix.BrowseResult, error) { return browseController(ctx, o) }}
	if f.ring == nil {
		f.ring = audit.NewRing(0)
	}
	// Not New's ctx: the serve cancels that once the browse is done.
	f.bg, f.stop = context.WithCancel(context.Background())
	f.w = newWriter(o, gen.Manifest)
	f.w.who = func(ctx context.Context, name string) TagWrite {
		tw, _ := ctx.Value(tagWhoKey{}).(TagWrite)
		if v, ok := f.Runtime().Tags().ReadPath(name); ok {
			switch v.(type) {
			case bool, string, float32, float64, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
				tw.Before = v // a scalar; a whole struct is never written
			}
		}
		return tw
	}
	if o.L5X != nil {
		f.l5x = newL5XCache(f.bg, *o.L5X)
	}
	if o.Program != nil {
		f.prog = &programPlane{cfg: *o.Program, source: o.Program.Source, auth: func(r *http.Request, perm string) (int, string) { return f.current().srv.Authorize(r, perm, "") }}
		f.prog.principal = func(r *http.Request) string { return f.current().srv.PrincipalOf(r) }
		f.prog.deployed = f.deployed
		f.prog.outside = func() time.Time {
			if c := f.codeState().Change; c != nil {
				return time.UnixMilli(c.AtMs)
			}
			return time.Time{}
		}
		if o.Program.Recorded != nil {
			if f.prog.rec, err = newRecordedState(o.Program.Recorded); err != nil {
				return nil, err
			}
		}
	}
	first, err := f.build(gen)
	if err != nil {
		return nil, err
	}
	f.cur = first
	return f, nil
}

// deployed is told of a deploy through serve that may have changed the
// controller's program (programPlane.changed).
func (f *Facade) deployed() {
	// What the controller refused while it was being changed (a download
	// refuses every tag until it is done) is asked for again (#1629).
	f.current().drv.RetryRefused()
	if f.l5x != nil {
		// The copy no longer shows what runs.
		f.l5x.refresh()
	}
	// Its tags may not be the ones bound any more.
	f.Refresh()
}

func dial(ctx context.Context, o Options) (*logix.Controller, error) {
	lopts := []logix.Option{logix.WithSlot(o.Slot), logix.WithLogger(o.Log)}
	if o.Port != 0 {
		lopts = append(lopts, logix.WithPort(o.Port))
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return logix.Dial(dctx, o.Host, lopts...)
}

// Tags is the number of controller tags bound.
func (f *Facade) Tags() int { return len(f.current().drv.InputNames()) }

// Skipped lists the tags the browse found but could not bind, with why.
func (f *Facade) Skipped() []string { return f.current().skipped }

// Run polls the controller and serves frames until ctx is cancelled, and
// binds the controller's tags again when Refresh asks and they changed.
func (f *Facade) Run(ctx context.Context) {
	defer f.stop()
	defer f.w.close()
	f.current().start()
	defer func() { f.current().stop() }()
	if f.opts.CodeWatch != nil {
		done := make(chan struct{})
		go func() { defer close(done); f.watchCode(ctx) }()
		defer func() { <-done }()
		if f.opts.CodeWatch.Presets != nil {
			done := make(chan struct{})
			go func() { defer close(done); f.watchPresets(ctx) }()
			defer func() { <-done }()
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.kick:
			f.rebind(ctx)
		}
	}
}

// routes is the API over s: its server's, with the facade's own in front.
func (f *Facade) routes(s *tagSet) http.Handler {
	api := s.srv.Handler()
	mux := http.NewServeMux()
	mux.Handle("/", api)
	mux.Handle("POST /api/tags", f.tagRoute(s, api))
	if f.prog != nil {
		mux.HandleFunc("GET /api/program", f.prog.get)
		mux.Handle("PUT /api/program", s.srv.Audited("program.edit", f.prog.auditTarget(false), f.prog.put))
		mux.Handle("POST /api/logix/deploy", s.srv.AuditedStream("logix.deploy", f.prog.auditTarget(true), f.prog.deployStream))
		mux.Handle("POST /api/logix/run", s.srv.Audited("logix.run", f.prog.auditTarget(false), f.prog.runAfter))
	} else {
		mux.HandleFunc("GET /api/program", programGone)
		mux.Handle("PUT /api/program", s.srv.Audited("program.edit", nil, programLocked))
		mux.Handle("POST /api/logix/deploy", s.srv.AuditedStream("logix.deploy", nil, noProject))
		mux.Handle("POST /api/logix/run", s.srv.Audited("logix.run", nil, noProject))
	}
	if f.l5x != nil {
		// The copy is a read: the server's read gate (GuardHost) decides
		// it. Starting an upload takes the edit permission, by either route.
		mayUpload := func(r *http.Request) (int, string) { return s.srv.Authorize(r, server.PermEdit, "") }
		// Without an auth: block there are no permissions: whoever may
		// read starts the first upload. Authorize would apply the write
		// rule there, which asks a GET for NAUTILUS_TOKEN.
		getMayUpload := mayUpload
		if f.opts.Server.Auth == nil {
			getMayUpload = func(*http.Request) (int, string) { return 0, "" }
		}
		mux.HandleFunc("GET /api/logix/l5x", f.l5x.getRoute(getMayUpload))
		mux.HandleFunc("POST /api/logix/l5x/refresh", f.l5x.refreshRoute(mayUpload))
	} else {
		mux.HandleFunc("GET /api/logix/l5x", noL5X)
		mux.HandleFunc("POST /api/logix/l5x/refresh", noL5X)
	}
	// The landing page is a gateway's, not the runtime's (gateway.go):
	// the runtime here runs no logic, so its scan figures would be about
	// this machine and read as the controller's.
	mux.HandleFunc("GET /{$}", gatewayPage)
	mux.HandleFunc("GET /_nautilus/{$}", gatewayPage)
	mux.HandleFunc("GET /api/logix/gateway", f.gatewayJSON)
	mux.HandleFunc("GET /api/program/history", programGone)
	mux.Handle("POST /api/program/rollback", s.srv.Audited("program.rollback", nil, programLocked))
	mux.Handle("POST /api/program/activate", s.srv.Audited("program.activate", nil, programLocked))
	// The facade's own routes (the program source among them) keep the
	// server's Host rule (#819), as the server's routes do.
	return s.srv.GuardHost(mux)
}

// The messages are what the extension shows: it surfaces a refused
// download's error verbatim ("download rejected — …").
const (
	msgNoSource = "this is a Logix controller: its program lives in Logix Designer, " +
		"not as nautilus source. Compare it with the repo's L5X using `naut logix drift`."
	msgNoEdit = "this is a Logix controller, which nautilus does not warm-swap. " +
		"Edit rungs online with `naut logix push --comm-path`, or download a " +
		"project with `naut logix download`."
	msgNoProject = "this `naut logix serve` has no project to deploy: restart it with " +
		"`--project <dir>` (a nautilus project with a target: logix section)"
)

func programGone(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, msgNoSource)
}

func programLocked(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusForbidden, msgNoEdit)
}

func noProject(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, msgNoProject)
}

func writeJSON(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	fmt.Fprintf(w, "{\"error\":%q}\n", msg)
}

// driverStatus reports the poll connection, plus the write connection's
// last failure — a write path that is failing while the polls succeed would
// otherwise be invisible until someone tried to set a value.
func (f *Facade) driverStatus() []server.DriverStatus { return f.statusOf(f.current()) }

func (f *Facade) statusOf(set *tagSet) []server.DriverStatus {
	h := set.drv.Health()
	s := server.DriverStatus{
		Kind:      "ethernet-ip",
		Name:      h.Host,
		Detail:    fmt.Sprintf("%s · slot %d · Logix facade", h.Host, h.Slot),
		LastError: h.LastError,
		SinceMs:   h.SinceMs,
	}
	switch {
	case h.Connected:
		s.State = "connected"
		s.Message = fmt.Sprintf("Polling %d tags", h.Tags)
	case h.LastError != "":
		s.State = "error"
		s.Message = "Connect failed — retrying"
	default:
		s.State = "connecting"
		s.Message = "Connecting to controller"
	}
	if werr := f.w.lastError(); werr != "" && s.State == "connected" {
		s.State = "degraded"
		s.Message = "Polling, but the last write failed"
		s.LastError = werr
	}
	// Tags that could not be read or bound again after a deploy outrank
	// both: what is polled may not be what the controller has (rebrowse.go).
	if note := f.tagsNote(); note != "" {
		if s.State == "connected" {
			s.State = "degraded"
		}
		s.Message = note
	}
	if c := f.codeState().Change; c != nil {
		s.Extra = map[string]any{"codeChange": *c}
	}
	pc, agree := f.presetState()
	if c := pc; c != nil {
		if s.Extra == nil {
			s.Extra = map[string]any{}
		}
		s.Extra["presetChange"] = *c
	}
	if p := f.opts.Program; p != nil && p.Controller != "" && agree {
		if s.Extra == nil {
			s.Extra = map[string]any{}
		}
		s.Extra["presetsAgree"] = p.Controller
	}
	return []server.DriverStatus{s}
}

// ── writes ──────────────────────────────────────────────────────────────

// writer sends tag writes to the controller over its own connection, so a
// write never waits behind a poll cycle and a slow write never stalls the
// polls. It dials lazily and redials after the connection breaks.
//
// Writes are rare and the connection carries nothing between them, so the
// far end closes it: the Forward Open asks for a 32 s connection timeout,
// and a controller (or `naut logix emulate`, at 30 s) drops a session that
// has been quiet that long. The writer only finds out by writing, so a
// connection idle past writerIdle is replaced before the write, and a write
// that still fails in transport is retried once on a fresh connection.
// Retrying is safe: a write sets a value, so sending it twice is the same
// as sending it once.
type writer struct {
	o     Options
	names names
	idle  time.Duration // replace the connection after this long unused
	// who is who asks for the write of name, and its value before
	// (what tagRoute put on ctx, the store); nil for none.
	who func(ctx context.Context, name string) TagWrite

	mu       sync.Mutex
	ctrl     *logix.Controller
	lastUsed time.Time
	err      string
}

// writerIdle is under both the 32 s connection timeout serve asks for and
// the emulator's 30 s session timeout.
const writerIdle = 20 * time.Second

func newWriter(o Options, m eip.Manifest) *writer {
	return &writer{o: o, names: newNames(m), idle: writerIdle}
}

// badRequest is a write that could never succeed, as opposed to one the
// controller failed.
type badRequest string

func (e badRequest) Error() string   { return string(e) }
func (e badRequest) HTTPStatus() int { return http.StatusBadRequest }

func (w *writer) write(ctx context.Context, name string, value any) error {
	// One name from here on, the served one: what it held before, the gate,
	// the journal and the refusals all speak of the same tag.
	name, _ = w.names.of(name)
	tw := TagWrite{Name: name, Value: value}
	if w.who != nil {
		who := w.who(ctx, name)
		tw.Before, tw.Requester, tw.Source = who.Before, who.Requester, who.Source
	}
	// The gate first: a refused write resolves nothing and dials nothing.
	if w.o.TagWrites == nil {
		return &TagWritesUnset{Name: name}
	}
	if err := w.o.TagWrites(tw); err != nil {
		return refusedWrite{err}
	}
	err := w.send(name, value)
	if w.o.TagWritten != nil {
		tw.Err = err
		if jerr := w.o.TagWritten(tw); jerr != nil && err == nil {
			return &TagWrittenNotJournalled{Name: name, Err: jerr}
		}
	}
	return err
}

// send writes value to the controller's name.
func (w *writer) send(name string, value any) error {
	if _, isObject := value.(map[string]any); isObject {
		return badRequest("a Logix write sets one value: name the member (" + name + ".Member)")
	}
	device, code, err := w.resolve(name)
	if err != nil {
		return err
	}
	data, err := logix.EncodeScalar(code, value)
	if err != nil {
		return badRequest(fmt.Sprintf("%s: %v", name, err))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stale := w.ctrl != nil && w.idle > 0 && time.Since(w.lastUsed) > w.idle
	for attempt := 0; ; attempt++ {
		if w.ctrl == nil || w.ctrl.Broken() || stale {
			stale = false
			if err := w.redial(ctx); err != nil {
				return err
			}
		}
		err := w.ctrl.WriteTag(ctx, device, code, 1, data)
		if err == nil {
			w.lastUsed = time.Now()
			w.err = ""
			return nil
		}
		w.err = fmt.Sprintf("write %s: %v", device, err)
		var cipErr *logix.CIPError
		if errors.As(err, &cipErr) {
			if cipErr.Permanent() {
				// The controller understood and refused: a constant, a
				// read-only tag, a type it will not take. Not a transport
				// failure, so it says nothing about the connection.
				return badRequest(fmt.Sprintf("the controller refused %s: %v", device, err))
			}
			return err
		}
		if attempt > 0 || ctx.Err() != nil {
			return err
		}
		// A transport failure: the connection went away under us. Once
		// more, on a new one.
		stale = true
	}
}

// redial replaces the write connection. Called with w.mu held.
func (w *writer) redial(ctx context.Context) error {
	if w.ctrl != nil {
		_ = w.ctrl.Close()
	}
	ctrl, err := dial(ctx, w.o)
	if err != nil {
		w.ctrl = nil
		w.err = err.Error()
		return fmt.Errorf("connect to %s: %w", w.o.Host, err)
	}
	w.ctrl = ctrl
	w.lastUsed = time.Now()
	return nil
}

// resolve maps a tag's served name, optionally with a dotted member path
// and array indexes ("TRS.Header.Valid", "Recipe.Steps[3]"), to the device
// path and the elementary type the controller expects.
func (w *writer) resolve(name string) (string, uint16, error) {
	root, rest, _ := strings.Cut(name, ".")
	rootName, rootIdx := splitIndex(root)
	b, ok := w.names.served[rootName]
	if !ok {
		return "", 0, badRequest(fmt.Sprintf("no tag named %s on this controller", rootName))
	}
	device := b.Device + rootIdx
	typ := b.Type
	if b.ArrayLen > 0 && rootIdx == "" {
		return "", 0, badRequest(fmt.Sprintf("%s is an array: write one element (%s[0])", rootName, rootName))
	}
	for rest != "" {
		var seg string
		seg, rest, _ = strings.Cut(rest, ".")
		field, idx := splitIndex(seg)
		f, ok := fieldOf(w.names.types[typ], field)
		if !ok {
			return "", 0, badRequest(fmt.Sprintf("%s has no member %s", typ, field))
		}
		if f.ArrayLen > 0 && idx == "" {
			return "", 0, badRequest(fmt.Sprintf("%s is an array: write one element", field))
		}
		device += "." + f.DeviceName() + idx
		typ = f.Type
	}
	if typ == "STRING" {
		return "", 0, badRequest(name + " is a STRING, which cannot be set from here yet")
	}
	ti, ok := logix.TypeByName(typ)
	if !ok {
		return "", 0, badRequest(fmt.Sprintf("%s is a %s: write one of its members", name, typ))
	}
	return device, ti.Code, nil
}

// fieldOf finds a member by its served name or the controller's own
// (`retain_` and `retain`), case-insensitively — Logix names are.
func fieldOf(td eip.TypeDef, name string) (eip.FieldDef, bool) {
	for _, f := range td.Fields {
		if fold(f.Name) == fold(name) || fold(f.DeviceName()) == fold(name) {
			return f, true
		}
	}
	return eip.FieldDef{}, false
}

// splitIndex splits "Steps[3]" into "Steps" and "[3]".
func splitIndex(seg string) (string, string) {
	if i := strings.IndexByte(seg, '['); i >= 0 {
		return seg[:i], seg[i:]
	}
	return seg, ""
}

func (w *writer) lastError() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (w *writer) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctrl != nil {
		_ = w.ctrl.Close()
		w.ctrl = nil
	}
}

// Runtime is the mirror store the controller's values are polled into —
// what a live acceptance run reads (acceptance.Live). Binding the tags
// again replaces it; without a deploy through this facade or a Refresh,
// that never happens.
func (f *Facade) Runtime() *runtime.Runtime { return f.current().rt }

// Write sends one value to the controller, the way an authorized POST
// /api/tags does: through Options.TagWrites first.
func (f *Facade) Write(name string, value any) error {
	return f.writeTo(context.Background(), f.current(), name, value)
}

// tagWhoKey carries, on a POST /api/tags request's context, who asks and
// through which surface (a TagWrite with only those set).
type tagWhoKey struct{}

// tagRoute is POST /api/tags: the server's route, with who asks put on
// the request's context, where the writer's hooks see it. Nothing is
// held across the request, so a client slow to send its body blocks no
// other write (the writer's own lock covers only the send).
func (f *Facade) tagRoute(s *tagSet, api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := TagWrite{Requester: Requester{Caller: s.srv.PrincipalOf(r), From: r.RemoteAddr}, Source: sourceOf(r)}
		api.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), tagWhoKey{}, who)))
	})
}

// sourceOf is the surface r came through, as the server's journal names
// it: the X-Nautilus-Client a client says, else hmi for a browser page,
// else api.
func sourceOf(r *http.Request) string {
	switch c := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Nautilus-Client"))); c {
	case "hmi", "ide", "cli", "api":
		return c
	}
	if r.Header.Get("Origin") != "" {
		return "hmi"
	}
	return "api"
}

// Ready blocks until the first poll has landed, or ctx ends.
func (f *Facade) Ready(ctx context.Context) error {
	for {
		if s := f.current(); s.drv.Health().Connected && len(s.rt.Tags().Snapshot()) > 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// controllerHasNoTags says whether a browse that bound nothing (err from
// codegen.Generate) found a controller that has no tags to bind, so serve
// may start with none.
//
// Only with a project (o.Program): serving a project is how VS Code
// downloads one, and a first download is what an empty controller needs.
// Without a project serve has nothing to show or to deploy, so it refuses.
//
// Only when every program scope was read: a scope whose tag list failed
// (a dropped link, a timeout) leaves its tags out of the browse, and a
// controller running a program would pass for empty.
func controllerHasNoTags(br *logix.BrowseResult, o Options, err error) bool {
	if o.Program == nil || !errors.Is(err, codegen.ErrNoTagsMatched) || len(br.SkippedScopes) > 0 {
		return false
	}
	// A --tags filter that matches nothing on a controller with tags is
	// a mistake to report, not an empty controller.
	return len(br.Symbols) == 0 || len(o.Tags) == 0
}
