// readback_test.go: a written tag shows what the node has, not what this
// host asked for (the runtime above the driver included, as `naut run` puts
// them together).

package host

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// copyProgramST assigns both outputs from the program's own tags on every
// scan, which is how a link between two controllers is written.
const copyProgramST = `
PROGRAM Main
VAR_EXTERNAL
	Want_SP : LREAL;
	Want_Run : BOOL;
	N1_SP : LREAL;
	N1_Run : BOOL;
END_VAR
N1_SP := Want_SP;
N1_Run := Want_Run;
END_PROGRAM
`

func readbackManifest() Manifest {
	return Manifest{
		Group: "G",
		Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
		Tags: []Binding{
			{Name: "N1_SP", Node: "N1", Metric: "SP", Type: "Double", Writable: true, Init: 0.0},
			{Name: "N1_Run", Node: "N1", Metric: "Run", Type: "Boolean", Writable: true, Init: false},
		},
	}
}

// newCopyHost is a host controller just started: a fresh driver and a fresh
// runtime whose program wants sp and run.
func newCopyHost(t *testing.T, sp float64, run bool) (*Driver, *runtime.Runtime) {
	t.Helper()
	d, _ := newTestDriver(t, readbackManifest(), Config{})
	d.baseline = true
	d.started = true
	rt, err := runtime.New(runtime.Options{
		Program: copyProgramST,
		Driver:  d,
		Scan:    50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.State("Want_SP", sp),
			runtime.State("Want_Run", run),
			runtime.Output("N1_SP", runtime.Init(0.0)),
			runtime.Output("N1_Run", runtime.Init(false)),
			runtime.Input("N1__Online"),
		},
	})
	if err != nil {
		t.Fatalf("host runtime: %v", err)
	}
	return d, rt
}

// The host restarted during a break and its program still wants 33 and TRUE;
// the node came back with 45 and FALSE, and nothing is sent to it (the
// baseline rule). The host's tags must not pass 33 and TRUE off as the node's.
func TestRestartedHostDoesNotShowItsOwnWish(t *testing.T) {
	d, rt := newCopyHost(t, 33, true)
	rt.Scan() // the first scan, the node still away
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, dbl("SP", 45), boolean("Run", false))))
	for range 5 {
		rt.Scan()
	}
	if !rt.Tags().Bool("N1__Online") {
		t.Fatal("N1__Online is FALSE after the birth")
	}
	q := rt.Quality()
	if got := rt.Tags().Real("N1_SP"); got != 45 && q["N1_SP"] != nio.Stale {
		t.Errorf("N1_SP shows %v, quality %v; the node has 45, want Stale", got, q["N1_SP"])
	}
	if got := rt.Tags().Bool("N1_Run"); got && q["N1_Run"] != nio.Stale {
		t.Errorf("N1_Run shows TRUE, quality %v; the node has FALSE, want Stale", q["N1_Run"])
	}
	if len(d.pending) != 0 {
		t.Errorf("the restart queued commands: %v", d.pending)
	}
}

// handOver is one scan's push of the program's values.
func handOver(t *testing.T, d *Driver, vals map[string]any) {
	t.Helper()
	if err := d.WriteOutputs(vals); err != nil {
		t.Fatal(err)
	}
}

