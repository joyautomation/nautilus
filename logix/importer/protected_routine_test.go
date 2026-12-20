package importer

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// A source-protected routine is <EncodedData> in its program's <Routines>
// (assumed to read like a protected Add-On Instruction's: no export of one
// has been seen). Nothing but Logix reads it, so the import carries none of
// it, says so, and takes nothing it may name for unused or for the writer's.

// withProtected puts a source-protected routine in program Main.
func withProtected(doc []byte) []byte {
	return []byte(strings.Replace(string(doc), "</Routines>", encRoutine+"\n</Routines>", 1))
}

func TestProtectedRoutineIsCountedAndSaid(t *testing.T) {
	doc := miniL5X([]string{"a:BOOL", "x:BOOL"}, "XIC(a)OTE(x);")
	plain := mustImport(t, doc)
	if plain.ProtectedRoutines != 0 || strings.Contains(string(plain.Files["nautilus.yaml"]), "protected:") {
		t.Fatalf("an export with none says something: %d, %s", plain.ProtectedRoutines, plain.Files["nautilus.yaml"])
	}
	p := mustImport(t, withProtected(doc))
	if p.ProtectedRoutines != 1 || p.Routines != 1 {
		t.Errorf("1 routine read + 1 protected, got %d + %d", p.Routines, p.ProtectedRoutines)
	}
	var said bool
	for _, n := range p.Notes {
		if n.Reason == "protected" && n.Owner == "Main/Hid" && strings.Contains(n.Text, "not carried") && strings.Contains(n.Text, "keeps it as the controller has it") {
			said = true
		}
	}
	if !said {
		t.Errorf("no note names Main/Hid: %v", p.Notes)
	}
	// the program has two routines now: its tags are the project's, as in
	// any program of several, and the manifest names the one with no file
	yml := string(p.Files["nautilus.yaml"])
	if !strings.Contains(yml, "protected: [Hid]") || !strings.Contains(yml, "Main_MainRoutine.ld") {
		t.Errorf("the manifest:\n%s", yml)
	}
}

// A protected main routine is in the manifest as main and as protected.
func TestProtectedMainRoutineIsRecorded(t *testing.T) {
	doc := strings.Replace(string(miniL5X([]string{"a:BOOL", "x:BOOL"}, "XIC(a)OTE(x);")), `MainRoutineName="MainRoutine"`, `MainRoutineName="Hid"`, 1)
	p := mustImport(t, withProtected([]byte(doc)))
	yml := string(p.Files["nautilus.yaml"])
	if !strings.Contains(yml, "main: Hid") || !strings.Contains(yml, "protected: [Hid]") {
		t.Errorf("the manifest:\n%s", yml)
	}
}

// What the readable ladder says of a timer is not all there is: a protected
// routine may run it, so a write to its PRE is refused, as it is where a TON
// does run it (the call takes PT from its own every scan).
func TestProtectedRoutineMayRunATimer(t *testing.T) {
	rungs := []string{"XIC(a)MOVE(5000,t.PRE);"}
	plain := string(mustImport(t, miniL5X(boxTags, rungs...)).Files["Main.ld"])
	if !strings.Contains(plain, "t.PRE := 5000") && !strings.Contains(plain, "5000") || strings.Contains(plain, "@logix verbatim") {
		t.Fatalf("with no protected routine the write is carried:\n%s", plain)
	}
	p := mustImport(t, withProtected(miniL5X(boxTags, rungs...)))
	if s := fmt.Sprint(p.Notes); !strings.Contains(s, "written while a TON/TOF runs t") {
		t.Errorf("the write to t.PRE is carried beside a routine that may run t: %s", s)
	}
}

// One MESSAGE tag sent by a readable MSG may be sent by a protected routine
// too: a READ or WRITE instance has one call.
func TestProtectedRoutineMaySendAMessage(t *testing.T) {
	tags := []string{"go:BOOL", "Line2:LineStatus"}
	msgs := []string{"M|CIP Data Table Read|R|Line2|2, 192.0.2.1|"}
	if s := fmt.Sprint(mustImport(t, msgL5X(tags, msgs, "XIC(go)MSG(M);")).Notes); strings.Contains(s, "source-protected") {
		t.Fatalf("with none: %s", s)
	}
	p := mustImport(t, withProtected(msgL5X(tags, msgs, "XIC(go)MSG(M);")))
	if s := fmt.Sprint(p.Notes); !strings.Contains(s, "M may also be sent by a source-protected routine") {
		t.Errorf("notes: %s", s)
	}
}

