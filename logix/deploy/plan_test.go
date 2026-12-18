package deploy

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// identityReply is the fake agent's ListIdentity answer, base64 as the
// agent sends it.
func (f *fakeAgent) identityReply() string {
	id := f.identity
	le := binary.LittleEndian
	item := le.AppendUint16(nil, 1)
	item = append(item, make([]byte, 16)...)
	item = le.AppendUint16(item, id.Vendor)
	item = le.AppendUint16(item, id.DeviceType)
	item = le.AppendUint16(item, id.ProductCode)
	item = append(item, 38, 11)
	item = le.AppendUint16(item, 0x3060)
	item = le.AppendUint32(item, id.Serial)
	item = append(item, byte(len(id.ProductName)))
	item = append(item, id.ProductName...)
	item = append(item, 3)
	body := le.AppendUint16(nil, 1)
	body = le.AppendUint16(body, 0x000C)
	body = le.AppendUint16(body, uint16(len(item)))
	body = append(body, item...)
	h := make([]byte, 24)
	le.PutUint16(h, 0x0063)
	le.PutUint16(h[2:], uint16(len(body)))
	return base64.StdEncoding.EncodeToString(append(h, body...))
}

// routeReply is a route-identity reply from the controller at the end
// of the path: SendRRData carrying the Get_Attributes_All reply of its
// Identity object.
func routeReply(id logixd.Identity) []byte {
	le := binary.LittleEndian
	d := le.AppendUint16(nil, id.Vendor)
	d = le.AppendUint16(d, id.DeviceType)
	d = le.AppendUint16(d, id.ProductCode)
	d = append(d, 33, 11)
	d = le.AppendUint16(d, 0x3060)
	d = le.AppendUint32(d, id.Serial)
	d = append(d, byte(len(id.ProductName)))
	d = append(d, id.ProductName...)
	return rrReply(append([]byte{0x81, 0, 0, 0}, d...))
}

// rrReply wraps a CIP reply (mr) as SendRRData's unconnected data item.
func rrReply(mr []byte) []byte {
	le := binary.LittleEndian
	body := make([]byte, 6, 16+len(mr))
	body = le.AppendUint16(body, 2)
	body = append(body, 0, 0, 0, 0, 0xB2, 0)
	body = le.AppendUint16(body, uint16(len(mr)))
	body = append(body, mr...)
	h := make([]byte, 24)
	le.PutUint16(h, 0x006F)
	le.PutUint16(h[2:], uint16(len(body)))
	return append(h, body...)
}

// withModules puts I/O modules into a controller's upload, after its
// Local module.
func withModules(t *testing.T, doc []byte, modules ...string) []byte {
	t.Helper()
	i := strings.Index(string(doc), "</Modules>")
	if i < 0 {
		t.Fatal("no </Modules> in the upload")
	}
	var b strings.Builder
	for _, m := range modules {
		name, cat, _ := strings.Cut(m, ":")
		b.WriteString(`<Module Name="` + name + `" CatalogNumber="` + cat + `" Vendor="1" ProductType="7" ProductCode="1" Major="1" Minor="1" ParentModule="Local" ParentModPortId="1" Inhibited="false"><Ports><Port Id="1" Address="1" Type="ICP" Upstream="true"/></Ports></Module>` + "\n")
	}
	return []byte(string(doc[:i]) + b.String() + string(doc[i:]))
}

// downloadCalls are the calls that change the controller.
func writes(f *fakeAgent) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasSuffix(c, "/download") || (strings.HasPrefix(c, "POST") && strings.HasSuffix(c, "/mode")) ||
			strings.HasSuffix(c, "/import-rungs") || strings.HasSuffix(c, "/partial-import-with-target") {
			out = append(out, c)
		}
	}
	return out
}

func buildPlan(t *testing.T, f *fakeAgent, c *logixd.Client, src string, o Options) *DownloadPlan {
	t.Helper()
	o.Client, o.Mode = c, BuildOnly
	if o.Target.CommPath == "" {
		o.Target = keepTarget(t)
	}
	rep, err := Run(context.Background(), src, o)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if rep.Plan == nil {
		t.Fatal("a build with a comm path reports no plan")
	}
	return rep.Plan
}

// The token: a controller in Run moves its values every scan, and that
// must not stale a plan; a tag added, a rung changed, a module changed, the
// source or the reset option changed must.
func TestPlanTokenIgnoresValuesButNotLogic(t *testing.T) {
	src := keepSource(t)
	f, c := newFakeAgent(t, running(t))
	base := buildPlan(t, f, c, src, Options{}).Token
	if base == "" || len(base) != 16 {
		t.Fatalf("token = %q", base)
	}
	if again := buildPlan(t, f, c, src, Options{}).Token; again != base {
		t.Errorf("same controller, same source: token %s then %s", base, again)
	}
	run := string(running(t))

	// A running counter: values move, the token does not.
	moved := strings.Replace(run, `Value="72.5"`, `Value="73.25"`, -1)
	if moved == run {
		t.Fatal("fixture: no value to move")
	}
	f.running = []byte(moved)
	if got := buildPlan(t, f, c, src, Options{}).Token; got != base {
		t.Errorf("a value moved and the token changed: %s → %s", base, got)
	}

	// The module case needs --remove-modules to plan at all, and that
	// option is in the token: compare each change with a base built with it.
	f.running = running(t)
	baseRM := buildPlan(t, f, c, src, Options{RemoveModules: true}).Token
	if baseRM == base {
		t.Error("--remove-modules and the token did not change")
	}
	for name, change := range map[string]func() []byte{
		"a tag added on the controller": func() []byte {
			return []byte(strings.Replace(run, "<Tags>", `<Tags><Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal"><Data Format="L5K"><![CDATA[0]]></Data></Tag>`, 1))
		},
		"a rung changed on the controller": func() []byte {
			return []byte(strings.Replace(run, "XIC(StartPB)", "XIO(StartPB)", 1))
		},
		"a module added on the controller": func() []byte { return withModules(t, []byte(run), "Out1:1756-OB16E") },
	} {
		changed := change()
		if string(changed) == run {
			t.Fatalf("%s: fixture unchanged", name)
		}
		f.running = changed
		if got := buildPlan(t, f, c, src, Options{RemoveModules: true}).Token; got == baseRM {
			t.Errorf("%s: the token did not change", name)
		}
	}
	f.running = running(t)
	if got := buildPlan(t, f, c, src+"\n", Options{}).Token; got != base {
		t.Error("a blank line at the end changes nothing written, and the token changed")
	}
	if got := buildPlan(t, f, c, strings.Replace(src, "END_LD", "  RUNG extra\n    StopPB ( HiLevelAlm )\nEND_LD", 1), Options{}).Token; got == base {
		t.Error("the source changed and the token did not")
	}
	// The manifest is part of what is downloaded: the same program with a
	// tag's description or initial value changed is another plan.
	for name, change := range map[string]func(*Target){
		"a description in nautilus.yaml":    func(tg *Target) { tg.Descs["HiLevelSP"] = "LAH-101 setpoint, raised" },
		"an initial value in nautilus.yaml": func(tg *Target) { tg.Inits["HiLevelSP"] = 90.0 },
	} {
		tg := keepTarget(t)
		change(&tg)
		if got := buildPlan(t, f, c, src, Options{Target: tg}).Token; got == base {
			t.Errorf("%s: the token did not change", name)
		}
	}
	// The project's hardware list and tag set, the controller's state and
	// --run-after: each is another plan.
	hw, err := writer.ParseHardware("hw.L5X", withModules(t, running(t), "Out1:1756-OB16E"))
	if err != nil {
		t.Fatal(err)
	}
	tg := keepTarget(t)
	tg.Hardware = hw
	if got := buildPlan(t, f, c, src, Options{Target: tg}).Token; got == base {
		t.Error("a module added to target.logix.hardware: the token did not change")
	}
	if got := buildPlan(t, f, c, strings.Replace(src, "SpareSP    : DINT;", "SpareSP    : DINT;\n    Extra2     : DINT;", 1), Options{}).Token; got == base {
		t.Error("a tag added to the project: the token did not change")
	}
	f.mode = "Program"
	stopped := buildPlan(t, f, c, src, Options{}).Token
	f.mode = "Run"
	if stopped == base {
		t.Error("the same plan on a stopped and a running controller: one token")
	}
	if got := buildPlan(t, f, c, src, Options{RunAfter: true}).Token; got == base {
		t.Error("--run-after and the token did not change")
	}
	// Where a rung sits in the export is not logic: blank lines or a
	// longer description above it leave the plan alone.
	f.running = []byte(strings.Replace(run, `<Rung Number="0"`, "\n\n\n"+`<Rung Number="0"`, 1))
	if string(f.running) == run {
		t.Fatal("fixture: no rung 0")
	}
	if got := buildPlan(t, f, c, src, Options{}).Token; got != base {
		t.Error("rungs moved down the export, nothing else changed, and the token changed")
	}
	// A UDT member retyped on the controller is.
	f.running = []byte(strings.Replace(run, `<Member Name="Speed" DataType="REAL"`, `<Member Name="Speed" DataType="DINT"`, 1))
	if string(f.running) == run {
		t.Fatal("fixture: no UDT member Speed REAL")
	}
	if got := buildPlan(t, f, c, src, Options{}).Token; got == base {
		t.Error("a UDT member retyped on the controller: the token did not change")
	}
	f.running = running(t)
	if got := buildPlan(t, f, c, src, Options{ResetValues: true}).Token; got == base {
		t.Error("--reset-values and the token did not change")
	}
}

