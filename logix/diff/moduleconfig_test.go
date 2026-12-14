package diff

import (
	"strings"
	"testing"
)

// mod is a module M as an export has it: a ConfigTag with one member, a
// Data connection with input and output data. Each field changes one
// part; the zero value is the base module.
type mod struct {
	rpi, progMode, input, output, id string
	noConfig                         bool
}

func (m mod) xml() string {
	or := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	id := ""
	if m.id != "" {
		id = ` DataExchangeId="` + m.id + `"`
	}
	config := `<ConfigTag ConfigSize="8" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="AB:X:C:0">` +
		`<DataValueMember Name="ProgMode" DataType="INT" Radix="Binary" Value="` + or(m.progMode, "2#0000") + `"/>` +
		`<DataValueMember Name="Pt00Filter" DataType="INT" Radix="Decimal" Value="1000"/></Structure></Data></ConfigTag>`
	if m.noConfig {
		config = ""
	}
	return `<Module Name="M" CatalogNumber="X" Vendor="1" ProductType="7" ProductCode="1" Major="1" Minor="1" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="false"` + id + `>` +
		`<EKey State="CompatibleModule"/><Ports><Port Id="1" Address="1" Type="PointIO" Upstream="true"/></Ports><Communications>` + config +
		`<Connections><Connection Name="Data" RPI="` + or(m.rpi, "20000") + `" Type="Output">` +
		`<InputTag ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="AB:X:I:0"><DataValueMember Name="Data" DataType="INT" Radix="Binary" Value="` + or(m.input, "2#0000") + `"/></Structure></Data></InputTag>` +
		`<OutputTag ExternalAccess="Read/Write"><Data Format="L5K"><![CDATA[[` + or(m.output, "0") + `]]]></Data></OutputTag>` +
		`</Connection></Connections></Communications></Module>`
}

// A module's I/O data is scan state: naut logix diff never compares it,
// as the controller's inputs move every scan. Its configuration is
// compared, and so is its DataExchangeId (#1898).
func TestDiffMasksAModulesIOData(t *testing.T) {
	for _, c := range []struct {
		name string
		up   mod
		want Verdict
	}{
		{"the same", mod{}, Same},
		{"live input and output data", mod{input: "2#0101", output: "7"}, Same},
		{"a ConfigTag member", mod{progMode: "2#0001"}, Changed},
		{"the RPI", mod{rpi: "10000"}, Changed},
		{"a DataExchangeId", mod{id: "{0A1B2C3D-1111-4222-8333-444455556666}"}, Changed},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := cmpXML(t, sections{modules: c.up.xml()}, sections{modules: mod{}.xml()})
			want(t, verdictOf(t, r, "module", "M"), c.want)
		})
	}
}

// What a download's plan reads of a module (#1893): its configuration
// without the I/O data, the DataExchangeId and the I/O comments, and the
// words for what differs, controller → project.
func TestModuleConfigChanges(t *testing.T) {
	for _, c := range []struct {
		name string
		up   mod
		want []string // the words, exactly; none for the same configuration
	}{
		{"the same", mod{}, nil},
		{"live input and output data", mod{input: "2#0101", output: "7"}, nil},
		{"a DataExchangeId", mod{id: "{0A1B2C3D-1111-4222-8333-444455556666}"}, nil},
		{"a ConfigTag member", mod{progMode: "2#0001"}, []string{"ConfigTag (ProgMode 2#0001 → 2#0000)"}},
		{"the RPI", mod{rpi: "10000"}, []string{"connection Data RPI 10000 → 20000"}},
		{"no ConfigTag on the controller", mod{noConfig: true}, []string{"ConfigTag: only in the project"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			up, err := ModuleConfigs(sections{modules: c.up.xml()}.xml())
			if err != nil {
				t.Fatal(err)
			}
			pr, err := ModuleConfigs(sections{modules: mod{}.xml()}.xml())
			if err != nil {
				t.Fatal(err)
			}
			got := ConfigChanges(up["m"], pr["m"])
			if (len(got) == 0) != (len(c.want) == 0) {
				t.Fatalf("changes = %q, want %q", got, c.want)
			}
			if words, w := strings.Join(got, "; "), strings.Join(c.want, "; "); words != w {
				t.Errorf("changes = %q, want %q", words, w)
			}
		})
	}
	if _, err := ModuleConfigs([]byte("not an L5X")); err == nil {
		t.Error("ModuleConfigs read a document that is not XML")
	}
}
