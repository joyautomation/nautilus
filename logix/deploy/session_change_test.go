package deploy

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// tookEdit is an online import the controller took: its first change
// counter moves by one edit's step, as Echo's does.
func (f *fakeAgent) tookEdit() {
	f.callsMu.Lock()
	f.edits += onlineEditStep
	f.callsMu.Unlock()
}

// signal reads the fake controller's change counters, laid out as
// eip/logix ChangeSignature returns them (attributes 1, 2, 3, 4, 10).
func (f *fakeAgent) signal(context.Context) (Signal, error) {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	if f.signalErr != nil {
		return Signal{}, f.signalErr
	}
	le := binary.LittleEndian
	b := le.AppendUint16(nil, 5)
	attr := func(id uint16, v []byte) {
		b = le.AppendUint16(b, id)
		b = le.AppendUint16(b, 0)
		b = append(b, v...)
	}
	attr(1, le.AppendUint16(nil, f.edits))
	attr(2, le.AppendUint16(nil, 2))
	attr(3, le.AppendUint32(nil, 0x5b39ffc1+f.downloads))
	attr(4, le.AppendUint32(nil, 0x43e03dd4))
	attr(10, le.AppendUint32(nil, 0x43e03bea))
	return Signal{Vendor: 1, Serial: 0xC0FFEE, Counters: hex.EncodeToString(b)}, nil
}

// changeElsewhere is an online edit made from another workstation: the
// controller now runs running, and its first counter moved by one step.
func (f *fakeAgent) changeElsewhere(running []byte) {
	f.callsMu.Lock()
	f.running = running
	f.edits += onlineEditStep
	f.callsMu.Unlock()
}

// downloadElsewhere is a download made from another workstation.
func (f *fakeAgent) downloadElsewhere(running []byte) {
	f.callsMu.Lock()
	f.running = running
	f.edits, f.downloads = 0, f.downloads+1
	f.callsMu.Unlock()
}

// checked gives a session's options the change signal (#1757): the comm
// path reaches the fake's controller directly, and ListIdentity answers
// with the serial the counters come from.
func (f *fakeAgent) checked(o Options) Options {
	f.identity = &logixd.Identity{Vendor: 1, DeviceType: 14, ProductCode: 1, Serial: 0xC0FFEE, ProductName: "1756-L85E"}
	o.Target.CommPath = `EmulateEthernet\10.0.0.9`
	o.ChangeSignal = f.signal
	return o
}

// demoWith is the demo program with Extra declared (decl, "" for none)
// and a third rung that uses it (rung, "" for none).
func demoWith(t *testing.T, decl, rung string) string {
	src := demoSource(t)
	if decl != "" {
		src = strings.Replace(src, "    HiLevelSP  : REAL := 85.0;", "    HiLevelSP  : REAL := 85.0;\n    Extra      : "+decl+";", 1)
	}
	if rung != "" {
		src = strings.Replace(src, "END_LD", "  RUNG extra\n    "+rung+"\nEND_LD", 1)
	}
	return src
}

func controllerOf(t *testing.T, src string) []byte {
	t.Helper()
	raw, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	return raw
}

// The issue's case (#1757): the session opened on a controller whose tag
// list then changed from elsewhere. An edit planned on the old list would
// name a tag the controller no longer has (deleted), or has in another
// shape (retyped), and Studio would create it. The change counters moved,
// so the session reads the controller again: the edit is refused and
// nothing is sent. A tag made since (new) was never on the old list: that
// edit is refused as needing a download, as before.
func TestSessionNeverEditsOnAStaleTagList(t *testing.T) {
	edit := demoWith(t, "BOOL", "StartPB ( Extra )")
	for _, tc := range []struct {
		name         string
		atOpen, then string
		download     bool
	}{
		{"deleted by a download", demoWith(t, "BOOL", ""), demoSource(t), true},
		{"retyped by a download", demoWith(t, "BOOL", ""), demoWith(t, "DINT", ""), true},
		{"made online since", demoSource(t), demoWith(t, "BOOL", ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFakeAgent(t, controllerOf(t, tc.atOpen))
			s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close(context.Background())
			if tc.download {
				f.downloadElsewhere(controllerOf(t, tc.then))
			} else {
				f.changeElsewhere(controllerOf(t, tc.then))
			}
			_, err = s.Edit(context.Background(), edit)
			var nd *NeedsDownloadError
			if !errors.As(err, &nd) || len(nd.Diffs) == 0 {
				t.Fatalf("err = %v (%T); want a refusal that names the tag set", err, err)
			}
			if len(f.imports) != 0 || len(f.routineImports) != 0 {
				t.Fatalf("sent on the old tag list: %v", f.imports)
			}
			var sc *SessionChangedError
			if tc.download && !errors.As(err, &sc) {
				t.Errorf("err = %v; want it to say the controller changed", err)
			}
		})
	}
}

