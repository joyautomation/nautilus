package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Whatever a person saw of a plan, and every byte that goes by it, is in its
// token.
func TestPreparedEditTokenNamesAllOfThePlan(t *testing.T) {
	make := func() (*preparedEdit, Target, []byte) {
		item := func(n string) []OntoItem { return []OntoItem{{Name: n, Details: []string{"why"}}} }
		return &preparedEdit{
			plan: &OntoPlan{Replace: item("P/Main"), NotSent: item("routine P/Other"), Differing: item("aoi A"), Kept: item("tag K")},
			name: "P/Main", expected: []byte("document"),
			edit: &routineEdit{partial: []byte("partial"), im: routineImport{rungs: true, running: 3}, warnings: []string{"w"}},
		}, Target{CommPath: "a", Serial: "1"}, []byte("upload")
	}
	pe, tgt, raw := make()
	was := pe.token(tgt, raw)
	if pe, tgt, raw := make(); pe.token(tgt, raw) != was {
		t.Error("one plan, two tokens")
	}
	for name, change := range map[string]func(*preparedEdit, *Target, *[]byte){
		"the routine":      func(p *preparedEdit, _ *Target, _ *[]byte) { p.name = "P/Other" },
		"the bytes sent":   func(p *preparedEdit, _ *Target, _ *[]byte) { p.edit.partial = []byte("partial ") },
		"how many rungs":   func(p *preparedEdit, _ *Target, _ *[]byte) { p.edit.im.running = 4 },
		"the kind":         func(p *preparedEdit, _ *Target, _ *[]byte) { p.edit.im.rungs = false },
		"what is expected": func(p *preparedEdit, _ *Target, _ *[]byte) { p.expected = []byte("another") },
		"a warning":        func(p *preparedEdit, _ *Target, _ *[]byte) { p.edit.warnings = nil },
		"what differs":     func(p *preparedEdit, _ *Target, _ *[]byte) { p.plan.Replace[0].Details[0] = "because" },
		"what is not sent": func(p *preparedEdit, _ *Target, _ *[]byte) { p.plan.NotSent = nil },
		"what is known":    func(p *preparedEdit, _ *Target, _ *[]byte) { p.plan.Differing = nil },
		"what is kept":     func(p *preparedEdit, _ *Target, _ *[]byte) { p.plan.Kept = nil },
		"one list, another": func(p *preparedEdit, _ *Target, _ *[]byte) {
			p.plan.Differing, p.plan.Kept = p.plan.Kept, p.plan.Differing
		},
		"the comm path": func(_ *preparedEdit, t *Target, _ *[]byte) { t.CommPath = "b" },
		"the serial":    func(_ *preparedEdit, t *Target, _ *[]byte) { t.Serial = "2" },
		"the upload":    func(_ *preparedEdit, _ *Target, r *[]byte) { *r = []byte("upload ") },
	} {
		pe, tgt, raw := make()
		if change(pe, &tgt, &raw); pe.token(tgt, raw) == was {
			t.Errorf("%s changed, and the token did not", name)
		}
	}
}

// Send has gates of its own, whoever calls it.
func TestPreparedEditSendGates(t *testing.T) {
	_, client := newFakeAgent(t, nil)
	refused := &NeedsDownloadError{Reason: "a new tag"}
	for name, c := range map[string]struct {
		p    *PreparedEdit
		w    Writes
		want func(error) bool
	}{
		"writes refused":  {&PreparedEdit{Token: "t"}, WritesRefused, func(err error) bool { return errors.As(err, new(*WritesRefusedError)) }},
		"writes unset":    {&PreparedEdit{Token: "t"}, WritesUnset, func(err error) bool { return errors.As(err, new(*WritesUnsetError)) }},
		"a refused plan":  {&PreparedEdit{ProjectPreview: ProjectPreview{Refused: refused}}, WritesAllowed, func(err error) bool { return errors.Is(err, refused) }},
		"nothing to send": {&PreparedEdit{}, WritesAllowed, func(err error) bool { return err != nil }},
	} {
		c.p.rep = &Report{}
		if _, err := c.p.Send(context.Background(), Options{Client: client, Target: target(), Writes: c.w}, ProjectEdit{}); !c.want(err) {
			t.Errorf("%s: %T %v", name, err, err)
		}
	}
}

