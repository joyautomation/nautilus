package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// A routed comm path (#1762): the change counters bind on the identity of
// the controller at the END of the path, read with route-identity, never
// on what ListIdentity says about the first hop (the bridge).
const bridgePath = `AB_ETH-1\10.0.0.9\Backplane\2`

var (
	// The bridge at the first hop: what ListIdentity would answer.
	en2t = &logixd.Identity{Vendor: 1, DeviceType: 12, ProductCode: 166, Serial: 0xC0FFEE, ProductName: "1756-EN2T"}
	// The controller in slot 2: what the routed read answers.
	l85 = &logixd.Identity{Vendor: 1, DeviceType: 14, ProductCode: 166, Serial: 0xC0FFEE, ProductName: "1756-L85E"}
)

func TestRoutedPathBindsOnTheControllerAtItsEnd(t *testing.T) {
	other := func(f func(*logixd.Identity)) *logixd.Identity { id := *l85; f(&id); return &id }
	for _, sc := range []struct {
		name  string
		route func(f *fakeAgent)
		reads []string
		// refused: the moved counters refused the download (the plan was
		// checked); plan is a line it must carry.
		refused bool
		plan    string
	}{
		{"the controller answers, still", func(f *fakeAgent) { f.route.id = l85 }, []string{"a", "a"}, false,
			"change counters are read again just before the download"},
		{"the controller answers, edited since", func(f *fakeAgent) { f.route.id = l85 }, []string{"a", "b"}, true,
			"change counters are read again"},
		// Each of these leaves the counters unused: the plan says so, and
		// the moved counters refuse nothing.
		{"another serial", func(f *fakeAgent) { f.route.id = other(func(i *logixd.Identity) { i.Serial = 0xBAD }) }, []string{"a", "b"}, false,
			"NOT CHECKED for edits since the upload: the change counters at target.logix.host are controller 16#00C0_FFEE's, and the comm path reaches 16#0000_0BAD"},
		{"another vendor", func(f *fakeAgent) { f.route.id = other(func(i *logixd.Identity) { i.Vendor = 2 }) }, []string{"a", "b"}, false,
			"NOT CHECKED for edits since the upload: the change counters at target.logix.host are vendor 1's controller 16#00C0_FFEE, and the comm path reaches vendor 2's"},
		{"not a controller", func(f *fakeAgent) { f.route.id = en2t }, []string{"a", "b"}, false,
			`the device at AB_ETH-1\10.0.0.9\Backplane\2 answers as 1756-EN2T (device type 12), not a controller`},
		{"an older agent", func(f *fakeAgent) {}, []string{"a", "b"}, false,
			"this logixd cannot ask past the first hop (it predates POST /v1/route-identity; update it)"},
		{"a refused path", func(f *fakeAgent) { f.route.forbid = "not in LOGIXD_COMM_ALLOW" }, []string{"a", "b"}, false,
			"NOT CHECKED for edits since the upload: the controller's serial could not be read over its comm path (route-identity: "},
		{"no answer", func(f *fakeAgent) { f.route.why = "no answer within 2 s" }, []string{"a", "b"}, false,
			"(route-identity: no answer within 2 s)"},
		{"the route failed", func(f *fakeAgent) { f.route.raw = rrReply([]byte{0xD2, 0, 0x01, 1, 0x04, 0x03}) }, []string{"a", "b"}, false,
			"(route-identity: the route through the first hop failed: CIP status 0x01 (extended 0x0304))"},
		{"a CIP error", func(f *fakeAgent) { f.route.raw = rrReply([]byte{0x81, 0, 0x08, 0}) }, []string{"a", "b"}, false,
			"refused to give its identity: CIP status 0x08"},
	} {
		t.Run(sc.name, func(t *testing.T) {
			f, c := newFakeAgent(t, running(t))
			f.mode, f.identity = "Program", en2t
			sc.route(f)
			o := Options{Client: c, Target: keepTarget(t), Confirm: "DemoLine", Mode: Download, ByFlags: Typed, ProgramMode: true}
			o.Target.CommPath = bridgePath
			i := 0
			o.ChangeSignal = func(context.Context) (Signal, error) {
				if i >= len(sc.reads) {
					t.Fatalf("read %d times", i+1)
				}
				i++
				return Signal{Vendor: 1, Serial: 0xC0FFEE, Counters: sc.reads[i-1]}, nil
			}
			rep, err := Run(context.Background(), keepSource(t), o)
			var ce *ControllerChangedError
			if sc.refused != errors.As(err, &ce) {
				t.Fatalf("err = %v, refused want %v", err, sc.refused)
			}
			if !sc.refused && err != nil {
				t.Fatal(err)
			}
			if rep.Plan == nil || !strings.Contains(strings.Join(rep.Plan.Lines(), "\n"), sc.plan) {
				t.Errorf("plan lacks %q:\n%s", sc.plan, strings.Join(rep.Plan.Lines(), "\n"))
			}
			// The routed read asked the whole path; ListIdentity (the
			// bridge's answer) was never used for it.
			if len(f.route.commPaths) == 0 || f.route.commPaths[0] != bridgePath {
				t.Errorf("route-identity asked %v, want %q", f.route.commPaths, bridgePath)
			}
			if n := called(f, "/v1/list-identity"); n != 0 {
				t.Errorf("ListIdentity asked %d times on a routed path", n)
			}
			// The plan's serial is the routed controller's, or unread.
			want := ""
			if f.route.id != nil && f.route.id.DeviceType == logixd.DeviceTypeController {
				want = formatSerial(f.route.id.Serial)
			}
			if rep.Plan.Serial != want {
				t.Errorf("plan serial = %q, want %q", rep.Plan.Serial, want)
			}
		})
	}
}

