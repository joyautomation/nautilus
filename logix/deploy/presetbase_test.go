package deploy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A one-routine project's preset, judged by its base (ruling-1696): the
// plant's values are the source of truth. d's preset is T#2S (2000) in
// the base; the controller and the project each hold it at 2000 or not.

// baseAt is a base that recorded d's preset at pre ("" for no entry).
func baseAt(pre string) func() (*Base, error) {
	return func() (*Base, error) {
		b := NewBase()
		if pre != "" {
			b.Settings["MainProgram.d.PRE"] = pre
		}
		return b, nil
	}
}

func TestOnlineEditJudgesAPresetByTheBase(t *testing.T) {
	for _, c := range []struct {
		name string
		base func() (*Base, error)
		ctrl string // d's preset on the controller
		pt   string // d's preset in the source
		// refuse is a piece of the refusal, "" for an edit that goes.
		refuse string
		kept   string // a piece of the one line a kept tune gives
		held   string // what the base holds for d after it
	}{
		{name: "tuned on the controller", base: baseAt("2000"), ctrl: "7000", pt: "T#2S",
			kept: "d.PRE: tuned on the controller, from 2000 to 7000: the online edit keeps the controller's value", held: "2000"},
		{name: "changed in the source", base: baseAt("2000"), ctrl: "2000", pt: "T#9S",
			refuse: "d.PRE: 2000 on the controller, 9000 in the project. To keep the controller's value, put PT := T#2S in the source; to restore the project's, download"},
		{name: "changed on both sides", base: baseAt("2000"), ctrl: "7000", pt: "T#9S",
			refuse: "d.PRE: changed on both sides since it was 2000: 7000 on the controller, 9000 in the project. To keep the controller's value, put PT := T#7S in the source"},
		{name: "no entry", base: baseAt(""), ctrl: "7000", pt: "T#2S",
			refuse: "d.PRE: 7000 on the controller, 2000 in the project."},
		{name: "no base", ctrl: "7000", pt: "T#2S",
			refuse: "d.PRE: 7000 on the controller, 2000 in the project."},
		{name: "an unreadable base", base: func() (*Base, error) { return nil, errors.New("logix-base.json: not JSON") }, ctrl: "7000", pt: "T#2S",
			refuse: "d.PRE: 7000 on the controller, 2000 in the project."},
		{name: "the same on both", base: baseAt(""), ctrl: "2000", pt: "T#2S", held: "2000"},
	} {
		running := withPRE(t, dlySrc("T#2S", "/Go"), c.ctrl)
		src := dlySrc(c.pt, "Go") // a rung of the routine changed too
		check := func(path string, f *fakeAgent, rep *Report, err error) {
			t.Helper()
			imported := len(f.imports) > 0
			if c.refuse != "" {
				var nd *NeedsDownloadError
				if !errors.As(err, &nd) || !strings.Contains(err.Error(), c.refuse) {
					t.Errorf("%s, %s: err = %v, want a refusal with %q", c.name, path, err, c.refuse)
				}
				if imported {
					t.Errorf("%s, %s: imported despite the refusal", c.name, path)
				}
				if rep != nil && rep.HeldPresets != nil {
					t.Errorf("%s, %s: a refused edit records %v", c.name, path, rep.HeldPresets)
				}
				return
			}
			if err != nil || !imported || !rep.Verified {
				t.Fatalf("%s, %s: err = %v, imported %v; want the edit to go and verify", c.name, path, err, imported)
			}
			if c.kept != "" && (len(rep.KeptPresets) != 1 || !strings.Contains(rep.KeptPresets[0], c.kept)) {
				t.Errorf("%s, %s: kept %q, want one line with %q", c.name, path, rep.KeptPresets, c.kept)
			}
			if c.kept == "" && len(rep.KeptPresets) > 0 {
				t.Errorf("%s, %s: kept %q, want none", c.name, path, rep.KeptPresets)
			}
			if got := rep.HeldPresets["MainProgram.d.PRE"]; got != c.held {
				t.Errorf("%s, %s: records d as %q, want %q", c.name, path, got, c.held)
			}
		}

		f, cl := newFakeAgent(t, running)
		rep, err := Run(context.Background(), src, Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: c.base})
		check("Run online", f, rep, err)

		f, cl = newFakeAgent(t, running)
		s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: target(), PresetBase: c.base}))
		if err != nil {
			t.Fatal(err)
		}
		rep, err = s.Edit(context.Background(), src)
		check("session", f, rep, err)
		s.Close(context.Background())
	}
}

