package l5x

import (
	"slices"
	"testing"
)

func TestOnlineEdits(t *testing.T) {
	doc := func(prog, body string) string {
		return `<RSLogix5000Content><Controller Name="Line1"><Programs><Program Name="Main"` + prog + `><Routines>` + body + `</Routines></Program></Programs></Controller></RSLogix5000Content>`
	}
	const plain = `<Routine Name="Fill" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text>NOP();</Text></Rung></RLLContent></Routine>`
	for name, c := range map[string]struct {
		src  string
		want []string
	}{
		"none":              {doc(` TestEdits="false"`, plain), nil},
		"accepted rungs":    {doc(` TestEdits="true"`, `<Routine Name="Fill" Type="RLL"><RLLContent><Rung Number="0" Type="N"/><Rung Number="1" Type="IR"/><Rung Number="2" Type="rR"/></RLLContent></Routine>`), []string{"routine Main/Fill has rung 1 in an edit zone (IR)"}},
		"text or a diagram": {doc("", plain+`<Routine Name="Calc" Type="ST"><STContent OnlineEditType="Original"/><STContent OnlineEditType="TestEdits"/></Routine>`), []string{"routine Main/Calc has an online edit in it"}},
		"only being tested": {doc(` TestEdits="true"`, plain), []string{"program Main is testing edits"}},
	} {
		got, err := OnlineEdits([]byte("\xef\xbb\xbf" + c.src))
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; want %q", name, got, err, c.want)
		}
	}
	if _, err := OnlineEdits([]byte("<a><b></a>")); err == nil {
		t.Error("broken XML has no edits")
	}
}