// A download whose plan no longer matches is refused before anything is
// built or sent; with the plan it was confirmed on, it goes.
func TestDownloadRefusesAStalePlan(t *testing.T) {
	src := keepSource(t)
	f, c := newFakeAgent(t, running(t))
	f.mode = "Program"
	token := buildPlan(t, f, c, src, Options{}).Token
	f.running = []byte(strings.Replace(string(running(t)), "XIC(StartPB)", "XIO(StartPB)", 1))
	f.calls = nil
	_, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: token})
	var pc *PlanChangedError
	if !errors.As(err, &pc) || pc.Confirmed != token {
		t.Fatalf("err = %v (%T)", err, err)
	}
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/build") || strings.HasSuffix(call, "/download") {
			t.Errorf("%s after the refusal", call)
		}
	}
	f.running = running(t)
	token = buildPlan(t, f, c, src, Options{}).Token
	if rep, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: token}); err != nil || !rep.Verified {
		t.Fatalf("the confirmed plan: err = %v", err)
	}
}

// The typed confirmation: wrong, refused; missing for a controller in
// Run asked into Program mode, refused; right, the download goes.
func TestDownloadNeedsTheControllersNameTyped(t *testing.T) {
	src := keepSource(t)
	for _, tc := range []struct {
		name, mode, confirm string
		programMode         bool
		want                string // "" goes
	}{
		{"run, no name", "Run", "", true, "type its name to confirm (--confirm DemoLine)"},
		{"remote run, no name", "Remote Run", "", true, "type its name"},
		{"wrong name", "Run", "Demoline", true, `the confirmation "Demoline" is not the controller's name "DemoLine"`},
		{"wrong name in program mode", "Program", "Skid", false, "is not the controller's name"},
		{"run, typed", "Run", "DemoLine", true, ""},
		{"program, no name needed", "Program", "", false, ""},
	} {
		f, c := newFakeAgent(t, running(t))
		f.mode = tc.mode
		rep, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: tc.programMode, Confirm: tc.confirm})
		if tc.want == "" {
			if err != nil || !rep.Verified {
				t.Errorf("%s: err = %v", tc.name, err)
			}
			continue
		}
		var ce *ConfirmError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
		if w := writes(f); len(w) > 0 {
			t.Errorf("%s: wrote %v", tc.name, w)
		}
	}
}

// A download confirmed by flags (#1758): refused, nothing written, once
// the plan is logged, unless target.logix.downloads allows it; allowed, it
// always needs the name, whatever the mode, and goes with a loud line
// just before anything is sent. A typed confirmation (the editor) is as
// it was: TestDownloadNeedsTheControllersNameTyped.
func TestDownloadConfirmedByFlags(t *testing.T) {
	src := keepSource(t)
	for _, tc := range []struct {
		name, mode, confirm string
		by                  FlagDownloads
		programMode         bool
		want                string // "" goes
	}{
		{"refused, named", "Program", "DemoLine", ByFlagsRefused, false, "target.logix.downloads is not allowed"},
		{"refused, in Run", "Run", "DemoLine", ByFlagsRefused, true, "target.logix.downloads is not allowed"},
		{"a value the gate does not know", "Program", "DemoLine", FlagDownloads(7), false, "target.logix.downloads is not allowed"},
		// The editor's download to a target that does not allow it
		// (#1795): naut logix serve refuses it first; this is the backstop,
		// in the editor's words.
		{"typed in the editor, not allowed", "Program", "DemoLine", TypedRefused, false, "refusing a download from the editor of DemoLine at "},
		{"typed in the editor, not allowed, in Run", "Run", "DemoLine", TypedRefused, true, "target.logix.downloads is not allowed"},
		// Fail closed: a caller that never says how its download was
		// confirmed is refused, never read as typed.
		{"the zero value: no confirmation source", "Program", "DemoLine", Unconfirmed, false, "does not say how it was confirmed"},
		{"the zero value, in Run", "Run", "DemoLine", Unconfirmed, true, "does not say how it was confirmed"},
		{"allowed, program, no name", "Program", "", ByFlagsAllowed, false, "needs the controller's name typed: --confirm DemoLine"},
		{"allowed, wrong name", "Program", "demoline", ByFlagsAllowed, false, "is not the controller's name"},
		{"allowed, named, no plan", "Program", "DemoLine", ByFlagsAllowed, false, "download refused, nothing sent: plan first"},
		{"allowed, run, named, no plan", "Run", "DemoLine", ByFlagsAllowed, true, "download refused, nothing sent: plan first"},
		{"allowed, program, named", "Program", "DemoLine", ByFlagsAllowed, false, ""},
		{"allowed, run, named", "Run", "DemoLine", ByFlagsAllowed, true, ""},
	} {
		f, c := newFakeAgent(t, running(t))
		f.mode = tc.mode
		token := ""
		if !strings.HasSuffix(tc.name, "no plan") {
			token = plannedToken(t, src, Options{Client: c, Target: keepTarget(t)})
		}
		planned := len(writes(f))
		var log []string
		rep, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ProgramMode: tc.programMode, Confirm: tc.confirm, ByFlags: tc.by, Plan: token,
			Log: func(format string, a ...any) { log = append(log, fmt.Sprintf(format, a...)) }})
		all := strings.Join(log, "\n")
		loud := strings.Contains(all, "DOWNLOAD CONFIRMED BY FLAGS of DemoLine at ")
		if !strings.Contains(all, "DOWNLOAD to DemoLine at ") {
			t.Errorf("%s: the plan was not logged:\n%s", tc.name, all)
		}
		if tc.want == "" {
			if err != nil || !rep.Verified {
				t.Errorf("%s: err = %v", tc.name, err)
			}
			if !loud || !strings.Contains(all, "downloads confirmed by flags: allowed (target.logix.downloads)") {
				t.Errorf("%s: no loud line or plan line:\n%s", tc.name, all)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
		if w := writes(f)[planned:]; len(w) > 0 {
			t.Errorf("%s: wrote %v", tc.name, w)
		}
		if loud {
			t.Errorf("%s: the loud line went out for a refused download:\n%s", tc.name, all)
		}
	}
}

