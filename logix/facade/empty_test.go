package facade

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// A new or blank Logix project has no user tags. Serve with a project is
// how VS Code downloads, so it must start on such a controller (#2160),
// and the first download's tags show without restarting it.
func TestServeOnAnEmptyControllerShowsTheTagsOfTheFirstDownload(t *testing.T) {
	r := startRig(t, &logixserver.TagSurfaceSpec{ControllerName: "Line1"}, projectPlane(), nil)
	if n := r.f.Tags(); n != 0 {
		t.Errorf("bound %d tags on a controller with none", n)
	}
	r.load(t, spec())
	r.edit(t)
	waitFor(t, "the downloaded tags' values", func() bool { return trsCount(state(t, r.url)) == "3" })
	if g := gateway(t, r.url); g.State != "connected" || g.Tags != 3 || strings.Contains(strings.ToLower(g.Message), "restart") {
		t.Errorf("gateway after the first download: %s, %d tags, %q", g.State, g.Tags, g.Message)
	}
	if w := r.srv.Writes(); len(w) != 0 {
		t.Errorf("binding the tags wrote %v to the controller", w)
	}
}

// Without a project there is nothing to deploy and nothing to serve, so
// an empty controller is still refused, with why.
func TestServeWithoutAProjectRefusesAControllerWithNoTags(t *testing.T) {
	empty := emulatorPort(t, &logixserver.TagSurfaceSpec{ControllerName: "Line1"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := New(ctx, Options{Host: "127.0.0.1", Port: empty, Poll: 20 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "no tags matched") {
		t.Fatalf("New without a project on an empty controller: err %v, want the no-tags refusal", err)
	}
}

// programOnly is a controller whose tags are all in one program's scope:
// nothing at controller scope.
func programOnly() *logixserver.TagSurfaceSpec {
	return &logixserver.TagSurfaceSpec{
		ControllerName: "Line1",
		Symbols: []logixserver.SymbolSpec{
			{Name: "Program:Main", Program: true},
			{Name: "Speed", Scope: "Program:Main", Datatype: "REAL"},
		},
		Tags: []logixserver.TagSpec{{Path: "Program:Main.Speed", Datatype: "REAL"}},
	}
}

// emulator is emulatorPort, with the server too, to make it fail.
func emulator(t *testing.T, s *logixserver.TagSurfaceSpec) (int, *logixserver.Server) {
	t.Helper()
	schema, tags, name, err := logixserver.CompileSurface(s)
	if err != nil {
		t.Fatal(err)
	}
	store := logixserver.NewTagStore()
	for _, tc := range tags {
		store.Set(tc.Path, tc.LeafType, tc.Default)
	}
	srv := logixserver.NewServer(store, schema, name, "127.0.0.1:0", nil)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(srv.Addr())
	port, _ := strconv.Atoi(ps)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx) }()
	return port, srv
}

func projectPlane() *ProgramPlane {
	return &ProgramPlane{Source: ladderA, Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}}
}

// A program scope whose tag list could not be read (a dropped link, a
// timeout) leaves its tags out of the browse. On a controller whose tags
// are all in that program the browse finds none, and the controller is
// running a program: serve must not take it for empty. It refuses and
// names the scope (review of #2161).
func TestServeRefusesWhenAProgramScopeCouldNotBeRead(t *testing.T) {
	port, srv := emulator(t, programOnly())
	srv.FailReads("Program:Main", true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, Poll: 20 * time.Millisecond, Program: projectPlane()})
	if err == nil {
		t.Fatalf("serve started with %d tags on a controller whose program scope could not be read", f.Tags())
	}
	for _, want := range []string{"Program:Main", "could not be read"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	// Read in full, the same controller serves its program's tag.
	srv.FailReads("Program:Main", false)
	f, err = New(ctx, Options{Host: "127.0.0.1", Port: port, Poll: 20 * time.Millisecond, Program: projectPlane()})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.Tags(); n != 1 {
		t.Errorf("bound %d tags, want 1", n)
	}
}

// After a deploy, a browse that skips a program scope would call its tags
// gone. The tags bound stay, the gateway says why, and once the scope can
// be read its tags are bound.
func TestTagsStayBoundWhileAProgramScopeCannotBeRead(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	waitFor(t, "connected", func() bool { return gateway(t, r.url).State == "connected" })
	more := spec()
	more.Symbols = append(more.Symbols, logixserver.SymbolSpec{Name: "Pump", Scope: "Program:MainProgram", Datatype: "DINT"})
	more.Tags = append(more.Tags, logixserver.TagSpec{Path: "Program:MainProgram.Pump", Datatype: "DINT"})
	r.load(t, more)
	r.srv.FailReads("Program:MainProgram", true)
	r.edit(t)
	waitFor(t, "the gateway to name the scope", func() bool {
		g := gateway(t, r.url)
		return g.State == "degraded" && strings.Contains(g.Message, "tag list of Program:MainProgram could not be read")
	})
	waitFor(t, "three tries", func() bool { return r.browses.Load() >= 3 })
	if n := r.rebinds(); n != 0 {
		t.Errorf("a browse that could not read a program scope was bound (%d times)", n)
	}
	r.srv.FailReads("Program:MainProgram", false)
	waitFor(t, "the scope's new tag", func() bool { _, ok := state(t, r.url)["MainProgram_Pump"]; return ok })
	if g := gateway(t, r.url); g.State != "connected" {
		t.Errorf("gateway once the scope was read: %s, %q", g.State, g.Message)
	}
}

// A controller with only module I/O tags ("Local:1:I") binds nothing by
// default: serve leaves those out unless --tags names them. With a project
// it is as good as empty, so serve starts.
func TestServeWithAProjectStartsOnAControllerWithOnlyModuleTags(t *testing.T) {
	port := emulatorPort(t, &logixserver.TagSurfaceSpec{
		ControllerName: "Line1",
		Symbols:        []logixserver.SymbolSpec{{Name: "Local:1:I", Datatype: "DINT"}},
		Tags:           []logixserver.TagSpec{{Path: "Local:1:I", Datatype: "DINT"}},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, Poll: 20 * time.Millisecond, Program: projectPlane()})
	if err != nil {
		t.Fatalf("serve with a project refused a controller with only module tags: %v", err)
	}
	if n := f.Tags(); n != 0 {
		t.Errorf("bound %d tags, want 0", n)
	}
	// A --tags filter that matches nothing is a mistake, not an empty
	// controller.
	if _, err := New(ctx, Options{Host: "127.0.0.1", Port: port, Tags: []string{"Nope*"}, Poll: 20 * time.Millisecond, Program: projectPlane()}); err == nil {
		t.Error("a --tags filter that matched nothing on a controller with tags started serve")
	}
}

// A project with no tags, downloaded over one with some, leaves serve with
// none, and no complaint.
func TestADownloadOfATaglessProjectBindsNone(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	r.load(t, &logixserver.TagSurfaceSpec{ControllerName: "Line1"})
	r.edit(t)
	waitFor(t, "no tags bound", func() bool { return r.f.Tags() == 0 })
	if g := gateway(t, r.url); g.State != "connected" {
		t.Errorf("gateway: %s, %q", g.State, g.Message)
	}
}