// An upload that does not read says nothing about a refused import: in
// doubt, and not "it did not take", which takes the note out.
func TestRefusedImportWithAnUploadThatDoesNotRead(t *testing.T) {
	pe := &preparedEdit{plan: &OntoPlan{}, name: "Line/Calc"}
	for _, after := range []string{"<RSLogix5000Content>", "", `<RSLogix5000Content><Controller Name="C"/></RSLogix5000Content>`} {
		if err := pe.refused([]byte(after), errors.New("finalize failed")); !errors.As(err, new(*OutcomeUnknownError)) {
			t.Errorf("%q: %v", after, err)
		}
	}
}

// Without a pinned serial, a one-file edit and a held session go to the
// controller they read, or nowhere; one whose serial never read goes as it
// always did, and says so.
func TestUnpinnedEditGoesToTheControllerItRead(t *testing.T) {
	ladder := demoSource(t)
	running, diags, err := writer.Write(ladder, writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	edited := strings.Replace(ladder, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	unit := func(serial uint32) *logixd.Identity {
		return &logixd.Identity{Vendor: 1, DeviceType: logixd.DeviceTypeController, Serial: serial, ProductName: "Echo"}
	}
	for _, c := range []struct {
		name       string
		read, then *logixd.Identity
		goes       bool
		says       string
	}{
		{"the same", unit(7), unit(7), true, ""},
		{"another", unit(7), unit(8), false, "reaches 16#0000_0008 now"},
		{"silent since", unit(7), nil, false, "could not be read"},
		{"never read", nil, nil, true, "its serial could not be read"},
	} {
		for _, way := range []string{"one edit", "a session"} {
			t.Run(c.name+", "+way, func(t *testing.T) {
				f, client := newFakeAgent(t, running)
				f.identity = c.read
				var log strings.Builder
				o := Options{Client: client, Target: target(), Writes: WritesAllowed, Mode: Online}
				o.Target.CommPath = `EmulateEthernet\192.0.2.1`
				o.Log = func(format string, a ...any) {
					fmt.Fprintf(&log, format+"\n", a...)
					if way == "one edit" && strings.Contains(format, "this can go as an online edit") {
						f.identity = c.then
					}
				}
				var err error
				if way == "one edit" {
					_, err = Run(context.Background(), edited, o)
				} else {
					s, cerr := Connect(context.Background(), o)
					if cerr != nil {
						t.Fatal(cerr)
					}
					defer s.Close(context.Background())
					f.identity = c.then
					_, err = s.Edit(context.Background(), edited)
				}
				if (len(f.imports) == 1) != c.goes || (err == nil) != c.goes {
					t.Errorf("%d import(s), %v", len(f.imports), err)
				}
				if !c.goes && !errors.As(err, new(*MismatchError)) {
					t.Errorf("err = %T %v", err, err)
				}
				if all := log.String() + fmt.Sprint(err); !strings.Contains(all, c.says) {
					t.Errorf("want %q:\n%s", c.says, all)
				}
			})
		}
	}
}

// A pinned serial that answered when the run began, and not when the plan
// was made: the edit is refused, where one without a pin goes with a line
// that says so.
func TestPinnedEditNeedsTheSerialAtThePlan(t *testing.T) {
	ladder := demoSource(t)
	running, diags, err := writer.Write(ladder, writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	edited := strings.Replace(ladder, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	for _, pin := range []string{"16#0000_0007", ""} {
		t.Run("pin "+pin, func(t *testing.T) {
			f, client := newFakeAgent(t, running)
			f.identity = &logixd.Identity{Vendor: 1, DeviceType: logixd.DeviceTypeController, Serial: 7, ProductName: "Echo"}
			var log strings.Builder
			o := Options{Client: client, Target: target(), Writes: WritesAllowed, Mode: Online}
			o.Target.CommPath, o.Target.Serial = `EmulateEthernet\192.0.2.1`, pin
			o.Log = func(format string, a ...any) {
				fmt.Fprintf(&log, format+"\n", a...)
				f.identity = nil // the first line comes after the check at the start
			}
			_, err := Run(context.Background(), edited, o)
			if pin == "" {
				if err != nil || len(f.imports) != 1 || !strings.Contains(log.String(), "its serial could not be read") {
					t.Fatalf("no pin: %d import(s), %v\n%s", len(f.imports), err, log.String())
				}
				return
			}
			var mm *MismatchError
			if !errors.As(err, &mm) || mm.What != "serial" || mm.Project != pin || mm.Note == "" || len(f.imports) != 0 {
				t.Fatalf("pinned: %d import(s), %T %v\n%s", len(f.imports), err, err, log.String())
			}
			// Refused at the send, so the plan was made: not the check at the start.
			if !strings.Contains(log.String(), "this can go as an online edit") {
				t.Errorf("refused before the plan:\n%s", log.String())
			}
		})
	}
}

// The editor holds one session for hours. target.logix.serial is checked
// when it opens, before the upload, and again right before each edit: a
// controller swapped behind the comm path gets nothing.
func TestSessionChecksThePinnedSerial(t *testing.T) {
	ladder := demoSource(t)
	same, diags, err := writer.Write(ladder, writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for _, c := range []struct {
		name    string
		running []byte
		target  Target
		edited  string
	}{
		{"ladder", same, target(), strings.Replace(ladder, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)},
		{"FBD", fbdRunning(t, fbdSrc), fbdTarget(), strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, client := newFakeAgent(t, c.running)
			unit := func(serial uint32) *logixd.Identity {
				return &logixd.Identity{Vendor: 1, DeviceType: logixd.DeviceTypeController, Serial: serial, ProductName: "Echo"}
			}
			// With the change counters, which keep the session across edits.
			const own = 0xC0FFEE
			o := f.checked(Options{Client: client, Target: c.target, Writes: WritesAllowed})
			o.Target.Serial = "16#00C0_FFEE"
			uploads := func() (n int) {
				for _, call := range f.calls {
					if strings.HasSuffix(call, "/upload-to-new") {
						n++
					}
				}
				return n
			}
			sent := func() int { return len(f.imports) + len(f.routineImports) }
			f.identity = unit(8)
			if _, err := Connect(context.Background(), o); !errors.As(err, new(*MismatchError)) || uploads() != 0 {
				t.Fatalf("opened on another controller: %v, %d upload(s)", err, uploads())
			}
			f.identity = unit(own)
			s, err := Connect(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close(context.Background())
			f.identity = unit(8)
			hooked := false
			if _, err := s.EditBefore(context.Background(), c.edited, func(*Report) (string, error) { hooked = true; return "", nil }); !errors.As(err, new(*MismatchError)) || sent() != 0 || hooked {
				t.Errorf("sent to another controller: %d import(s), %v, hook %v", sent(), err, hooked)
			}
			f.identity = unit(own)
			if _, err := s.Edit(context.Background(), c.edited); sent() != 1 {
				t.Errorf("back on its own controller: %d import(s), %v", sent(), err)
			}
			if uploads() != 2 {
				t.Errorf("%d upload(s): the session that met another controller was kept", uploads())
			}
		})
	}
}

// Counters read for the plan with nowhere left to read them from refuse the
// send; they are not skipped, and nothing falls over.
func TestRecheckSignalWithoutAHost(t *testing.T) {
	rep := &Report{signalOK: true}
	if err := rep.recheckSignal(context.Background(), Options{Mode: Online}); !errors.As(err, new(*PlanAgainError)) || !strings.Contains(err.Error(), "target.logix.host") {
		t.Errorf("err = %v", err)
	}
}