// plannedToken is the token of the plan a build of src prints.
func plannedToken(t *testing.T, src string, o Options) string {
	t.Helper()
	o.Mode = BuildOnly
	rep, err := Run(context.Background(), src, o)
	if err != nil || rep.Plan == nil || rep.Plan.Token == "" {
		t.Fatalf("no plan: %v", err)
	}
	return rep.Plan.Token
}

// Every download that can go has a plan whose token confirms it: a build
// and a download work the token out at different points, and a script has
// no other way in. A controller with no project included.
func TestAPlannedTokenConfirmsItsDownload(t *testing.T) {
	src := keepSource(t)
	for _, tc := range []struct {
		name, mode string
		up         []byte
		o          Options
	}{
		{"a controller with no project", "Program", nil, Options{}},
		{"--reset-values", "Run", running(t), Options{ProgramMode: true, ResetValues: true}},
		{"--run-after", "Run", running(t), Options{ProgramMode: true, RunAfter: true}},
		{"--remove-modules", "Program", withModules(t, running(t), "Out1:1756-OB16E"), Options{RemoveModules: true}},
	} {
		f, c := newFakeAgent(t, tc.up)
		f.mode = tc.mode
		o := tc.o
		o.Client, o.Target, o.Confirm, o.ByFlags = c, keepTarget(t), "DemoLine", ByFlagsAllowed
		o.Plan = plannedToken(t, src, o)
		o.Mode = Download
		if rep, err := Run(context.Background(), src, o); err != nil || !rep.Verified {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}

// The loud line of a download confirmed by flags goes out after the
// build and every check, right before the controller is changed, naming
// the logixd; a check that refuses after the build (the controller left
// Run since its plan) never prints it.
func TestFlagDownloadLoudLineIsTheLastThingBeforeTheWrite(t *testing.T) {
	src := keepSource(t)
	for _, tc := range []struct {
		name   string
		moveTo string // the mode the controller reads once the build is done; "" stays
		sends  bool
	}{
		{"sent", "", true},
		{"the controller left Run since the plan", "Program", false},
	} {
		f, c := newFakeAgent(t, running(t))
		f.mode = "Run"
		token := plannedToken(t, src, Options{Client: c, Target: keepTarget(t)})
		var mu sync.Mutex
		var events []string
		add := func(e string) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e)
		}
		built := false
		f.hook = func(r *http.Request) {
			add("REQ " + r.Method + " " + r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/build") {
				built = true
			}
			if built && tc.moveTo != "" && strings.HasSuffix(r.URL.Path, "/mode") && r.Method == http.MethodGet {
				f.mode = tc.moveTo
			}
		}
		_, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ProgramMode: true, Confirm: "DemoLine", ByFlags: ByFlagsAllowed, Plan: token,
			Log: func(format string, a ...any) { add(fmt.Sprintf(format, a...)) }})
		mu.Lock()
		ev := append([]string{}, events...)
		mu.Unlock()
		loudAt, buildAt, writeAt := -1, -1, -1
		for i, e := range ev {
			switch {
			case strings.HasPrefix(e, "DOWNLOAD CONFIRMED BY FLAGS of DemoLine at ") && loudAt < 0:
				loudAt = i
				if want := LoudLine("DemoLine", keepTarget(t).CommPath, c.BaseURL); e != want {
					t.Errorf("%s: loud line %q, want %q", tc.name, e, want)
				}
			case strings.HasSuffix(e, "/build"):
				buildAt = i
			case writeAt < 0 && (strings.HasSuffix(e, "/download") || strings.HasPrefix(e, "REQ POST") && strings.HasSuffix(e, "/mode")):
				writeAt = i
			}
		}
		if !tc.sends {
			if err == nil || loudAt >= 0 || writeAt >= 0 {
				t.Errorf("%s: err = %v, loud at %d, write at %d:\n%s", tc.name, err, loudAt, writeAt, strings.Join(ev, "\n"))
			}
			continue
		}
		if err != nil || buildAt < 0 || writeAt < 0 || !(buildAt < loudAt && loudAt < writeAt) {
			t.Errorf("%s: err = %v; build at %d, loud line at %d, first write at %d:\n%s", tc.name, err, buildAt, loudAt, writeAt, strings.Join(ev, "\n"))
		}
	}
}

// Refused before any write: a controller holding another project, another
// processor, a module the download would remove, a pinned serial that is
// another unit or cannot be read.
func TestDownloadRefusesAnotherController(t *testing.T) {
	src := keepSource(t)
	run := string(running(t))
	echoPath := `EmulateEthernet\10.0.0.9`
	for _, tc := range []struct {
		name     string
		running  string
		target   func(*Target)
		identity *logixd.Identity
		remove   bool
		want     string
	}{
		{name: "another project", running: strings.Replace(run, `Name="DemoLine" ProcessorType`, `Name="Boiler" ProcessorType`, 1),
			want: `the controller holds project "Boiler", and this project is "DemoLine"`},
		{name: "another processor", running: strings.Replace(run, `ProcessorType="1756-L85E"`, `ProcessorType="1756-L83E"`, 1),
			want: "the controller is a 1756-L83E, and this project is for a 1756-L85E"},
		{name: "a module removed", running: string(withModules(t, []byte(run), "Out1:1756-OB16E")),
			want: "REMOVE 1 I/O module(s) the controller has, because the project does not list them: Out1 (1756-OB16E, slot 1)"},
		{name: "serial pinned, another unit", target: func(tg *Target) { tg.CommPath, tg.Serial = echoPath, "16#0000_0002" },
			identity: &logixd.Identity{Vendor: 1, DeviceType: 14, ProductCode: 1, Serial: 1, ProductName: "1756-L85E"},
			want:     "the controller's serial is 16#0000_0001, and target.logix.serial pins 16#0000_0002"},
		{name: "serial pinned, behind a bridge", target: func(tg *Target) { tg.Serial = "1" },
			want: "the controller's serial could not be read (the comm path goes through 1.2.3.4"},
	} {
		running := run
		if tc.running != "" {
			running = tc.running
		}
		f, c := newFakeAgent(t, []byte(running))
		f.mode, f.identity = "Program", tc.identity
		tg := keepTarget(t)
		if tc.target != nil {
			tc.target(&tg)
		}
		_, err := Run(context.Background(), src, Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine", RemoveModules: tc.remove})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v\n want %q", tc.name, err, tc.want)
		}
		for _, call := range f.calls {
			if strings.HasSuffix(call, "/build") || strings.HasSuffix(call, "/download") {
				t.Errorf("%s: %s after the refusal", tc.name, call)
			}
		}
		// A build reports the refusal in its plan, and does not fail.
		f.calls = nil
		rep, err := Run(context.Background(), src, Options{Client: c, Target: tg, Mode: BuildOnly})
		if err != nil || rep.Plan == nil || !strings.Contains(rep.Plan.Refused, tc.want) ||
			!strings.Contains(strings.Join(rep.Plan.Lines(), "\n"), "REFUSED: ") {
			t.Errorf("%s: build: err = %v, plan = %+v", tc.name, err, rep.Plan)
		}
	}

	// The same serial, read at the controller's own address, goes; and
	// --remove-modules takes the module away on purpose.
	f, c := newFakeAgent(t, running(t))
	f.mode = "Program"
	f.identity = &logixd.Identity{Vendor: 1, DeviceType: 14, ProductCode: 1, Serial: 0xC0FFEE, ProductName: "1756-L85E"}
	tg := keepTarget(t)
	tg.CommPath, tg.Serial = echoPath, "16#00C0_FFEE"
	rep, err := Run(context.Background(), src, Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine"})
	if err != nil || rep.Plan.Serial != "16#00C0_FFEE" {
		t.Errorf("the pinned serial: err = %v, plan serial %q", err, rep.Plan.Serial)
	}
	f, c = newFakeAgent(t, withModules(t, running(t), "Out1:1756-OB16E"))
	f.mode = "Program"
	rep, err = Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, Confirm: "DemoLine", RemoveModules: true})
	if err != nil || len(rep.Plan.Removed) != 1 {
		t.Errorf("--remove-modules: err = %v, removed %v", err, rep.Plan.Removed)
	}
}