// A kept tune never becomes the base: the next edit, the source's preset
// unchanged, is kept again, not "changed in the source".
func TestAKeptTuneStaysKept(t *testing.T) {
	running := withPRE(t, dlySrc("T#2S", "/Go"), "7000")
	b := NewBase()
	b.Settings["MainProgram.d.PRE"] = "2000"
	base := func() (*Base, error) { return b, nil }
	edits := []string{dlySrc("T#2S", "Go"), dlySrc("T#2S", "/Go")}

	// The fake's import puts the project's data on the controller; an
	// online edit does not, so the tune is put back after each.
	f, cl := newFakeAgent(t, running)
	prev := dlySrc("T#2S", "/Go")
	for i, src := range edits {
		f.running, prev = withPRE(t, prev, "7000"), src
		rep, err := Run(context.Background(), src, Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: base})
		if err != nil || !rep.Verified || len(rep.KeptPresets) != 1 {
			t.Fatalf("Run, edit %d: err = %v, kept %q; want it to go, the tune kept", i+1, err, rep.KeptPresets)
		}
		b.HoldPresets(rep.HeldPresets)
	}
	if got := b.Settings["MainProgram.d.PRE"]; got != "2000" {
		t.Errorf("Run: the base holds d at %q after two kept edits, want 2000", got)
	}

	b.Settings["MainProgram.d.PRE"] = "2000"
	f, cl = newFakeAgent(t, running)
	s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: target(), PresetBase: base}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	for i, src := range edits {
		rep, err := s.Edit(context.Background(), src)
		if err != nil || !rep.Verified || len(rep.KeptPresets) != 1 {
			t.Fatalf("session, edit %d: err = %v, kept %q; want it to go, the tune kept", i+1, err, rep.KeptPresets)
		}
		b.HoldPresets(rep.HeldPresets)
	}
	if got := b.Settings["MainProgram.d.PRE"]; got != "2000" {
		t.Errorf("session: the base holds d at %q after two kept edits, want 2000", got)
	}
}

// A MESSAGE's parameters are not the base's: a difference refuses, with a
// base entry for every preset, a tune kept beside it or not.
func TestAMessageDifferenceRefusesWithABase(t *testing.T) {
	tgt := target()
	tgt.Channels = []writer.Channel{{Name: "line2", Type: "cip", Host: "192.0.2.12"}}
	running, diags, err := writer.Write(presetLD, writer.Options{Controller: "DemoLine", Channels: tgt.Channels})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	src := strings.Replace(strings.Replace(presetLD, "/Go ( Y2 )", "Go ( Y2 )", 1), "'Count'", "'Other'", 1)
	base := baseAt("2000")
	want := `rd: RemoteElement is "Count" on the controller, "Other" in the project`
	f, cl := newFakeAgent(t, running)
	_, err = Run(context.Background(), src, Options{Client: cl, Target: tgt, Mode: Online, Writes: WritesAllowed, PresetBase: base})
	if err == nil || !strings.Contains(err.Error(), want) || len(f.imports) > 0 {
		t.Errorf("Run online: err = %v, imports %d; want a refusal with %q", err, len(f.imports), want)
	}
	f, cl = newFakeAgent(t, running)
	s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: tgt, PresetBase: base}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if _, err = s.Edit(context.Background(), src); err == nil || !strings.Contains(err.Error(), want) || len(f.imports) > 0 {
		t.Errorf("session: err = %v, imports %d; want a refusal with %q", err, len(f.imports), want)
	}
}

