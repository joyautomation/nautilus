package facade

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip/cip"
	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// watchRig is a rig whose facade watches the controller's code, once the
// watch has its first value. sent lists the terminal's deploys.
func watchRig(t *testing.T, plane *ProgramPlane, sent func() []SentDeploy, before func(*rig)) *rig {
	t.Helper()
	r := startRig(t, spec(), plane, func(r *rig) {
		r.f.opts.CodeWatch = &CodeWatch{Sent: sent}
		if before != nil {
			before(r)
		}
	})
	waitFor(t, "the watch reads", func() bool { return r.f.codeState().Watch == watching })
	r.ticks()
	return r
}

// ticks waits for as many reads of the counters as a change needs to settle
// and be judged, and then some.
func (r *rig) ticks() {
	n := r.srv.CounterReads() + 5
	for end := time.Now().Add(20 * time.Second); r.srv.CounterReads() < n && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
}

// moved moves the emulator's first counter by n, as steps of an online edit.
func (r *rig) moved(n uint16) {
	r.counters.Edits += n
	r.srv.SetCounters(r.counters)
}

// downloaded gives the counters a download's values.
func (r *rig) downloaded() {
	r.counters.Edits = 0
	r.counters.Download += 1000
	r.counters.Fourth++
	r.counters.Tenth++
	r.srv.SetCounters(r.counters)
}

// liveChanges gives the first change a live stream carries on its driver
// block: the editor's (no query), or one of deltas.
func liveChanges(t *testing.T, base, query string) <-chan CodeChange {
	t.Helper()
	res, err := http.Get(base + "/api/stream" + query)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	out := make(chan CodeChange, 1)
	go func() {
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var f struct {
				Drivers []struct {
					Extra struct {
						CodeChange *CodeChange `json:"codeChange"`
					} `json:"extra"`
				} `json:"drivers"`
			}
			b, _ := strings.CutPrefix(sc.Text(), "data: ")
			if json.Unmarshal([]byte(b), &f) == nil && len(f.Drivers) > 0 && f.Drivers[0].Extra.CodeChange != nil {
				out <- *f.Drivers[0].Extra.CodeChange
				return
			}
		}
	}()
	return out
}

// change is what the gateway says of a change made elsewhere.
func change(t *testing.T, r *rig) *CodeChange {
	t.Helper()
	return gateway(t, r.url).CodeChange
}

// An edit or a download made in Studio 5000 is reported, once, and what it
// added to the tags is bound with no restart. Nothing is written.
func TestCodeChangedElsewhereIsReported(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(*rig)
	}{
		{"online edit", func(r *rig) { r.moved(2) }},
		{"download", func(r *rig) { r.downloaded() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := watchRig(t, projectPlane(), nil, nil)
			if ch := change(t, r); ch != nil {
				t.Fatalf("a change reported before there was one: %+v", ch)
			}
			early, delta := liveChanges(t, r.url, ""), liveChanges(t, r.url, "?delta=1&blocks=delta")
			r.load(t, changedSpec())
			c.do(r)
			waitFor(t, "the change reported", func() bool { return change(t, r) != nil })
			waitFor(t, "the new tag bound", func() bool { _, ok := state(t, r.url)["Level"]; return ok })
			first := *change(t, r)
			for name, live := range map[string]<-chan CodeChange{
				"a live stream open all the while": early, "one opened later": liveChanges(t, r.url, ""),
				"a delta stream open all the while": delta, "one opened later, of deltas": liveChanges(t, r.url, "?delta=1&blocks=delta"),
			} {
				select {
				case got := <-live:
					if got != first {
						t.Errorf("%s got %+v, want %+v", name, got, first)
					}
				case <-time.After(5 * time.Second):
					t.Errorf("%s never got the change", name)
				}
			}
			r.ticks()
			if ch := change(t, r); *ch != first || first.ID == "" || first.Controller != projectPlane().Controller {
				t.Errorf("the change became %+v, was %+v", ch, first)
			}
			// Another step of the same edit is another change.
			r.moved(2)
			waitFor(t, "the next change", func() bool { return change(t, r).ID != first.ID })
			if w := r.srv.Writes(); len(w) != 0 {
				t.Errorf("the watch wrote %v", w)
			}
		})
	}
}