// Program mode is a step of its own, read back: a controller that stays
// in Run (its keyswitch) is refused with nothing downloaded and is NOT in
// doubt. Asked to, a verified download puts a controller that was running
// back in Run; one that was stopped is refused --run-after up front.
func TestDownloadProgramModeStepAndRunAfter(t *testing.T) {
	src := keepSource(t)
	f, c := newFakeAgent(t, running(t))
	f.keyswitchRun = true
	_, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"})
	var ke *KeyswitchError
	var ou *OutcomeUnknownError
	if !errors.As(err, &ke) || errors.As(err, &ou) || !strings.Contains(err.Error(), "keyswitch in RUN") {
		t.Fatalf("keyswitch: err = %v (%T)", err, err)
	}
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/download") {
			t.Error("downloaded with the controller in Run")
		}
	}

	f, c = newFakeAgent(t, running(t))
	var lines []string
	rep, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", RunAfter: true,
		Log: func(format string, a ...any) { lines = append(lines, format) }})
	if err != nil || !rep.Verified || rep.ModeAfter != "Run" {
		t.Fatalf("run after: err = %v, report = %+v", err, rep)
	}
	if strings.Join(f.modeSets, ",") != "Program,Run" {
		t.Errorf("modes asked for = %v, want Program then Run", f.modeSets)
	}
	// Run only after the verify: the last upload comes before the Run.
	lastUpload, run := -1, -1
	for i, call := range f.calls {
		if strings.HasSuffix(call, "/upload-to-new") {
			lastUpload = i
		}
		if strings.HasPrefix(call, "POST") && strings.HasSuffix(call, "/mode") {
			run = i
		}
	}
	if run < lastUpload {
		t.Errorf("Run before the verify: %v", f.calls)
	}

	// Stopped before: --run-after is refused, nothing written.
	f, c = newFakeAgent(t, running(t))
	f.mode = "Program"
	_, err = Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, Confirm: "DemoLine", RunAfter: true})
	var re *RunAfterError
	if !errors.As(err, &re) || len(writes(f)) > 0 {
		t.Errorf("run after a stopped controller: err = %v, writes %v", err, writes(f))
	}
	// A verify that fails: never Run.
	f, c = newFakeAgent(t, running(t))
	f.downloadKeeps = true
	src2 := strings.Replace(src, "END_LD", "  RUNG extra\n    StopPB ( HiLevelAlm )\nEND_LD", 1)
	_, err = Run(context.Background(), src2, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", RunAfter: true})
	if err == nil || strings.Join(f.modeSets, ",") != "Program" {
		t.Errorf("failed verify: err = %v, modes %v", err, f.modeSets)
	}
}

// The plan says what happens, in words: the stop, the outputs, the
// modules, the values.
func TestPlanLinesSayWhatHappens(t *testing.T) {
	f, c := newFakeAgent(t, withModules(t, running(t), "Out1:1756-OB16E"))
	p := buildPlan(t, f, c, keepSource(t), Options{ProgramMode: true})
	text := strings.Join(p.Lines(), "\n")
	for _, want := range []string{
		"DOWNLOAD to DemoLine at " + keepTarget(t).CommPath + " (plan " + p.Token + ")",
		"mode: Run now → Program for the download → it STAYS in Program mode afterwards",
		"THE CONTROLLER STOPS",
		"every output goes to the state its module's configuration gives Program mode",
		"I/O modules (outputs go to their Program-mode state): Out1 (1756-OB16E, slot 1)",
		"REMOVED by the download (not in the project): Out1 (1756-OB16E, slot 1)",
		"tag values: 12 kept from the controller",
		"REFUSED: the download would REMOVE 1 I/O module(s)",
		"NOT CHECKED for edits since the upload: no change signal (target.logix.host is not set). An online edit made on the controller after its upload is replaced by the download",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lacks %q:\n%s", want, text)
		}
	}
	if p.Confirmation() != "DemoLine" {
		t.Errorf("confirmation = %q", p.Confirmation())
	}
}

// The mode is read again after the build: a controller that left the
// state its plan was made on is refused with nothing changed.
func TestDownloadRefusesAControllerThatChangedModeSincePlan(t *testing.T) {
	src := keepSource(t)
	for _, c := range []struct {
		name, plan, during string
		o                  Options
	}{
		// Run at the plan, --run-after; stopped during the build: it would
		// be downloaded and started.
		{"stopped since", "Run", "Program", Options{ProgramMode: true, Confirm: "DemoLine", RunAfter: true}},
		// Program at the plan, no name typed; started during the build: it
		// would be stopped on a plan that said it was stopped already.
		{"started since", "Program", "Run", Options{ProgramMode: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, cl := newFakeAgent(t, running(t))
			f.mode = c.plan
			f.hook = func(r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/build") {
					f.mode = c.during
				}
			}
			o := c.o
			o.Client, o.Target, o.Mode, o.ByFlags = cl, keepTarget(t), Download, Typed
			_, err := Run(context.Background(), src, o)
			var me *ModeChangedError
			if !errors.As(err, &me) || me.Plan != c.plan || me.Now != c.during {
				t.Fatalf("err = %v (%T)", err, err)
			}
			if w := writes(f); len(w) > 0 {
				t.Errorf("changed the controller: %v", w)
			}
		})
	}
}

