package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// Options.BeforeEdit runs once per online edit, at its point of no
// return: an error refuses the edit with nothing imported (RecordError),
// and an edit that changes nothing never runs it. The same for each way
// an online edit goes: deploy.Run (ladder and FBD) and a held Session
// (ladder and FBD; Connect's hook, or EditBefore's for one edit).
func TestBeforeEditRunsAtThePointOfNoReturn(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	ldEdit := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	fbdEdit := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	type path struct {
		name              string
		agent             func(t *testing.T) (*fakeAgent, Options)
		unchanged, edited string
		// edit runs one edit with hook as its BeforeEdit.
		edit func(t *testing.T, o Options, src string, hook func(*Report) (string, error)) (*Report, error)
	}
	ld := func(t *testing.T) (*fakeAgent, Options) {
		f, c := newFakeAgent(t, same)
		return f, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed}
	}
	fbd := func(t *testing.T) (*fakeAgent, Options) {
		f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
		f.studioShape = true
		return f, Options{Client: c, Target: fbdTarget(), Mode: Online, Writes: WritesAllowed}
	}
	run := func(t *testing.T, o Options, src string, hook func(*Report) (string, error)) (*Report, error) {
		o.BeforeEdit = hook
		return Run(context.Background(), src, o)
	}
	// Connect's hook: what Edit runs.
	session := func(t *testing.T, o Options, src string, hook func(*Report) (string, error)) (*Report, error) {
		o.BeforeEdit = hook
		s, err := connect(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		return s.Edit(context.Background(), src)
	}
	// EditBefore's hook, over Connect's, which must not run.
	editBefore := func(t *testing.T, o Options, src string, hook func(*Report) (string, error)) (*Report, error) {
		o.BeforeEdit = func(*Report) (string, error) { t.Error("Connect's hook ran for an EditBefore edit"); return "", nil }
		s, err := connect(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		return s.EditBefore(context.Background(), src, hook)
	}
	for _, p := range []path{
		{"run ld", ld, src, ldEdit, run},
		{"run fbd", fbd, fbdSrc, fbdEdit, run},
		{"session ld", ld, src, ldEdit, session},
		{"session fbd", fbd, fbdSrc, fbdEdit, session},
		{"session ld, EditBefore", ld, src, ldEdit, editBefore},
		{"session fbd, EditBefore", fbd, fbdSrc, fbdEdit, editBefore},
	} {
		t.Run(p.name, func(t *testing.T) {
			imported := func(f *fakeAgent) int { return len(f.imports) + len(f.routineImports) }
			// Allowed: once, with the report naming what the edit changes.
			f, o := p.agent(t)
			var calls int
			var seen Report
			rep, err := p.edit(t, o, p.edited, func(r *Report) (string, error) {
				calls++
				seen = *r
				return "; audit entry e1 -> /j", nil
			})
			if err != nil || rep.Applied != Online || !rep.Verified || calls != 1 || imported(f) != 1 {
				t.Fatalf("allowed: err=%v applied=%v calls=%d imports=%d", err, rep.Applied, calls, imported(f))
			}
			if seen.Controller == "" || seen.Program == "" || seen.Routine == "" || len(seen.Diffs) == 0 {
				t.Errorf("the hook's report does not say what the edit changes: %+v", seen)
			}
			// Its error: refused, nothing imported.
			f, o = p.agent(t)
			_, err = p.edit(t, o, p.edited, func(*Report) (string, error) { return "", errors.New("journal full") })
			var re *RecordError
			if !errors.As(err, &re) || !strings.Contains(err.Error(), "nothing sent") || imported(f) != 0 {
				t.Errorf("hook error: err=%v imports=%d", err, imported(f))
			}
			// An edit that changes nothing never runs it.
			f, o = p.agent(t)
			calls = 0
			if _, err := p.edit(t, o, p.unchanged, func(*Report) (string, error) { calls++; return "", nil }); err != nil || calls != 0 || imported(f) != 0 {
				t.Errorf("unchanged: err=%v calls=%d imports=%d", err, calls, imported(f))
			}
		})
	}
}