// What serve deployed itself is no change made elsewhere: online edits, two
// in a row faster than the counters are read, and a download. With somebody
// else's edit on top of it, it is.
func TestCodeServeDeployedIsNotReported(t *testing.T) {
	var r *rig
	var extra atomic.Int32
	same := false
	plane := projectPlane()
	plane.Plan = testPlan
	plane.Deploy = func(context.Context, string, func(string)) (*deploy.Report, error) {
		r.moved(uint16(2 + extra.Load()))
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}
	plane.Download = func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
		r.srv.RefuseCounters(cip.StatusDeviceStateConflict)
		time.Sleep(4 * r.f.codeEvery)
		r.downloaded()
		return &deploy.Report{Applied: deploy.Download, Verified: true, Same: same, ModeBefore: "Run", ModeAfter: "Program"}, nil
	}
	r = watchRig(t, plane, nil, nil)
	quiet := func(what string) {
		t.Helper()
		r.ticks()
		if ch := change(t, r); ch != nil {
			t.Fatalf("%s by serve reported as %+v", what, ch)
		}
	}
	r.edit(t)
	quiet("an online edit")
	r.edit(t)
	r.edit(t)
	quiet("two online edits")
	download := func() {
		t.Helper()
		if _, evs := postDeploy(t, r.url, map[string]any{"mode": "download", "source": ladderB, "confirm": "Line1", "plan": "p"}); len(events(evs, "done")) != 1 {
			t.Fatalf("download: %v", evs)
		}
	}
	download()
	quiet("a download")
	same = true // sent all the same, when the controller runs it already
	download()
	quiet("a download of the same logic")

	extra.Store(2) // somebody in Studio at the same moment
	r.edit(t)
	waitFor(t, "an edit made during serve's own", func() bool { return change(t, r) != nil })
	download()
	waitFor(t, "a download replaces what was changed", func() bool { return change(t, r) == nil })
	r.ticks()
	if ch := change(t, r); ch != nil {
		t.Errorf("after the download: %+v", ch)
	}
}

// A deploy in doubt accounts for nothing: what it left is reported.
func TestCodeAfterADeployInDoubtIsReported(t *testing.T) {
	var r *rig
	plane := projectPlane()
	plane.Deploy = func(context.Context, string, func(string)) (*deploy.Report, error) {
		r.moved(2)
		return &deploy.Report{Applied: deploy.Online}, &deploy.OutcomeUnknownError{Err: fmt.Errorf("the link dropped")}
	}
	r = watchRig(t, plane, nil, nil)
	if code, _ := putProgram(t, r.url, ladderB, ""); code != http.StatusBadGateway {
		t.Fatalf("deploy in doubt: %d", code)
	}
	waitFor(t, "the change reported", func() bool { return change(t, r) != nil })
}

// A verified deploy that moved nothing by the time it ended does not
// account for somebody's edit later.
func TestADeployDoesNotAccountForALaterEdit(t *testing.T) {
	r := watchRig(t, projectPlane(), nil, nil)
	r.edit(t)
	r.ticks()
	r.moved(2)
	waitFor(t, "the later edit reported", func() bool { return change(t, r) != nil })
}

// What is no change of code is not one here: a tag written, the value a
// controller shows for a moment at the end of a download, a refused read, a
// link that drops and comes back.
func TestTheWatchIsQuietWhenTheCodeDidNotChange(t *testing.T) {
	r := watchRig(t, projectPlane(), nil, nil)
	if code, body := post(t, r.url, `{"name":"Speed","value":2}`); code/100 != 2 {
		t.Fatalf("write: %d %s", code, body)
	}
	was := r.counters
	odd := was
	odd.Edits++ // never twice in a row
	r.srv.QueueCounters(odd, was, odd, was, was, odd)
	r.ticks()
	r.ticks()
	half := was // what Echo shows for up to a second as a download ends
	half.Edits = 0xffff
	r.srv.SetCounters(half)
	r.ticks()
	r.srv.RefuseCounters(cip.StatusDeviceStateConflict)
	r.ticks()
	if s := r.f.codeState().Watch; s != watching {
		t.Errorf("during a download the watch says %q", s)
	}
	r.srv.SetCounters(was)
	r.ticks()
	if ch := change(t, r); ch != nil || r.browses.Load() != 0 {
		t.Errorf("reported %+v and browsed %d times, with no change of code", ch, r.browses.Load())
	}
}

