package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// A timer called Retain is Retain_ in the project: its preset is compared
// with the controller's Retain, so a change of it is refused online and not
// passed over as a tag the controller does not have.
func TestAPresetOfATagNamedLikeAKeywordIsCompared(t *testing.T) {
	src := strings.NewReplacer("    d  : TON;", "    Retain_ : TON;", "d:TON", "Retain_:TON").Replace(presetLD)
	tgt := target()
	tgt.Channels = []writer.Channel{{Name: "line2", Type: "cip", Host: "192.0.2.12"}}
	running, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Channels: tgt.Channels})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, cl := newFakeAgent(t, running)
	_, err = Run(context.Background(), strings.Replace(src, "T#2S", "T#5S", 1), Options{Client: cl, Target: tgt, Mode: Online, Writes: WritesAllowed})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !strings.Contains(err.Error(), "Retain.PRE: 2000 on the controller, 5000 in the project") {
		t.Errorf("err = %v, want the preset named", err)
	}
	if len(f.imports)+len(f.routineImports) > 0 {
		t.Error("imported despite the refusal")
	}
}

// Which keywords Logix takes as a name is not measured on a controller. One
// it does not take fails as the project is built, before the controller is
// touched, and the person reads which name it was.
func TestANameLogixDoesNotTakeFailsTheBuildByName(t *testing.T) {
	src := strings.Replace(demoSource(t), "END_VAR", "END_VAR\nVAR\n  Retain_ : BOOL;\nEND_VAR", 1)
	f, c := newFakeAgent(t, []byte(`<?xml version="1.0"?><RSLogix5000Content><Controller Name="DemoLine"><Programs/></Controller></RSLogix5000Content>`))
	f.importLog = map[string][]any{"full": logEvents(`<ImportLog>`,
		`<Exception Severity='Error' Mnemonic='XMLSrv_E_SOMETHING'>`, `<Text>`, `<![CDATA[Tag 'Retain' could not be created.]]>`, `</Text>`, `</Exception>`,
		`<Summary Warnings="0" Errors="1"/>`, `</ImportLog>`)}
	_, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"})
	if err == nil || !strings.Contains(err.Error(), "Tag 'Retain' could not be created.") {
		t.Errorf("err = %v, want Logix's reason with the tag's name", err)
	}
	if n := called(f, "/download"); n != 0 {
		t.Errorf("%d downloads after a build that failed", n)
	}
}
