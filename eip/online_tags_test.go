package eip

import (
	"reflect"
	"testing"
)

// #1502: OnlineTags is the companion WithOnlineTag names, whatever its
// spelling, and none without one.
func TestOnlineTags(t *testing.T) {
	d, err := New("127.0.0.1", testManifest(), WithOnlineTag("PlcUp"))
	if err != nil {
		t.Fatal(err)
	}
	if got := d.OnlineTags(); !reflect.DeepEqual(got, []string{"PlcUp"}) {
		t.Errorf("OnlineTags() = %v, want [PlcUp]", got)
	}
	d, err = New("127.0.0.1", testManifest())
	if err != nil {
		t.Fatal(err)
	}
	if got := d.OnlineTags(); got != nil {
		t.Errorf("OnlineTags() = %v without a companion, want none", got)
	}
}