// An edit made elsewhere that this edit's plan does not see (counters
// moved, the routine and tags as they were): read again, the plan is the
// same, and the edit goes.
func TestSessionChangedElsewhereSamePlanGoes(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, controllerOf(t, src))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.changeElsewhere(f.running)
	rep, err := s.Edit(context.Background(), strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1))
	if err != nil || !rep.Verified {
		t.Fatalf("err = %v report %+v", err, rep)
	}
	if n := called(f, "/upload-to-new"); n != 2 {
		t.Errorf("uploads = %d, want the open and one read again", n)
	}
}

// An edit made elsewhere to the routine this edit replaces: read again,
// the plan is not the one made before, and it is refused unsent (the
// person reviews the edit again).
func TestSessionChangedElsewherePlanDiffersIsRefused(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, controllerOf(t, src))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.changeElsewhere(controllerOf(t, strings.Replace(src, "GE(LevelPct", "GT(LevelPct", 1)))
	_, err = s.Edit(context.Background(), strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1))
	var sc *SessionChangedError
	if !errors.As(err, &sc) || !strings.Contains(err.Error(), "review the edit again") {
		t.Fatalf("err = %v; want SessionChangedError", err)
	}
	if len(f.imports) != 0 {
		t.Fatalf("sent: %v", f.imports)
	}
}

// Counters that cannot be read before the import refuse the edit unsent,
// and the next edit reads the controller again.
func TestSessionCountersUnreadableRefuses(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, controllerOf(t, src))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.signalErr = errors.New("no answer")
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	_, err = s.Edit(context.Background(), edited)
	var sc *SessionChangedError
	if !errors.As(err, &sc) || sc.Read == nil || len(f.imports) != 0 {
		t.Fatalf("err = %v, imports %v; want a refusal, nothing sent", err, f.imports)
	}
	f.signalErr = nil
	if _, err := s.Edit(context.Background(), edited); err != nil {
		t.Fatal(err)
	}
	if n := called(f, "/upload-to-new"); n != 2 {
		t.Errorf("uploads = %d, want the next edit to read the controller again", n)
	}
}

// Moved again while the session read the controller: refused unsent.
func TestSessionChangedTwiceIsRefused(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, controllerOf(t, src))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.changeElsewhere(f.running)
	uploads := 0
	f.hook = func(r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/upload-to-new") {
			if uploads++; uploads == 1 {
				f.changeElsewhere(f.running)
			}
		}
	}
	_, err = s.Edit(context.Background(), strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1))
	var sc *SessionChangedError
	if !errors.As(err, &sc) || !sc.Again || len(f.imports) != 0 {
		t.Fatalf("err = %v, imports %v; want refused as changed twice", err, f.imports)
	}
}

// After this session's own verified edit, the counters moved by exactly
// one edit are adopted and the next edit stays warm; moved by more (an
// edit elsewhere landed between the import and the read), the session
// reads the controller again before the next edit.
func TestSessionRebasesOnlyOnItsOwnEdit(t *testing.T) {
	for _, elsewhere := range []bool{false, true} {
		src := demoSource(t)
		f, c := newFakeAgent(t, controllerOf(t, src))
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
		if err != nil {
			t.Fatal(err)
		}
		if elsewhere {
			f.hook = func(r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/partial-export") {
					f.hook = nil
					f.changeElsewhere(f.running)
				}
			}
		}
		edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
		rep, err := s.Edit(context.Background(), edited)
		if err != nil || !rep.Verified {
			t.Fatalf("elsewhere %v: err = %v", elsewhere, err)
		}
		if warned := strings.Contains(strings.Join(rep.Warnings, "\n"), "changed from elsewhere"); warned != elsewhere {
			t.Errorf("elsewhere %v: warnings %q", elsewhere, rep.Warnings)
		}
		if rep, err := s.Edit(context.Background(), src); err != nil || !rep.Verified {
			t.Fatalf("elsewhere %v: second edit: err = %v", elsewhere, err)
		}
		want := 1
		if elsewhere {
			want = 2
		}
		if n := called(f, "/upload-to-new"); n != want {
			t.Errorf("elsewhere %v: uploads = %d, want %d", elsewhere, n, want)
		}
		s.Close(context.Background())
	}
}

