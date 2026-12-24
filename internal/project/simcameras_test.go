//go:build !js

package project

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/server"
)

// Of a camera that is off three things are kept, and only of a row whose id
// can be in a path.
func TestSimCameras(t *testing.T) {
	proj, err := simLoad(t, map[string]string{"p.st": simProgram, "nautilus.yaml": "tasks: [{program: p.st}]\n" + simTags + `
sparkplug: {broker: "tcp://SECRET:1", group-id: SECRET, edge-node: SECRET}
cameras:
  - {id: dock, label: "The dock", asset: A1, kind: onvif, url: "http://SECRET/x", snapshot-url: "http://SECRET/y", credentials: true, profile: SECRET}
  - {id: gate, asset: A2, kind: no-such-kind}
  - {id: dock, label: twice, asset: A1, kind: virtual}
  - {id: "../x", label: a path, asset: A1, kind: virtual}
  - {id: "http://u:SECRET@h", asset: A1, kind: virtual}
  - {label: no id, asset: A1, kind: virtual}
  - {id: noasset, kind: virtual}
`})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprint([]server.CameraOff{{ID: "dock", Label: "The dock", Asset: "A1"}, {ID: "gate", Asset: "A2"}})
	if got := fmt.Sprint(proj.SimCameras()); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if len(proj.Cameras) > 0 {
		t.Errorf("the project still has cameras: %v", proj.Cameras)
	}
	rows := proj.DriverStatus(nil, nil)()
	if len(rows) != 1 || rows[0].Kind != "sparkplug" || rows[0].State != "offline" || rows[0].Message != SimSwitchedOff {
		t.Errorf("rows: %+v", rows)
	}
	if got := fmt.Sprintf("%+v %+v", rows, proj.SimReplaced); strings.Contains(got, "SECRET") {
		t.Errorf("a value of what is off is kept: %s", got)
	}

	// Neither is there for a project that has none.
	bare, err := simLoad(t, map[string]string{"p.st": simProgram, "nautilus.yaml": "tasks: [{program: p.st}]\n" + simTags})
	if err != nil {
		t.Fatal(err)
	}
	if bare.SimCameras() != nil || bare.DriverStatus(nil, nil) != nil {
		t.Error("something is off that the project does not have")
	}
}