// A controller without change counters is served as ever, and the gateway
// says the watch is off.
func TestAControllerWithoutChangeCounters(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), func(r *rig) {
		r.f.opts.CodeWatch = &CodeWatch{}
		r.f.slow = 100 * time.Millisecond
		r.srv.RefuseCounters(cip.StatusPathDestUnknown)
	})
	waitFor(t, "the gateway to say it", func() bool { return strings.HasPrefix(gateway(t, r.url).CodeWatch, "not watching") })
	r.load(t, changedSpec())
	r.edit(t)
	waitFor(t, "a deploy's tags bound all the same", func() bool { return r.rebinds() == 1 })
	if g := gateway(t, r.url); g.State != "connected" || g.CodeChange != nil {
		t.Errorf("gateway: %+v", g)
	}
	r.srv.SetCounters(r.counters) // a firmware that has them, say
	waitFor(t, "asked again later", func() bool { return r.f.codeState().Watch == watching })
}

// A serve not asked to watch (naut test --live) reads no counters.
func TestNoWatchUnlessAsked(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	r.moved(2)
	time.Sleep(8 * r.f.codeEvery)
	if g := gateway(t, r.url); r.srv.CounterReads() != 0 || g.CodeWatch != "" || g.CodeChange != nil || r.browses.Load() != 0 {
		t.Errorf("gateway %+v after %d browses, want no watch", g, r.browses.Load())
	}
}

// A deploy of the project from a terminal accounts for one change of its
// own kind; its tags are bound; and it is reported after all when it ends
// without having been verified.
func TestATerminalsDeploy(t *testing.T) {
	var mu sync.Mutex
	var list []SentDeploy
	r := watchRig(t, projectPlane(), func() []SentDeploy {
		mu.Lock()
		defer mu.Unlock()
		return append([]SentDeploy(nil), list...)
	}, nil)
	set := func(d ...SentDeploy) { mu.Lock(); list = d; mu.Unlock() }
	quiet := func(what string) {
		t.Helper()
		r.ticks()
		if ch := change(t, r); ch != nil {
			t.Fatalf("%s: reported %+v", what, ch)
		}
	}
	edit := SentDeploy{ID: "a", At: time.Now()}
	set(edit)
	r.load(t, changedSpec())
	r.moved(2)
	waitFor(t, "the terminal's tags bound", func() bool { return r.rebinds() == 1 })
	quiet("an online edit under way in a terminal")
	edit.Ended, edit.Verified = time.Now(), true
	set(edit)
	quiet("the same, verified")
	// It ended a moment after the counters are seen to move.
	down := SentDeploy{ID: "b", Download: true, At: time.Now(), Ended: time.Now().Add(time.Minute), Verified: true}
	set(edit, down)
	r.downloaded()
	quiet("a download from a terminal")

	r.moved(2) // Studio, and no mark is left for it
	waitFor(t, "an edit no deploy accounts for", func() bool { return change(t, r) != nil })
	set(edit, down, SentDeploy{ID: "c", Download: true, At: time.Now()})
	r.downloaded()
	waitFor(t, "a download from a terminal replaces it", func() bool { return change(t, r) == nil })
	set(edit, down, SentDeploy{ID: "c", Download: true, At: time.Now(), Ended: time.Now()})
	waitFor(t, "the download that then failed its verify", func() bool { return change(t, r) != nil })
}

