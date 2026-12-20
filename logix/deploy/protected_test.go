package deploy

import (
	"bytes"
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

// lockedAs gives the block another encoded text in the exports from then on.
func lockedAs(code string) func(*fakeAgent) {
	return func(f *fakeAgent) {
		was := f.export
		f.export = func(doc []byte) []byte {
			return was(bytes.Replace(doc, []byte(`EncryptionConfig="9">CODE0<`), []byte(`EncryptionConfig="9">`+code+"<"), 1))
		}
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
			doubt: "something else may have changed on the controller in the same seconds (its change counters moved by more than one edit does), and source-protected code can't be compared"},
		{name: "a download in the same seconds", up: protectedUp, then: func(f *fakeAgent) { f.edits, f.downloads = 0, f.downloads+1 }, doubt: "something else may have changed on the controller"},
		{name: "an edit Logix does not count", up: protectedUp, then: func(f *fakeAgent) { f.edits -= onlineEditStep }, says: protectedSaid},
		{name: "the counters do not read", up: protectedUp, then: func(f *fakeAgent) { f.signalErr = errors.New("no answer") }, says: protectedSaid,
			warns: "NOT CHECKED: whether something else changed on the controller in the same seconds"},
		{name: "another length", up: protectedUp, then: lockedAs("CODE0CODE0"), says: protectedSaid, warns: "source-protected aoi Locked: its encoded text has another length than before, so its code may have changed"},
		{name: "no encoded text left", up: protectedUp, then: lockedAs(""), doubt: "aoi Locked: source-protected, and its encoded text is there on one side only"},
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
			if w := strings.Join(rep.Warnings, "\n"); !strings.Contains(w, c.warns) || c.warns == "" && (strings.Contains(w, "NOT CHECKED") || strings.Contains(w, "another length")) {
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

// Protected code whose encoded text is gone from the built project, or from
// the controller after the download, fails it; one of another length is a
// warning, at both.
func TestProjectDownloadWhereProtectedCodeLostItsText(t *testing.T) {
	const locked = `EncryptionConfig="9">CODE0<`
	for _, c := range []struct {
		name, code string
		from       string // the first file that holds it: the built project, or the upload after
		fails      string
	}{
		{"gone from the built project", "", "built", "aoi Locked: source-protected, and its encoded text is there on one side only"},
		{"gone after the download", "", "after", "aoi Locked: source-protected, and its encoded text is there on one side only"},
		{"another length in the built project", "CODE0CODE0", "built", ""},
		{"another length after the download", "CODE0CODE0", "after", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, client := newFakeAgent(t, []byte(protectedUp))
			f.fbdOverwrite = true
			plan := protectedPlan(t)
			e := ProjectDownload{Plan: func(up []byte, _ *l5x.File) (*OntoPlan, error) { return plan(up) }}
			var log strings.Builder
			downloaded := false
			f.export = func(doc []byte) []byte {
				if built := bytes.Contains(doc, []byte("A := 2;")); built && downloaded == (c.from == "after") {
					return bytes.Replace(doc, []byte(locked), []byte(`EncryptionConfig="9">`+c.code+"<"), 1)
				}
				return doc
			}
			o := f.checked(Options{Client: client, Target: Target{Controller: "C", Revision: "38.11"}, Mode: BuildOnly, ProgramMode: true, Confirm: "C", ByFlags: ByFlagsAllowed})
			o.Log = func(format string, a ...any) {
				line := fmt.Sprintf(format, a...)
				downloaded = downloaded || strings.HasPrefix(line, "downloaded ")
				log.WriteString(line + "\n")
			}
			rep, err := RunProjectDownload(context.Background(), o, e)
			if err != nil {
				t.Fatal(err)
			}
			o.Mode, o.Plan = Download, rep.Plan.Token
			rep, err = RunProjectDownload(context.Background(), o, e)
			if c.fails != "" {
				why := fmt.Sprint(err)
				if ve := (*VerifyError)(nil); errors.As(err, &ve) {
					why += strings.Join(ve.Diffs, "\n")
				}
				if err == nil || !strings.Contains(why, c.fails) || rep.Verified || downloaded != (c.from == "after") {
					t.Errorf("err = %v, downloaded %v\n%s", err, downloaded, log.String())
				}
				return
			}
			said := map[string]string{"built": log.String(), "after": strings.Join(rep.Warnings, "\n")}[c.from]
			if err != nil || !strings.Contains(said, "source-protected aoi Locked: its encoded text has another length than before, so its code may have changed") {
				t.Errorf("%v:\n%s\n%q", err, log.String(), rep.Warnings)
			}
		})
	}
}
