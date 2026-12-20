package deploy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Today's one-file online edit, ladder and FBD: a change made to the
// controller from elsewhere between its upload and the import moves the
// change counters, and nothing is sent. Without counters it goes, and says
// in one line that this was not checked.
func TestOneFileOnlineEditChecksTheChangeCounters(t *testing.T) {
	ladder := func(t *testing.T) (*fakeAgent, Options, string) {
		src := demoSource(t)
		same, _, err := writer.Write(src, writer.Options{Controller: "DemoLine"})
		if err != nil {
			t.Fatal(err)
		}
		f, c := newFakeAgent(t, same)
		return f, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed}, strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	}
	for _, c := range []struct {
		name       string
		host       bool
		move, fail bool // between the two reads
		firstFails bool
		otherUnit  bool
		sent       bool
		says       string // in the log, or the refusal
	}{
		{name: "counters hold", host: true, sent: true},
		{name: "counters moved", host: true, move: true, says: "its change counters moved"},
		{name: "counters unread the second time", host: true, fail: true, says: "could not be read again before the online edit"},
		{name: "no host", sent: true, says: "NOT CHECKED"},
		{name: "counters unread", host: true, firstFails: true, sent: true, says: "NOT CHECKED"},
		{name: "another controller's counters", host: true, otherUnit: true, sent: true, says: "NOT CHECKED"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, o, src := ladder(t)
			f.identity = &logixd.Identity{Vendor: 1, DeviceType: logixd.DeviceTypeController, Serial: 7, ProductName: "Echo"}
			o.Target.CommPath = `EmulateEthernet\192.0.2.1`
			reads := 0
			if c.host {
				o.ChangeSignal = func(context.Context) (Signal, error) {
					reads++
					s := Signal{Vendor: 1, Serial: 7, Counters: "0500"}
					if c.otherUnit {
						s.Serial = 8
					}
					switch {
					case c.firstFails, reads == 2 && c.fail:
						return Signal{}, errors.New("timeout")
					case reads == 2 && c.move:
						s.Counters = "0700"
					}
					return s, nil
				}
			}
			log := ""
			o.Log = func(format string, a ...any) { log += fmt.Sprintf(format, a...) + "\n" }
			rep, err := Run(context.Background(), src, o)
			if sent := len(f.imports) == 1; sent != c.sent || (err == nil) != c.sent || rep.Verified != c.sent {
				t.Fatalf("sent %v, want %v; verified %v: %v\n%s", sent, c.sent, rep.Verified, err, log)
			}
			got := log
			if err != nil {
				got = err.Error()
				if !errors.As(err, new(*ControllerChangedError)) {
					t.Errorf("want a ControllerChangedError, got %T", err)
				}
			}
			if !strings.Contains(got, c.says) || c.says == "" && strings.Contains(log, "NOT CHECKED") {
				t.Errorf("want %q in:\n%s", c.says, got)
			}
		})
	}
}

// The partial an online edit sends comes from the writer's online path, not
// from the plan's document: one that says something else is not sent.
func TestPlanRoutineRefusesAPartialUnlikeThePlan(t *testing.T) {
	up := strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<Tags>\n"+strings.Replace(ontoTag, "%", "A", 1)+"\n</Tags>\n<Programs>", 1)
	before, err := l5x.Parse([]byte(up))
	if err != nil {
		t.Fatal(err)
	}
	src := "PROGRAM Main\nVAR_EXTERNAL A : DINT; END_VAR\nA := 2;\nEND_PROGRAM\n"
	tgt := Target{Controller: "C", Program: "P", Routine: "Main", Language: "st"}
	plan := func(expected string) error {
		_, err := planRoutine("P/Main", src, tgt, tgt.writerOptions(&Report{}), before, []byte(up), []byte(expected), nil)
		return err
	}
	if err := plan(strings.Replace(up, "A := 1;", "A := 2;", 1)); err != nil {
		t.Errorf("the plan's own routine: %v", err)
	}
	if err := plan(strings.Replace(up, "A := 1;", "A := 3;", 1)); err == nil || !strings.Contains(err.Error(), "is not what the plan compared, so it is not sent") {
		t.Errorf("another routine than the plan's would go: %v", err)
	}
}

// What the plan does not judge for the routine it sends is judged on the
// partial: a MESSAGE's parameters. A block setting is the plan's.
func TestPlanRoutineJudgesAMessagesParameters(t *testing.T) {
	tgt := target()
	tgt.Channels = []writer.Channel{{Name: "line2", Type: "cip", Host: "192.0.2.12"}}
	write := func(src string) []byte {
		t.Helper()
		raw, diags, err := writer.Write(src, tgt.writerOptions(&Report{}))
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		return raw
	}
	up := write(presetLD)
	before, err := l5x.Parse(up)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, to, says string }{
		{"'Count'", "'Other'", "rd: RemoteElement"},
		{"T#2S", "T#5S", ""},
	} {
		src := strings.Replace(strings.Replace(presetLD, "/Go ( Y2 )", "Go ( Y2 )", 1), c.from, c.to, 1)
		_, err := planRoutine("MainProgram/MainRoutine", src, tgt, tgt.writerOptions(&Report{}), before, up, write(src), nil)
		if c.says == "" && err != nil || c.says != "" && (!errors.As(err, new(*NeedsDownloadError)) || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s to %s: %v, want %q", c.from, c.to, err, c.says)
		}
	}
}

