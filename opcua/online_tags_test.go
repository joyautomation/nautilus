package opcua

import (
	"reflect"
	"testing"
)

// #1502: OnlineTags is the one companion, named or defaulted.
func TestOnlineTags(t *testing.T) {
	d, err := New("opc.tcp://127.0.0.1:4840", Manifest{}, fastOpts(WithOnlineTag("UaUp"))...)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.OnlineTags(); !reflect.DeepEqual(got, []string{"UaUp"}) {
		t.Errorf("OnlineTags() = %v, want [UaUp]", got)
	}
	d, err = New("opc.tcp://127.0.0.1:4840", Manifest{}, fastOpts()...)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.OnlineTags(); !reflect.DeepEqual(got, []string{d.OnlineTagName()}) || got[0] == "" {
		t.Errorf("OnlineTags() = %v, want the default companion %q", got, d.OnlineTagName())
	}
}
