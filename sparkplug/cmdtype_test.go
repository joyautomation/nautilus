package sparkplug

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

const untypedTypesST = `
TYPE
	Mode : (Idle, Run);
	Inner : STRUCT
		Count : DINT;
	END_STRUCT;
	Unit : STRUCT
		Rate : REAL;
		Steps : DINT;
		Sub : Inner;
		St : Mode;
	END_STRUCT;
END_TYPE
`

func untypedNode(t *testing.T, buf *bytes.Buffer, opts ...Option) *Node {
	t.Helper()
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL\n\tD : DINT;\n\tI : INT;\n\tL : LINT;\n\tU : UDINT;\n\tR : REAL;\n\tB : BOOL;\n\tS : STRING;\n\tM : Unit;\n\tE : Mode;\n\tT : TIME;\nEND_VAR\nEND_PROGRAM\n",
		Libraries: []string{untypedTypesST},
		Driver:    nio.NewMemory(),
		Scan:      50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.State("D", int64(7)), runtime.State("I", int64(7)), runtime.State("L", int64(7)), runtime.State("U", int64(7)), runtime.State("R", 1.5), runtime.State("Loose", 1.5),
			runtime.State("B", false), runtime.State("S", "a"), runtime.Typed("M", runtime.RoleState, "Unit"),
			runtime.Typed("E", runtime.RoleState, "Mode"), runtime.Typed("T", runtime.RoleState, "TIME"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E", Log: slog.New(slog.NewTextHandler(buf, nil))},
		append([]Option{WithWritable("*")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// command applies one NCMD of metrics that state no datatype, as decoded from
// the wire: Payload.Encode always writes one.
func command(t *testing.T, n *Node, ms ...*spb.Payload_Metric) {
	t.Helper()
	b, err := proto.Marshal(&spb.Payload{Metrics: ms})
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePayload(b)
	if err != nil {
		t.Fatal(err)
	}
	n.applyCommand("", p)
}

func cmdInt(name string, v uint32) *spb.Payload_Metric {
	return &spb.Payload_Metric{Name: proto.String(name), Value: &spb.Payload_Metric_IntValue{IntValue: v}}
}
func cmdLong(name string, v uint64) *spb.Payload_Metric {
	return &spb.Payload_Metric{Name: proto.String(name), Value: &spb.Payload_Metric_LongValue{LongValue: v}}
}
func cmdDbl(name string, v float64) *spb.Payload_Metric {
	return &spb.Payload_Metric{Name: proto.String(name), Value: &spb.Payload_Metric_DoubleValue{DoubleValue: v}}
}
func cmdTemplate(name string, ms ...*spb.Payload_Metric) *spb.Payload_Metric {
	return &spb.Payload_Metric{Name: proto.String(name), Value: &spb.Payload_Metric_TemplateValue{
		TemplateValue: &spb.Payload_Template{Metrics: ms}}}
}

func wantRead(t *testing.T, n *Node, path string, want any) {
	t.Helper()
	if got, _ := n.rt.Tags().ReadPath(path); got != want {
		t.Errorf("%s = %v (%T), want %v (%T)", path, got, got, want, want)
	}
}

func TestUntypedCommandIsReadAsBorn(t *testing.T) {
	buf := &bytes.Buffer{}
	n := untypedNode(t, buf)
	command(t, n, cmdInt("D", 5), cmdLong("U", 3_000_000_000), cmdDbl("R", 2.5),
		&spb.Payload_Metric{Name: proto.String("B"), Value: &spb.Payload_Metric_BooleanValue{BooleanValue: true}},
		&spb.Payload_Metric{Name: proto.String("S"), Value: &spb.Payload_Metric_StringValue{StringValue: "b"}})
	wantRead(t, n, "D", int64(5))
	wantRead(t, n, "U", int64(3_000_000_000))
	wantRead(t, n, "R", 2.5)
	wantRead(t, n, "B", true)
	wantRead(t, n, "S", "b")
	command(t, n, cmdLong("D", ^uint64(0))) // -1
	wantRead(t, n, "D", int64(-1))
}

// neg5 is -5 as int_value carries it for an Int32 and narrower.
const neg5 = uint32(0xFFFFFFFB)

// int_value is read by the declared type: an int32 for a signed type of 32
// bits or fewer, else the unsigned number.
func TestUntypedIntValueIsReadByTheDeclaredType(t *testing.T) {
	buf := &bytes.Buffer{}
	n := untypedNode(t, buf)
	command(t, n, cmdInt("D", neg5), cmdInt("I", neg5), cmdInt("U", 3_000_000_000), cmdInt("L", 3_000_000_000))
	wantRead(t, n, "D", int64(-5))
	wantRead(t, n, "I", int64(-5))
	wantRead(t, n, "U", int64(3_000_000_000))
	wantRead(t, n, "L", int64(3_000_000_000))
	command(t, n, cmdLong("L", ^uint64(0)))
	wantRead(t, n, "L", int64(-1))
}

// An integer fills a REAL that holds it exactly.
func TestUntypedIntegerCommandToAReal(t *testing.T) {
	n := untypedNode(t, &bytes.Buffer{})
	command(t, n, cmdInt("R", 4))
	wantRead(t, n, "R", 4.0)
	command(t, n, cmdLong("R", ^uint64(4))) // -5
	wantRead(t, n, "R", -5.0)
	command(t, n, cmdLong("R", 1<<53+1))
	command(t, n, cmdInt("R", neg5), cmdInt("Loose", neg5)) // -5 or 4294967291
	wantRead(t, n, "R", -5.0)
	wantRead(t, n, "Loose", 1.5) // declared by no program
}

func TestUntypedCommandOutsideTheTypeIsRefused(t *testing.T) {
	buf := &bytes.Buffer{}
	n := untypedNode(t, buf)
	for range 2 {
		command(t, n, cmdDbl("D", 9))
	}
	command(t, n, cmdInt("I", 70_000), cmdLong("U", ^uint64(0)), cmdLong("L", 0), cmdDbl("L", 1))
	wantRead(t, n, "D", int64(7))
	wantRead(t, n, "I", int64(7))
	wantRead(t, n, "U", int64(7))
	wantRead(t, n, "L", int64(0))
	line := "command write refused — " + untypedRefusal + `" tag=D`
	if got := strings.Count(buf.String(), line); got != 1 {
		t.Errorf("%d lines %q, want 1:\n%s", got, line, buf)
	}
	command(t, n, cmdLong("D", 3_000_000_000))
	wantRead(t, n, "D", int64(7))
	if !strings.Contains(buf.String(), `out of the tag's range" tag=D`) {
		t.Errorf("long_value past DINT not refused for its range:\n%s", buf)
	}
}

// A template's members state no datatype either; one that cannot be typed is
// refused by name and the others apply. A member path is typed the same way.
func TestUntypedTemplateCommand(t *testing.T) {
	buf := &bytes.Buffer{}
	n := untypedNode(t, buf)
	command(t, n, cmdTemplate("M", cmdDbl("Rate", 3), cmdDbl("Steps", 9),
		cmdTemplate("Sub", cmdInt("Count", neg5))))
	wantRead(t, n, "M.Rate", 3.0)
	wantRead(t, n, "M.Steps", int64(0))
	wantRead(t, n, "M.Sub.Count", int64(-5))
	if !strings.Contains(buf.String(), "tag=M.Steps") {
		t.Errorf("M.Steps not refused by name:\n%s", buf)
	}
	command(t, n, cmdInt("m.sub.count", 8))
	wantRead(t, n, "M.Sub.Count", int64(8))
	command(t, n, cmdInt("M.Sub.Count", neg5))
	wantRead(t, n, "M.Sub.Count", int64(-5))
}

func TestUntypedFlattenedMemberCommand(t *testing.T) {
	n := untypedNode(t, &bytes.Buffer{}, WithFlattenUDTs())
	command(t, n, cmdInt("M/Sub/Count", neg5))
	wantRead(t, n, "M.Sub.Count", int64(-5))
}

func cmdStr(name, v string) *spb.Payload_Metric {
	return &spb.Payload_Metric{Name: proto.String(name), Value: &spb.Payload_Metric_StringValue{StringValue: v}}
}

// An enumeration takes its member's name, as a stated String does; nothing
// else born an integer takes one. A float_value is a REAL's.
func TestUntypedEnumTimeAndFloatCommand(t *testing.T) {
	buf := &bytes.Buffer{}
	n := untypedNode(t, buf)
	command(t, n, cmdStr("E", "Run"), cmdTemplate("M", cmdStr("St", "Run")), cmdLong("T", 500),
		&spb.Payload_Metric{Name: proto.String("R"), Value: &spb.Payload_Metric_FloatValue{FloatValue: 0.5}})
	wantRead(t, n, "E", "Run")
	wantRead(t, n, "M.St", "Run")
	wantRead(t, n, "T", int64(500))
	wantRead(t, n, "R", 0.5)
	command(t, n, cmdStr("D", "9"), cmdStr("T", "T#1s"))
	wantRead(t, n, "D", int64(7))
	wantRead(t, n, "T", int64(500))
	command(t, n, cmdInt("T", 3_000_000_000)) // a TIME is 64 bits
	wantRead(t, n, "T", int64(3_000_000_000))
}