// A controller tag the program has one of its own of: Logix would bind the
// routine to the program's.
func TestPlanRoutineRefusesAShadowedTag(t *testing.T) {
	tag := strings.Replace(ontoTag, "%", "A", 1)
	up := strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<Tags>\n"+tag+"\n</Tags>\n<Programs>", 1)
	up = strings.Replace(up, "<Tags/>\n<Routines>", "<Tags>\n"+tag+"\n</Tags>\n<Routines>", 1)
	before, err := l5x.Parse([]byte(up))
	if err != nil {
		t.Fatal(err)
	}
	tgt := Target{Controller: "C", Program: "P", Routine: "Main", Language: "st"}
	_, err = planRoutine("P/Main", "PROGRAM Main\nVAR_EXTERNAL A : DINT; END_VAR\nA := 2;\nEND_PROGRAM\n", tgt, tgt.writerOptions(&Report{}), before, []byte(up), []byte(strings.Replace(up, "A := 1;", "A := 2;", 1)), nil)
	if !errors.As(err, new(*OntoRefusedError)) {
		t.Errorf("the program's own A would be written: %v", err)
	}
}

// target.logix.serial pins the controller for an online edit as it does for
// a download.
func TestOneFileOnlineEditChecksThePinnedSerial(t *testing.T) {
	src := demoSource(t)
	same, _, err := writer.Write(src, writer.Options{Controller: "DemoLine"})
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	for pin, sent := range map[string]bool{"7": true, "8": false} {
		f, c := newFakeAgent(t, same)
		f.identity = &logixd.Identity{Vendor: 1, DeviceType: logixd.DeviceTypeController, Serial: 7, ProductName: "Echo"}
		o := Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed}
		o.Target.CommPath, o.Target.Serial = `EmulateEthernet\192.0.2.1`, pin
		if _, err := Run(context.Background(), edited, o); (len(f.imports) == 1) != sent || (err == nil) != sent {
			t.Errorf("serial 7, pinned to %s: %d import(s), %v", pin, len(f.imports), err)
		}
	}
}

// The routine sent is the plan's, in the language the controller has it in.
func TestPlanRoutineIsThePlannedOne(t *testing.T) {
	up := strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<Tags>\n"+strings.Replace(ontoTag, "%", "A", 1)+"\n</Tags>\n<Programs>", 1)
	src := "PROGRAM Main\nVAR_EXTERNAL A : DINT; END_VAR\nA := 2;\nEND_PROGRAM\n"
	tgt := Target{Controller: "C", Program: "P", Routine: "Main", Language: "st"}
	plan := func(planned, up string) error {
		before, err := l5x.Parse([]byte(up))
		if err != nil {
			t.Fatal(err)
		}
		_, err = planRoutine(planned, src, tgt, tgt.writerOptions(&Report{}), before, []byte(up), []byte(strings.Replace(up, "A := 1;", "A := 2;", 1)), nil)
		return err
	}
	if err := plan("p/main", up); err != nil {
		t.Error(err)
	}
	if err := plan("P/Other", up); err == nil || !strings.Contains(err.Error(), "the plan is for routine P/Other, and its file writes P/Main: not sent") {
		t.Errorf("another routine than the plan's: %v", err)
	}
	ladder := regexp.MustCompile(`(?s)<Routine Name="Main" Type="ST">.*?</Routine>`).ReplaceAllString(up, `<Routine Name="Main" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine>`)
	if err := plan("P/Main", ladder); ladder == up || err == nil || !strings.Contains(err.Error(), "P/Main is a RLL routine on the controller, not ST") {
		t.Errorf("a ladder routine replaced by ST: %v", err)
	}
}

// A preview that could not make a plan fails; it does not say that the edit
// would be refused.
func TestPreviewThatCannotPlanFails(t *testing.T) {
	same, _, err := writer.Write(demoSource(t), writer.Options{Controller: "DemoLine"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		err    error
		failed bool
	}{{errors.New("no such file"), true}, {&ChooseRoutineError{[]string{"P/A", "P/B"}}, false}} {
		f, client := newFakeAgent(t, same)
		f.identity = &logixd.Identity{Vendor: 1, DeviceType: logixd.DeviceTypeController, Serial: 7, ProductName: "Echo"}
		o := Options{Client: client, Target: target()}
		o.Target.CommPath = `EmulateEthernet\192.0.2.1`
		out, err := PreviewProjectEdit(context.Background(), o, ProjectEdit{Plan: func([]byte, *l5x.File, string) (*OntoPlan, error) { return nil, c.err }})
		if c.failed && !errors.Is(err, c.err) || !c.failed && (err != nil || !errors.Is(out.Refused, c.err)) {
			t.Errorf("%v: %+v, %v", c.err, out, err)
		}
	}
}
