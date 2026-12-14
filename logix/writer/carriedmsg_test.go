package writer

import (
	"strings"
	"testing"
)

// A carried message: invented address and path.
const carriedGeneric = `<MessageParameters MessageType="CIP Generic" RequestedLength="12" ConnectedFlag="2" ConnectionPath="1, 0" ServiceCode="16#004b" LocalElement="Buf[0]" Note="a &amp; b &quot;q&quot; &lt;x&gt;" LargePacketUsage="false"/>`

const carriedProg = "PROGRAM Main\nVAR_EXTERNAL Y : BOOL; END_VAR\nLD\n  RUNG r0\n    ( Y )\nEND_LD\nEND_PROGRAM\n"

func carriedOpts(msg string) Options {
	return Options{AllTags: true, LogixAttrs: map[string]TagAttrs{"GenMsg": {Message: msg}}}
}

func diagText(diags []Diag) string {
	var s []string
	for _, d := range diags {
		s = append(s, d.Rule+": "+d.Message)
	}
	return strings.Join(s, "\n")
}

// An unsent MESSAGE the tag file carries is written with its parameters
// exactly as carried.
func TestCarriedMessageWrittenByteForByte(t *testing.T) {
	out, diags, err := Write(carriedProg, carriedOpts(carriedGeneric))
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	want := `<Tag Name="GenMsg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">
<Data Format="Message">
` + carriedGeneric + `
</Data>
</Tag>`
	if !strings.Contains(string(out), want) {
		t.Errorf("missing\n%s\nin\n%s", want, out)
	}
}

// Without all-tags a tag no program names is not written, as for every tag.
func TestCarriedMessageNeedsAllTags(t *testing.T) {
	o := carriedOpts(carriedGeneric)
	o.AllTags = false
	out, _, err := Write(carriedProg, o)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "GenMsg") {
		t.Errorf("written without all-tags:\n%s", out)
	}
}

// A message the writer cannot spell back exactly is refused by tag name,
// and nothing of it is written.
func TestCarriedMessageRefusedWhenNotExact(t *testing.T) {
	for name, msg := range map[string]string{
		"two spaces":     `<MessageParameters A="1"  B="2"/>`,
		"an apostrophe":  `<MessageParameters A="it&apos;s"/>`,
		"not an element": `MessageType=CIP`,
		"children":       `<MessageParameters A="1"><X/></MessageParameters>`,
	} {
		out, diags, err := Write(carriedProg, carriedOpts(msg))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		txt := diagText(diags)
		if !strings.Contains(txt, ruleMessage) || !strings.Contains(txt, "GenMsg") || !strings.Contains(txt, "cannot be written back exactly") {
			t.Errorf("%s: diags %q", name, txt)
		}
		if strings.Contains(string(out), `Name="GenMsg"`) {
			t.Errorf("%s: written anyway", name)
		}
	}
}

// A program that declares a carried message is refused: the message is
// written as carried, so no block or call may share its name.
func TestCarriedMessageNamedByProgramRefused(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Y : BOOL; GenMsg : BOOL; END_VAR\nLD\n  RUNG r0\n    GenMsg ( Y )\nEND_LD\nEND_PROGRAM\n"
	_, diags, err := Write(src, carriedOpts(carriedGeneric))
	if err != nil {
		t.Fatal(err)
	}
	if txt := diagText(diags); !strings.Contains(txt, "GenMsg") || !strings.Contains(txt, "the program declares it too") {
		t.Errorf("diags %q", txt)
	}
	// Named without a declaration, the program is refused as for any tag it
	// cannot type.
	src = "PROGRAM Main\nVAR_EXTERNAL Y : BOOL; END_VAR\nLD\n  RUNG r0\n    GenMsg ( Y )\nEND_LD\nEND_PROGRAM\n"
	_, diags, err = Write(src, carriedOpts(carriedGeneric))
	if err != nil {
		t.Fatal(err)
	}
	if txt := diagText(diags); !strings.Contains(txt, "GenMsg") || !strings.Contains(txt, "may not name it") {
		t.Errorf("diags %q", txt)
	}
}

// The same in structured text.
func TestCarriedMessageNamedByStProgramRefused(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Y : BOOL; END_VAR\nY := GenMsg;\nEND_PROGRAM\n"
	out, diags, err := WriteST(src, carriedOpts(carriedGeneric))
	if err != nil {
		t.Fatal(err)
	}
	if txt := diagText(diags); !strings.Contains(txt, "may not name it") {
		t.Errorf("diags %q\n%s", txt, out)
	}
}