// Marks that do not account for a change: of a deploy long ended, of one
// that failed, of one from before serve, of the other kind.
func TestATerminalsDeployThatIsNotThisChange(t *testing.T) {
	now := time.Now
	for name, d := range map[string]func() SentDeploy{
		"ended before the change": func() SentDeploy {
			return SentDeploy{At: now(), Ended: now().Add(-time.Second), Verified: true}
		},
		"failed":            func() SentDeploy { return SentDeploy{At: now(), Ended: now()} },
		"before this serve": func() SentDeploy { return SentDeploy{At: now().Add(-time.Minute)} },
		"a download":        func() SentDeploy { return SentDeploy{At: now(), Download: true} },
	} {
		t.Run(name, func(t *testing.T) {
			var m atomic.Pointer[SentDeploy]
			r := watchRig(t, projectPlane(), func() []SentDeploy {
				if d := m.Load(); d != nil {
					return []SentDeploy{*d}
				}
				return nil
			}, nil)
			v := d()
			m.Store(&v)
			r.moved(2)
			waitFor(t, "the change reported", func() bool { return change(t, r) != nil })
		})
	}
}

// A type that never reads is not browsed for for ever: after five misses of
// the same types serve waits for the next change, or, with no watch, tries
// seldom.
func TestABrowseThatKeepsMissingTheSameTypesStops(t *testing.T) {
	var broken atomic.Bool
	unread := func(r *rig) {
		browse := r.f.browse
		r.f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
			br, err := browse(ctx)
			if err == nil && broken.Load() {
				clear(br.Templates)
			}
			return br, err
		}
	}
	broken.Store(true)
	r := watchRig(t, projectPlane(), nil, unread)
	r.load(t, changedSpec())
	r.moved(2)
	waitFor(t, "serve says it stopped", func() bool { return strings.Contains(gateway(t, r.url).Message, "stopped trying") })
	n := r.browses.Load()
	time.Sleep(6 * r.f.retry)
	if r.browses.Load() != n || n != maxMisses {
		t.Errorf("%d browses, then %d; want %d and no more", n, r.browses.Load(), maxMisses)
	}
	broken.Store(false)
	r.moved(2)
	waitFor(t, "the next change makes it look again", func() bool { return r.rebinds() == 1 })

	broken.Store(true)
	seldom := startRig(t, spec(), projectPlane(), func(r *rig) { unread(r); r.f.slow = 400 * time.Millisecond })
	seldom.load(t, changedSpec())
	seldom.edit(t)
	waitFor(t, "serve says it tries seldom", func() bool { return strings.Contains(gateway(t, seldom.url).Message, "every 10 minutes") })
	n = seldom.browses.Load()
	time.Sleep(200 * time.Millisecond)
	if got := seldom.browses.Load(); got > n+1 {
		t.Errorf("%d more browses in half its interval", got-n)
	}
	broken.Store(false)
	waitFor(t, "it does try", func() bool { return seldom.rebinds() == 1 })
}

// A terminal's deploy that was killed accounts for no change for ever.
func TestATerminalsDeployThatNeverEnded(t *testing.T) {
	var m atomic.Pointer[SentDeploy]
	r := watchRig(t, projectPlane(), func() []SentDeploy {
		if d := m.Load(); d != nil {
			return []SentDeploy{*d}
		}
		return nil
	}, func(r *rig) { r.f.sentLimit = 3 * time.Second })
	m.Store(&SentDeploy{ID: "a", At: time.Now()})
	r.moved(2)
	r.ticks()
	if ch := change(t, r); ch != nil {
		t.Fatalf("reported while it may run: %+v", ch)
	}
	waitFor(t, "the change reported", func() bool { return change(t, r) != nil })
}

// A deploy that never ended is still judged after a later one accounted for
// a change of its own and verified it.
func TestALaterTerminalDeployDoesNotHideOneThatNeverEnded(t *testing.T) {
	var m atomic.Pointer[[]SentDeploy]
	r := watchRig(t, projectPlane(), func() []SentDeploy {
		if d := m.Load(); d != nil {
			return *d
		}
		return nil
	}, func(r *rig) { r.f.sentLimit = 4 * time.Second })
	a := SentDeploy{ID: "a", At: time.Now()}
	m.Store(&[]SentDeploy{a})
	r.moved(2)
	r.ticks()
	b := SentDeploy{ID: "b", At: time.Now()}
	m.Store(&[]SentDeploy{a, b})
	r.moved(2)
	r.ticks()
	b.Ended, b.Verified = time.Now(), true
	m.Store(&[]SentDeploy{a, b})
	r.ticks()
	if ch := change(t, r); ch != nil {
		t.Fatalf("reported while the first may run: %+v", ch)
	}
	waitFor(t, "the first deploy's change reported", func() bool { return change(t, r) != nil })
}

