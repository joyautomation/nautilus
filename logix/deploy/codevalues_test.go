package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// timerTag is a TIMER tag as a controller exports it, with this PRE.
func timerTag(name, pre string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write" OpcUaAccess="None">
<Data Format="L5K">
<![CDATA[[0,` + pre + `,0]]]>
</Data>
<Data Format="Decorated">
<Structure DataType="TIMER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + pre + `"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="EN" DataType="BOOL" Value="0"/>
<DataValueMember Name="TT" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
`
}

// messageTag is a MESSAGE tag in the form an Echo controller (v38)
// exported one, 2026-12-02: the writer's attributes in its order, with
// CommTypeCode and LocalIndex, and OpcUaAccess on the tag.
func messageTag(name, params string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write" OpcUaAccess="None">
<Data Format="Message">
<MessageParameters ` + params + `/>
</Data>
</Tag>
`
}

const echoMessage = `MessageType="CIP Data Table Read" RemoteElement="Count" RequestedLength="1" ConnectedFlag="2" ConnectionPath="2, 192.0.2.12" CommTypeCode="0" LocalIndex="0" LocalElement="Count"`

func upload(t *testing.T, progTags string) *l5x.File {
	t.Helper()
	f, err := l5x.Parse([]byte(`<?xml version="1.0"?><RSLogix5000Content><Controller Name="C"><Tags/><Programs><Program Name="Main"><Tags>
` + progTags + `</Tags><Routines/></Program></Programs></Controller></RSLogix5000Content>`))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCodeValueDiffs(t *testing.T) {
	pre := func(tag, v string) writer.CodeValue {
		return writer.CodeValue{Scope: "Main", Tag: tag, Member: "PRE", Value: v, Kind: "TIMER"}
	}
	msg := func(member, v string) writer.CodeValue {
		return writer.CodeValue{Scope: "Main", Tag: "rd", Member: member, Value: v, Kind: "MESSAGE"}
	}
	writtenMsg := []writer.CodeValue{
		msg("MessageType", "CIP Data Table Read"), msg("RemoteElement", "Count"), msg("RequestedLength", "1"),
		msg("ConnectedFlag", "2"), msg("ConnectionPath", "2, 192.0.2.12"), msg("LocalElement", "Count"),
	}
	for _, c := range []struct {
		name string
		want []writer.CodeValue
		have string
		diff string // "" for none, else a substring of the one sentence
	}{
		{"same preset", []writer.CodeValue{pre("d", "2000")}, timerTag("d", "2000"), ""},
		{"zero against zero", []writer.CodeValue{pre("d", "0")}, timerTag("d", "0"), ""},
		{"zero against 2000", []writer.CodeValue{pre("d", "0")}, timerTag("d", "2000"), "d.PRE: 2000 on the controller, 0 in the project."},
		{"tuned from an HMI", []writer.CodeValue{pre("d", "2000")}, timerTag("d", "7000"),
			"d.PRE: 7000 on the controller, 2000 in the project. To keep the controller's value, put PT := T#7S in the source; to restore the project's, download."},
		{"a counter", []writer.CodeValue{{Scope: "Main", Tag: "c", Member: "PRE", Value: "3", Kind: "COUNTER"}},
			strings.ReplaceAll(strings.ReplaceAll(timerTag("c", "5"), "TIMER", "COUNTER"), `"TT"`, `"CU"`), "put PV := 5 in the source"},
		{"an array element", []writer.CodeValue{{Scope: "Main", Tag: "a", Element: "[1]", Member: "PRE", Value: "500", Kind: "TIMER"}},
			`<Tag Name="a" TagType="Base" DataType="TIMER" Dimensions="2" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Array DataType="TIMER" Dimensions="2">
<Element Index="[0]"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Value="500"/></Structure></Element>
<Element Index="[1]"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Value="1500"/></Structure></Element>
</Array>
</Data>
</Tag>
`, "a[1].PRE: 1500 on the controller, 500 in the project. To keep the controller's value, put PT := T#1S500MS in the source"},
		{"no data exported", []writer.CodeValue{pre("d", "2000")}, `<Tag Name="d" TagType="Base" DataType="TIMER"/>` + "\n", "the controller's export carries no value"},
		{"a tag the controller lacks", []writer.CodeValue{pre("new", "2000")}, timerTag("d", "1"), ""},
		{"message as Echo exports it", writtenMsg, messageTag("rd", echoMessage), ""},
		{"message spaced and cased otherwise", writtenMsg, messageTag("rd", strings.NewReplacer(`"2, 192.0.2.12"`, `"2,192.0.2.12"`, `"CIP Data Table Read"`, `"CIP DATA TABLE READ"`, `RemoteElement="Count"`, `RemoteElement="count"`).Replace(echoMessage)), ""},
		{"message remote changed", writtenMsg, messageTag("rd", strings.Replace(echoMessage, `RemoteElement="Count"`, `RemoteElement="Other"`, 1)),
			`rd: RemoteElement is "Other" on the controller, "Count" in the project.`},
		{"message path changed", writtenMsg, messageTag("rd", strings.Replace(echoMessage, `"2, 192.0.2.12"`, `"2, 192.0.2.13"`, 1)), "ConnectionPath"},
		{"message parameter missing", writtenMsg, messageTag("rd", strings.Replace(echoMessage, `LocalElement="Count"`, ``, 1)), "has no LocalElement"},
	} {
		got := codeValueDiffs(c.want, upload(t, c.have))
		switch {
		case c.diff == "" && len(got) != 0:
			t.Errorf("%s: %q, want no difference", c.name, got)
		case c.diff != "" && (len(got) != 1 || !strings.Contains(got[0], c.diff)):
			t.Errorf("%s: %q, want one containing %q", c.name, got, c.diff)
		}
	}
}

// The writer's MESSAGE parameters against each form an Echo controller
// (v38) exported them in, 2026-12-03 (the address made a documentation
// one): a READ, a READ of a structure member, a WRITE of a whole array
// over a channel with a slot. An unchanged project is no difference.
func TestCodeValuesMatchEchoMessageForms(t *testing.T) {
	src := `PROGRAM MainProgram
VAR_EXTERNAL Go : BOOL; Done : BOOL; Count : DINT; Line_Status : LineStatus; END_VAR
VAR rd : READ; wr : WRITE; rd2 : READ; Arr : ARRAY [0..3] OF DINT; END_VAR
LD
  RUNG m1
    Go rd:READ(ID := 'self', VAR_1 := 'Count', RD_1 := Count) ( Done )
  RUNG m2
    Go wr:WRITE(ID := 'selfslot', VAR_1 := 'MainProgram.Arr[1]', SD_1 := Arr) ( Done )
  RUNG m3
    Go rd2:READ(ID := 'self', VAR_1 := 'Line_Status.Mode', RD_1 := Line_Status.Mode) ( Done )
END_LD
END_PROGRAM
`
	slot := 0
	opts := writer.Options{Controller: "C", Libs: []string{"TYPE\n  LineStatus : STRUCT\n    Mode : DINT;\n    Alarm : BOOL;\n  END_STRUCT;\nEND_TYPE\n"},
		Channels: []writer.Channel{{Name: "self", Type: "cip", Host: "192.0.2.12"}, {Name: "selfslot", Type: "cip", Host: "192.0.2.12", Slot: &slot}}}
	code, err := writer.CodeValues("p.ld", src, opts)
	if err != nil || len(code) != 18 {
		t.Fatalf("code values %d, %v; want 18 (6 per MESSAGE)", len(code), err)
	}
	echo := messageTag("rd", `MessageType="CIP Data Table Read" RemoteElement="Count" RequestedLength="1" ConnectedFlag="2" ConnectionPath="2, 192.0.2.12" CommTypeCode="0" LocalIndex="0" LocalElement="Count"`) +
		messageTag("rd2", `MessageType="CIP Data Table Read" RemoteElement="Line_Status.Mode" RequestedLength="1" ConnectedFlag="2" ConnectionPath="2, 192.0.2.12" CommTypeCode="0" LocalIndex="0" LocalElement="Line_Status.Mode"`) +
		messageTag("wr", `MessageType="CIP Data Table Write" RemoteElement="MainProgram.Arr[1]" RequestedLength="4" ConnectedFlag="2" ConnectionPath="2, 192.0.2.12, 1, 0" CommTypeCode="0" LocalIndex="0" LocalElement="Arr[0]"`)
	f, err := l5x.Parse([]byte(`<?xml version="1.0"?><RSLogix5000Content><Controller Name="C"><Tags/><Programs><Program Name="MainProgram"><Tags>
` + echo + `</Tags><Routines/></Program></Programs></Controller></RSLogix5000Content>`))
	if err != nil {
		t.Fatal(err)
	}
	if d := codeValueDiffs(code, f); len(d) != 0 {
		t.Errorf("an unchanged project against Echo's forms: %q", d)
	}
}

func TestIECTime(t *testing.T) {
	for ms, want := range map[int64]string{0: "T#0MS", 7000: "T#7S", 1500: "T#1S500MS", 90000: "T#1M30S", 3600000: "T#1H", 250: "T#250MS"} {
		if got := iecTime(ms); got != want {
			t.Errorf("iecTime(%d) = %s, want %s", ms, got, want)
		}
	}
}

const presetLD = `PROGRAM MainProgram
VAR_EXTERNAL Go : BOOL; Y : BOOL; Y2 : BOOL; X : DINT; END_VAR
VAR
    d  : TON;
    rd : READ;
END_VAR
LD
  RUNG r1
    Go d:TON(PT := T#2S) ( Y )
  RUNG r2
    /Go ( Y2 )
  RUNG r3
    Go rd:READ(ID := 'line2', VAR_1 := 'Count', RD_1 := X) ( Y2 )
END_LD
END_PROGRAM
`

// Both online paths refuse a change to a value the program decides that
// lives in tag data — alone or with a rung change — and take a rung
// change that leaves them alone, MESSAGE tags included.
func TestOnlineEditRefusesACodeValueChange(t *testing.T) {
	tgt := target()
	tgt.Channels = []writer.Channel{{Name: "line2", Type: "cip", Host: "192.0.2.12"}}
	running, diags, err := writer.Write(presetLD, writer.Options{Controller: "DemoLine", Channels: tgt.Channels})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	rungChange := strings.Replace(presetLD, "/Go ( Y2 )", "Go ( Y2 )", 1)
	for _, c := range []struct {
		name, src string
		refuse    string // "" for an edit that goes through
	}{
		{"rung change only", rungChange, ""},
		{"preset only", strings.Replace(presetLD, "T#2S", "T#5S", 1), "d.PRE: 2000 on the controller, 5000 in the project"},
		{"preset and rung", strings.Replace(rungChange, "T#2S", "T#5S", 1), "d.PRE: 2000 on the controller, 5000 in the project"},
		{"message remote", strings.Replace(rungChange, "'Count'", "'Other'", 1), `rd: RemoteElement is "Count" on the controller, "Other" in the project`},
	} {
		check := func(path string, f *fakeAgent, err error) {
			var nd *NeedsDownloadError
			imported := len(f.imports) > 0 || len(f.routineImports) > 0
			if c.refuse == "" {
				if err != nil || !imported {
					t.Errorf("%s, %s: err = %v, imported %v; want the edit to go through", c.name, path, err, imported)
				}
				return
			}
			if !errors.As(err, &nd) || !strings.Contains(err.Error(), c.refuse) {
				t.Errorf("%s, %s: err = %v, want NeedsDownloadError with %q", c.name, path, err, c.refuse)
			}
			if imported {
				t.Errorf("%s, %s: imported despite the refusal", c.name, path)
			}
		}

		f, cl := newFakeAgent(t, running)
		rep, err := Run(context.Background(), c.src, Options{Client: cl, Target: tgt, Mode: Online, Writes: WritesAllowed})
		check("Run online", f, err)
		if c.refuse != "" && (rep == nil || rep.Same || len(rep.CodeDiffs) != 1) {
			t.Errorf("%s, Run online: report %+v, want one code difference and not Same", c.name, rep)
		}

		f, cl = newFakeAgent(t, running)
		s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: tgt}))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Edit(context.Background(), c.src)
		check("session", f, err)
		s.Close(context.Background())
	}
}

