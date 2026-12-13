package writer

import (
	"os"
	"strings"
	"testing"
)

// A hardware configuration's own <EthernetNetwork> (a ring supervisor's
// settings) is written as the file has it, in the place of Logix
// Designer's default and only once; a configuration without one, or no
// configuration, gets the default; a 5580 gets none.
func TestHardwareEthernetNetworkIsCarried(t *testing.T) {
	const ring = `<EthernetNetwork SupervisorModeEnabled="true" SupervisorPrecedence="200" BeaconInterval="500" BeaconTimeout="2000" VLANID="0"/>`
	raw, err := os.ReadFile("testdata/local/1769-L30ER.L5X")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), ethernetNetwork) {
		t.Fatal("the L30ER export lacks the default <EthernetNetwork>")
	}
	// The element over two lines, in a file with CRLF line ends: written
	// with LF, as XML reads it.
	lf := strings.ReplaceAll(string(raw), "\r\n", "\n")
	ringML := strings.Replace(ring, `" `, "\"\n ", 1)
	src := "PROGRAM P\nVAR A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"
	write := func(hwRaw string) string {
		t.Helper()
		o := Options{ProcessorType: "1769-L30ER", MajorRev: "38"}
		if hwRaw != "" {
			hw, err := ParseHardware("hardware.L5X", []byte(hwRaw))
			if err != nil {
				t.Fatal(err)
			}
			o.Hardware = hw
		}
		doc, diags, err := Write(src, o)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%v %v", err, diags)
		}
		return string(doc)
	}
	for name, c := range map[string]struct{ hw, want string }{
		"a ring supervisor":           {strings.Replace(string(raw), ethernetNetwork, ring, 1), ring},
		"a ring supervisor, CRLF":     {strings.ReplaceAll(strings.Replace(lf, ethernetNetwork, ringML, 1), "\n", "\r\n"), ringML},
		"a configuration without one": {strings.Replace(string(raw), ethernetNetwork, "", 1), ethernetNetwork},
		"no configuration":            {"", ethernetNetwork},
	} {
		doc := write(c.hw)
		if !strings.Contains(doc, "</EthernetPorts>\n"+c.want+"\n</Controller>") || strings.Count(doc, "<EthernetNetwork") != 1 {
			t.Errorf("%s: the controller ends\n%s", name, doc[strings.LastIndex(doc, "<EthernetPorts>"):])
		}
	}
	if d := DefaultEthernetNetwork("1769-L30ER", "38"); d != ethernetNetwork {
		t.Errorf("an L30ER's default: %q", d)
	}
	if d := DefaultEthernetNetwork("1756-L85E", ""); d != "" {
		t.Errorf("an L85E's default: %q", d)
	}
}

// Any family's carried <EthernetNetwork> is written, the hardware
// configuration being the controller's own; a family whose exports have
// none (a ControlLogix 5580) gets none when nothing is carried, with a
// configuration or without.
func TestEthernetNetworkOnOtherFamilies(t *testing.T) {
	const ring = `<EthernetNetwork SupervisorModeEnabled="true" SupervisorPrecedence="200" BeaconInterval="500" BeaconTimeout="2000" VLANID="0"/>`
	raw, err := os.ReadFile("testdata/local/1756-L85E.L5X")
	if err != nil {
		t.Fatal(err)
	}
	src := "PROGRAM P\nVAR A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"
	for name, c := range map[string]struct {
		hw   string
		want string // "" for no element
	}{
		"no configuration":            {"", ""},
		"a configuration without one": {string(raw), ""},
		"a configuration with one":    {strings.Replace(string(raw), "</EthernetPorts>", "</EthernetPorts>\n"+ring, 1), ring},
	} {
		o := Options{ProcessorType: "1756-L85E", MajorRev: "38"}
		if c.hw != "" {
			hw, err := ParseHardware("hardware.L5X", []byte(c.hw))
			if err != nil {
				t.Fatal(err)
			}
			o.Hardware = hw
		}
		doc, diags, err := Write(src, o)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", name, err, diags)
		}
		got := string(doc)
		if c.want == "" && strings.Contains(got, "<EthernetNetwork") || c.want != "" && !strings.Contains(got, "</EthernetPorts>\n"+c.want+"\n</Controller>") {
			t.Errorf("%s: the controller ends\n%s", name, got[strings.LastIndex(got, "<EthernetPorts>"):])
		}
	}
}