// One deploy in a terminal accounts for one change, though it still runs
// when somebody else's edit comes.
func TestATerminalsDeployAccountsForOneChange(t *testing.T) {
	var m atomic.Pointer[SentDeploy]
	r := watchRig(t, projectPlane(), func() []SentDeploy {
		if d := m.Load(); d != nil {
			return []SentDeploy{*d}
		}
		return nil
	}, nil)
	m.Store(&SentDeploy{ID: "a", At: time.Now()})
	r.moved(2)
	r.ticks()
	if ch := change(t, r); ch != nil {
		t.Fatalf("the terminal's own reported: %+v", ch)
	}
	r.moved(2)
	waitFor(t, "the second change reported", func() bool { return change(t, r) != nil })
}

// A controller closes a connection nothing is asked on. The watch asks
// nothing while a deploy runs, and goes on right after a long one.
func TestTheWatchGoesOnAfterALongDeploy(t *testing.T) {
	var r *rig
	const idle = time.Second
	plane := projectPlane()
	plane.Deploy = func(context.Context, string, func(string)) (*deploy.Report, error) {
		time.Sleep(idle * 3 / 2)
		r.moved(2)
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}
	r = watchRig(t, plane, nil, func(r *rig) { r.f.opts.Port = idleProxy(t, r.srv.Addr(), idle) })
	r.edit(t)
	for range 200 {
		if s := r.f.codeState().Watch; s != watching {
			t.Fatalf("after the deploy the watch says %q", s)
		}
		time.Sleep(time.Millisecond)
	}
	r.moved(2)
	waitFor(t, "a change after it reported", func() bool { return change(t, r) != nil })
}

// idleProxy passes connections on to addr, and closes one that is quiet for
// idle.
func idleProxy(t *testing.T, addr string, idle time.Duration) (port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", addr)
			if err != nil {
				in.Close()
				continue
			}
			go func() { _, _ = io.Copy(in, out); in.Close() }()
			go func() {
				defer in.Close()
				defer out.Close()
				b := make([]byte, 4096)
				for {
					_ = in.SetReadDeadline(time.Now().Add(idle))
					n, err := in.Read(b)
					if err != nil {
						return
					}
					if _, err := out.Write(b[:n]); err != nil {
						return
					}
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// A download from elsewhere (Studio 5000, a terminal) refuses every tag
// while it runs, and the driver takes a refusal as for good: what it refused
// is asked for again once the watch sees the change, as after a deploy
// through serve (#1629). Before, a member written off then read Bad zero
// until serve restarted (a timer's preset among them, on the Echo).
func TestACodeChangeElsewhereRetriesWhatTheControllerRefused(t *testing.T) {
	r := watchRig(t, projectPlane(), nil, nil)
	waitFor(t, "TRS.Count 3 in the frame", func() bool { tags, _ := frame(t, r.url); return trsCount(tags) == "3" })
	r.srv.RefuseReads("TRS", true)
	r.srv.RefuseReads("TRS.Count", true)
	waitFor(t, "TRS.Count refused (Bad)", func() bool { _, q := frame(t, r.url); return q["TRS.Count"] == "bad" })
	// The download is over: the controller serves the struct again, with the
	// value its new program gave it.
	r.srv.RefuseReads("TRS", false)
	r.srv.RefuseReads("TRS.Count", false)
	r.store.UpdateValue("TRS.Count", 9.0)
	r.downloaded()
	waitFor(t, "the change reported", func() bool { return change(t, r) != nil })
	waitFor(t, "TRS.Count read again after the change", func() bool {
		tags, q := frame(t, r.url)
		return trsCount(tags) == "9" && q["TRS.Count"] == ""
	})
}