// Without counters known to be the comm path's controller's (no host, a
// path through a bridge, a first read that fails), every edit reads the
// controller again first, so a tag deleted since is never planned on.
func TestSessionWithoutCountersReadsEveryEdit(t *testing.T) {
	edit := demoWith(t, "BOOL", "StartPB ( Extra )")
	for _, tc := range []struct {
		name string
		opts func(f *fakeAgent, o Options) Options
	}{
		{"no host", func(f *fakeAgent, o Options) Options { return o }},
		{"through a bridge", func(f *fakeAgent, o Options) Options {
			o = f.checked(o)
			o.Target.CommPath = `AB_ETH-1\10.0.0.9\Backplane\0`
			return o
		}},
		{"first read fails", func(f *fakeAgent, o Options) Options {
			f.signalErr = errors.New("no answer")
			return f.checked(o)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFakeAgent(t, controllerOf(t, demoWith(t, "BOOL", "")))
			var lines []string
			s, err := connect(context.Background(), tc.opts(f, Options{Client: c, Target: target(), Log: func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }}))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close(context.Background())
			f.signalErr = nil
			// Opened just now: the edit uses the session as it is (the
			// editor connects and edits at once).
			if rep, err := s.Edit(context.Background(), demoWith(t, "BOOL", "")); err != nil || !rep.Same || called(f, "/upload-to-new") != 1 {
				t.Fatalf("fresh session: err %v, uploads %d; want it used as opened", err, called(f, "/upload-to-new"))
			}
			// A minute later, the controller downloaded to from elsewhere.
			s.opened = s.opened.Add(-time.Minute)
			f.downloadElsewhere(controllerOf(t, demoSource(t)))
			_, err = s.Edit(context.Background(), edit)
			var nd *NeedsDownloadError
			if !errors.As(err, &nd) || len(f.imports) != 0 {
				t.Fatalf("err = %v, imports %v; want a refusal on the fresh tag list", err, f.imports)
			}
			if n := called(f, "/upload-to-new"); n != 2 {
				t.Errorf("uploads = %d, want the edit to read the controller again", n)
			}
			if !strings.Contains(strings.Join(lines, "\n"), "change counters are not used") {
				t.Errorf("the log does not say why: %q", lines)
			}
		})
	}
}

// One online edit moves attribute 1 by 2 and nothing else (Echo,
// 2026-12-08, the readings below).
func TestOneOnlineEdit(t *testing.T) {
	const at = "050001000000%s02000000010003000000cc10e35e04000000d43de0430a000000ea3be043"
	sig := func(a1 string) Signal { return Signal{Vendor: 1, Serial: 0x601fb3aa, Counters: fmt.Sprintf(at, a1)} }
	for _, tc := range []struct {
		before, now Signal
		want        bool
	}{
		{sig("0000"), sig("0200"), true},
		{sig("0600"), sig("0800"), true},
		{sig("ffff"), sig("0100"), true}, // a UINT wraps
		{sig("0000"), sig("0000"), false},
		{sig("0000"), sig("0400"), false}, // two edits
		{sig("0000"), sig("0100"), false},
		{sig("0200"), sig("0000"), false}, // a download resets it
		{sig("0000"), Signal{Vendor: 1, Serial: 0x601fb3aa, Counters: strings.Replace(sig("0200").Counters, "cc10e35e", "c1ff395b", 1)}, false},
		{sig("0000"), Signal{Vendor: 1, Serial: 1, Counters: sig("0200").Counters}, false},
		{sig("0000"), Signal{Vendor: 1, Serial: 0x601fb3aa, Counters: "zz"}, false},
	} {
		if got := oneOnlineEdit(tc.before, tc.now); got != tc.want {
			t.Errorf("%s -> %s: %v, want %v", tc.before.Counters[12:16], tc.now.Counters, got, tc.want)
		}
	}
}

// The FBD session has the same guard (#1757): a controller tag the edit
// names, deleted by a download from elsewhere after the session opened,
// is never planned on.
func TestSessionFBDNeverEditsOnAStaleTagList(t *testing.T) {
	stop := `<Tag Name="Stop" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>`
	running := fbdRunning(t, fbdSrc)
	if !bytes.Contains(running, []byte(stop)) {
		t.Fatal("fixture: no Stop tag")
	}
	withExtra := bytes.Replace(running, []byte(stop), []byte(stop+"\n"+strings.ReplaceAll(stop, `"Stop"`, `"Extra"`)), 1)
	f, c := newFakeAgent(t, withExtra)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: fbdTarget()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.downloadElsewhere(running)
	edit := strings.Replace(fbdSrc, "    Stop : BOOL;\n", "    Stop : BOOL;\n    Extra : BOOL;\n", 1)
	edit = strings.Replace(edit, "Dly(IN := Start)", "Dly(IN := Extra)", 1)
	_, err = s.Edit(context.Background(), edit)
	var sc *SessionChangedError
	if !errors.As(err, &sc) || !strings.Contains(err.Error(), "Extra") {
		t.Fatalf("err = %v; want refused as changed, naming Extra", err)
	}
	if len(f.routineImports) != 0 {
		t.Fatalf("sent on the old tag list: %v", f.routineImports)
	}
	if n := called(f, "/upload-to-new"); n != 2 {
		t.Errorf("uploads = %d, want the open and one read again", n)
	}
}

