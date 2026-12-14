package l5x

import (
	"encoding/xml"
	"strings"
	"testing"
)

func attrs(kv ...string) []xml.Attr {
	var a []xml.Attr
	for i := 0; i < len(kv); i += 2 {
		a = append(a, xml.Attr{Name: xml.Name{Local: kv[i]}, Value: kv[i+1]})
	}
	return a
}

// Canonical text reads back as the attributes it was made from, in order,
// with & " < > and the whitespace characters spelled as Logix spells them.
func TestMessageParametersRoundTrip(t *testing.T) {
	in := attrs("MessageType", "CIP Generic", "Note", `a & b "q" <x> 'y'`+"\t\n\r", "Path", "1, 0", "Empty", "")
	text, err := MessageParametersXML(in)
	if err != nil {
		t.Fatal(err)
	}
	const want = `<MessageParameters MessageType="CIP Generic" Note="a &amp; b &quot;q&quot; &lt;x&gt; 'y'&#x9;&#xA;&#xD;" Path="1, 0" Empty=""/>`
	if text != want {
		t.Fatalf("spelled\n%s\nwant\n%s", text, want)
	}
	got, err := ParseMessageParameters(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(in) {
		t.Fatalf("%d attributes, want %d", len(got), len(in))
	}
	for i := range in {
		if got[i] != in[i] {
			t.Errorf("attribute %d: %v, want %v", i, got[i], in[i])
		}
	}
}

// Text that is not byte for byte what the import writes is refused: a
// write-back never normalises a message.
func TestMessageParametersRefusesWhatItCannotSpellBack(t *testing.T) {
	for name, text := range map[string]string{
		"two spaces":         `<MessageParameters A="1"  B="2"/>`,
		"newline between":    "<MessageParameters A=\"1\"\n B=\"2\"/>",
		"a space before />":  `<MessageParameters A="1" />`,
		"an open/close pair": `<MessageParameters A="1"></MessageParameters>`,
		"an apostrophe ref":  `<MessageParameters A="it&apos;s"/>`,
		"a decimal ref":      `<MessageParameters A="&#38;"/>`,
		"single quotes":      `<MessageParameters A='1'/>`,
		"a raw >":            `<MessageParameters A="a>b"/>`,
		"a namespace":        `<MessageParameters xmlns:x="u" x:A="1"/>`,
		"a repeated name":    `<MessageParameters A="1" A="2"/>`,
		"another element":    `<Other A="1"/>`,
		"text after":         `<MessageParameters A="1"/> `,
		"children":           `<MessageParameters A="1"><X/></MessageParameters>`,
		"not XML":            `MessageType=CIP`,
		"no attributes":      `<MessageParameters/>`,
	} {
		if _, err := ParseMessageParameters(text); err == nil {
			t.Errorf("%s: %q was accepted", name, text)
		}
	}
	for name, a := range map[string][]xml.Attr{
		"a control character": attrs("A", "x\x01y"),
		"bytes not UTF-8":     attrs("A", "x\xffy"),
		"a repeated name":     attrs("A", "1", "A", "2"),
		"a namespaced name":   {{Name: xml.Name{Space: "u", Local: "A"}, Value: "1"}},
	} {
		if text, err := MessageParametersXML(a); err == nil {
			t.Errorf("%s: spelled as %q", name, text)
		}
	}
	if _, err := ParseMessageParameters(`<MessageParameters A="1"  B="2"/>`); err == nil || !strings.Contains(err.Error(), "not spelled the way") {
		t.Errorf("the refusal does not say why: %v", err)
	}
}