// --run-after reads the mode back: a controller that stays in Program is
// reported as stopped, never as back in Run.
func TestRunAfterReadsTheModeBack(t *testing.T) {
	f, c := newFakeAgent(t, running(t))
	f.hook = func(r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/download") {
			f.keyswitchRun = true // held in Program from here on
		}
	}
	rep, err := Run(context.Background(), keepSource(t), Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", RunAfter: true})
	if err != nil || !rep.Verified {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if inRun(rep.ModeAfter) || !strings.Contains(rep.ModeWarning, "it is STOPPED") {
		t.Errorf("mode after %q, warning %q", rep.ModeAfter, rep.ModeWarning)
	}
}

// #1784: Options.BeforeDownload is called once, after the build and
// every check and before anything changes the controller; its note ends
// the loud line, and its error refuses the download, nothing sent. A
// download a check refuses never calls it.
func TestBeforeDownloadIsTheRecordBeforeTheWrite(t *testing.T) {
	src := keepSource(t)
	for _, tc := range []struct {
		name   string
		moveTo string // the mode the controller reads once the build is done; "" stays
		fail   bool   // the hook's record fails
		called bool
		sends  bool
	}{
		{"sent", "", false, true, true},
		{"the record fails", "", true, true, false},
		{"a check refuses it", "Program", false, false, false},
	} {
		f, c := newFakeAgent(t, running(t))
		f.mode = "Run"
		token := plannedToken(t, src, Options{Client: c, Target: keepTarget(t)})
		var mu sync.Mutex
		var events []string
		add := func(e string) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e)
		}
		built := false
		f.hook = func(r *http.Request) {
			add("REQ " + r.Method + " " + r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/build") {
				built = true
			}
			if built && tc.moveTo != "" && strings.HasSuffix(r.URL.Path, "/mode") && r.Method == http.MethodGet {
				f.mode = tc.moveTo
			}
		}
		calls := 0
		_, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ProgramMode: true, Confirm: "DemoLine", ByFlags: ByFlagsAllowed, Plan: token,
			Log: func(format string, a ...any) { add(fmt.Sprintf(format, a...)) },
			BeforeDownload: func(rep *Report) (string, error) {
				calls++
				add("RECORD")
				if rep.Plan == nil || rep.Plan.Token == "" {
					t.Errorf("%s: the record has no plan: %+v", tc.name, rep.Plan)
				}
				if tc.fail {
					return "", errors.New("disk full")
				}
				return "; audit entry X -> /j", nil
			}})
		mu.Lock()
		ev := append([]string{}, events...)
		mu.Unlock()
		recordAt, buildAt, loudAt, writeAt := -1, -1, -1, -1
		for i, e := range ev {
			switch {
			case e == "RECORD":
				recordAt = i
			case strings.HasPrefix(e, "DOWNLOAD CONFIRMED BY FLAGS"):
				loudAt = i
				if want := LoudLine("DemoLine", keepTarget(t).CommPath, c.BaseURL) + "; audit entry X -> /j"; e != want {
					t.Errorf("%s: loud line %q, want %q", tc.name, e, want)
				}
			case strings.HasSuffix(e, "/build"):
				buildAt = i
			case writeAt < 0 && (strings.HasSuffix(e, "/download") || strings.HasPrefix(e, "REQ POST") && strings.HasSuffix(e, "/mode")):
				writeAt = i
			}
		}
		want := 0
		if tc.called {
			want = 1
		}
		if calls != want {
			t.Errorf("%s: BeforeDownload called %d times, want %d", tc.name, calls, want)
		}
		if !tc.sends {
			var re *RecordError
			if err == nil || writeAt >= 0 || loudAt >= 0 || tc.fail != errors.As(err, &re) {
				t.Errorf("%s: err = %v, loud at %d, write at %d:\n%s", tc.name, err, loudAt, writeAt, strings.Join(ev, "\n"))
			}
			continue
		}
		if err != nil || !(buildAt < recordAt && recordAt < loudAt && loudAt < writeAt) {
			t.Errorf("%s: err = %v; build at %d, record at %d, loud line at %d, first write at %d:\n%s", tc.name, err, buildAt, recordAt, loudAt, writeAt, strings.Join(ev, "\n"))
		}
	}
}

// The editor's other-logixd refusal never prints a URL's credentials,
// query or fragment, whatever its caller passes (#1889).
func TestFlagDownloadsRefusedErrorBareURLs(t *testing.T) {
	e := &FlagDownloadsRefusedError{Controller: "DemoLine", Editor: true,
		Agent: "http://me:servepw@127.0.0.1:1/?token=q2#f", WantAgent: "https://ops:manifestpw@192.0.2.1:8188/x?token=q1"}
	msg := e.Error()
	for _, secret := range []string{"servepw", "manifestpw", "me:", "ops:", "q1", "q2", "#f"} {
		if strings.Contains(msg, secret) {
			t.Errorf("the refusal carries %q: %s", secret, msg)
		}
	}
	if !strings.Contains(msg, "through the logixd at http://127.0.0.1:1/: target.logix.agent is https://192.0.2.1:8188/x,") {
		t.Errorf("msg = %s", msg)
	}
}

// embeddedIO is a CompactLogix 5370 L1's embedded Discrete_IO module, as
// Logix Designer exports it (the writer's lab row).
func embeddedIO(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "writer", "testdata", "local", "1769-L16ER-BB1B.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, `<Module Name="Discrete_IO"`)
	j := strings.Index(s[i:], "</Module>")
	if i < 0 || j < 0 {
		t.Fatal("no Discrete_IO module in the lab row")
	}
	return s[i:i+j+len("</Module>")] + "\n"
}

// A project that lacks the controller's embedded Discrete_IO module is
// refused, --remove-modules or not: Logix Designer cannot remove the
// module, it adds it back at its default configuration over the
// controller's own. The plan names it on a line of its own, not as a
// removal.
func TestDownloadRefusesResettingTheEmbeddedModule(t *testing.T) {
	src := keepSource(t)
	run := string(running(t))
	i := strings.Index(run, "</Modules>")
	upload := []byte(run[:i] + embeddedIO(t) + run[i:])
	const want = "RESET the controller's embedded I/O module Discrete_IO (Embedded, slot 1) to Logix Designer's default configuration"
	for _, remove := range []bool{false, true} {
		f, c := newFakeAgent(t, upload)
		f.mode = "Program"
		_, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, Confirm: "DemoLine", RemoveModules: remove})
		var re *EmbeddedModuleResetError
		if !errors.As(err, &re) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "--remove-modules does not cover it") {
			t.Errorf("--remove-modules %v: err = %v", remove, err)
		}
		if w := writes(f); len(w) != 0 {
			t.Errorf("--remove-modules %v: %v after the refusal", remove, w)
		}
		rep, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: BuildOnly, RemoveModules: remove})
		if err != nil || rep.Plan == nil {
			t.Fatalf("build: err = %v", err)
		}
		lines := strings.Join(rep.Plan.Lines(), "\n")
		if len(rep.Plan.Removed) != 0 || len(rep.Plan.Reset) != 1 || !strings.Contains(rep.Plan.Refused, want) ||
			!strings.Contains(lines, "RESET to Logix Designer's defaults by the download (embedded; it cannot be removed): Discrete_IO (Embedded, slot 1)") ||
			strings.Contains(lines, "REMOVED by the download") {
			t.Errorf("--remove-modules %v: plan removed %v reset %v refused %q\n%s", remove, rep.Plan.Removed, rep.Plan.Reset, rep.Plan.Refused, lines)
		}
	}

	// A hand-made project for the 1769-L16ER-BB1B at v38: the writer emits
	// the embedded module itself, so the plan neither resets nor removes it.
	l16 := strings.Replace(string(upload), `ProcessorType="1756-L85E"`, `ProcessorType="1769-L16ER-BB1B"`, 1)
	f, c := newFakeAgent(t, []byte(l16))
	f.mode = "Program"
	tg := keepTarget(t)
	tg.Processor = "1769-L16ER-BB1B"
	rep, err := Run(context.Background(), src, Options{Client: c, Target: tg, Mode: BuildOnly})
	if err != nil || rep.Plan == nil || len(rep.Plan.Reset) != 0 || len(rep.Plan.Removed) != 0 || rep.Plan.Refused != "" {
		t.Errorf("the L16ER's own project: err = %v, plan = %+v", err, rep.Plan)
	}
}

