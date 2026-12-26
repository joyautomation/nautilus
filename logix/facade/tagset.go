package facade

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/codegen"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// tagSet is one set of controller tags and what serves it: the driver that
// polls them, the runtime that carries them and the API server over it.
// All three fix their tags when they are built, so a controller whose tags
// changed gets a new set, and the facade puts it in the old one's place
// (rebrowse.go). What must outlive a set is the facade's: the program
// plane, the uploaded L5X, the write connection and the audit list.
type tagSet struct {
	manifest eip.Manifest
	names    names
	skipped  []string
	drv      *eip.Driver
	rt       *runtime.Runtime
	srv      *server.Server
	handler  http.Handler
	ctx      context.Context // ends when the set is replaced
	cancel   context.CancelFunc
	done     chan struct{} // closed when all of it has stopped
}

// build makes the set for out. It reaches nothing: start does.
func (f *Facade) build(out codegen.Output) (*tagSet, error) {
	o, m := f.opts, out.Manifest
	dopts := []eip.Option{eip.WithSlot(o.Slot), eip.WithLogger(o.Log)}
	if o.Port != 0 {
		dopts = append(dopts, eip.WithPort(o.Port))
	}
	if o.Poll > 0 {
		dopts = append(dopts, eip.WithScanRate(o.Poll))
	}
	drv, err := eip.New(o.Host, m, dopts...)
	if err != nil {
		return nil, err
	}
	s := &tagSet{manifest: m, names: newNames(m), skipped: out.Skipped, drv: drv, done: make(chan struct{})}
	s.rt, err = runtime.New(runtime.Options{
		Program: emptyProgram,
		Driver:  drv,
		Inputs:  drv.InputNames(),
		Meta:    s.names.meta(o.Meta),
	})
	if err != nil {
		return nil, err
	}
	sopts := o.Server
	sopts.AuditRing = f.ring
	if f.current() != nil {
		// The first set's server journals a change of the certificate,
		// for as long as serve runs: one entry, however many sets.
		sopts.TLS = nil
	}
	sopts.TagWriter = nil
	sopts.TagWriterContext = func(ctx context.Context, name string, value any) error { return f.writeTo(ctx, s, name, value) }
	sopts.Drivers = func() []server.DriverStatus { return f.statusOf(s) }
	// The runtime runs no program, so it declares no types: /api/meta takes
	// the browsed ones, and a client sees which tags are instances of which
	// Add-On Instruction (the editor's instance picker).
	fronted := server.Fronted{}
	if sopts.Fronted != nil {
		fronted = *sopts.Fronted
	}
	if fronted.TagTypes == nil {
		fronted.TagTypes = drv.TagTypes
	}
	sopts.Fronted = &fronted
	s.srv = server.New(s.rt, sopts)
	s.handler = f.routes(s)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// start polls the controller and serves frames until stop.
func (s *tagSet) start() {
	s.drv.Start(s.ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s.rt.Run(s.ctx) }()
	go func() { defer wg.Done(); s.srv.Run(s.ctx) }()
	go func() { wg.Wait(); s.drv.Stop(); close(s.done) }()
}

// stop ends the set, its open /api/stream connections included, and waits
// for it.
func (s *tagSet) stop() {
	s.cancel()
	<-s.done
}

// firstRead waits until every tag of the set has been read and is in its
// store, at most limit. False when ctx ended.
func (s *tagSet) firstRead(ctx context.Context, limit time.Duration) bool {
	ctx2, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for !s.drv.Health().Primed {
		if !sleep(ctx2, 10*time.Millisecond) {
			return ctx.Err() == nil
		}
	}
	// A scan that began after the read carries it into the store.
	for n := s.rt.Stats().Count; s.rt.Stats().Count < n+2; {
		if !sleep(ctx2, 10*time.Millisecond) {
			return ctx.Err() == nil
		}
	}
	return true
}

// current is the set being served; nil only while New builds the first.
func (f *Facade) current() *tagSet {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// tagsRebound refuses a write that reached the set just replaced: the tag
// may be of another type now, and the client still shows the old one.
type tagsRebound struct{}

func (tagsRebound) Error() string {
	return "the controller's tags changed and serve has just bound the new ones: nothing sent; look at the value and try again"
}
func (tagsRebound) HTTPStatus() int { return http.StatusServiceUnavailable }

// writeTo writes for a request s's server took. A swap waits for the
// writes in flight.
func (f *Facade) writeTo(ctx context.Context, s *tagSet, name string, value any) error {
	f.wmu.RLock()
	defer f.wmu.RUnlock()
	if f.current() != s {
		return tagsRebound{}
	}
	return f.w.write(ctx, name, value)
}

// swap puts a set for out in the current one's place. The new one is built
// and has read its tags before the old one stops, so a failure leaves the
// old one serving and nobody sees a tag without a value. deploys is
// noDeploy's count from before out was read: when a deploy has begun since,
// nothing is replaced (errDeployBegan).
func (f *Facade) swap(ctx context.Context, out codegen.Output, deploys int) error {
	if f.deployBegan(deploys) {
		return errDeployBegan // do not even dial a controller being changed
	}
	next, err := f.build(out)
	if err != nil {
		return err
	}
	next.start()
	// Past the limit it is served all the same: the controller has been
	// seen with these tags twice, and the driver goes on trying.
	if !next.firstRead(ctx, firstReadLimit) {
		next.stop()
		return ctx.Err()
	}
	f.wmu.Lock()
	// A deploy begins under the program plane's lock, so held here none can
	// begin between this check and the change of sets. It comes after wmu,
	// never before: that one waits for the writes in flight.
	if p := f.prog; p != nil {
		p.mu.Lock()
		if p.changes != deploys {
			p.mu.Unlock()
			f.wmu.Unlock()
			next.stop()
			return errDeployBegan
		}
	}
	f.mu.Lock()
	old := f.cur
	f.cur = next
	f.rebinds++
	f.note = "" // these are the controller's tags
	f.mu.Unlock()
	if f.prog != nil {
		f.prog.mu.Unlock()
	}
	f.w.names = next.names
	f.wmu.Unlock()
	old.stop()
	return nil
}

// firstReadLimit bounds the wait for a new set's first read.
const firstReadLimit = 10 * time.Second

// Handler is the nautilus API over the tags bound now, with the program
// endpoints answered for a controller whose program lives in Logix
// Designer.
//
// A request stays with the set that took it. When that set is replaced
// only its /api/stream connections end, so the client connects again and
// gets the new tags; a deploy still streaming goes on to its end.
func (f *Facade) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := f.current()
		if strings.TrimSuffix(r.URL.Path, "/") == "/api/stream" {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			defer context.AfterFunc(s.ctx, cancel)()
			r = r.WithContext(ctx)
		}
		s.handler.ServeHTTP(w, r)
	})
}

// sleep waits d; false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
