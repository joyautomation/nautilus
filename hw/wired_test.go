package hw

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Wired commands (#1458 slice 15b): a struct-wiring member cloned from a
// manifest write. The runtime's push rules own the baseline, so the first
// value Base sees is a command; an action's release sends nothing; two
// actions of one write rising together send nothing; a value dropped at a
// closed gate is never replayed on the reopen.

type wiredWire struct {
	mu   sync.Mutex
	sent []string
}

func (w *wiredWire) write(_ context.Context, _ string, d WriteDecl, v ir.Value) error {
	if v.Kind == ir.TypeInt && v.I == 0 {
		return ErrNoWrite
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch v.Kind {
	case ir.TypeInt:
		w.sent = append(w.sent, fmt.Sprintf("%s=%d", d.Name, v.I))
	default:
		w.sent = append(w.sent, fmt.Sprintf("%s=%v", d.Name, v.B))
	}
	return nil
}

func (w *wiredWire) got() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.sent, ",")
}

// settle waits for want, then a little longer so a write that should not
// happen has its chance to.
func (w *wiredWire) settle(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for w.got() != want && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	if g := w.got(); g != want {
		t.Fatalf("sent %q, want %q", g, want)
	}
}

func press(n int64) *ir.Value { v := ir.IntVal(n); return &v }

func wiredBase(t *testing.T, writes ...WriteDecl) (*Base, *wiredWire) {
	t.Helper()
	f := newFakeWire()
	ww := &wiredWire{}
	b, err := NewBase(Config{
		Kind:    "test",
		Sources: []SourceConfig{{ID: "N1", Interval: 20 * time.Millisecond, RetryMin: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond, Enable: "N1_Enable"}},
		Tags: []TagDecl{
			{Name: "Node", Type: "Server", Source: "N1", Members: map[string]Binding{"PowerOn": {}}},
			{Name: "Out", Type: "PDUOutlet", Source: "N1", Members: map[string]Binding{"On": {}}},
		},
		Writes: writes,
		Poll:   f.poll,
		Write:  ww.write,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.set("N1", DefaultClass, Result{Updates: []Update{{"Node", "PowerOn", ir.BoolVal(true)}}})
	ctx, cancel := context.WithCancel(context.Background())
	f.watch(b)
	_ = b.WriteOutputs(nio.Values{"N1_Enable": true})
	b.Start(ctx)
	t.Cleanup(func() { cancel(); b.Stop() })
	f.waitPoll(t, "N1/default")
	return b, ww
}

func restart(o string) WriteDecl {
	return WriteDecl{Name: "Node.Cmd.Restart", Tag: "Node", Member: "PowerOn", Kind: ir.TypeInt, Action: true, Wired: true, Origin: o, Press: press(4)}
}

func forceOff(o string) WriteDecl {
	return WriteDecl{Name: "Node.Cmd.ForceOff", Tag: "Node", Member: "PowerOn", Kind: ir.TypeInt, Action: true, Wired: true, Origin: o, Press: press(3)}
}

func adminSetting() WriteDecl {
	return WriteDecl{Name: "Out.Cmd.On", Tag: "Out", Member: "On", Wired: true, Origin: "OUT_Cmd"}
}

// A setting's first value is a command (the runtime hands a member only
// once written), and a level handed unchanged N times is sent once.
func TestWiredSettingFirstValueIsSentOnce(t *testing.T) {
	b, w := wiredBase(t, adminSetting())
	for range 5 {
		_ = b.WriteOutputs(nio.Values{"Out.Cmd.On": true})
	}
	w.settle(t, "Out.Cmd.On=true")
	_ = b.WriteOutputs(nio.Values{"Out.Cmd.On": false})
	_ = b.WriteOutputs(nio.Values{"Out.Cmd.On": false})
	w.settle(t, "Out.Cmd.On=true,Out.Cmd.On=false")
}

// An action fires its Press once per rising edge; the release sends nothing.
func TestWiredActionFiresOncePerEdge(t *testing.T) {
	b, w := wiredBase(t, restart("NODE1_PowerCmd"))
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true}) // the first press is a command
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
	w.settle(t, "Node.Cmd.Restart=4")
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": false}) // release: nothing
	w.settle(t, "Node.Cmd.Restart=4")
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
	w.settle(t, "Node.Cmd.Restart=4,Node.Cmd.Restart=4")
	if h := b.Health(); h.Writes != 2 || h.Conflicts != 0 {
		t.Fatalf("health %+v", h)
	}
}