// l16Upload is a 1769-L16ER-BB1B controller's upload: its Local module
// and its embedded Discrete_IO module as the lab exported them (at their
// defaults), the Discrete_IO changed by edit.
func l16Upload(t *testing.T, edit func(module string) string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "writer", "testdata", "local", "1769-L16ER-BB1B.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	module := func(doc, name string) (int, int) {
		i := strings.Index(doc, `<Module Name="`+name+`"`)
		j := strings.Index(doc[i:], "</Module>")
		if i < 0 || j < 0 {
			t.Fatalf("no %s module", name)
		}
		return i, i + j + len("</Module>")
	}
	lab := string(b)
	li, lj := module(lab, "Local")
	run := string(running(t))
	ri, rj := module(run, "Local")
	run = run[:ri] + lab[li:lj] + run[rj:]
	i := strings.Index(run, "</Modules>")
	run = run[:i] + edit(embeddedIO(t)) + run[i:]
	return []byte(strings.Replace(run, `ProcessorType="1756-L85E"`, `ProcessorType="1769-L16ER-BB1B"`, 1))
}

// edit replaces each old with its new in s, once each, and fails when one
// is not there.
func edit(t *testing.T, s string, oldNew ...string) string {
	t.Helper()
	for i := 0; i < len(oldNew); i += 2 {
		if !strings.Contains(s, oldNew[i]) {
			t.Fatalf("no %q to edit", oldNew[i])
		}
		s = strings.Replace(s, oldNew[i], oldNew[i+1], 1)
	}
	return s
}

// A download that replaces the configuration of a module the controller
// has (#1893): a hand-made project for a 1769-L16ER-BB1B sends the
// embedded Discrete_IO at its defaults (the writer's own), over a
// controller whose Discrete_IO has its outputs on in Program mode, a
// slower input filter and another RPI. The plan names the module and what
// changes; the download is refused, nothing sent, unless --change-modules
// says it is meant, and the flag is in the plan's token. A controller
// whose Discrete_IO is at its defaults, or differs from them only in its
// live input and output data, downloads as before.
func TestDownloadRefusesChangingAModulesConfiguration(t *testing.T) {
	src := keepSource(t)
	tg := keepTarget(t)
	tg.Processor = "1769-L16ER-BB1B"
	custom := func(m string) string {
		return edit(t, m,
			`Name="Pt00FilterOffOn" DataType="INT" Radix="Decimal" Value="1000"`, `Name="Pt00FilterOffOn" DataType="INT" Radix="Decimal" Value="500"`,
			`Name="ProgMode" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0000"`, `Name="ProgMode" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0011"`,
			`RPI="20000"`, `RPI="10000"`)
	}
	build := func(t *testing.T, upload []byte, o Options) *DownloadPlan {
		t.Helper()
		f, c := newFakeAgent(t, upload)
		f.mode = "Program"
		o.Client, o.Target, o.Mode = c, tg, BuildOnly
		rep, err := Run(context.Background(), src, o)
		if err != nil || rep.Plan == nil {
			t.Fatalf("build: err = %v", err)
		}
		return rep.Plan
	}

	t.Run("a custom configuration is refused, then goes with --change-modules", func(t *testing.T) {
		upload := l16Upload(t, custom)
		const what = "Discrete_IO (Embedded, slot 1): ConfigTag (Pt00FilterOffOn 500 → 1000; ProgMode 2#0000_0000_0000_0011 → 2#0000_0000_0000_0000); connection Data RPI 10000 → 20000"
		p := build(t, upload, Options{})
		lines := strings.Join(p.Lines(), "\n")
		if len(p.Changed) != 1 || p.Changed[0] != what || len(p.Removed) != 0 || len(p.Reset) != 0 ||
			!strings.Contains(p.Refused, "CHANGE the configuration of 1 I/O module(s)") || !strings.Contains(p.Refused, "--change-modules") ||
			!strings.Contains(lines, "CHANGED by the download, its configuration replaced with the project's (controller → project): "+what) {
			t.Fatalf("plan changed %q refused %q\n%s", p.Changed, p.Refused, lines)
		}

		f, c := newFakeAgent(t, upload)
		f.mode = "Program"
		_, err := Run(context.Background(), src, Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: p.Token})
		var ce *ModulesChangedError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), what) {
			t.Fatalf("download without --change-modules: err = %v (%T)", err, err)
		}
		if w := writes(f); len(w) != 0 {
			t.Errorf("%v after the refusal", w)
		}

		meant := build(t, upload, Options{ChangeModules: true})
		if meant.Refused != "" || len(meant.Changed) != 1 || !meant.ChangeModules || meant.Token == p.Token ||
			!strings.Contains(strings.Join(meant.Lines(), "\n"), "CHANGED by the download") {
			t.Fatalf("--change-modules: refused %q changed %q token %s (without it %s)", meant.Refused, meant.Changed, meant.Token, p.Token)
		}
		// The plan made without the flag does not confirm a download with it.
		f, c = newFakeAgent(t, upload)
		f.mode = "Program"
		_, err = Run(context.Background(), src, Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: p.Token, ChangeModules: true})
		var pc *PlanChangedError
		if !errors.As(err, &pc) {
			t.Errorf("--change-modules on a plan made without it: err = %v (%T)", err, err)
		}
		f, c = newFakeAgent(t, upload)
		f.mode = "Program"
		if _, err = Run(context.Background(), src, Options{Client: c, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: meant.Token, ChangeModules: true}); err != nil {
			t.Errorf("--change-modules on its own plan: err = %v", err)
		}
		if !slices.ContainsFunc(writes(f), func(c string) bool { return strings.HasSuffix(c, "/download") }) {
			t.Errorf("--change-modules: no download (%v)", writes(f))
		}
	})

	t.Run("the controller's configuration changed since the plan stales it", func(t *testing.T) {
		p := build(t, l16Upload(t, custom), Options{ChangeModules: true})
		again := build(t, l16Upload(t, func(m string) string { return edit(t, custom(m), `RPI="10000"`, `RPI="5000"`) }), Options{ChangeModules: true})
		if again.Token == p.Token {
			t.Errorf("the controller's RPI moved and the token stayed %s", p.Token)
		}
	})

	defaults := build(t, l16Upload(t, func(m string) string { return m }), Options{})
	for _, c := range []struct {
		name string
		edit func(string) string
	}{
		{"the defaults", func(m string) string { return m }},
		{"the defaults, with live input and output data", func(m string) string {
			return edit(t, m,
				`<DataValueMember Name="Data" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0000"/>`, `<DataValueMember Name="Data" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0101"/>`,
				`<![CDATA[[0]]]>`, `<![CDATA[[1]]]>`,
				`<DataValueMember Name="Data" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0000"/>`, `<DataValueMember Name="Data" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0001"/>`)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := build(t, l16Upload(t, c.edit), Options{})
			if len(p.Changed) != 0 || len(p.Unread) != 0 || p.Refused != "" {
				t.Errorf("changed %q unread %q refused %q", p.Changed, p.Unread, p.Refused)
			}
			// I/O data moves every scan on a running controller: it never
			// stales a plan.
			if p.Token != defaults.Token {
				t.Errorf("token %s, the defaults' %s", p.Token, defaults.Token)
			}
		})
	}

	t.Run("a controller's module without its ConfigTag is a change", func(t *testing.T) {
		p := build(t, l16Upload(t, func(m string) string {
			i, j := strings.Index(m, "<ConfigTag"), strings.Index(m, "</ConfigTag>")
			return m[:i] + m[j+len("</ConfigTag>"):]
		}), Options{})
		if len(p.Changed) != 1 || !strings.Contains(p.Changed[0], "ConfigTag: only in the project") || p.Refused == "" {
			t.Errorf("changed %q refused %q", p.Changed, p.Refused)
		}
	})
}

