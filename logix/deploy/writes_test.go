package deploy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// connect is Connect for a test that edits: target.logix.writes allows
// it. The refusals have their own tests below.
func connect(ctx context.Context, o Options) (*Session, error) {
	o.Writes = WritesAllowed
	return Connect(ctx, o)
}

// TestOnlineEditRefusedUnlessWritesAllowed: an online edit (deploy.Run,
// any language) and an online session (Connect) go only with
// Options.Writes allowed. Refused or unset, nothing is asked of the
// agent: not even a read.
func TestOnlineEditRefusedUnlessWritesAllowed(t *testing.T) {
	var calls atomic.Int32
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "no", http.StatusTeapot)
	}))
	defer agent.Close()
	c := logixd.New(agent.URL, "t")
	tgt := Target{Controller: "Line", Revision: "38.11", CommPath: `AB_ETH-1\192.0.2.4\Backplane\0`}
	fbd := tgt
	fbd.Language, fbd.Program, fbd.Routine = "fbd", "P", "R"
	for _, c2 := range []struct {
		name   string
		writes Writes
		want   func(error) bool
	}{
		{"refused", WritesRefused, func(err error) bool {
			var we *WritesRefusedError
			return errors.As(err, &we) && strings.Contains(err.Error(), "refusing an online edit of Line at "+tgt.CommPath+": target.logix.writes is not allowed")
		}},
		{"unset", WritesUnset, func(err error) bool { return errors.As(err, new(*WritesUnsetError)) }},
		{"unknown value", Writes(99), func(err error) bool { return errors.As(err, new(*WritesRefusedError)) }},
	} {
		for _, run := range []struct {
			name string
			do   func(Options) error
		}{
			{"run ld", func(o Options) error { _, err := Run(context.Background(), "PROGRAM P\nEND_PROGRAM\n", o); return err }},
			{"run fbd", func(o Options) error { o.Target = fbd; _, err := Run(context.Background(), "", o); return err }},
			{"connect", func(o Options) error { _, err := Connect(context.Background(), o); return err }},
		} {
			calls.Store(0)
			err := run.do(Options{Client: c, Target: tgt, Mode: Online, Writes: c2.writes})
			if !c2.want(err) {
				t.Errorf("%s, %s: err = %v", c2.name, run.name, err)
			}
			if n := calls.Load(); n != 0 {
				t.Errorf("%s, %s: %d request(s) reached the agent, want none", c2.name, run.name, n)
			}
		}
	}
	// Connect refuses whatever Mode says: a session is for editing.
	if _, err := Connect(context.Background(), Options{Client: c, Target: tgt, Writes: WritesRefused}); !errors.As(err, new(*WritesRefusedError)) {
		t.Errorf("Connect with Mode BuildOnly, writes refused: err = %v", err)
	}
	// A build or a download is not an online edit: Writes is not asked.
	_, err := Run(context.Background(), "PROGRAM P\nEND_PROGRAM\n", Options{Client: c, Target: tgt, Mode: BuildOnly})
	if errors.As(err, new(*WritesUnsetError)) || errors.As(err, new(*WritesRefusedError)) {
		t.Errorf("a build is refused by the writes gate: %v", err)
	}
}

// TestWritesRefusedErrorTexts: each refusal says what was refused and
// the one step that lets it go, and prints a logixd URL bare.
func TestWritesRefusedErrorTexts(t *testing.T) {
	for _, c := range []struct {
		e    WritesRefusedError
		want string
	}{
		{WritesRefusedError{Controller: "Line", CommPath: "P1", Editor: true},
			"refusing an online edit from the editor of Line at P1: target.logix.writes is not allowed (the default is refused); nothing sent. To let nautilus change the program this controller runs, set target.logix.writes: allowed in the project's nautilus.yaml"},
		{WritesRefusedError{Controller: "Line", CommPath: "P1", Mode: "Run"},
			"refusing to put Line at P1 in Run: target.logix.writes is not allowed (the default is refused); nothing sent. Set target.logix.writes: allowed in the project's nautilus.yaml"},
		{WritesRefusedError{CommPath: "P1", AskedCommPath: "P2"},
			`refusing an online edit at --comm-path P2: target.logix.comm-path is "P1", and target.logix.writes covers that controller only; nothing sent`},
		{WritesRefusedError{Controller: "Line", CommPath: "P1", Agent: "u:secrettok@h2:8090", WantAgent: "http://me:secretpw@h1:8090/?token=secretq"},
			"refusing an online edit of Line through the logixd at h2:8090: target.logix.agent is http://h1:8090/,"},
	} {
		if got := c.e.Error(); !strings.HasPrefix(got, c.want) || strings.Contains(got, "secret") {
			t.Errorf("Error() = %q, want it to start %q, with no credential", got, c.want)
		}
	}
}

// The loud line before a download confirmed by flags names the logixd
// bare: no credentials, query or fragment.
func TestLoudLinePrintsTheAgentBare(t *testing.T) {
	got := LoudLine("Line", "P1", "http://me:secretpw@192.0.2.7:8188/?token=secretq")
	if strings.Contains(got, "secret") || !strings.Contains(got, "via http://192.0.2.7:8188/ ") {
		t.Errorf("LoudLine = %q", got)
	}
}