// An action with no Press (an SNMP set: map) hands Write its TRUE, never
// the FALSE release, even when the set: map has an entry for it.
func TestWiredActionWithoutPressSendsTrueOnly(t *testing.T) {
	d := WriteDecl{Name: "Out.Cmd.Reboot", Tag: "Out", Member: "On", Action: true, Wired: true, Origin: "OUT_Reboot"}
	b, w := wiredBase(t, d)
	_ = b.WriteOutputs(nio.Values{"Out.Cmd.Reboot": true})
	_ = b.WriteOutputs(nio.Values{"Out.Cmd.Reboot": false})
	w.settle(t, "Out.Cmd.Reboot=true")
}

// A press dropped at a closed gate or a parked source never fires when the
// gate reopens, whatever the runtime hands again; a change after does.
func TestWiredDroppedPressNeverReplays(t *testing.T) {
	for _, how := range []string{"gate", "park"} {
		t.Run(how, func(t *testing.T) {
			b, w := wiredBase(t, restart("NODE1_PowerCmd"))
			var gmu sync.Mutex
			open := true
			b.SetWriteGate(func() bool { gmu.Lock(); defer gmu.Unlock(); return open })
			shut := func(v bool) {
				if how == "gate" {
					gmu.Lock()
					open = !v
					gmu.Unlock()
					return
				}
				_ = b.WriteOutputs(nio.Values{"N1_Enable": !v})
			}
			shut(true)
			_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
			w.settle(t, "")
			shut(false)
			_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true}) // the full push after the reopen
			w.settle(t, "")
			_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": false})
			_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
			w.settle(t, "Node.Cmd.Restart=4")
		})
	}
}

// Two actions of one manifest write rising in one call send nothing: no
// winner is picked, whatever order the map gives them. The conflict is
// counted and named on the row; the pair, still held, sends nothing on the
// next call either; a single press after the release goes out.
func TestWiredConflictSendsNothing(t *testing.T) {
	for i := range 8 { // map order varies: every run must agree
		b, w := wiredBase(t, restart("NODE1_PowerCmd"), forceOff("NODE1_PowerCmd"))
		both := nio.Values{"Node.Cmd.Restart": true, "Node.Cmd.ForceOff": true}
		_ = b.WriteOutputs(both)
		_ = b.WriteOutputs(both)
		w.settle(t, "")
		h := b.Health()
		if h.Conflicts != 1 || !strings.Contains(h.Sources[0].LastWriteError, "Node.Cmd.ForceOff and Node.Cmd.Restart rose in the same scan") {
			t.Fatalf("run %d: conflicts %d, row %q", i, h.Conflicts, h.Sources[0].LastWriteError)
		}
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": false, "Node.Cmd.ForceOff": false})
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true, "Node.Cmd.ForceOff": false})
		w.settle(t, "Node.Cmd.Restart=4")
	}
}

// Actions of two different writes rising together are no conflict.
func TestWiredActionsOfTwoWritesBothGo(t *testing.T) {
	b, w := wiredBase(t, restart("NODE1_Restart"), forceOff("NODE1_Off"))
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
	w.settle(t, "Node.Cmd.Restart=4")
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.ForceOff": true, "Node.Cmd.Restart": false})
	w.settle(t, "Node.Cmd.Restart=4,Node.Cmd.ForceOff=3")
}

// CONDITION 2: kind: changes only wiring members. A scalar command tag
// marked Action behaves exactly as one that is not: the first value is a
// baseline, and every change, the return to FALSE too, is sent.
func TestScalarCommandIgnoresAction(t *testing.T) {
	for _, action := range []bool{false, true} {
		t.Run(fmt.Sprint("action=", action), func(t *testing.T) {
			b, w := wiredBase(t, WriteDecl{Name: "OUT_Cmd", Tag: "Out", Member: "On", Action: action, Origin: "x", Press: press(9)})
			_ = b.WriteOutputs(nio.Values{"OUT_Cmd": true}) // baseline
			w.settle(t, "")
			_ = b.WriteOutputs(nio.Values{"OUT_Cmd": false})
			_ = b.WriteOutputs(nio.Values{"OUT_Cmd": true})
			w.settle(t, "OUT_Cmd=false,OUT_Cmd=true")
		})
	}
}

