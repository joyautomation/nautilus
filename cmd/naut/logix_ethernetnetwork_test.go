package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ringSupervisor is a CompactLogix 5370's <EthernetNetwork> as the
// controller of a Device Level Ring's active supervisor exports it: not
// Logix Designer's default.
const ringSupervisor = `<EthernetNetwork SupervisorModeEnabled="true" SupervisorPrecedence="200" BeaconInterval="500" BeaconTimeout="2000" VLANID="0"/>`

// A controller's ring supervisor settings go round: naut logix import
// carries a non-default <EthernetNetwork> into hardware.L5X as the export
// has it, the write gives it back in place of Logix Designer's default,
// and logix diff reads the round trip as the same. A controller at the
// default gets no hardware file for it (it has no I/O modules), and the
// write's default is the same.
func TestLogixEthernetNetworkRoundTrip(t *testing.T) {
	for _, c := range []struct {
		name, network string
		carried       bool
	}{
		{"a ring supervisor", ringSupervisor, true},
		{"the default", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := t.TempDir()
			ld := filepath.Join(src, "Line.ld")
			if err := os.WriteFile(ld, []byte("PROGRAM Line\nVAR A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			up := filepath.Join(src, "up.L5X")
			var code int
			e, _ := captureStderr(t, func() int {
				captureStdout(t, func() int {
					code = runLogixWrite([]string{ld, "-o", up, "--controller", "Mini", "--processor", "1769-L30ER"})
					return code
				})
				return code
			})
			if code != 0 {
				t.Fatalf("write: %d %s", code, e)
			}
			if c.network != "" {
				editFile(t, up, func(s string) string {
					const def = `<EthernetNetwork SupervisorModeEnabled="false" SupervisorPrecedence="0" BeaconInterval="400" BeaconTimeout="1960" VLANID="0"/>`
					if !strings.Contains(s, def) {
						t.Fatalf("the write lacks the default <EthernetNetwork>:\n%s", s)
					}
					return strings.Replace(s, def, c.network, 1)
				})
			}
			proj := importOf(t, up)
			hw, err := os.ReadFile(filepath.Join(proj, "hardware.L5X"))
			if c.carried != (err == nil && strings.Contains(string(hw), c.network)) {
				t.Errorf("hardware.L5X carries the network: want %v: %v\n%s", c.carried, err, hw)
			}
			if out, code := diffAll(t, proj, up); code != 0 {
				t.Errorf("diff exit %d, want 0:\n%s", code, out)
			}
		})
	}
}

// naut logix deploy sends the hardware configuration's ring supervisor
// settings too: the download never resets them to Logix Designer's
// defaults.
func TestLogixDeployCarriesEthernetNetwork(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	raw, err := os.ReadFile(filepath.Join("..", "..", "logix", "writer", "testdata", "local", "1769-L30ER.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	hw := strings.Replace(string(raw), `<EthernetNetwork SupervisorModeEnabled="false" SupervisorPrecedence="0" BeaconInterval="400" BeaconTimeout="1960" VLANID="0"/>`, ringSupervisor, 1)
	dir := writeFiles(t, map[string]string{
		"nautilus.yaml": fillManifest(url, "    processor: 1769-L30ER\n    hardware: hardware.L5X\n"),
		"Fill.ld":       fillLadder,
		"hardware.L5X":  hw,
	})
	if got := deployed(t, f, dir).Controller.EthernetNetworkXML; got != ringSupervisor {
		t.Errorf("deployed <EthernetNetwork> %q, want %q", got, ringSupervisor)
	}
}