// A written tag follows the node through its life: not Good until the node
// reports the value, whatever became of the command.
func TestWrittenTagIsGoodOnlyWhileTheNodeHasIt(t *testing.T) {
	d, _ := newTestDriver(t, readbackManifest(), Config{})
	seq := uint64(0)
	node := func(ms ...sparkplug.Metric) {
		t.Helper()
		seq++
		d.handleMessage("spBv1.0/G/NDATA/N1", enc(t, data(seq, ms...)))
	}
	sp, run := 45.0, false
	expect := func(step string, wantSP, wantRun nio.Quality) {
		t.Helper()
		handOver(t, d, map[string]any{"N1_SP": sp, "N1_Run": run}) // every scan hands both
		if q := d.Quality(); q["N1_SP"] != wantSP || q["N1_Run"] != wantRun {
			t.Errorf("%s: SP %v, Run %v; want %v, %v", step, q["N1_SP"], q["N1_Run"], wantSP, wantRun)
		}
	}
	expect("the node has never reported", nio.NotConnected, nio.NotConnected)
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, dbl("SP", 45), boolean("Run", false))))
	// Equal to what the node has: nothing more will arrive (report by
	// exception), and nothing more is needed.
	expect("the node already has both", nio.Good, nio.Good)

	sp, run = 33, true
	expect("written, not reported yet", nio.Stale, nio.Stale)
	node(dbl("SP", 33), boolean("Run", true))
	expect("the node reports both", nio.Good, nio.Good)
	expect("the same values handed over again", nio.Good, nio.Good)

	sp = 120
	node(dbl("SP", 100))        // it clamps
	node(boolean("Run", false)) // and resets the pulse
	expect("clamped, and the pulse reset", nio.Stale, nio.Stale)
	sp, run = 100, false
	expect("the program follows the node", nio.Good, nio.Good)

	node(typedMetric("SP", spb.DataType_String, "x"))
	expect("a value the tag cannot hold", nio.Bad, nio.Good)
	node(dbl("SP", 100))
	d.handleMessage("spBv1.0/G/NDEATH/N1", enc(t, ndeath(1)))
	expect("the node is away", nio.Stale, nio.Stale)
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(2, dbl("SP", 100), boolean("Run", false))))
	expect("back with the same values", nio.Good, nio.Good)
}

// 33.3 has no exact float32: a Float metric, or a node that keeps its reals
// in 32 bits, reports the nearest one, and that is the value asked for.
func TestWrittenRealIsConfirmedAtTheNodesWidth(t *testing.T) {
	narrow := float64(float32(33.3))
	for _, typ := range []string{"Float", "Double"} {
		m := Manifest{Group: "G", Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
			Tags: []Binding{{Name: "N1_SP", Node: "N1", Metric: "SP", Type: typ, Writable: true}}}
		d, _ := newTestDriver(t, m, Config{})
		dt := spb.DataType_Float
		if typ == "Double" {
			dt = spb.DataType_Double
		}
		d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, typedMetric("SP", dt, narrow))))
		handOver(t, d, map[string]any{"N1_SP": 33.3})
		if q := d.Quality(); q["N1_SP"] != nio.Good {
			t.Errorf("%s: 33.3 reported as %v: %v, want Good", typ, narrow, q["N1_SP"])
		}
		handOver(t, d, map[string]any{"N1_SP": 33.30001})
		if q := d.Quality(); q["N1_SP"] != nio.Stale {
			t.Errorf("%s: another value: %v, want Stale", typ, q["N1_SP"])
		}
	}
}

// A member output answers for its own member of the template, and a both:
// leaf is left to the runtime.
func TestWrittenMemberFollowsItsTemplate(t *testing.T) {
	m := testManifest()
	m.Tags = append(m.Tags, Binding{Name: "W6_Pump1.Run", Node: "W6", Metric: "Pump1", Member: "Run", Type: "Motor", Writable: true, Command: true})
	d, _ := newTestDriver(t, m, Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, pumpTemplate(45))))
	handOver(t, d, map[string]any{"W6_Pump1_Speed": 33.0, "W6_Pump1.Run": false})
	if q := d.Quality(); q["W6_Pump1_Speed"] != nio.Stale || q["W6_Pump1"] != nio.Good {
		t.Errorf("unconfirmed: %v; want the member Stale, its struct tag Good", q)
	}
	if _, said := d.Quality()["W6_Pump1.Run"]; said {
		t.Error("a both: leaf got a verdict from the driver")
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, motorInstance("Pump1", dbl("Speed", 33)))))
	if q := d.Quality(); q["W6_Pump1_Speed"] != nio.Good {
		t.Errorf("the node reports 33: %v, want Good", q["W6_Pump1_Speed"])
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", nullDbl("Speed")))))
	if q := d.Quality(); q["W6_Pump1_Speed"] != nio.Bad {
		t.Errorf("the node has no value for the member: %v, want Bad", q["W6_Pump1_Speed"])
	}
}