// The runtime re-hands its whole push whenever any output moves, so after a
// reopen or a re-enable a held value arrives again and again: a press or a
// level dropped at the closed gate, or sent before it, is never sent on any
// of those re-hands (Fable review of #1554).
func TestWiredHeldValueNeverResentAfterABlip(t *testing.T) {
	for _, tc := range []struct {
		name, how string
		decl      WriteDecl
		key       string
		sentFirst bool
		want      string
	}{
		{"action dropped, gate", "gate", restart("NODE1_PowerCmd"), "Node.Cmd.Restart", false, ""},
		{"action dropped, park", "park", restart("NODE1_PowerCmd"), "Node.Cmd.Restart", false, ""},
		{"action sent, gate", "gate", restart("NODE1_PowerCmd"), "Node.Cmd.Restart", true, "Node.Cmd.Restart=4"},
		{"action sent, park", "park", restart("NODE1_PowerCmd"), "Node.Cmd.Restart", true, "Node.Cmd.Restart=4"},
		{"setting sent, gate", "gate", adminSetting(), "Out.Cmd.On", true, "Out.Cmd.On=true"},
		{"setting sent, park", "park", adminSetting(), "Out.Cmd.On", true, "Out.Cmd.On=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, w := wiredBase(t, tc.decl)
			var gmu sync.Mutex
			open := true
			b.SetWriteGate(func() bool { gmu.Lock(); defer gmu.Unlock(); return open })
			shut := func(v bool) {
				if tc.how == "gate" {
					gmu.Lock()
					open = !v
					gmu.Unlock()
					return
				}
				_ = b.WriteOutputs(nio.Values{"N1_Enable": !v})
			}
			if tc.sentFirst {
				_ = b.WriteOutputs(nio.Values{tc.key: true})
				w.settle(t, tc.want)
			}
			shut(true)
			_ = b.WriteOutputs(nio.Values{tc.key: true})
			shut(false)
			for range 4 {
				_ = b.WriteOutputs(nio.Values{tc.key: true})
			}
			w.settle(t, tc.want)
		})
	}
}

// Across a lease term Base keeps its memory (Fable re-check of #1554): a
// held press re-handed after the term changed (a scan that passed its gate
// under the old term, #621) is not sent again, and a press dropped at a
// gate shut at the start of a term does not fire on the reopen.
func TestWiredMemoryOutlivesATermChange(t *testing.T) {
	t.Run("held press re-handed", func(t *testing.T) {
		b, w := wiredBase(t, restart("NODE1_PowerCmd"))
		var mu sync.Mutex
		term := uint64(1)
		b.SetSendGate(func() (bool, time.Duration, uint64) { mu.Lock(); defer mu.Unlock(); return true, -1, term })
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
		w.settle(t, "Node.Cmd.Restart=4")
		mu.Lock()
		term = 2
		mu.Unlock()
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
		w.settle(t, "Node.Cmd.Restart=4")
	})
	t.Run("dropped at a shut gate in a new term", func(t *testing.T) {
		b, w := wiredBase(t, restart("NODE1_PowerCmd"))
		var mu sync.Mutex
		term, open := uint64(1), true
		b.SetSendGate(func() (bool, time.Duration, uint64) { mu.Lock(); defer mu.Unlock(); return open, -1, term })
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": false})
		mu.Lock()
		term, open = 2, false
		mu.Unlock()
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true}) // dropped
		mu.Lock()
		open = true
		mu.Unlock()
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
		_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true})
		w.settle(t, "")
	})
}

// Two actions of one write in one call meet one gate: a gate that closes
// between them must not let one through (white box: no poll loop, so the
// call's own looks are the only ones).
func TestWiredConflictMeetsOneGate(t *testing.T) {
	f := newFakeWire()
	ww := &wiredWire{}
	b, err := NewBase(Config{
		Kind:    "test",
		Sources: []SourceConfig{{ID: "N1", Interval: time.Hour}},
		Tags:    []TagDecl{{Name: "Node", Type: "Server", Source: "N1", Members: map[string]Binding{"PowerOn": {}}}},
		Writes:  []WriteDecl{restart("NODE1_PowerCmd"), forceOff("NODE1_PowerCmd")},
		Poll:    f.poll,
		Write:   ww.write,
	})
	if err != nil {
		t.Fatal(err)
	}
	looks := 0
	b.SetWriteGate(func() bool { looks++; return looks == 1 }) // open once, then shut
	_ = b.WriteOutputs(nio.Values{"Node.Cmd.Restart": true, "Node.Cmd.ForceOff": true})
	s := b.bySource["N1"]
	s.mu.Lock()
	queued := len(s.pending)
	s.mu.Unlock()
	if queued != 0 || b.Health().Conflicts != 1 {
		t.Fatalf("queued %d, conflicts %d: a gate read per command let one action of the pair through", queued, b.Health().Conflicts)
	}
}
