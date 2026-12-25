package facade

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// A new or blank Logix project has no user tags. Serve with a project is
// how VS Code downloads, so it must start on such a controller: before
// #2160 it exited with "no tags matched", and the first download of a
// project could only be done from a terminal. After the download, serve
// browses again and says the tags changed (rebrowse.go).
func TestServeWithAProjectStartsOnAControllerWithNoTags(t *testing.T) {
	empty := emulatorPort(t, &logixserver.TagSurfaceSpec{ControllerName: "Line1"})
	full := emulatorPort(t, spec())

	ctx, cancel := context.WithCancel(context.Background())
	deployed := 0
	plane := &ProgramPlane{Source: ladderA, Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
		deployed++
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}}
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: empty, TagWrites: allowWrites, Poll: 20 * time.Millisecond, Program: plane})
	if err != nil {
		cancel()
		t.Fatalf("serve with a project refused a controller with no tags: %v", err)
	}
	if n := f.Tags(); n != 0 {
		t.Errorf("bound %d tags on a controller with none", n)
	}
	// After the deploy the controller has its program's tags.
	f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
		o := f.opts
		o.Port = full
		return browseController(ctx, o)
	}
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	api := httptest.NewServer(f.Handler())
	t.Cleanup(func() { api.Close(); cancel(); <-done })

	if code, body := putProgram(t, api.URL, ladderB, sourceHash(ladderA)); code != http.StatusOK {
		t.Fatalf("PUT /api/program: %d %v", code, body)
	}
	if deployed != 1 {
		t.Fatalf("deployed %d times, want 1", deployed)
	}
	waitFor(t, "degraded once the deploy gave the controller tags", func() bool { return gateway(t, api.URL).State == "degraded" })
	if msg := gateway(t, api.URL).Message; !strings.Contains(msg, "Restart `naut logix serve`") || !strings.Contains(msg, "new") {
		t.Errorf("gateway message %q does not name the new tags and say to restart serve", msg)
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

	// After a deploy, a browse that skips the scope would call its tags
	// gone: the verdict stands instead.
	srv.FailReads("Program:Main", true)
	f.rebrowse(ctx)
	if f.drift != "" {
		t.Errorf("a browse that could not read a program scope reported drift %q", f.drift)
	}
	// The gateway status says so, not only the log.
	if d := f.driverStatus()[0]; !strings.Contains(d.Message, "tag list of Program:Main could not be read") {
		t.Errorf("status after a skipped scope: %q %q", d.State, d.Message)
	}
	// A verdict from an earlier deploy still comes first.
	f.drift = "an earlier verdict"
	if d := f.driverStatus()[0]; d.Message != "an earlier verdict" {
		t.Errorf("status with a drift verdict standing: %q", d.Message)
	}
	// Read in full after the next deploy, both clear.
	srv.FailReads("Program:Main", false)
	f.rebrowse(ctx)
	if d := f.driverStatus()[0]; strings.Contains(d.Message, "could not be read") || f.tagsChanged() != "" {
		t.Errorf("status after a full browse: %q", d.Message)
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

// A project with no tags, downloaded, leaves a controller with none: the
// browse after it is no failure, and it clears an earlier drift verdict.
func TestABrowseAfterADeployOfATaglessProjectFindsNoDrift(t *testing.T) {
	port := emulatorPort(t, &logixserver.TagSurfaceSpec{ControllerName: "Line1"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, Poll: 20 * time.Millisecond, Program: projectPlane()})
	if err != nil {
		t.Fatal(err)
	}
	f.drift = "an earlier deploy's verdict"
	f.rebrowse(ctx)
	if f.drift != "" {
		t.Errorf("drift after a browse of a controller with no tags, as bound: %q", f.drift)
	}
}