// A session on a routed path whose controller answers stays warm: its
// counters are used, so an edit does not read the controller again.
func TestSessionOnARoutedPathUsesTheCounters(t *testing.T) {
	for _, sc := range []struct {
		name    string
		id      *logixd.Identity
		checked bool
	}{
		{"the controller", l85, true},
		{"another vendor's", &logixd.Identity{Vendor: 2, DeviceType: 14, ProductCode: 166, Serial: 0xC0FFEE, ProductName: "x"}, false},
		{"none (older agent)", nil, false},
	} {
		t.Run(sc.name, func(t *testing.T) {
			f, c := newFakeAgent(t, controllerOf(t, demoWith(t, "BOOL", "")))
			o := f.checked(Options{Client: c, Target: target()})
			f.identity, f.route.id = en2t, sc.id
			o.Target.CommPath = bridgePath
			s, err := Connect(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close(context.Background())
			if s.checked != sc.checked {
				t.Errorf("checked = %v (%s), want %v", s.checked, s.unchecked, sc.checked)
			}
		})
	}
}

// target.logix.serial on a routed path (#1762): the pin is checked against
// the controller at the end of the path. Its serial downloads; a path whose
// end answers as the bridge (not a controller) is refused, nothing sent,
// even when the pin is the bridge's own serial.
func TestRoutedPathSerialPin(t *testing.T) {
	bridge := &logixd.Identity{Vendor: 1, DeviceType: 12, ProductCode: 166, Serial: 0xB41D, ProductName: "1756-EN2T"}
	for _, sc := range []struct {
		name  string
		route *logixd.Identity
		pin   string
		want  string // "" downloads
	}{
		{"the controller's serial", l85, "16#00C0_FFEE", ""},
		{"another unit", l85, "16#0000_0002", "the controller's serial is 16#00C0_FFEE, and target.logix.serial pins 16#0000_0002"},
		{"the bridge's serial", bridge, "16#0000_B41D", "target.logix.serial pins 16#0000_B41D, but the controller's serial could not be read"},
	} {
		t.Run(sc.name, func(t *testing.T) {
			f, c := newFakeAgent(t, running(t))
			f.mode, f.identity, f.route.id = "Program", bridge, sc.route
			tg := keepTarget(t)
			tg.CommPath, tg.Serial = bridgePath, sc.pin
			_, err := Run(context.Background(), keepSource(t), Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine"})
			if sc.want == "" {
				if err != nil || called(f, "/download") != 1 {
					t.Fatalf("err = %v, downloads %d; want one download", err, called(f, "/download"))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), sc.want) || called(f, "/download") != 0 {
				t.Fatalf("err = %v, downloads %d; want refused with %q, nothing sent", err, called(f, "/download"), sc.want)
			}
		})
	}
}
