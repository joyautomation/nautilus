package writer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// target.logix.controller-attributes: each key, as given, over the
// processor family's default, in Logix Designer's order (after
// ReportMinorOverflow: EtherNetIPMode, AutoDiagsEnabled, WebServerEnabled,
// DataExchangeId); an absent key is the family's default.
func TestControllerAttributes(t *testing.T) {
	src := "PROGRAM P\nVAR A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"
	const id = "{0A1B2C3D-1111-4222-8333-444455556666}"
	for _, c := range []struct {
		name, processor string
		attrs           map[string]string
		want            map[string]string // "" for an attribute that must be absent
		order           string
	}{
		{"an L85E at its defaults", "1756-L85E", nil,
			map[string]string{"AutoDiagsEnabled": "true", "WebServerEnabled": "false", "InhibitAutomaticFirmwareUpdate": "0", "DataExchangeId": ""},
			`ReportMinorOverflow="false" AutoDiagsEnabled="true" WebServerEnabled="false">`},
		{"an L85E as uploaded", "1756-L85E",
			map[string]string{"AutoDiagsEnabled": "false", "WebServerEnabled": "true", "InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": id},
			map[string]string{"AutoDiagsEnabled": "false", "WebServerEnabled": "true", "InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": id},
			`ReportMinorOverflow="false" AutoDiagsEnabled="false" WebServerEnabled="true" DataExchangeId="` + id + `">`},
		{"an L16ER at its defaults", "1769-L16ER-BB1B", nil,
			map[string]string{"AutoDiagsEnabled": "", "WebServerEnabled": "", "InhibitAutomaticFirmwareUpdate": "0", "DataExchangeId": ""},
			`ReportMinorOverflow="false">`},
		{"an L16ER as uploaded", "1769-L16ER-BB1B",
			map[string]string{"InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": id},
			map[string]string{"AutoDiagsEnabled": "", "WebServerEnabled": "", "InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": id},
			`ReportMinorOverflow="false" DataExchangeId="` + id + `">`},
		{"a 5069-L306ER as uploaded", "5069-L306ER",
			map[string]string{"AutoDiagsEnabled": "false", "DataExchangeId": id},
			map[string]string{"AutoDiagsEnabled": "false", "WebServerEnabled": "false", "DataExchangeId": id},
			`ReportMinorOverflow="false" EtherNetIPMode="A1/A2: Dual-IP" AutoDiagsEnabled="false" WebServerEnabled="false" DataExchangeId="` + id + `">`},
	} {
		doc, diags, err := Write(src, Options{ProcessorType: c.processor, MajorRev: "38", MinorRev: "11", ControllerAttrs: c.attrs})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", c.name, err, diags)
		}
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range c.want {
			if got, ok := f.Controller.Attrs[k]; got != v || ok != (v != "") {
				t.Errorf("%s: %s = %q (present %v), want %q", c.name, k, got, ok, v)
			}
		}
		head := regexp.MustCompile(`(?s)<Controller .*?>`).Find(doc)
		if !strings.HasSuffix(string(head), c.order) {
			t.Errorf("%s: the <Controller> element ends\n%s\nwant\n%s", c.name, head, c.order)
		}
	}
	// The defaults naut logix import compares an upload with.
	if d := ControllerAttributeDefaults("1756-L85E", "38"); len(d) != 3 || d["AutoDiagsEnabled"] != "true" || d["WebServerEnabled"] != "false" || d["InhibitAutomaticFirmwareUpdate"] != "0" {
		t.Errorf("an L85E's defaults: %v", d)
	}
	if d := ControllerAttributeDefaults("1769-L16ER-BB1B", "38"); len(d) != 1 || d["InhibitAutomaticFirmwareUpdate"] != "0" {
		t.Errorf("an L16ER's defaults: %v", d)
	}
}

// A CompactLogix 5370's export has neither AutoDiagsEnabled nor
// WebServerEnabled: a controller-attributes key its family does not carry
// is refused by name at every way in (a ladder or ST project, a skeleton),
// never written; InhibitAutomaticFirmwareUpdate and DataExchangeId it has.
func TestControllerAttributesTheFamilyLacksAreRefused(t *testing.T) {
	ld := "PROGRAM P\nVAR A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"
	st := "PROGRAM P\nVAR A : BOOL; B : BOOL; END_VAR\nB := A;\nEND_PROGRAM\n"
	for _, key := range []string{"AutoDiagsEnabled", "WebServerEnabled"} {
		o := Options{ProcessorType: "1769-L16ER-BB1B", MajorRev: "38", ControllerAttrs: map[string]string{key: "false", "DataExchangeId": "{0A1B2C3D-1111-4222-8333-444455556666}"}}
		for name, write := range map[string]func() ([]byte, []Diag, error){
			"Write":         func() ([]byte, []Diag, error) { return Write(ld, o) },
			"WriteST":       func() ([]byte, []Diag, error) { return WriteST(st, o) },
			"WriteSkeleton": func() ([]byte, []Diag, error) { return WriteSkeleton("p.ld", ld, o) },
		} {
			doc, _, err := write()
			if err == nil || !strings.Contains(err.Error(), key+": a 1769-L16ER-BB1B's controller has no such attribute") {
				t.Errorf("%s with %s on an L16ER: %v\n%.300s", name, key, err, doc)
			}
		}
		if p := ControllerAttributeProblem("1769-L16ER-BB1B", "38.11", map[string]string{key: "true"}); !strings.Contains(p, key) {
			t.Errorf("%s: %q", key, p)
		}
		if p := ControllerAttributeProblem("", "", map[string]string{key: "true"}); p != "" {
			t.Errorf("%s on the default L85E: %q", key, p)
		}
	}
	if p := ControllerAttributeProblem("1769-L16ER-BB1B", "38", map[string]string{"InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": "{0A1B2C3D-1111-4222-8333-444455556666}"}); p != "" {
		t.Errorf("an L16ER's own attributes: %q", p)
	}
}