// An edit made elsewhere to the very routine this edit replaces must not
// pass as the same plan, even where the differences read the same: an ST
// routine's difference is "the body differs" without the body, and ladder
// rungs past the shorter side are never compared. Replacing them would
// revert the other workstation's edit on a running controller.
func TestSessionSameRoutineEditedElsewhereIsRefused(t *testing.T) {
	t.Run("ST body", func(t *testing.T) {
		src := "PROGRAM Calc\nVAR_EXTERNAL\n  A : REAL;\n  B : REAL;\nEND_VAR\nB := A * 2.0;\nEND_PROGRAM\n"
		write := func(s string) []byte {
			raw, _, err := writer.WriteST(s, writer.Options{Controller: "DemoLine"})
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
		f, c := newFakeAgent(t, write(src))
		tgt := target()
		tgt.Language = "st"
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: tgt}))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		f.changeElsewhere(write(strings.Replace(src, "B := A * 2.0;", "B := A * 2.0;\nA := 0.0;", 1)))
		_, err = s.Edit(context.Background(), strings.Replace(src, "A * 2.0", "A * 3.0", 1))
		var sc *SessionChangedError
		if !errors.As(err, &sc) || len(f.routineImports) != 0 {
			t.Fatalf("err = %v, imports %v; want refused unsent", err, f.routineImports)
		}
	})
	t.Run("ladder tail rung", func(t *testing.T) {
		src := demoSource(t)
		f, c := newFakeAgent(t, controllerOf(t, src))
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		f.changeElsewhere(controllerOf(t, strings.Replace(src, "END_LD", "  RUNG interlock\n    StopPB ( HiLevelAlm )\nEND_LD", 1)))
		_, err = s.Edit(context.Background(), strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1))
		var sc *SessionChangedError
		if !errors.As(err, &sc) || len(f.imports) != 0 {
			t.Fatalf("err = %v, imports %v; want refused unsent", err, f.imports)
		}
	})
}

// The counters are read after the plan, just before the import: a
// download from elsewhere that lands while the edit is being planned and
// staged is seen there, and nothing is sent.
func TestSessionChangeDuringTheEditIsSeen(t *testing.T) {
	f, c := newFakeAgent(t, controllerOf(t, demoWith(t, "BOOL", "StartPB ( Extra )")))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/files/edit-") {
			f.hook = nil
			f.downloadElsewhere(controllerOf(t, demoSource(t)))
		}
	}
	_, err = s.Edit(context.Background(), demoWith(t, "BOOL", "StopPB ( Extra )"))
	var sc *SessionChangedError
	if !errors.As(err, &sc) || len(f.imports) != 0 {
		t.Fatalf("err = %v, imports %v; want refused unsent", err, f.imports)
	}
}

// Read again after the counters moved, a session whose counters can no
// longer be read cannot tell whether the controller moved once more: the
// edit is refused unsent.
func TestSessionCountersLostOnTheReadAgainRefuses(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, controllerOf(t, src))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.changeElsewhere(f.running)
	// The counters fail from the moment the guard drops the session: the
	// open's first read (before its upload) is the one that fails.
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sessions/") {
			f.callsMu.Lock()
			f.signalErr = errors.New("no answer")
			f.callsMu.Unlock()
		}
	}
	_, err = s.Edit(context.Background(), strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1))
	var sc *SessionChangedError
	if !errors.As(err, &sc) || sc.Read == nil || len(f.imports) != 0 {
		t.Fatalf("err = %v, imports %v; want refused unsent", err, f.imports)
	}
}