// A transfer that did not verify records nothing: an import the SDK
// refused, one in doubt, a verify that found something else, a download
// that did not take.
func TestAFailedTransferRecordsNoPreset(t *testing.T) {
	running := withPRE(t, dlySrc("T#2S", "/Go"), "2000")
	src := dlySrc("T#2S", "Go")
	for _, c := range []struct {
		name string
		set  func(*fakeAgent)
	}{
		{"import refused", func(f *fakeAgent) { f.importFails = "refuse" }},
		{"import in doubt", func(f *fakeAgent) { f.importFails = "fatal" }},
		{"import log in doubt", func(f *fakeAgent) { f.importLog = map[string][]any{"import": droppedEvents("Spare")} }},
		{"verify found another", func(f *fakeAgent) {
			// The controller's routine read back is not what was sent.
			f.exportFails, f.hook = 0, func(r *http.Request) {
				if r.URL.Path == "/v1/convert" || strings.HasSuffix(r.URL.Path, "/partial-export") {
					if len(f.imports) > 0 {
						f.running = running
					}
				}
			}
		}},
	} {
		f, cl := newFakeAgent(t, running)
		c.set(f)
		rep, err := Run(context.Background(), src, Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: baseAt("")})
		if err == nil || rep.Verified || rep.HeldPresets != nil {
			t.Errorf("Run, %s: err = %v, verified %v, records %v; want an error and nothing recorded", c.name, err, rep.Verified, rep.HeldPresets)
		}
		f, cl = newFakeAgent(t, running)
		s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: target(), PresetBase: baseAt("")}))
		if err != nil {
			t.Fatal(err)
		}
		c.set(f)
		rep, err = s.Edit(context.Background(), src)
		if err == nil || rep.Verified || rep.HeldPresets != nil {
			t.Errorf("session, %s: err = %v, verified %v, records %v; want an error and nothing recorded", c.name, err, rep.Verified, rep.HeldPresets)
		}
		s.Close(context.Background())
	}

	f, cl := newFakeAgent(t, running)
	f.downloadKeeps = true
	token := plannedToken(t, dlySrc("T#9S", "Go"), Options{Client: cl, Target: target()})
	rep, err := Run(context.Background(), dlySrc("T#9S", "Go"), Options{Client: cl, Target: target(), Mode: Download, Writes: WritesAllowed, ByFlags: ByFlagsAllowed, Plan: token, Confirm: "DemoLine", ProgramMode: true, PresetBase: baseAt("")})
	if !errors.As(err, new(*OutcomeUnknownError)) || rep.Verified || rep.HeldPresets != nil {
		t.Errorf("download that did not take: err = %v, verified %v, records %v; want an error and nothing recorded", err, rep.Verified, rep.HeldPresets)
	}
}

// A verified download records the project's presets as the controller
// holds them after it, a tune it put back included: a download judges
// nothing by the base. One the controller holds at another value after it
// has no entry.
func TestAVerifiedDownloadRecordsItsPresets(t *testing.T) {
	for _, c := range []struct {
		name, held string
		readBack   func([]byte) []byte
	}{
		{name: "as sent", held: "2000"},
		{name: "another value after it", readBack: func(b []byte) []byte {
			return []byte(strings.Replace(strings.Replace(string(b), "[0,2000,0]", "[0,5000,0]", 1), `Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"`, 1))
		}},
	} {
		f, cl := newFakeAgent(t, withPRE(t, dlySrc("T#2S", "/Go"), "7000"))
		f.readBack = c.readBack
		token := plannedToken(t, dlySrc("T#2S", "Go"), Options{Client: cl, Target: target()})
		rep, err := Run(context.Background(), dlySrc("T#2S", "Go"), Options{Client: cl, Target: target(), Mode: Download, Writes: WritesAllowed, ByFlags: ByFlagsAllowed, Plan: token, Confirm: "DemoLine", ProgramMode: true, PresetBase: baseAt("2000")})
		if err != nil || !rep.Verified || rep.HeldPresets == nil {
			t.Fatalf("%s: err = %v, verified %v, records %v; want a verified download that records", c.name, err, rep != nil && rep.Verified, rep.HeldPresets)
		}
		if got, ok := rep.HeldPresets["MainProgram.d.PRE"]; got != c.held || ok != (c.held != "") {
			t.Errorf("%s: records d as %q (%v), want %q", c.name, got, ok, c.held)
		}
		if len(rep.KeptPresets) > 0 {
			t.Errorf("%s: a download keeps %q: it sends the project's presets", c.name, rep.KeptPresets)
		}
	}
}