// Fail closed: a configuration that cannot be read, on either side, is
// never "unchanged": the plan says so, and the download is refused,
// --change-modules or not (that flag says a change shown is meant).
func TestUnreadableModuleConfigurationIsRefused(t *testing.T) {
	have := map[string]*l5x.Module{"discrete_io": {Name: "Discrete_IO", CatalogNumber: "Embedded", Ports: []l5x.ModulePort{{Address: "1", Upstream: true}}}}
	good := l16Upload(t, func(m string) string { return m })
	for _, c := range []struct {
		name        string
		before, gen []byte
		side        string
	}{
		{"the controller's", []byte("not an L5X"), good, "the controller's configuration could not be read ("},
		{"the project's", good, []byte("not an L5X"), "the project's configuration could not be read ("},
		{"a module the upload's XML lacks", []byte(strings.Replace(string(good), `<Module Name="Discrete_IO"`, `<Module Name="Other"`, 1)), good, "the controller's configuration could not be read"},
	} {
		changed, unread := configChanges(planInput{beforeRaw: c.before, genRaw: c.gen}, have, []string{"discrete_io"})
		if len(changed) != 0 || len(unread) != 1 || !strings.Contains(unread[0], "Discrete_IO (Embedded, slot 1): "+c.side) {
			t.Errorf("%s: changed %q unread %q", c.name, changed, unread)
		}
	}
	p := &DownloadPlan{Controller: "DemoLine", ProjectController: "DemoLine", Unread: []string{"Discrete_IO (Embedded, slot 1): the controller's configuration could not be read (x)"}}
	for _, flag := range []bool{false, true} {
		var ue *ModuleConfigUnreadError
		if err := p.check(Options{ChangeModules: flag}); !errors.As(err, &ue) || !strings.Contains(err.Error(), "--change-modules or not") {
			t.Errorf("--change-modules %v: check = %v", flag, err)
		}
	}
	if lines := strings.Join(p.Lines(), "\n"); !strings.Contains(lines, "NOT READ, so it may be changed by the download: Discrete_IO") {
		t.Errorf("the plan does not say it:\n%s", lines)
	}
}

// A project whose target.logix.hardware carries the controller's own
// modules (naut logix import of its export) sends them as they are, so
// its plan changes none. A hardware file exported earlier, before the
// controller's configuration moved, is a change the plan names (#1893).
func TestDownloadComparesTheHardwareFilesModules(t *testing.T) {
	src := keepSource(t)
	custom := func(m string) string {
		return edit(t, m, `Name="ProgMode" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0000"`, `Name="ProgMode" DataType="INT" Radix="Binary" Value="2#0000_0000_0000_0011"`, `RPI="20000"`, `RPI="10000"`)
	}
	controller := l16Upload(t, custom)
	for _, c := range []struct {
		name    string
		export  []byte
		changed string
	}{
		{"its own export", controller, ""},
		{"a stale export", l16Upload(t, func(m string) string { return edit(t, custom(m), `RPI="10000"`, `RPI="40000"`) }),
			"Discrete_IO (Embedded, slot 1): connection Data RPI 10000 → 40000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hw, err := writer.ParseHardware("hardware.L5X", c.export)
			if err != nil {
				t.Fatal(err)
			}
			tg := keepTarget(t)
			tg.Processor, tg.Hardware = "1769-L16ER-BB1B", hw
			f, cl := newFakeAgent(t, controller)
			f.mode = "Program"
			rep, err := Run(context.Background(), src, Options{Client: cl, Target: tg, Mode: BuildOnly})
			if err != nil || rep.Plan == nil {
				t.Fatalf("build: err = %v", err)
			}
			p := rep.Plan
			if got := strings.Join(p.Changed, " | "); got != c.changed || len(p.Unread) != 0 || len(p.Removed) != 0 || len(p.Reset) != 0 || (p.Refused == "") != (c.changed == "") {
				t.Errorf("changed %q (want %q) unread %q removed %q reset %q refused %q", got, c.changed, p.Unread, p.Removed, p.Reset, p.Refused)
			}
		})
	}
}

// outputImage sets the Discrete_IO module's output data to v, in both its
// forms.
func outputImage(t *testing.T, m string, v int) string {
	t.Helper()
	i := strings.Index(m, "<OutputTag")
	j := strings.Index(m, "</OutputTag>")
	if i < 0 || j < 0 {
		t.Fatal("no OutputTag")
	}
	out := edit(t, m[i:j], `<![CDATA[[0]]]>`, fmt.Sprintf(`<![CDATA[[%d]]]>`, v),
		`Value="2#0000_0000_0000_0000"`, fmt.Sprintf(`Value="2#%s"`, binary16(v)))
	return m[:i] + out + m[j:]
}

func binary16(v int) string {
	s := fmt.Sprintf("%016b", v)
	return s[0:4] + "_" + s[4:8] + "_" + s[8:12] + "_" + s[12:16]
}

// sentOutput is the Discrete_IO module's OutputTag in the L5X a download
// sent.
func sentOutput(t *testing.T, sent []byte) string {
	t.Helper()
	s := string(sent)
	i := strings.Index(s, `<Module Name="Discrete_IO"`)
	if i < 0 {
		t.Fatal("no Discrete_IO in what was sent")
	}
	s = s[i:]
	a, b := strings.Index(s, "<OutputTag"), strings.Index(s, "</OutputTag>")
	if a < 0 || b < 0 {
		t.Fatal("no OutputTag in the sent Discrete_IO")
	}
	return s[a:b]
}