// Run in Online mode reads the import's log, as the session does: a
// problem there after the routine went in is in doubt (#1696 fold-in).
func TestOnlineEditReadsTheImportLog(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	f.importLog = map[string][]any{"import": droppedEvents("Spare")}
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	_, err := Run(context.Background(), edited, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	var ou *OutcomeUnknownError
	var le *ImportLogError
	if !errors.As(err, &ou) || !errors.As(err, &le) {
		t.Fatalf("err = %v, want OUTCOME UNKNOWN wrapping an ImportLogError", err)
	}
}

const dlyLD = `PROGRAM MainProgram
VAR_EXTERNAL Go : BOOL; Y : BOOL; Y2 : BOOL; END_VAR
VAR
    d   : TON;
    e   : TON;
    Dly : TIME;
END_VAR
LD
  RUNG r1
    Go d:TON(PT := %s) ( Y )
  RUNG r2
    %s ( Y2 )
  RUNG r3
    Go e:TON(PT := Dly) ( Y )
END_LD
END_PROGRAM
`

func dlySrc(pt, contact string) string {
	return strings.Replace(strings.Replace(dlyLD, "%s", pt, 1), "%s", contact, 1)
}

// withPRE is a generated project with d's PRE as the logic left it: what
// the controller holds after a MOVE ran (the fake agent runs no logic).
func withPRE(t *testing.T, src string, pre string) []byte {
	t.Helper()
	full, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	doc := string(full)
	i := strings.Index(doc, `<Tag Name="d"`)
	j := i + strings.Index(doc[i:], "</Tag>")
	tag := doc[i:j]
	tag = strings.Replace(tag, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+pre+`" X="`, 1)
	return []byte(doc[:i] + tag + doc[j:])
}

// Fable's sequence on #1697: a session edit makes the preset a variable's
// (a MOVE goes online and sets PRE), the next one puts the literal back.
// The session's upload at open still says 2000, but the controller holds
// the variable's value: the session reads it again and refuses.
func TestSessionRereadsAPresetItsOwnEditMoved(t *testing.T) {
	v1, v2 := dlySrc("T#2S", "/Go"), dlySrc("Dly", "/Go")
	running, _, _ := writer.Write(v1, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, running)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if _, err := s.Edit(context.Background(), v2); err != nil {
		t.Fatalf("edit 1 (PT := Dly): %v", err)
	}
	// The MOVE ran: PRE is Dly's value now.
	f.running = withPRE(t, v2, "9000")
	_, err = s.Edit(context.Background(), v1)
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !strings.Contains(err.Error(), "d.PRE: 9000 on the controller, 2000 in the project") {
		t.Fatalf("edit 2 (PT := T#2S again): err = %v, want a refusal naming 9000", err)
	}
	if len(f.imports) != 1 {
		t.Errorf("imports = %d, want only edit 1's", len(f.imports))
	}
}

// A session's upload can be stale the other way: the controller was
// downloaded with the new preset after the session opened. The session
// reads it again before refusing, and the edit goes through.
func TestSessionRereadsBeforeRefusing(t *testing.T) {
	running, _, _ := writer.Write(dlySrc("T#2S", "/Go"), writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, running)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	// A download (from the CLI, say) put T#5S on the controller.
	f.running, _, _ = writer.Write(dlySrc("T#5S", "/Go"), writer.Options{Controller: "DemoLine"})
	if _, err := s.Edit(context.Background(), dlySrc("T#5S", "Go")); err != nil {
		t.Fatalf("err = %v, want the edit to go through on a fresh read", err)
	}
	if len(f.imports) != 1 {
		t.Errorf("imports = %d, want 1", len(f.imports))
	}
}

const blockLD = `FUNCTION_BLOCK Delay
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR t1 : TON; END_VAR
LD
  RUNG r0
    Go t1:TON(PT := %s) ( Q )
END_LD
END_FUNCTION_BLOCK

PROGRAM MainProgram
VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR
VAR dly : Delay; END_VAR
LD
  RUNG r0
    dly:Delay(Go := A, Q => B)
END_LD
END_PROGRAM
`

// A literal preset in a block's body changed: the definition, which no
// online edit changes. Both paths refuse.
func TestOnlineEditRefusesABlockBodyPreset(t *testing.T) {
	running, diags, err := writer.Write(strings.Replace(blockLD, "%s", "T#5S", 1), writer.Options{Controller: "DemoLine"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	edited := strings.Replace(blockLD, "%s", "T#2S", 1)
	want := "Delay's local t1.PRE: 5000 in the controller's definition, 2000 in the project. An Add-On Instruction's definition cannot change online; download."
	f, c := newFakeAgent(t, running)
	_, err = Run(context.Background(), edited, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !strings.Contains(err.Error(), strings.TrimSuffix(want, ".")) || len(f.imports)+len(f.routineImports) > 0 {
		t.Errorf("Run online: err = %v, imports %d", err, len(f.imports))
	}
	f, c = newFakeAgent(t, running)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	_, err = s.Edit(context.Background(), edited)
	if !errors.As(err, &nd) || !strings.Contains(err.Error(), strings.TrimSuffix(want, ".")) || len(f.imports) > 0 {
		t.Errorf("session: err = %v, imports %d", err, len(f.imports))
	}
}