// The record after a verified edit is the whole set. An edit that makes
// d's preset a variable's (a MOVE sets it) leaves no entry for d, so when
// the next one puts the literal back over the MOVE's 9000, the edit is
// refused, as #1697 refuses it, not kept as a tune.
func TestARecordIsTheWholeSet(t *testing.T) {
	v1, v2 := dlySrc("T#2S", "/Go"), dlySrc("Dly", "/Go")
	running, _, _ := writer.Write(v1, writer.Options{Controller: "DemoLine"})
	want := "d.PRE: 9000 on the controller, 2000 in the project"
	for _, path := range []string{"Run online", "session"} {
		b := NewBase()
		b.Settings["MainProgram.d.PRE"] = "2000"
		base := func() (*Base, error) { return b, nil }
		f, cl := newFakeAgent(t, running)
		edit := func(src string) (*Report, error) {
			return Run(context.Background(), src, Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: base})
		}
		if path == "session" {
			s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: target(), PresetBase: base}))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close(context.Background())
			edit = func(src string) (*Report, error) { return s.Edit(context.Background(), src) }
		}
		rep, err := edit(v2)
		if err != nil || !rep.Verified {
			t.Fatalf("%s, edit 1 (PT := Dly): %v", path, err)
		}
		b.HoldPresets(rep.HeldPresets)
		if _, ok := b.Settings["MainProgram.d.PRE"]; ok {
			t.Errorf("%s: the base keeps d (%v) after an edit that makes its preset a variable's", path, b.Settings)
		}
		f.running = withPRE(t, v2, "9000") // the MOVE ran
		_, err = edit(v1)
		var nd *NeedsDownloadError
		if !errors.As(err, &nd) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s, edit 2 (PT := T#2S again): err = %v, want a refusal with %q", path, err, want)
		}
	}
}

// An online edit writes no tag data: what it records is its judgement
// before the import, not the upload after it, so a tune made during the
// edit takes no entry away.
func TestAnOnlineEditRecordsItsJudgement(t *testing.T) {
	src := dlySrc("T#2S", "Go")
	f, cl := newFakeAgent(t, withPRE(t, dlySrc("T#2S", "/Go"), "2000"))
	f.hook = func(r *http.Request) {
		if r.URL.Path == "/v1/upload-to-new" && len(f.imports) > 0 {
			f.running = withPRE(t, src, "7000") // an HMI's write during the edit
		}
	}
	rep, err := Run(context.Background(), src, Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: baseAt("2000")})
	if err != nil || !rep.Verified {
		t.Fatalf("err = %v; want a verified edit", err)
	}
	if got := rep.HeldPresets["MainProgram.d.PRE"]; got != "2000" {
		t.Errorf("records d as %q, want 2000: a tune during the edit is the next edit's to judge", got)
	}
}

