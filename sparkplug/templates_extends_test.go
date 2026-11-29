package sparkplug

import (
	"reflect"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// STRUCT EXTENDS reaches the wire flat: Pump EXTENDS Motor is one Pump
// Template with Motor's members first, no Motor definition and no base
// reference. A nested struct member stays a nested Template, so the paths
// a host sees (Pump.Gear.Teeth) do not change.
func TestExtendedStructIsOneFlatTemplate(t *testing.T) {
	prog, err := st.Parse(`
TYPE
  Gear : STRUCT
    Teeth : INT;
  END_STRUCT;
  Motor : STRUCT
    Run   : BOOL;
    Drive : Gear;
    Speed : REAL;
  END_STRUCT;
  Pump : STRUCT EXTENDS Motor
    Flow : REAL;
  END_STRUCT;
END_TYPE`)
	if err != nil {
		t.Fatal(err)
	}
	types, err := st.Types(prog)
	if err != nil {
		t.Fatal(err)
	}
	pump := types["Pump"]
	n := &Node{classRBE: map[string]RBE{DefaultClass: {}}, tagOwner: map[string]string{}}
	defs := n.templateDefs(map[string]ir.Value{"P1": ir.Zero(pump)}, 100)

	// Gear (nested, defined first) and Pump; Motor is not a definition of
	// its own.
	if got, want := names(defs), []string{"Gear", "Pump"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("definitions = %v, want %v", got, want)
	}
	def := defs[1].Value.(*Template)
	if got, want := names(def.Metrics), []string{"Run", "Drive", "Speed", "Flow"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Pump members = %v, want Motor's first: %v", got, want)
	}
	ref, ok := def.Metrics[1].Value.(*Template)
	if !ok || ref.TemplateRef != "Gear" || ref.IsDefinition {
		t.Errorf("Pump.Drive = %+v, want a nested Template referencing Gear", def.Metrics[1].Value)
	}

	// The instance carries the same flat member list.
	m, err := MetricFromValue("P1", ir.Zero(pump), "Pump")
	if err != nil {
		t.Fatal(err)
	}
	inst := m.Value.(*Template)
	if inst.TemplateRef != "Pump" || !reflect.DeepEqual(names(inst.Metrics), []string{"Run", "Drive", "Speed", "Flow"}) {
		t.Errorf("Pump instance = ref %q members %v", inst.TemplateRef, names(inst.Metrics))
	}
}
