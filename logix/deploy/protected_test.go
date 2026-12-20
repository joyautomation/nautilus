package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// plainUp is ontoUp with its tag, protectedUp has a source-protected block
// and routine too.
var plainUp = strings.Replace(ontoUp, "<Tags/>\n<Programs>", `<Tags><Tag Name="A" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="L5K"><![CDATA[1]]></Data><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="1"/></Data></Tag></Tags>
<Programs>`, 1)

var protectedUp = strings.NewReplacer("<Tags><Tag",
	`<AddOnInstructionDefinitions><EncodedData EncodedType="AddOnInstructionDefinition" Name="Locked" Revision="1.0" EditedDate="2026-01-01T00:00:00.000Z" EncryptionConfig="9">CODE0</EncodedData></AddOnInstructionDefinitions>
<Tags><Tag`,
	"</Routines>\n</Program>", `<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="9">CODE0</EncodedData></Routines>
</Program>`).Replace(plainUp)

// encodedAnew makes every export of f encode the protected code otherwise.
func encodedAnew(f *fakeAgent) {
	n := 0
	f.export = func(doc []byte) []byte {
		n++
		return []byte(strings.ReplaceAll(string(doc), ">CODE0<", fmt.Sprintf(">CODE%d<", n)))
	}
}

const protectedSaid = "source-protected, so compared by name, header and parameters only, not by code: aoi Locked, routine P/Secret"

func protectedPlan(t *testing.T) func([]byte) (*OntoPlan, error) {
	base := ontoBase(t, plainUp, plainUp)
	return func(up []byte) (*OntoPlan, error) {
		in := ontoIn(strings.Replace(plainUp, "A := 1;", "A := 2;", 1), base)
		in.Upload, in.Online = up, true
		return PlanOnto(in)
	}
}

// An online edit beside source-protected code is verified though every
// export encodes it anew, and says that its code was not compared. Only the
// controller's change counters show a change to that code made in the same
// seconds: moved by more than the edit, it is in doubt.
func TestOnlineEditBesideProtectedCode(t *testing.T) {
	for _, c := range []struct {
		name  string
		up    string
		then  func(*fakeAgent) // right after the edit
		doubt string           // "" for verified
		says  string
		warns string
	}{
		{name: "encoded anew", up: protectedUp, then: func(*fakeAgent) {}, says: protectedSaid},
		{name: "another edit in the same seconds", up: protectedUp, then: func(f *fakeAgent) { f.tookEdit() },
			doubt: "its change counters did not move by this edit alone), and source-protected code can't be compared"},
		{name: "a download in the same seconds", up: protectedUp, then: func(f *fakeAgent) { f.edits, f.downloads = 0, f.downloads+1 }, doubt: "something else changed on the controller"},
		{name: "an edit Logix does not count", up: protectedUp, then: func(f *fakeAgent) { f.edits -= onlineEditStep }, says: protectedSaid},
		{name: "the counters do not read", up: protectedUp, then: func(f *fakeAgent) { f.signalErr = errors.New("no answer") }, says: protectedSaid,
			warns: "NOT CHECKED: whether something else changed on the controller in the same seconds"},
		{name: "another edit, no protected code", up: plainUp, then: func(f *fakeAgent) { f.tookEdit() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, client := newFakeAgent(t, []byte(c.up))
			encodedAnew(f)
			taken := false
			f.readBack = func([]byte) []byte {
				taken = true
				return []byte(strings.Replace(c.up, "A := 1;", "A := 2;", 1))
			}
			var log strings.Builder
			o := f.checked(Options{Client: client, Target: Target{Controller: "C", Revision: "38.11"}, Mode: Online, Writes: WritesAllowed})
			o.Log = func(format string, a ...any) {
				if fmt.Fprintf(&log, format+"\n", a...); strings.HasPrefix(format, "online edit live") {
					c.then(f)
				}
			}
			plan := protectedPlan(t)
			rep, err := RunProjectEdit(context.Background(), o, ProjectEdit{
				Plan:      func(up []byte, _ *l5x.File, _ string) (*OntoPlan, error) { return plan(up) },
				Generated: func(string) bool { return false },
				Source: func(string, *l5x.File) (string, Target, error) {
					tgt := o.Target
					tgt.Program, tgt.Routine, tgt.Language = "P", "Main", "st"
					return "PROGRAM Main\nVAR_EXTERNAL\n  A : DINT;\nEND_VAR\nA := 2;\nEND_PROGRAM\n", tgt, nil
				},
				Settle: func(*OntoPlan, string, BaseRoutine) error { return nil },
			})
			if !taken {
				t.Fatalf("nothing was sent: %v", err)
			}
			var ve *VerifyError
			switch {
			case c.doubt == "" && (err != nil || !rep.Verified):
				t.Errorf("not verified: %v", err)
			case c.doubt != "" && (!errors.As(err, new(*OutcomeUnknownError)) || !errors.As(err, &ve) || len(ve.Diffs) != 1 || !strings.Contains(ve.Diffs[0], c.doubt)):
				t.Errorf("err = %v, %+v, want in doubt: %s", err, ve, c.doubt)
			}
			if c.doubt == "" && !strings.Contains(log.String(), "with P/Main replaced"+map[bool]string{true: "; " + c.says}[c.says != ""]+"\n") {
				t.Errorf("the verified line:\n%s", log.String())
			}
			if w := strings.Join(rep.Warnings, "\n"); !strings.Contains(w, c.warns) || c.warns == "" && strings.Contains(w, "NOT CHECKED") {
				t.Errorf("warnings %q, want %q", w, c.warns)
			}
		})
	}
}

// A project download beside source-protected code passes its read-back and
// its verify, and says before the confirmation and after what they compare.
func TestProjectDownloadBesideProtectedCode(t *testing.T) {
	f, client := newFakeAgent(t, []byte(protectedUp))
	f.fbdOverwrite = true
	encodedAnew(f)
	plan := protectedPlan(t)
	e := ProjectDownload{Plan: func(up []byte, _ *l5x.File) (*OntoPlan, error) { return plan(up) }}
	var log strings.Builder
	o := f.checked(Options{Client: client, Target: Target{Controller: "C", Revision: "38.11"}, Mode: BuildOnly, ProgramMode: true, Confirm: "C", ByFlags: ByFlagsAllowed})
	o.Log = func(format string, a ...any) { fmt.Fprintf(&log, format+"\n", a...) }
	rep, err := RunProjectDownload(context.Background(), o, e)
	if err != nil || rep.Plan == nil || rep.Plan.Refused != "" {
		t.Fatalf("the plan: %v, %+v", err, rep.Plan)
	}
	if notes := strings.Join(rep.Plan.Notes, "\n"); !strings.Contains(notes, "source-protected: 2. Their code goes back as this plan's upload copied it") {
		t.Errorf("the plan does not say it:\n%s", notes)
	}
	o.Mode, o.Plan = Download, rep.Plan.Token
	log.Reset()
	if rep, err = RunProjectDownload(context.Background(), o, e); err != nil || !rep.Verified {
		t.Fatalf("the download: %v", err)
	}
	for _, want := range []string{"read back " + protectedSaid, "of it " + protectedSaid + "; the code is the copy this plan's upload made"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("no %q in\n%s", want, log.String())
		}
	}
}