func TestHoldPresets(t *testing.T) {
	b := NewBase()
	b.Settings["MainProgram.d.PRE"] = "2000"
	b.Settings["MainProgram.e.PRE"] = "500"
	held := map[string]string{"MainProgram.d.PRE": "3000", "MainProgram.f.PRE": "10"}
	if !b.HoldPresets(held) {
		t.Fatal("HoldPresets says nothing changed")
	}
	if !maps.Equal(b.Settings, held) {
		t.Fatalf("settings %v, want %v: the whole set", b.Settings, held)
	}
	if b.HoldPresets(map[string]string{"MainProgram.d.PRE": "3000", "MainProgram.f.PRE": "10"}) {
		t.Error("HoldPresets of what the base holds says it changed")
	}
	// The file round-trips as settings alone: no controller lists.
	dir := t.TempDir()
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	r, err := ReadBase(dir)
	if err != nil || r == nil || r.Settings["MainProgram.d.PRE"] != "3000" || r.Had != nil || len(r.Routines) != 0 {
		t.Errorf("read back %+v, %v", r, err)
	}
	if !b.HoldPresets(map[string]string{}) || len(b.Settings) != 0 {
		t.Errorf("an empty set leaves %v", b.Settings)
	}
}

// A preset in an Add-On Instruction's body is the definition's literal,
// and the base of a one-routine project never speaks for it: a verified
// transfer records none, and an entry under its name, as if the
// controller's value were a tune, still leaves an online edit refused.
// The literal wins, as it does over a kept instance's data, which goes
// only when its packed PRE is that literal (cmd/naut
// logixkeptpresets.go). So the two never speak for the same preset.
func TestTheBaseNeverSpeaksForABlockBodyPreset(t *testing.T) {
	src := strings.Replace(blockLD, "%s", "T#5S", 1)
	code, err := writer.CodeValues("program.ld", src, writer.Options{Controller: "DemoLine"})
	if err != nil {
		t.Fatal(err)
	}
	var local *writer.CodeValue
	for i, v := range code {
		if v.AOI == "Delay" && v.Tag == "t1" && v.Member == "PRE" {
			local = &code[i]
		}
	}
	if local == nil || local.Value != "5000" {
		t.Fatalf("no literal preset of Delay's t1 among %+v", code)
	}
	if presetCode(*local) || len(presetsOf(code)) != 0 {
		t.Errorf("the base would record %+v", presetsOf(code))
	}

	running, diags, err := writer.Write(strings.Replace(blockLD, "%s", "T#2S", 1), writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	base := func() (*Base, error) {
		b := NewBase()
		b.Settings[SettingName(*local)] = "5000"
		return b, nil
	}
	f, c := newFakeAgent(t, running)
	_, err = Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: base})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !strings.Contains(err.Error(), "Delay's local t1.PRE: 2000 in the controller's definition, 5000 in the project") || len(f.imports)+len(f.routineImports) > 0 {
		t.Errorf("Run online with a base entry for it: err = %v, imports %d", err, len(f.imports))
	}
}