// A timer's preset no readable rung runs is said lost with the hedge: a
// protected routine may run it, and then it is carried there.
func TestProtectedRoutineHedgesALostPreset(t *testing.T) {
	tags := []string{"a:BOOL", "idle:TIMER=100"}
	say := func(doc []byte) string {
		for _, n := range mustImport(t, doc).Notes {
			if n.Reason == "init" && strings.Contains(n.Text, "idle") {
				return n.Text
			}
		}
		return ""
	}
	if s := say(miniL5X(tags, "XIC(idle.DN)OTE(a);")); !strings.Contains(s, "no TON, TOF or CTU runs it") || strings.Contains(s, "protected") {
		t.Fatalf("with none: %q", s)
	}
	if s := say(withProtected(miniL5X(tags, "XIC(idle.DN)OTE(a);"))); !strings.Contains(s, "no readable TON, TOF or CTU runs it, but a source-protected routine may") || strings.Contains(s, "so a write gives the controller 0") || !strings.Contains(s, "a write onto an upload keeps the tag as the controller has it") {
		t.Errorf("with one: %q", s)
	}
	// the program's own timer: its own program's protected routine may run it
	own := func(doc []byte) []byte {
		d := string(doc)
		el := regexp.MustCompile(`(?s)<Tag Name="idle".*?</Tag>\n`).FindString(d)
		d = strings.Replace(d, el, "", 1)
		return []byte(strings.Replace(d, "<Tags/>\n<Routines>", "<Tags>"+el+"</Tags>\n<Routines>", 1))
	}
	two := `<Routine Name="Other" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(a)OTE(a);]]></Text></Rung></RLLContent></Routine>` + "\n"
	plain := func(extra string) []byte {
		return []byte(strings.Replace(string(own(miniL5X(tags, "XIC(idle.DN)OTE(a);"))), "</Routines>", extra+"</Routines>", 1))
	}
	if s := say(plain(two)); !strings.Contains(s, "no TON, TOF or CTU runs it") || strings.Contains(s, "protected") {
		t.Fatalf("its own, a second readable routine: %q", s)
	}
	if s := say(plain(encRoutine)); !strings.Contains(s, "no readable TON, TOF or CTU runs it, but a source-protected routine may") {
		t.Errorf("its own, a protected routine: %q", s)
	}
}

// Protected code the parser does not take as a routine is still counted and
// said: a <Routine> that holds its code as <EncodedData> is a protected
// routine (no file, no empty routine), and one with no name is counted and
// noted but not listed in the manifest.
func TestProtectedCodeInOtherShapesIsNeverSilent(t *testing.T) {
	doc := miniL5X([]string{"a:BOOL", "x:BOOL"}, "XIC(a)OTE(x);")
	for name, el := range map[string]string{
		"inside a routine":  `<Routine Name="Hid" Type="ST"><EncodedData EncodedType="Routine" EncryptionConfig="1">QUJDRA==</EncodedData></Routine>`,
		"no name":           `<EncodedData EncodedType="Routine" Type="RLL" EncryptionConfig="1">QUJDRA==</EncodedData>`,
		"below the program": `<EncodedData EncodedType="Routine" Name="Hid" EncryptionConfig="1">QUJDRA==</EncodedData>`,
	} {
		d := strings.Replace(string(doc), "</Routines>", el+"\n</Routines>", 1)
		if name == "below the program" {
			d = strings.Replace(string(doc), "</Routines>", "</Routines>\n"+el, 1)
		}
		p := mustImport(t, []byte(d))
		if p.ProtectedRoutines != 1 || p.Routines != 1 {
			t.Errorf("%s: %d read + %d protected, want 1 + 1", name, p.Routines, p.ProtectedRoutines)
		}
		yml := string(p.Files["nautilus.yaml"])
		if name == "no name" == strings.Contains(yml, "protected:") {
			t.Errorf("%s: the manifest:\n%s", name, yml)
		}
		if strings.Contains(yml, `""`) {
			t.Errorf("%s: an empty name in the manifest:\n%s", name, yml)
		}
		for f := range p.Files {
			if strings.Contains(f, "Hid") {
				t.Errorf("%s: a file %s for a protected routine", name, f)
			}
		}
	}
}

// The note on a lost value says only what holds for a timer array's element
// and a counter's count too: a write onto an upload keeps the tag.
func TestProtectedRoutineLostValueNoteClaimsOnlyTheKeptTag(t *testing.T) {
	for name, tag := range map[string]string{"a timer array's element": "idle:TIMER[4]=800", "a counter's count": "idle:COUNTER=0"} {
		use := "XIC(idle.DN)OTE(a);"
		if strings.Contains(tag, "[") {
			use = "XIC(idle[0].DN)OTE(a);"
		}
		doc := string(miniL5X([]string{"a:BOOL", tag}, use))
		if strings.Contains(tag, "[") {
			doc = regexp.MustCompile(`(?s)<Data Format="Decorated">.*?</Data>`).ReplaceAllString(doc, `<Data Format="Decorated"><Array DataType="TIMER" Dimensions="4"><Element Index="[0]"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="800"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/></Structure></Element></Array></Data>`)
		}
		if strings.Contains(tag, "COUNTER") {
			doc = strings.Replace(doc, `Name="ACC" DataType="DINT" Radix="Decimal" Value="0"`, `Name="ACC" DataType="DINT" Radix="Decimal" Value="7"`, 1)
		}
		var text string
		for _, n := range mustImport(t, withProtected([]byte(doc))).Notes {
			if n.Reason == "init" && strings.Contains(n.Text, "idle") {
				text = n.Text
			}
		}
		if !strings.Contains(text, "a write onto an upload keeps the tag as the controller has it") || strings.Contains(text, "tags file") || strings.Contains(text, "gives the controller 0") {
			t.Errorf("%s: %q", name, text)
		}
	}
}