// "Already runs this logic" is not answered on a view the controller has
// moved on from: the counters are read first. Moved with the routine
// unchanged, the answer stands after the read again; moved with the
// routine changed, the edit is refused for review.
func TestSessionSameIsCheckedAgainstTheCounters(t *testing.T) {
	src := demoSource(t)
	for _, changed := range []bool{false, true} {
		f, c := newFakeAgent(t, controllerOf(t, src))
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
		if err != nil {
			t.Fatal(err)
		}
		now := f.running
		if changed {
			now = controllerOf(t, strings.Replace(src, "GE(LevelPct", "GT(LevelPct", 1))
		}
		f.changeElsewhere(now)
		rep, err := s.Edit(context.Background(), src)
		var sc *SessionChangedError
		switch {
		case changed && !errors.As(err, &sc):
			t.Errorf("changed: err = %v; want refused for review", err)
		case !changed && (err != nil || !rep.Same):
			t.Errorf("unchanged: err = %v, same %v", err, rep.Same)
		}
		if n := called(f, "/upload-to-new"); n != 2 || len(f.imports) != 0 {
			t.Errorf("changed %v: uploads %d imports %d; want one read again, nothing sent", changed, n, len(f.imports))
		}
		s.Close(context.Background())
	}
}

// The FBD session's "already runs this logic" is checked against the
// counters too.
func TestSessionFBDSameIsCheckedAgainstTheCounters(t *testing.T) {
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: fbdTarget()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.changeElsewhere(fbdRunning(t, strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)))
	_, err = s.Edit(context.Background(), fbdSrc)
	var sc *SessionChangedError
	if !errors.As(err, &sc) || len(f.routineImports) != 0 || called(f, "/upload-to-new") != 2 {
		t.Fatalf("err = %v, imports %v; want read again and refused for review", err, f.routineImports)
	}
}

// An FBD import the SDK refused but the controller took moves the
// counters: the session cannot claim that step, and the next edit reads
// the controller again.
func TestSessionFBDRefusedButTakenReadsAgain(t *testing.T) {
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: fbdTarget()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.importErr = map[string]any{"kind": "operation_failed", "message": "sheet 1 does not verify", "fatal": false}
	f.hook = func(r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/partial-import-with-target") {
			f.tookEdit()
		}
	}
	edited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	if _, err := s.Edit(context.Background(), edited); err == nil {
		t.Fatal("the refused import reported success")
	}
	f.importErr, f.hook = nil, nil
	if _, err := s.Edit(context.Background(), edited); err != nil {
		t.Fatal(err)
	}
	if n := called(f, "/upload-to-new"); n != 2 {
		t.Errorf("uploads = %d, want the next edit to read the controller again", n)
	}
}

// The just-opened shortcut is one edit's, and only for Connect's open: a
// second edit at once reads the controller again, and so does a third
// right after the second (whose own open is not a fresh session).
func TestSessionFreshShortcutIsOneShot(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, controllerOf(t, src))
	s, err := connect(context.Background(), Options{Client: c, Target: target()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	for i := 1; i <= 3; i++ {
		if _, err := s.Edit(context.Background(), src); err != nil {
			t.Fatal(err)
		}
		if n := called(f, "/upload-to-new"); n != i {
			t.Errorf("edit %d: uploads = %d, want %d", i, n, i)
		}
	}
}

// Which moves of the counters a deploy, or some in a row, account for.
func TestOwnStep(t *testing.T) {
	sig := func(edits uint16, download byte) string {
		return hex.EncodeToString([]byte{5, 0, 1, 0, 0, 0, byte(edits), byte(edits >> 8), 2, 0, 0, 0, 2, 0,
			3, 0, 0, 0, download, 0, 0, 0, 4, 0, 0, 0, 1, 0, 0, 0, 10, 0, 0, 0, 1, 0, 0, 0})
	}
	for _, c := range []struct {
		name        string
		before, now string
		download    bool
		edits       int
		want        bool
	}{
		{"an edit", sig(4, 1), sig(6, 1), false, 1, true},
		{"two edits", sig(4, 1), sig(8, 1), false, 2, true},
		{"an edit and somebody's", sig(4, 1), sig(8, 1), false, 1, false},
		{"over the top", sig(0xfffe, 1), sig(0, 1), false, 1, true},
		{"a download for an edit", sig(0, 1), sig(2, 2), false, 1, false},
		{"nothing deployed", sig(4, 1), sig(4, 1), false, 0, false},
		{"a download", sig(4, 1), sig(0, 2), true, 0, true},
		{"a download and an edit after it", sig(4, 1), sig(2, 2), true, 1, true},
		{"a download and somebody's edit", sig(4, 1), sig(2, 2), true, 0, false},
		{"an edit for a download", sig(4, 1), sig(0, 1), true, 0, false},
		{"not counters", "zz", "zz", true, 0, false},
	} {
		if got := OwnStep(c.before, c.now, c.download, c.edits); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
