package project

import (
	"os"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/opcua"
)

// #1568: a driver's tag-classes: are handed to it in sorted class order, so
// a tag two classes' patterns match lands in the same class every start (a
// later assignment overrides an earlier one). Ranging the map directly
// gave a random class per start.
func TestTagClassesReachADriverInSortedOrder(t *testing.T) {
	src, err := os.ReadFile("project_full.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "range d.TagClasses") {
		t.Error("project_full.go ranges the tag-classes map directly: use sortedClassNames, so the order is the same every start")
	}
}

// #1568: the OPC UA client's status row pluralises "scan class" right.
func TestOPCUAClientStatusSaysScanClasses(t *testing.T) {
	s := opcuaClientStatus(opcua.Health{State: "connected", Tags: 3, Classes: 2})
	if !strings.HasSuffix(s.Message, "in 2 scan classes") {
		t.Errorf("message = %q", s.Message)
	}
	s = opcuaClientStatus(opcua.Health{State: "connected", Tags: 1, Classes: 1})
	if !strings.HasSuffix(s.Message, "1 tag in 1 scan class") {
		t.Errorf("message = %q", s.Message)
	}
}
