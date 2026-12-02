// manifest.go is the committed description of what a project reads from
// one S7 CPU over its PLC Web API: each nautilus tag, the CPU symbol it is
// bound to, and its IEC type. `naut siemens import` writes it from a
// CPU's browse (import.go), or it is written by hand; validated offline in
// New, so `naut check` and `naut build` pass with no CPU in sight.
//
// The YAML shapes carry no yaml struct tags, so the on-disk keys are the
// lowercased Go field names ("symbol", "scanclass"), the opcua and modbus
// manifests' convention, decoded with KnownFields(true) so a typo is an
// error rather than a silently dropped binding. The one exception is
// Tag.Event, yaml:"-": it has no key (an `event:` key is refused as
// unknown), because struct wiring sets it, as for OPC UA.
package live

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/joyautomation/nautilus/siemens/webapi"
	"gopkg.in/yaml.v3"
)

// Manifest is one project's surface against one CPU.
type Manifest struct {
	Tags []Tag
}

// Tag binds one nautilus tag to one CPU variable.
type Tag struct {
	// Name is the nautilus tag (what ST declares under VAR_EXTERNAL).
	Name string
	// Symbol is the variable as the Web API names it: `"Tags".Level`,
	// `"Main_DB".dwell.ET`, `"Data".arr[3]`.
	Symbol string
	// Type is the tag's IEC type: BOOL, SINT … ULINT, BYTE … LWORD, REAL,
	// LREAL or TIME (read as milliseconds).
	Type string
	// Writable makes this an output too: the program's value is written
	// to the CPU through the write gate, held while the CPU is not in RUN
	// (driver.go). The tag is still read, for the start-up baseline and
	// the read-back. TIME is not written yet (ConvertWrite).
	Writable bool
	// ScanClass names the poll group; "" is the default class. The
	// driver's tag-classes: override it, so the manifest can be
	// regenerated and the policy stays in the project.
	ScanClass string
	// Desc is the variable's comment, for the tag file.
	Desc string
	// Event marks a command that is a trigger, not a level (write.go,
	// rule 8). Struct wiring sets it for an `event: true` member (#1458);
	// it has no manifest key, because the runtime's event rules (a
	// baseline after a start, a gate reopen or an ask for every output)
	// are what keep a trigger from going out twice on the driver's other
	// paths. The driver's part: a press (TRUE) is never sent late or
	// twice. One raised while writes are held, or whose request failed or
	// did not go out, is dropped, logged and counted
	// (DriverHealth.DroppedEvents). A BOOL, and writable: FALSE is the
	// release and always goes out, so the CPU's variable is never left
	// set.
	Event bool `yaml:"-"`
	// Area is where the variable lives: "DB" for a data block member, the
	// CPU's area ("I", "Q", "M") for a PLC tag-table tag. It prices the
	// read in the scan-rate floor, as the bench measured them apart: a
	// tag-table read costs several times a data block member's, so
	// anything but "DB", an empty area included, is priced as one (the
	// conservative side). `naut siemens import` writes it.
	Area string
}

// DefaultClass is the scan class of every binding that isn't assigned one.
const DefaultClass = "default"

// Types are the IEC types a binding may declare: those Decode reads.
var Types = []string{"BOOL", "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT",
	"BYTE", "WORD", "DWORD", "LWORD", "REAL", "LREAL", "TIME"}

// LoadManifest decodes a siemens_manifest.yaml. It does not validate: New
// does (Validate).
func LoadManifest(r io.Reader) (Manifest, error) {
	var m Manifest
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true) // a typo is an error, not a silently dropped binding
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return Manifest{}, errors.New("siemens manifest is empty")
		}
		return Manifest{}, fmt.Errorf("siemens manifest: %w", err)
	}
	return m, nil
}

// ParseManifest is LoadManifest over bytes.
func ParseManifest(raw []byte) (Manifest, error) { return LoadManifest(bytes.NewReader(raw)) }

// Validate checks the manifest offline: every tag named once (case
// folded, as ST names are), a symbol the Web API could resolve, a type the
// driver reads, writable only on a type the driver writes, and event only
// on a writable BOOL.
func (m Manifest) Validate() error {
	var errs []string
	seen := map[string]string{}
	for i, t := range m.Tags {
		where := fmt.Sprintf("tags[%d]", i)
		if t.Name != "" {
			where += " (" + t.Name + ")"
		}
		switch {
		case t.Name == "":
			errs = append(errs, where+": name is required")
		case seen[strings.ToLower(t.Name)] != "":
			errs = append(errs, fmt.Sprintf("%s: name %s is already %s", where, t.Name, seen[strings.ToLower(t.Name)]))
		default:
			seen[strings.ToLower(t.Name)] = fmt.Sprintf("tags[%d]", i)
		}
		if t.Symbol == "" {
			errs = append(errs, where+": symbol is required (the CPU variable, like \"Tags\".Level)")
		} else if err := webapi.ParseSymbol(t.Symbol); err != nil {
			errs = append(errs, where+": "+err.Error())
		}
		if !knownType(t.Type) {
			errs = append(errs, fmt.Sprintf("%s: type %q is not one the driver reads (%s)", where, t.Type, strings.Join(Types, ", ")))
		}
		if t.Event && t.Type != "BOOL" {
			errs = append(errs, fmt.Sprintf("%s: event on a %s: an event command is a BOOL, whose release FALSE is safe to send late", where, t.Type))
		}
		if t.Event && !t.Writable {
			errs = append(errs, where+": event without writable: event marks a command that is a trigger")
		}
		if t.Writable && t.Type == "TIME" {
			errs = append(errs, where+": writable: true on a TIME: the Web API's encoding of a TIME write is not measured on a CPU yet (#789), so it is read only")
		}
	}
	const shown = 5
	switch {
	case len(errs) > shown:
		return fmt.Errorf("siemens manifest: %s; and %d more", strings.Join(errs[:shown], "; "), len(errs)-shown)
	case len(errs) > 0:
		return errors.New("siemens manifest: " + strings.Join(errs, "; "))
	}
	return nil
}

func knownType(t string) bool {
	for _, k := range Types {
		if t == k {
			return true
		}
	}
	return false
}