// A record of another controller is not believed: an online edit judges as
// with no base, and says so once, naming both. A record that names none
// (an older one), or this controller, is believed. A verified transfer
// names the controller its record is of, in the report.
func TestAPresetRecordOfAnotherControllerIsNotBelieved(t *testing.T) {
	recorded := func(controller string) func() (*Base, error) {
		return func() (*Base, error) {
			b := NewBase()
			b.Controller = controller
			b.Settings["MainProgram.d.PRE"] = "2000"
			return b, nil
		}
	}
	running := withPRE(t, dlySrc("T#2S", "/Go"), "7000") // tuned on the controller
	src := dlySrc("T#2S", "Go")
	for _, c := range []struct {
		name, controller string
		believed         bool
	}{
		{"this controller", "DemoLine", true},
		{"this controller, another case", "demoline", true},
		{"no controller", "", true},
		{"another controller", "OtherLine", false},
	} {
		check := func(path string, f *fakeAgent, rep *Report, err error, lines []string) {
			t.Helper()
			said := strings.Join(lines, "\n")
			if c.believed {
				if err != nil || !rep.Verified || len(rep.KeptPresets) != 1 || strings.Contains(said, "are not believed") {
					t.Errorf("%s, %s: err = %v, kept %q; want the tune kept, nothing said:\n%s", c.name, path, err, rep.KeptPresets, said)
				}
			} else {
				var nd *NeedsDownloadError
				if !errors.As(err, &nd) || len(f.imports) > 0 {
					t.Errorf("%s, %s: err = %v, imports %d; want the preset refused as with no base", c.name, path, err, len(f.imports))
				}
				for _, want := range []string{`records presets of controller "OtherLine"`, `this is controller "DemoLine"`, "--controller DemoLine"} {
					if strings.Count(said, want) != 1 {
						t.Errorf("%s, %s: want one line with %s, said:\n%s", c.name, path, want, said)
					}
				}
			}
		}
		var lines []string
		f, cl := newFakeAgent(t, running)
		rep, err := Run(context.Background(), src, Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: recorded(c.controller), Log: func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }})
		check("Run online", f, rep, err, lines)

		lines = nil
		f, cl = newFakeAgent(t, running)
		s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: target(), PresetBase: recorded(c.controller), Log: func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }}))
		if err != nil {
			t.Fatal(err)
		}
		rep, err = s.Edit(context.Background(), src)
		check("session", f, rep, err, lines)
		s.Close(context.Background())
	}
}

// A verified download or online edit says which controller its record is of.
func TestAVerifiedTransferNamesTheControllerOfItsRecord(t *testing.T) {
	f, cl := newFakeAgent(t, withPRE(t, dlySrc("T#2S", "/Go"), "2000"))
	rep, err := Run(context.Background(), dlySrc("T#2S", "Go"), Options{Client: cl, Target: target(), Mode: Online, Writes: WritesAllowed, PresetBase: baseAt("2000")})
	if err != nil || !rep.Verified || rep.PresetController != "DemoLine" {
		t.Errorf("Run online: err = %v, record of %q, want DemoLine", err, rep.PresetController)
	}
	f, cl = newFakeAgent(t, withPRE(t, dlySrc("T#2S", "/Go"), "7000"))
	s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: target(), PresetBase: baseAt("2000")}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if rep, err = s.Edit(context.Background(), dlySrc("T#2S", "Go")); err != nil || rep.PresetController != "DemoLine" {
		t.Errorf("session: err = %v, record of %q, want DemoLine", err, rep.PresetController)
	}
	f, cl = newFakeAgent(t, withPRE(t, dlySrc("T#2S", "/Go"), "7000"))
	token := plannedToken(t, dlySrc("T#2S", "Go"), Options{Client: cl, Target: target()})
	rep, err = Run(context.Background(), dlySrc("T#2S", "Go"), Options{Client: cl, Target: target(), Mode: Download, Writes: WritesAllowed, ByFlags: ByFlagsAllowed, Plan: token, Confirm: "DemoLine", ProgramMode: true, PresetBase: baseAt("2000")})
	if err != nil || !rep.Verified || rep.PresetController != "DemoLine" {
		t.Errorf("download: err = %v, record of %q, want DemoLine", err, rep.PresetController)
	}
	_ = f
}

// An upload with no controller name is "not known": no mismatch, no stamp.
func TestAnUploadWithNoControllerNameIsNotAMismatch(t *testing.T) {
	b := NewBase()
	b.Controller = "Line"
	b.Settings["Fill.d.PRE"] = "2000"
	uf := &l5x.File{Controller: &l5x.Controller{}}
	if err := b.CheckController(uf); err != nil {
		t.Errorf("an unnamed upload is a mismatch: %v", err)
	}
	if nb, note := believedBase(b, uf); nb != b || note != "" {
		t.Errorf("an unnamed upload made the base not believed: %q", note)
	}
	var r Report
	r.stampPresets(uf)
	if r.PresetController != "" {
		t.Errorf("an unnamed upload stamps %q", r.PresetController)
	}
}