// A module's I/O data is scan state, never compared (#1893), so the
// download never sends the image a project holds: the controller's is
// kept, as a tag's value is. A hardware file exported when the outputs
// were on ([3]) does not put [3] back over a controller at [0], and a
// hand-made project's default image does not reset a controller's. The
// plan says how many it keeps, and --reset-values does not change it.
func TestDownloadKeepsTheControllersModuleIOData(t *testing.T) {
	src := keepSource(t)
	for _, c := range []struct {
		name       string
		controller int
		export     int // the hardware file's output image; -1 none (hand-made)
		reset      bool
	}{
		{"a stale hardware export", 0, 3, false},
		{"a stale hardware export, --reset-values", 0, 3, true},
		{"a hand-made project's default image", 5, -1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			controller := l16Upload(t, func(m string) string { return outputImage(t, m, c.controller) })
			tg := keepTarget(t)
			tg.Processor = "1769-L16ER-BB1B"
			if c.export >= 0 {
				hw, err := writer.ParseHardware("hardware.L5X", l16Upload(t, func(m string) string { return outputImage(t, m, c.export) }))
				if err != nil {
					t.Fatal(err)
				}
				tg.Hardware = hw
			}
			f, cl := newFakeAgent(t, controller)
			f.mode = "Program"
			var sent []byte
			rep, err := Run(context.Background(), src, Options{Client: cl, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine", ResetValues: c.reset,
				Keep: func(name string, raw []byte) {
					if name == "DemoLine.L5X" {
						sent = raw
					}
				}})
			if err != nil {
				t.Fatalf("download: %v", err)
			}
			want := fmt.Sprintf(`<![CDATA[[%d]]]>`, c.controller)
			if got := sentOutput(t, sent); !strings.Contains(got, want) || !strings.Contains(got, `Value="2#`+binary16(c.controller)+`"`) {
				t.Errorf("sent output image, want the controller's %s:\n%s", want, got)
			}
			lines := strings.Join(rep.Plan.Lines(), "\n")
			if len(rep.Plan.Changed) != 0 || !strings.Contains(lines, "module I/O data: 2 kept from the controller, never the project's stored image: Discrete_IO connection Data InputTag; Discrete_IO connection Data OutputTag") {
				t.Errorf("changed %q\n%s", rep.Plan.Changed, lines)
			}
		})
	}
}

// A project with Add-On Instructions is built from a skeleton, not the
// whole L5X: the skeleton carries the modules, so it keeps the
// controller's I/O data too.
func TestAnAOIProjectsSkeletonKeepsTheControllersModuleIOData(t *testing.T) {
	motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
	src, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
	tg := target()
	tg.Libs, tg.Processor = []string{string(motor)}, "1769-L16ER-BB1B"
	controller := l16Upload(t, func(m string) string { return outputImage(t, m, 5) })
	f, cl := newFakeAgent(t, controller)
	f.mode = "Program"
	var skeleton []byte
	_, err := Run(context.Background(), string(src), Options{Client: cl, Target: tg, Mode: Download, ByFlags: Typed, Confirm: "DemoLine",
		Keep: func(name string, raw []byte) {
			if strings.HasSuffix(name, ".skeleton.L5X") {
				skeleton = raw
			}
		}})
	if skeleton == nil {
		t.Fatalf("no skeleton was built (err %v)", err)
	}
	if got := sentOutput(t, skeleton); !strings.Contains(got, `<![CDATA[[5]]]>`) {
		t.Errorf("the skeleton's output image is not the controller's [5]:\n%s", got)
	}
}

// outputTag applies f to the Discrete_IO module's OutputTag element.
func outputTag(t *testing.T, m string, f func(string) string) string {
	t.Helper()
	i, j := strings.Index(m, "<OutputTag"), strings.Index(m, "</OutputTag>")
	if i < 0 || j < 0 {
		t.Fatal("no OutputTag")
	}
	return m[:i] + f(m[i:j]) + m[j:]
}

// dropData removes the <Data Format="format"> elements of an element's
// text ("" every one).
func dropData(s, format string) string {
	for {
		i := strings.Index(s, `<Data Format="`+format)
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "</Data>")
		s = s[:i] + s[i+j+len("</Data>"):]
	}
}

// Fail closed: where the controller's I/O data cannot be kept for a module
// it has (another data type, no data, no Decorated data to check the type
// by), the project's image would be sent over it. The plan names each such
// tag and why, it is in the token, and the download is refused unless
// --change-modules; with it, the project's image is sent.
func TestDownloadRefusesSendingTheProjectsIOImage(t *testing.T) {
	src := keepSource(t)
	// The two controllers' configurations and logic are the same, so only
	// what is not kept, and why, tells their plans apart.
	tokens := map[string]string{}
	defer func() {
		if a, b := tokens["the controller's tag without data"], tokens["the controller's tag with L5K data only"]; a == "" || a == b {
			t.Errorf("the token does not cover what is not kept: %q and %q", a, b)
		}
	}()
	for _, c := range []struct {
		name               string
		controller, export func(string) string
		why                string
	}{
		{"another data type in the export",
			func(m string) string { return m },
			func(m string) string {
				return outputTag(t, m, func(o string) string { return edit(t, o, "AB:Embedded_DiscreteIO:O:0", "AB:Embedded_DiscreteIO:O:1") })
			},
			"the controller's data is a AB:Embedded_DiscreteIO:O:0, the project's a AB:Embedded_DiscreteIO:O:1"},
		{"the controller's tag without data",
			func(m string) string { return outputTag(t, m, func(o string) string { return dropData(o, "") }) },
			func(m string) string { return m },
			"the controller exports no data for it"},
		{"the controller's tag with L5K data only",
			func(m string) string {
				return outputTag(t, m, func(o string) string { return dropData(o, "Decorated") })
			},
			func(m string) string { return m },
			"the controller exports no Decorated data for it, so its type cannot be checked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			controller := l16Upload(t, func(m string) string { return c.controller(outputImage(t, m, 0)) })
			hw, err := writer.ParseHardware("hardware.L5X", l16Upload(t, func(m string) string { return c.export(outputImage(t, m, 3)) }))
			if err != nil {
				t.Fatal(err)
			}
			tg := keepTarget(t)
			tg.Processor, tg.Hardware = "1769-L16ER-BB1B", hw
			run := func(o Options) (*Report, []byte, *fakeAgent, error) {
				f, cl := newFakeAgent(t, controller)
				f.mode = "Program"
				var sent []byte
				o.Client, o.Target = cl, tg
				o.Keep = func(name string, raw []byte) {
					if name == "DemoLine.L5X" {
						sent = raw
					}
				}
				rep, err := Run(context.Background(), src, o)
				return rep, sent, f, err
			}
			const tag = "Discrete_IO connection Data OutputTag ("
			rep, _, _, err := run(Options{Mode: BuildOnly})
			if err != nil {
				t.Fatal(err)
			}
			p := rep.Plan
			tokens[c.name] = p.Token
			want := tag + c.why + ")"
			lines := strings.Join(p.Lines(), "\n")
			if len(p.ModuleIONotKept) != 1 || p.ModuleIONotKept[0] != want || !strings.Contains(p.Refused, "--change-modules") ||
				!strings.Contains(lines, "module I/O data NOT kept, the project's image is sent: "+want) {
				t.Fatalf("not kept %q refused %q\n%s", p.ModuleIONotKept, p.Refused, lines)
			}
			_, _, f, err := run(Options{Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: p.Token})
			var ne *ModuleIONotKeptError
			if !errors.As(err, &ne) || !strings.Contains(err.Error(), want) {
				t.Fatalf("download: err = %v (%T)", err, err)
			}
			if w := writes(f); len(w) != 0 {
				t.Errorf("%v after the refusal", w)
			}
			meant, _, _, err := run(Options{Mode: BuildOnly, ChangeModules: true})
			if err != nil || meant.Plan.Refused != "" || meant.Plan.Token == p.Token {
				t.Fatalf("--change-modules: err %v refused %q token %s (%s without)", err, meant.Plan.Refused, meant.Plan.Token, p.Token)
			}
			_, sent, _, err := run(Options{Mode: Download, ByFlags: Typed, Confirm: "DemoLine", Plan: meant.Plan.Token, ChangeModules: true})
			if err != nil || !strings.Contains(sentOutput(t, sent), `<![CDATA[[3]]]>`) {
				t.Errorf("--change-modules: err %v, sent the project's [3]? %s", err, sentOutput(t, sent))
			}
		})
	}
}
