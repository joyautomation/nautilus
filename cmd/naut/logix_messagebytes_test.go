package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Two unsent messages, with invented addresses and paths: a CIP Generic one
// (no READ/WRITE form) whose text has every character XML escapes, and a
// CIP Data Table Read no MSG sends. Their parameters are as Logix Designer
// writes them, attribute order and spelling included.
const unsentMessages = `<Tag Name="GenMsg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">
<Data Format="Message">
<MessageParameters MessageType="CIP Generic" RequestedLength="12" ConnectedFlag="2" ConnectionPath="1, 0" CommTypeCode="0" ServiceCode="16#004b" ObjectType="16#0342" TargetObject="0" AttributeNumber="16#0000" LocalIndex="0" LocalElement="Buf[0]"
 DestinationTag="Buf[100]" LargePacketUsage="false" Note="a &amp; b &quot;q&quot; &lt;x&gt;" Nel="a&#x85;b&#x80;c&#x9F;d&#x2028;e"/>
</Data>
</Tag>
<Tag Name="RdMsg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">
<Data Format="Message">
<MessageParameters MessageType="CIP Data Table Read" RemoteElement="Remote[1]" RequestedLength="4" ConnectedFlag="1" ConnectionPath="2, 192.0.2.40" CommTypeCode="0" LocalIndex="0" LocalElement="Buf[0]" CacheConnections="true"/>
</Data>
</Tag>
`

// An unsent MESSAGE keeps its MessageParameters attribute for attribute, in order: import
// carries it in the tag file's logix: message:, the write gives it back, and
// logix diff finds the project SAME as the upload.
func TestLogixUnsentMessageBytesRoundTrip(t *testing.T) {
	_, up := pragmaProject(t)
	raw, _ := os.ReadFile(up)
	doc := strings.Replace(string(raw), "<Tags>\n", "<Tags>\n"+unsentMessages, 1)
	if doc == string(raw) {
		t.Fatal("the fixture has no <Tags> line")
	}
	if err := os.WriteFile(up, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	tagfile, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	for _, want := range []string{
		`name: GenMsg`, `Note=\"a &amp; b &quot;q&quot; &lt;x&gt;\"`, "Nel=\\\"a\\x85b\\x80c\\x9fd\u2028e\\\"/>", `ServiceCode=\"16#004b\"`, `name: RdMsg`, `CacheConnections=\"true\"/>`,
	} {
		if !strings.Contains(string(tagfile), want) {
			t.Errorf("the tag file lacks %s:\n%s", want, tagfile)
		}
	}
	stdout, _, code := diffRun(t, proj, up)
	if code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, stdout)
	}
	progs, _ := filepath.Glob(filepath.Join(proj, "*.ld"))
	if len(progs) == 0 {
		t.Fatalf("the import wrote no ladder program in %s", proj)
	}
	out := filepath.Join(t.TempDir(), "back.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{progs[0], "-o", out})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write: %d %s", c, e)
	}
	back, _ := os.ReadFile(out)
	f, err := l5x.Parse(back)
	if err != nil {
		t.Fatal(err)
	}
	orig, _ := l5x.Parse([]byte(doc))
	want := map[string]*l5x.Tag{}
	for _, tg := range orig.Controller.Tags {
		want[tg.Name] = tg
	}
	for _, name := range []string{"GenMsg", "RdMsg"} {
		var got *l5x.Tag
		for _, tg := range f.Controller.Tags {
			if tg.Name == name {
				got = tg
			}
		}
		if got == nil {
			t.Errorf("%s is not written back", name)
			continue
		}
		g, w := got.Message, want[name].Message
		if len(g) != len(w) {
			t.Errorf("%s: %d attributes written, %d uploaded", name, len(g), len(w))
			continue
		}
		for i := range w {
			if g[i] != w[i] {
				t.Errorf("%s attribute %d: wrote %v, uploaded %v", name, i, g[i], w[i])
			}
		}
	}
}
