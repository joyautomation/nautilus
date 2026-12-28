package runtime

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/retain"
)

// #2190: what a load did not restore is listed in the scan diagnostics.

func refusedRows(r *Runtime) string {
	s := r.Stats()
	var b strings.Builder
	for _, x := range s.RetainRefused {
		fmt.Fprintf(&b, "%s tag=%s task=%s var=%s member=%s type=%s saved=%s keeps=%s\n",
			x.Kind, x.Tag, x.Task, x.Variable, x.Member, x.Type, x.Saved, x.Keeps)
	}
	fmt.Fprintf(&b, "count=%d unread=%v\n", s.RetainRefusedCount, s.RetainUnread)
	return b.String()
}

func TestRetainRefusedListsTagsAndLocals(t *testing.T) {
	long := strings.Repeat("x", 200)
	store := &fakeStore{state: retain.State{
		Tags: map[string]any{"S": long, "Old": 3.0, "Plain": 2.0, "NaNs": "no", "Later": 1.0},
		Locals: map[string]map[string]any{
			MainTaskName: {"K": "no", "Was": 4.0, "C": map[string]any{"CV": 2.0, "Extra": 1.0}},
			"nowhere":    {"Z": 1.0},
		},
	}}
	rt, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL S : REAL; Plain : REAL; NaNs : REAL; END_VAR\n" +
			"VAR RETAIN K : DINT := 5; C : CTU; END_VAR\nEND_PROGRAM\n",
		Tags:   []TagDef{Setpoint("S", 1.5), State("Plain", 1.0), Setpoint("NaNs", math.NaN()), {Name: "Later", Role: RoleInput}},
		Retain: store,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()

	// A declared tag that is not retained is not gone: Plain, which has a
	// value, nor Later, which has none until a driver delivers it.
	want := "gone tag= task=Main var=C.Extra member= type= saved=1 keeps=\n" +
		"type tag= task=Main var=K member= type=DINT saved=\"no\" keeps=5\n" +
		"gone tag= task=Main var=Was member= type= saved=4 keeps=\n" +
		"gone tag= task=nowhere var=Z member= type= saved=1 keeps=\n" +
		"type tag=NaNs task= var= member= type=REAL saved=\"no\" keeps=\n" +
		"gone tag=Old task= var= member= type= saved=3 keeps=\n" +
		"type tag=S task= var= member= type=REAL saved=\"" + long + "\" keeps=1.5\n" +
		"count=7 unread=false\n"
	want = strings.ReplaceAll(want, "Main", MainTaskName)
	if got := refusedRows(rt); got != want {
		t.Errorf("rows:\n%s\nwant:\n%s", got, want)
	}
	if _, err := json.Marshal(rt.Stats().RetainRefused); err != nil {
		t.Error(err)
	}
}

// Gone values are state only, the list keeps 100 of them and counts all,
// and each load has its own list.
func TestRetainRefusedIsCappedAndReplacedAtEachLoad(t *testing.T) {
	store := &fakeStore{state: retain.State{Tags: map[string]any{}}}
	for i := range 130 {
		store.state.Tags[fmt.Sprintf("Old%03d", i)] = i
	}
	coord := &flag{lead: true}
	rt, err := New(Options{
		Program: "PROGRAM P\nEND_PROGRAM\n",
		Tags:    []TagDef{Setpoint("S", 1.0)},
		Retain:  store, Coordinator: coord,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	s := rt.Stats()
	if len(s.RetainRefused) != 100 || s.RetainRefusedCount != 130 || s.RetainRefused[0].Tag != "Old000" || s.RetainRefused[99].Tag != "Old099" {
		t.Fatalf("%d rows of %d, %+v", len(s.RetainRefused), s.RetainRefusedCount, s.RetainRefused)
	}
	if s.RetainErrors != 0 || s.LastRetainError != "" {
		t.Errorf("a gone value raised a retain error: %q", s.LastRetainError)
	}

	takeAgain := func() {
		coord.lead = false
		rt.Scan()
		time.Sleep(time.Millisecond)
		coord.lead = true
		rt.Scan()
	}
	store.mu.Lock()
	store.fail = true
	store.mu.Unlock()
	takeAgain()
	if got := refusedRows(rt); got != "count=0 unread=true\n" {
		t.Errorf("after a load that failed:\n%s", got)
	}
	store.mu.Lock()
	store.fail, store.state = false, retain.State{Tags: map[string]any{"Older": 1.0}}
	store.mu.Unlock()
	takeAgain()
	if got := refusedRows(rt); got != "gone tag=Older task= var= member= type= saved=1 keeps=\ncount=1 unread=false\n" {
		t.Errorf("after the next load:\n%s", got)
	}
}

func TestRetainRefusedListsMembers(t *testing.T) {
	store := &fakeStore{state: retain.State{Members: map[string]map[string]retain.Member{
		"M1":  {"SpeedSP": {Type: "DINT", Value: 40}, "Gone": {Type: "REAL", Value: 1.0}, "Lim.Hi": {Type: "REAL", Value: "x"}},
		"Old": {"X": {Type: "REAL", Value: 2.0}},
	}}}
	r := newMtr(t, store, nil, nil)
	r.LoadRetained()
	got := refusedRows(r)
	for _, w := range []string{
		"gone tag= task= var= member=M1.Gone type= saved=1 keeps=\n",
		"type tag= task= var= member=M1.Lim.Hi type=REAL saved=\"x\" keeps=",
		"type tag= task= var= member=M1.SpeedSP type=REAL saved=40 keeps=",
		"gone tag= task= var= member=Old.X type= saved=2 keeps=\n",
		"count=4 ",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in:\n%s", w, got)
		}
	}
}

func TestRetainRefusedListsSubstitutes(t *testing.T) {
	store, clk := &fakeStore{}, noon()
	rt, _ := newRetainSubRig(t, nil, store, clk)
	rt.LoadRetained()
	rt.Scan()
	subFor(t, rt, "Level", 95, time.Hour, false)
	save(t, rt)

	rt2, _ := newRetainSubRig(t, nil, store, clk, "Flow") // Level's rule is gone, before its first read
	rt2.LoadRetained()
	rt2.Scan()
	want := "substitute tag=Level task= var= member= type=REAL saved=95 keeps=\ncount=1 unread=false\n"
	if got := refusedRows(rt2); got != want {
		t.Errorf("rows:\n%s\nwant:\n%s", got, want)
	}
}
