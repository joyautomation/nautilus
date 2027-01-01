// Package writer turns nautilus ladder source into a Logix L5X project: the
// nautilus → Allen-Bradley writer of docs/design/logix-authoring.md §4.
//
// It works from the ladder GRAPH (lang/ld.Graph), never the IR: the graph
// keeps rung comments, integer widths as declared, and source lines, all of
// which the IR loses (logix-target.md §6.4). Each nautilus rung becomes one
// Logix rung of neutral text — the same text Logix exports, so the reader in
// lang/l5x parses what this emits and the round trip is a test, not a hope.
//
// The supported subset is small and enforced here, once, for two consumers:
// `naut check --target logix` runs the same lowering and reports its
// diagnostics; `naut logix write` runs it and emits the L5X. A construct the
// writer cannot express is a diagnostic naming the construct and the
// alternative, never a download failure.
//
// What maps, and how (every rewrite the round-trip comparator undoes):
//
//	Name / /Name                  XIC / XIO
//	[ a | b ]                     [ a ,b ]        nesting preserved
//	( X ) ( S X ) ( R X )         OTE / OTL / OTU; several coils become the
//	                              [OTE(a) ,OTE(b) ] branch Logix writes
//	GT(a, b) … NE(a, b)           GT … NE (neutral-text names); a negated
//	                              compare is its complement (/GT → LE)
//	+Name at the head of a rung   XIC(Name)ONS(rt_<rung>_<Name>)
//	+Name / -Name elsewhere       a helper rung XIC(Name)OSR|OSF(st,out)
//	                              placed before, then XIC(out) in place —
//	                              because ONS/OSR/OSF act on the rung-in
//	                              condition, which is only Name itself at
//	                              the head of a rung
//	( P q ) ( st ), its header    OSR(st,q) (OSF for ( N q )), the rung's
//	  naming st (@logix OSR st)   only coils: an import carried the
//	                              one-shot's storage bit (oneshot.go)
//	t:TON(PT := T#10S)            TON(t,?,?) with PRE in the TIMER tag;
//	                              power continues as XIC(t.DN), since a
//	                              Logix timer passes rung-in through
//	t:TOF(PT := …)                TOF(t,?,?) ends its rung; anything after
//	                              it moves to a new rung headed XIC(t.DN),
//	                              because DN can be true while the input
//	                              is false
//	c:CTU(PV := 5, R := x)        CTU(c,?,?) with PRE in the COUNTER tag,
//	                              ending its rung the same way (DN stays
//	                              true at the preset with no pulse present),
//	                              plus XIC(x)RES(c) on the rung after
//	PT := tvar / PV := ivar       a helper rung MOVE(tvar,t.PRE) before,
//	                              tvar carried as a DINT of milliseconds
//	t.Q t.ET t.IN c.CV c.Q        t.DN t.ACC t.EN c.ACC c.DN
//	VAR_EXTERNAL / VAR            controller tag / program tag
//	PROGRAM                       one program, MainRoutine, one task
package writer

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// Options shape the project around the program. Every field has a default
// that produces a buildable project for the DemoLine fixture.
type Options struct {
	// Warn, when set, takes the writer's warnings: what it writes on
	// purpose but differently from nautilus, for the CLI to print. Never a
	// refusal (those are Diags).
	Warn func(string)
	// TreeSTBlocks writes every ST Add-On Instruction body as the tree
	// renders it, not as its own text: the text a naut wrote before bodies
	// went out as their own, which `naut logix diff` knows an upload by.
	TreeSTBlocks bool
	// Quiet is the warning rules the project switches off (nautilus.yaml
	// check: disable:, lower-case IDs). Warn is not called for them.
	// Another rule named here (an error) is not switched off.
	Quiet map[string]bool
	// NeverSentWhole says no whole project written with these options is
	// ever sent: it is rendered for the diff, and for the plans that send
	// single routines by it. A block the project holds in part (@logix
	// not-carried) is then written as it is, so the rest can be compared.
	// Left out, such a block refuses the write.
	NeverSentWhole bool
	// Controller is the Logix controller (project) name. Default: the
	// nautilus PROGRAM name.
	Controller string
	// Program is the Logix program name. Default: the nautilus PROGRAM name.
	Program string
	// Routine is the ladder routine's name. Default "MainRoutine".
	Routine string
	// Task is the task the program is scheduled in. Default "MainTask".
	Task string
	// PeriodMs makes the task PERIODIC at this rate; 0 is CONTINUOUS.
	PeriodMs int
	// ProcessorType, MajorRev, MinorRev and SoftwareRevision identify the
	// target. Defaults: 1756-L85E, 38, 11 — what ECHO1 runs — and the
	// software revision of the target's major revision
	// (SoftwareRevisionFor). A Hardware configuration's Local module must
	// agree with ProcessorType, MajorRev and MinorRev (logix/hardware).
	ProcessorType    string
	MajorRev         string
	MinorRev         string
	SoftwareRevision string
	// ExportDate is written verbatim; empty leaves the attribute pinned
	// ("(pinned)", what lang/l5x.Normalize writes), so a regenerated
	// project is byte-identical to the last one unless the logic changed.
	ExportDate string
	// Libs are project library sources in scope for the parse (FB
	// signatures). A user block is rejected either way, but with its
	// signature known the message can say so by name.
	Libs []string
	// LibNames is what to call each library, by its source, where a refusal
	// inside one of its blocks names it (Diag.File).
	LibNames map[string]string
	// Inits and Descs are the manifest's initial values and descriptions
	// by tag name, for the tags the program declares VAR_EXTERNAL: a
	// nautilus tag's seed and desc live in nautilus.yaml, not in the
	// program, and the Logix tag carries both.
	Inits map[string]any
	// Aliases are the manifest's alias bindings: a controller tag that is
	// a Logix alias of an I/O point or another tag ("Local:1:I.Data.3").
	Aliases map[string]string
	Descs   map[string]string
	// LogixAttrs are the manifest's Logix-only tag attributes by tag name
	// (a tag's logix: key): the ExternalAccess and Radix the upload had,
	// written back as they were. Absent is Logix's default.
	LogixAttrs map[string]TagAttrs
	// Tags are the manifest's tags by name, with the IEC type each one has
	// in scope (its type:, else the type its init: implies). A program
	// names a tag without declaring it (#177/#210); a program — ladder or
	// ST — that does gets the tag as a controller tag, typed from here, as
	// if it had said VAR_EXTERNAL (uses.go).
	Tags map[string]string
	// AllTags writes every tag in Tags as a controller tag, whether or not
	// the program names it (target.logix.all-tags): an imported project's
	// tag file is the controller's tag set, and a tag only an external
	// client reads or writes is still a tag the controller must have
	// (#370). Off, a tag no program names is not written (LGA-001). An
	// unnamed tag the Logix subset cannot carry (a STRING, a LINT) is not
	// written either way, and a manifest tag with neither type: nor init:
	// is not in Tags, so it has no type to write.
	AllTags bool
	// ControllerScoped names program variables (VAR) to write as
	// controller tags instead of program tags
	// (target.logix.controller-scoped): a block instance the import found
	// at controller scope goes back there, so a client reading it by name
	// (AcceptTmr.ACC) still finds it (#371). Each must be a VAR of the
	// program; its description comes from Descs.
	ControllerScoped []string
	// Channels are the manifest's channels: (msg.go): where a READ or
	// WRITE block's ID points, and so the ConnectionPath of the MSG it is
	// written as. Messages carries, per instance, the MSG parameters the
	// import found that the block does not say (target.logix.messages).
	Channels []Channel
	Messages []Message
	// check: a rules check with no manifest in hand (Check), so a
	// channel it cannot see is not an error here; naut check resolves
	// IDs against the manifest itself.
	check bool
	// Hardware is the project's I/O configuration (target.logix.hardware):
	// its <Modules> section replaces the Local module the writer would
	// generate, verbatim, and every alias of a rack point must name a
	// module in it (hardware.go). nil: the Local module only, from the
	// processor (localModules).
	Hardware *Hardware
	// Definitions are the types and Add-On Instructions no program uses,
	// as the controller had them (target.logix.definitions,
	// definitions.go): a whole-project write (Write, WriteST,
	// WriteSkeleton) puts them back unchanged, or is refused. A partial
	// write does not read them: the controller keeps its own. nil: none,
	// and the write holds only the definitions something in it uses.
	Definitions *Carried
	// TagPrints, when not nil, gets TagPrint of every tag a write writes
	// with its data, by its label (KeptTag.Label): what the import records
	// of a tag whose data it keeps, and what a write checks it against.
	TagPrints map[string]string
	// ControllerAttrs are target.logix.controller-attributes: <Controller>
	// attributes as uploaded, over the processor family's defaults
	// (ControllerAttributeDefaults). Keys other than those the defaults
	// name and DataExchangeId are ignored; the manifest check refuses them.
	ControllerAttrs map[string]string
	// Upload is the controller's tag names (UploadTagsOf an upload), for
	// an FBD routine `naut logix import` made: a controller tag it named
	// <Program>_<Tag> is written as program Program's tag Tag when the
	// controller has it there, and a name that is both or neither is a
	// PromotedNameError (promoted.go). nil: names are written as they
	// are. Only an FBD routine takes it; any other write refuses it.
	Upload *UploadTags
	// ProgramTags are the project's tags that are a Logix program's own,
	// by lower-cased nautilus name (a tag's logix: { program: P }): a
	// ladder or ST routine of Program gives each back as its program tag,
	// and leaves another program's out (progtags.go).
	ProgramTags map[string]ProgramTag
	// checkTags is ProgramTags for a rules check (CheckProgramWarnings),
	// which reads one file and does not know its Logix program: a name is
	// judged by it, and nothing is moved to a program.
	checkTags map[string]ProgramTag
	// Side is the side code: logic nautilus adds beside the user's
	// program, in its own Logix program scheduled after it, for testing,
	// verification and metrics. Nothing of it touches the user's routine.
	Side Side
}

// Side selects the side code the writer emits (package doc of side.go).
type Side struct {
	// Heartbeat names a controller DINT the side program increments once
	// per task scan — the scan counter a live test waits on. Empty: none.
	Heartbeat string
}

// SideProgram is the Logix program the side code lives in.
const SideProgram = "Nautilus"

// Enabled reports whether any side code is configured.
func (s Side) Enabled() bool { return s.Heartbeat != "" }

func (o Options) withDefaults(program string) Options {
	def := func(p *string, v string) {
		if *p == "" {
			*p = v
		}
	}
	program = l5x.LogixName(program) // PROGRAM Retain_ is the controller's Retain
	def(&o.Controller, program)
	def(&o.Program, program)
	def(&o.Routine, "MainRoutine")
	def(&o.Task, "MainTask")
	def(&o.ProcessorType, "1756-L85E")
	def(&o.MajorRev, "38")
	def(&o.MinorRev, "11")
	def(&o.SoftwareRevision, SoftwareRevisionFor(o.MajorRev))
	def(&o.ExportDate, "(pinned)")
	return o
}

// SoftwareRevisionFor is the SoftwareRevision an export of a project at
// this major firmware revision carries: the Logix Designer release that
// wrote it, which shares the controller's major revision but not its
// minor. A v38.11 controller's export says "38.01" (lang/l5x/testdata/
// demoline.L5X, exported by ECHO1's Logix Designer), the only release a
// real export in the repo shows; any other major gets its first release,
// "<major>.00" — "36.00" for v36, which is what the batch-skid yardstick
// (examples/batch-skid/line/Line.L5X, a stand-in export) says. Before
// #373 every project claimed 38.01, whatever its target.
func SoftwareRevisionFor(major string) string {
	major = strings.TrimSpace(major)
	if major == "" || major == "38" {
		return "38.01"
	}
	return major + ".00"
}

// family is what a controller family's project carries around its Local
// module, as Logix Designer exports it: the backplane port's type, which
// of the Local module's ports are Ethernet, the controller's
// <EthernetPorts> labels, and the <Controller> attributes that differ by
// family. Taken from projects the SDK created for each processor on
// Logix Designer v38 and exported to L5X (testdata/local, #373).
type family struct {
	Name string
	// Backplane is the Local module's port 1 type.
	Backplane string
	// EthernetPortIDs are the Local module's Ethernet port ids.
	EthernetPortIDs []int
	// EthernetLabels are the controller's <EthernetPort> labels, port 1
	// first.
	EthernetLabels []string
	// TimeSlice: the controller carries TimeSlice="20"
	// ShareUnusedTimeSlice="1" after MinorRev and the redundancy pad
	// percentages, and has no AutoDiagsEnabled or WebServerEnabled
	// (CompactLogix 5370).
	TimeSlice bool
	// EtherNetIPMode is the controller's EtherNetIPMode attribute, ""
	// for none.
	EtherNetIPMode string
	// EthernetNetwork: the controller has an <EthernetNetwork> (its
	// Device Level Ring supervisor settings) after <EthernetPorts>, as
	// every CompactLogix 5370 export has; the writer gives it Logix
	// Designer's defaults (ethernetNetwork).
	EthernetNetwork bool
}

// DefaultEthernetNetwork is the <EthernetNetwork> the writer gives a
// project for this processor (major revision major, "" is 38) when its
// hardware configuration carries none: Logix Designer's default for a
// CompactLogix 5370, "" for a processor whose export has none.
func DefaultEthernetNetwork(processor, major string) string {
	if lm, _ := localModuleFor(processor, major); lm.Family.EthernetNetwork {
		return ethernetNetwork
	}
	return ""
}

// ethernetNetwork is a new project's <EthernetNetwork>, as Logix
// Designer v38 exports it for every CompactLogix 5370 (testdata/local): no
// ring supervisor, the default beacon timing, no VLAN.
const ethernetNetwork = `<EthernetNetwork SupervisorModeEnabled="false" SupervisorPrecedence="0" BeaconInterval="400" BeaconTimeout="1960" VLANID="0"/>`

var (
	controlLogix5580 = &family{Name: "ControlLogix 5580", Backplane: "ICP",
		EthernetPortIDs: []int{2}, EthernetLabels: []string{"1"}}
	compactLogix5370 = &family{Name: "CompactLogix 5370", Backplane: "Compact",
		EthernetPortIDs: []int{2}, EthernetLabels: []string{"1", "2"}, TimeSlice: true, EthernetNetwork: true}
	// The 5370 L1 (1769-L1x): a 5370 controller whose backplane is the
	// embedded POINT I/O bus, with an embedded Discrete_IO module.
	compactLogix5370L1 = &family{Name: "CompactLogix 5370 L1", Backplane: "PointIO",
		EthernetPortIDs: []int{2}, EthernetLabels: []string{"1", "2"}, TimeSlice: true, EthernetNetwork: true}
	compactLogix5380 = &family{Name: "CompactLogix 5380", Backplane: "5069",
		EthernetPortIDs: []int{3, 4}, EthernetLabels: []string{"A1", "A2"},
		EtherNetIPMode: "A1/A2: Dual-IP"}
)

// localModule is the controller's own entry under <Modules>: the identity
// Logix Designer checks the processor against, and its ports.
type localModule struct {
	ProductType, ProductCode string
	// BusSize is the backplane port's slot count.
	BusSize int
	Family  *family
	// Major, when set, is the only firmware major revision the row was
	// taken at and is known for: a target at another revision gets the
	// fallback and LocalModuleWarning, not this row. "" is any revision.
	Major string
	// EmbeddedMinor, when set, is the minor revision of the controller's
	// embedded Discrete_IO module (embeddedDiscreteIO), which the writer
	// emits after the Local module. "": the controller has none.
	EmbeddedMinor string
}

// localModules are the Local modules Logix Designer itself writes, by
// catalog number: each row is a project the SDK created for that
// processor on Logix Designer v38 (ws-test), exported to L5X and kept
// verbatim in testdata/local, which TestLocalModulesMatchExports checks
// the writer against. The 1756-L85E's is also DemoLine's
// (lang/l5x/testdata/demoline.L5X, ECHO1). The CompactLogix 5370 L1 rows
// come from projects logixd created on a lab Logix Designer v38
// (2026-12-13): each has an embedded Discrete_IO module, which the writer
// emits as that export has it, and Logix Designer refused the 1756-L85E's
// Local module for an L16ER outright. They hold for v38 only (Major).
// A processor not here is not guessed (#373): a CompactLogix 5370 L2
// (1769-L2x) has embedded analog and counter modules no export has shown
// us, a safety controller has a safety partner, and v38 cannot create a
// CompactLogix 5480.
var localModules = map[string]localModule{
	"1756-L81E": {"14", "164", 17, controlLogix5580, "", ""},
	"1756-L82E": {"14", "165", 17, controlLogix5580, "", ""},
	"1756-L83E": {"14", "166", 17, controlLogix5580, "", ""},
	"1756-L84E": {"14", "167", 17, controlLogix5580, "", ""},
	"1756-L85E": {"14", "168", 17, controlLogix5580, "", ""},

	"1769-L30ER":     {"14", "106", 9, compactLogix5370, "", ""},
	"1769-L30ER-NSE": {"14", "109", 9, compactLogix5370, "", ""},
	"1769-L30ERM":    {"14", "156", 9, compactLogix5370, "", ""},
	"1769-L33ER":     {"14", "107", 17, compactLogix5370, "", ""},
	"1769-L33ERM":    {"14", "110", 17, compactLogix5370, "", ""},
	"1769-L36ERM":    {"14", "108", 31, compactLogix5370, "", ""},

	"1769-L16ER-BB1B":  {"14", "153", 8, compactLogix5370L1, "38", "1"},
	"1769-L18ER-BB1B":  {"14", "154", 10, compactLogix5370L1, "38", "11"},
	"1769-L18ERM-BB1B": {"14", "155", 10, compactLogix5370L1, "38", "11"},
	"1769-L19ER-BB1B":  {"14", "152", 10, compactLogix5370L1, "38", "11"},

	"5069-L306ER":     {"14", "196", 9, compactLogix5380, "", ""},
	"5069-L306ERM":    {"14", "189", 9, compactLogix5380, "", ""},
	"5069-L310ER":     {"14", "216", 9, compactLogix5380, "", ""},
	"5069-L310ER-NSE": {"14", "188", 9, compactLogix5380, "", ""},
	"5069-L310ERM":    {"14", "190", 9, compactLogix5380, "", ""},
	"5069-L320ER":     {"14", "217", 17, compactLogix5380, "", ""},
	"5069-L320ERM":    {"14", "192", 17, compactLogix5380, "", ""},
	"5069-L330ER":     {"14", "218", 32, compactLogix5380, "", ""},
	"5069-L330ERM":    {"14", "193", 32, compactLogix5380, "", ""},
	"5069-L340ER":     {"14", "219", 32, compactLogix5380, "", ""},
	"5069-L340ERM":    {"14", "194", 32, compactLogix5380, "", ""},
	"5069-L350ERM":    {"14", "195", 32, compactLogix5380, "", ""},
	"5069-L380ERM":    {"14", "228", 32, compactLogix5380, "", ""},
	"5069-L3100ERM":   {"14", "230", 32, compactLogix5380, "", ""},
}

// fallbackLocal is what a project for a processor with no known Local
// module gets: the 1756-L85E's, as every project did before #373, so
// existing output is unchanged. LocalModuleWarning says so.
var fallbackLocal = localModules["1756-L85E"]

// localModuleFor is the processor's Local module at the firmware major
// revision major ("" is the default, 38), or the fallback and false.
func localModuleFor(processor, major string) (localModule, bool) {
	m, ok := localModules[strings.ToUpper(strings.TrimSpace(processor))]
	if !ok {
		return fallbackLocal, false
	}
	if major = strings.TrimSpace(major); major == "" {
		major = "38"
	}
	if m.Major != "" && m.Major != major {
		return fallbackLocal, false
	}
	return m, true
}

// LocalModuleWarning is "" when the writer knows the processor's own Local
// module (its identity and backplane, from Logix Designer's own export),
// and otherwise the warning `naut logix write` and `naut logix deploy`
// print: the project is written with the 1756-L85E's Local module and
// only the catalog number changed, which Logix Designer may refuse or
// misidentify. An empty processor is the default, the 1756-L85E. revision
// is the target's firmware, major.minor or the major alone ("" is 38): a
// row taken at one major revision only (the 5370 L1s, v38) is not used at
// another.
func LocalModuleWarning(processor, revision string) string {
	if strings.TrimSpace(processor) == "" {
		return ""
	}
	major, _, _ := strings.Cut(revision, ".")
	if _, ok := localModuleFor(processor, major); ok {
		return ""
	}
	if m, ok := localModules[strings.ToUpper(strings.TrimSpace(processor))]; ok {
		return fmt.Sprintf("processor %s at revision %s: nautilus has its Local module and embedded I/O only at v%s, so the project's Local module is the 1756-L85E's — ProductType %s, ProductCode %s, a %d-slot backplane — with only the catalog number changed; Logix Designer may refuse the project, so check that it opens before a download, or give target.logix.hardware an export of a project at this revision (#373)",
			processor, revision, m.Major, fallbackLocal.ProductType, fallbackLocal.ProductCode, fallbackLocal.BusSize)
	}
	return fmt.Sprintf("processor %s: nautilus has no verified Local module for it (it has them for the ControlLogix 5580 1756-L8xE, CompactLogix 5370 1769-L3x, CompactLogix 5370 L1 1769-L16ER-BB1B, 1769-L18ER-BB1B, 1769-L18ERM-BB1B and 1769-L19ER-BB1B at v38 and CompactLogix 5380 5069-L3xx processors), so the project's Local module is the 1756-L85E's — ProductType %s, ProductCode %s, a %d-slot backplane — with only the catalog number changed; Logix Designer may refuse the project or misidentify the controller, so check that it opens before a download (#373)",
		processor, fallbackLocal.ProductType, fallbackLocal.ProductCode, fallbackLocal.BusSize)
}

// Diag is one thing the writer cannot express, located in the source.
// Rule is the stable identifier of the rule that fired (rules.go), so an
// editor can group or document them; Message names the construct and the
// alternative.
type Diag struct {
	Rule    string
	Line    int
	Rung    string // the rung's name, "" for a declaration-level rule
	Message string
	// Block and Lib are the block Line is a line of and the library source that
	// declares it, when the refusal is inside a library block's own body or
	// declarations; "" when Line is a line of the source that was checked. File
	// is that library's name, when the caller gave one (Options.LibNames).
	Block, Lib, File string
	// Off: switched off by Options.Quiet or an @allow pragma, whose reason
	// Why is; CheckProgramAll hands these back apart from the warnings.
	Off bool
	Why string
}

func (d Diag) String() string {
	at := strconv.Itoa(d.Line)
	switch {
	case d.File != "":
		at = d.File + ":" + at
	case d.Lib != "":
		at = fmt.Sprintf("block %s, line %d of its source", d.Block, d.Line)
	}
	return fmt.Sprintf("%s: logix target: %s [%s]", at, d.Message, d.Rule)
}

// At is where d is said by a caller that checked the file own: the library's
// file and line for a refusal inside its block. A block of a library nobody
// named has no file to point at, so it is own, line 0, and the message says
// where.
func (d Diag) At(own string) (file string, line int, message string) {
	switch {
	case d.Lib == "":
		return own, d.Line, d.Message
	case d.File != "":
		return d.File, d.Line, d.Message
	}
	return own, 0, fmt.Sprintf("in block %s, line %d of its source: %s", d.Block, d.Line, d.Message)
}

// NameLibs gives each refusal inside a library's block the name names has for
// that library's source.
func NameLibs(diags []Diag, names map[string]string) {
	for i := range diags {
		if d := &diags[i]; d.Lib != "" && d.File == "" {
			d.File = names[d.Lib]
		}
	}
}

// Check runs the writer's rules over ladder source and reports every
// construct the Logix target cannot express. A parse error is returned as
// err; nil diagnostics means the source writes cleanly.
func Check(src string, libs ...string) ([]Diag, error) {
	m, err := ld.Graph(src, libs...)
	if err != nil {
		return nil, err
	}
	lw := lowerSrc(m, src, Options{Libs: libs, check: true}.withDefaults(m.Name))
	return lw.diags, nil
}

// checkLD lowers ladder source as Check does, for its warnings too.
func checkLD(src string, tags map[string]ProgramTag, libs ...string) (*lowered, error) {
	m, err := ld.Graph(src, libs...)
	if err != nil {
		return nil, err
	}
	return lowerSrc(m, src, Options{Libs: libs, check: true, checkTags: tags}.withDefaults(m.Name)), nil
}

// Write lowers ladder source to an L5X controller export. Diagnostics are
// returned alongside a nil document when any rule fires: the writer never
// emits a project it knows will not build.
func Write(src string, opts Options) ([]byte, []Diag, error) {
	if err := refuseIncomplete(src, opts.Libs...); err != nil {
		return nil, nil, err
	}
	if err := errUploadNotFBD(opts); err != nil {
		return nil, nil, err
	}
	m, err := ld.Graph(src, opts.Libs...)
	if err != nil {
		return nil, nil, err
	}
	if m.Name == "" {
		return nil, nil, fmt.Errorf("logix writer: source declares no PROGRAM")
	}
	opts = opts.withDefaults(m.Name)
	if err := errControllerAttrs(opts); err != nil {
		return nil, nil, err
	}
	lw := lowerSrc(m, src, opts)
	lw.refuseUnsendable()
	if len(lw.diags) > 0 {
		return nil, lw.diags, nil
	}
	return emit(lw, opts), nil, nil
}

// ── lowering ────────────────────────────────────────────────────────────────

// lowered is the Logix-shaped program: tags by scope and rungs of neutral
// text, in order, plus every diagnostic the lowering raised.
type lowered struct {
	// cs is what the POU's constant expressions may name (presetconst.go).
	cs    *constScope
	model *ld.Model
	opts  Options
	diags []Diag
	// allows: the @allow pragmas that switch a Logix warning off.
	allows []lint.TargetAllow
	// warns: the warnings written (pairStateUsed), for naut check and the
	// editor (CheckProgramWarnings); Options.Warn gets them as they come.
	warns []Diag
	// pairWarned: the pair-state warning went out (PairStateWarning).
	pairWarned bool
	// pairOff, strOff: the same, for one that was switched off.
	pairOff bool
	strOff  map[string]bool

	vars     map[string]ld.VarDecl // by lower-cased name
	ctrlTags []tagDef
	progTags []tagDef
	rungs    []rungOut
	// sideRungs is the side program's routine (side.go).
	sideRungs []rungOut

	// presetVars are TIME/integer variables that feed a preset (the only
	// place a TIME is allowed); genNames guards generated tag names.
	presetVars map[string]bool
	// computedIdx names the arrays of blocks some call indexes with a
	// variable. Their elements' presets go through MOVE helpers at every
	// call, literal index or not: a preset in the tag's data is set once,
	// while a nautilus call binds PT each time — and a MOVE for the
	// variable-indexed call would otherwise overwrite a literal-indexed
	// element's preset for good (found on Echo, 2026-10-03). A
	// literal-indexed element still carries its preset in the tag's data
	// too: that is its value from download until its first call.
	computedIdx map[string]bool
	presetCalls map[string]presetCall // onePreset: the first call's preset of each block
	// movedPre names the blocks whose PRE a MOVE in the logic writes (a
	// preset from a variable, a computed index): never a code value.
	movedPre map[string]bool
	// preOf maps a variable the @logix pre-of: pragma names to the
	// instance whose .PRE it stands for (preof.go).
	preOf map[string]preAlias
	// resetRES names the counters whose @logix pragma says reset: RES,
	// with the pragma's declaration line, -1 once a rung has written it.
	resetRES   map[string]int
	resetAfter map[string]bool // those of them that are timers (reset: after)
	genNames   map[string]string
	// genMarkers maps a generated bit to the header marker (edge-rung,
	// en-rung) of the rung that took it, for the clash's diagnostic.
	genMarkers map[string]string
	// strTypes are the libraries' aliases of STRING, usedStr the ones a
	// declaration uses (their <DataType>s), strWarned the instructions
	// that warned logix/string-unmeasured (strings.go).
	strTypes  map[string]*strType
	usedStr   map[string]*strType
	strWarned map[string]bool
	// strInits counts the string values refused (#1842): an unnamed
	// manifest tag holding one is refused by name, not left out
	// (declareUnnamed), since its value would be lost.
	strInits int
	// noted: the block pragma warnings given (blockAllows), once each.
	noted map[string]bool
	// root is the program's lowering for a block body's (child): where
	// its string warnings go.
	root *lowered
	// declAttrs are the @logix attributes of the declaration being lowered,
	// for addTag to put on the tag it makes.
	declAttrs *pragma.Found
	// pragmas caches each source's @logix pragmas by declaration line (on the root).
	pragmas map[string]map[int]pragma.Found
	// types are the UDTs resolved so far (nil: known bad); rawTypes the
	// TYPE declarations found in the libraries (types.go).
	types    map[string]*udt
	rawTypes map[string]*st.TypeDecl
	// allDecls is every TYPE the libraries declare, for flattening STRUCT
	// EXTENDS.
	allDecls []st.TypeDecl
	// typeSrc is the library source each raw type is declared in, for
	// its descriptions (types.go).
	typeSrc map[string]*fbcatalog.CommentSrc
	// declName and declDesc are the declaration being lowered and the
	// description its trailing comment gives (declDescription).
	declName, declDesc string
	// enums are the enumerations the libraries declare, by ir.NameKey
	// (enum.go): DINT tags, their members integers.
	enums map[string]*ir.EnumDef
	// structTypes are the STRUCT types as the compiler resolves them, by
	// ir.NameKey (enum.go): a UDT's start value comes from here.
	structTypes map[string]*ir.Type
	// st marks a Structured Text program: block instances are FBD
	// structures, TIME is a DINT, and the routine is stLines.
	st      bool
	stLines []string
	// stTree is the same routine as the tree renders it; stSrc its own text
	// (stcheck.go). The finished stLines are checked against stTree.
	stTree []string
	stSrc  *stSource
	// src is the program source (a ladder file may declare blocks of its
	// own); aois the Add-On Instructions resolved so far (nil: known
	// bad), aoiOrder the ones to emit, in first-use order; inAOI marks a
	// block body being lowered (aoi.go).
	src      string
	aois     map[string]*aoiDef
	aoiOrder []*aoiDef
	inAOI    bool
	// libIx indexes what the libraries declare (aoi.go).
	libIx *libIndex
	// clocks are the LOCAL_TIME instances declared, clockUsed those a
	// call or a member read needs as a tag (system.go).
	clocks, clockUsed map[string]bool
	// clockFold: the instances whose calls fold into a GSV into the
	// import's array (planClocks).
	clockFold map[string]bool
}

// blockType is the Logix structure behind a block instance: TIMER and
// COUNTER on a ladder rung, FBD_TIMER and FBD_COUNTER in an ST routine.
func (lw *lowered) blockType(typ string) string {
	if lw.st {
		return stBlockTypes[strings.ToUpper(typ)]
	}
	return blockTypes[strings.ToUpper(typ)]
}

// tagDef is one Logix tag to emit.
type tagDef struct {
	Name     string
	DataType string // BOOL SINT INT DINT REAL LREAL TIMER COUNTER
	Dim      int    // 0 scalar, n = Dimensions="n"
	Value    string // scalar initial value in Logix spelling ("0", "85.0"); "" = zero
	// Elems are an array's initial values in Logix spelling, from index
	// 0; an element past the end is zero.
	Elems  []string
	Preset int64 // TIMER.PRE / COUNTER.PRE
	// PresetLit marks Preset as a literal from the call (PT := T#2S), which
	// lives only in the tag's data: a value the program decides
	// (CodeValues). A preset a MOVE sets is in the logic instead.
	PresetLit bool
	// Timer is a global timer's starting state from the manifest's init:
	// (timerinit.go): ACC and the EN, TT and DN bits. nil starts them at 0.
	Timer *timerState
	// Presets holds per-element presets for an array of timers or counters
	// (Dim > 0), keyed by index; elements not present preset to 0.
	Presets map[int]int64
	Scope   string // "" controller, else the program
	Desc    string
	Line    int
	// Struct is set for a tag of a user-defined type; Init its manifest
	// initial value (a map of members), when any.
	Struct *udt
	Init   any
	// Message is a MESSAGE tag's parameters, from the READ or WRITE call
	// that sends it (msg.go); nil until a rung calls it.
	Message *msgParams
	// AOI marks an Add-On Instruction instance; AOIData is its data
	// (aoidata.go).
	AOI     bool
	AOIData []aoiMember
	// Alias makes the tag a Logix alias tag of this operand (an I/O point,
	// another tag); it carries no data of its own.
	Alias string
	// ext and radixOv are the tag's carried ExternalAccess and Radix ("" is
	// Logix's default: Read/Write, the type's usual radix).
	ext, radixOv string
	// dxid is an alias tag's carried DataExchangeId ("" for none).
	dxid string
	// Constant is the tag's Constant="true" (a @logix constant: true on a
	// program tag, or the tag file's logix: constant).
	Constant bool
	// constSrc says where Constant came from (a pragma line, the tag file).
	constSrc string
	// noData writes the tag without its data: an online edit's context
	// tag (onlineTags).
	noData bool
	// Str marks a string (strings.go). StrText is its initial value, the
	// text itself; "" writes the tag with no data, which Logix reads as
	// empty.
	Str     bool
	StrText string
}

// rungOut is one emitted rung.
type rungOut struct {
	Comment string
	Text    string // neutral text without the trailing ';'
	Source  string // the nautilus rung it came from
	Line    int
	// ahead is what a rung the writer sets ahead of its rung serves: the
	// block a preset MOVE or a reset is for, the bit an edge's one-shot
	// gives the rung (checkLate). "" for any other rung.
	ahead string
	// reset is the counter a reset rung (rungCtx.mid) resets.
	reset string
}

func lowerSrc(m *ld.Model, src string, opts Options) *lowered {
	lw := &lowered{model: m, opts: opts, vars: map[string]ld.VarDecl{},
		presetVars: map[string]bool{}, computedIdx: map[string]bool{}, genNames: map[string]string{}, aois: map[string]*aoiDef{},
		clocks: map[string]bool{}, clockUsed: map[string]bool{}}
	lw.loadTypes()
	lw.src = src
	lw.headerStrings(src)
	// A program's @allow of a warning rule its own rungs raise (a rung
	// kept as Logix text); a block's are read with its source.
	lw.allows, _ = logixAllows(src)
	for _, v := range m.Vars {
		if v.POU != "" {
			continue // a block's own; lowered with the block (aoi.go)
		}
		lw.vars[strings.ToLower(v.Name)] = v
	}
	implicit := lw.implicitLadder(src)
	for _, v := range implicit {
		lw.vars[strings.ToLower(v.Name)] = v
	}
	// Presets are found before tags are typed, because a TIME variable is
	// legal only when every use of it is a preset.
	for _, r := range m.Rungs {
		if r.POU == "" {
			lw.scanPresets(r.Elements)
		}
	}
	cs := fbcatalog.NewCommentSrc(src)
	for _, v := range m.Vars {
		if v.POU == "" {
			lw.declName, lw.declDesc = strings.ToLower(v.Name), lw.declDescription(cs, m.Vars, v)
			lw.declare(v)
		}
	}
	lw.declName, lw.declDesc = "", ""
	for _, v := range implicit {
		lw.declare(v)
	}
	lw.declareUnnamed()
	lw.declareCarriedMessages()
	lw.checkControllerScoped()
	lw.checkHardware()
	lw.checkConstantWritesLD(m)
	notes := lw.notesByLine()
	lw.planClocks(m.Rungs, "")
	lw.checkPreOfInstances()
	for _, r := range m.Rungs {
		if r.POU != "" {
			continue
		}
		lw.rung(r, notes[r.Line])
	}
	lw.checkPreOfBound()
	lw.checkResetBound()
	lw.dropUnusedClocks()
	lw.checkMessages()
	lw.checkCarriedMessages()
	lw.programTagsBack()
	lw.side()
	lw.namesForLogix()
	return lw
}

// headerStrings refuses what the ST lexer cannot read in a ladder file:
// a string literal left open (`'abc$'`, the $' an escaped quote), an
// escape IEC has not got, a comment never closed. The ladder's
// declaration scanner is forgiving, for editors: it drops such a
// declaration, and the writer would give the controller a program with
// the tag missing and no word said (#1879). naut check reads the file
// through the same lexer; a well-formed ladder file lexes clean, rungs
// and all.
func (lw *lowered) headerStrings(src string) {
	_, errs := st.LexErrors(src)
	for _, e := range errs {
		lw.diag(ruleInit, e.Pos.Line, "", "line %d:%d: %s; the declaration is not read, so nothing is written", e.Pos.Line, e.Pos.Col, e.Msg)
	}
}

func (lw *lowered) diag(rule string, line int, rung, format string, a ...any) {
	d := Diag{Rule: rule, Line: line, Rung: rung, Message: fmt.Sprintf(format, a...)}
	// An operand checked twice on its way through a lowering reports once.
	for _, prev := range lw.diags {
		if prev == d {
			return
		}
	}
	lw.diags = append(lw.diags, d)
}

// notesByLine maps a rung's header line to the `//` note run that sits
// directly above it. Logix has one comment per rung, so the note and the
// header's (* … *) text travel together.
func (lw *lowered) notesByLine() map[int]string {
	out := map[int]string{}
	for _, c := range lw.model.Comments {
		out[c.EndLine+1] = c.Text
	}
	return out
}

// rungComment joins a rung's note run and header comment the way the
// comparator expects to find them in the L5X. A lint pragma
// (`(* @allow LD006: … *)`) is a setting for naut check, not rung
// documentation, so it never reaches the controller.
func rungComment(notes, header string) string {
	header = pragma.StripOneShots(pragma.StripLimit(header))
	if lint.IsPragma(header) {
		header = ""
	}
	if strings.Contains(notes, "@allow") {
		var keep []string
		for _, l := range strings.Split(notes, "\n") {
			if !lint.IsPragma(l) {
				keep = append(keep, l)
			}
		}
		notes = strings.Join(keep, "\n")
	}
	switch {
	case notes != "" && header != "":
		return notes + "\n" + header
	case notes != "":
		return notes
	default:
		return header
	}
}

// ── declarations ────────────────────────────────────────────────────────────

var (
	arrayRe = regexp.MustCompile(`(?i)^ARRAY\s*\[\s*(-?\d+)\s*\.\.\s*(-?\d+)\s*(,[^\]]*)?\]\s*OF\s+([A-Za-z_][A-Za-z0-9_]*)$`)
	nameRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// scalarTypes maps nautilus element types onto Logix atomic types. The
// width comes from the declaration, which is the whole reason the writer
// reads the graph and not the IR.
var scalarTypes = map[string]string{
	"BOOL": "BOOL", "SINT": "SINT", "INT": "INT", "DINT": "DINT",
	"REAL": "REAL", "LREAL": "LREAL",
}

const arrayInitRefused = "an array initializer is written only for a program's own one-dimensional array of BOOL, SINT, INT, DINT, REAL or LREAL; this array would download as zeros, so set its values from logic or the HMI"

// arrayLits folds a program array's `[...]` initial value (repeat counts
// and library constants included) to one Logix literal per element of
// Logix type typ.
func (lw *lowered) arrayLits(v ld.VarDecl, typ string) ([]string, string) {
	p, err := st.Parse("PROGRAM nautilus_init\nVAR a : " + v.Type + " := " + v.Init + "; END_VAR\nEND_PROGRAM\n")
	if err != nil {
		return nil, "initial value: " + err.Error()
	}
	cs := lw.scope()
	text, why := declInit(cs.file, p.VarBlocks, p.VarBlocks[0].Variables[0], cs.libs)
	if why != "" {
		return nil, why
	}
	var lits []string
	for i, e := range strings.Split(strings.Trim(text, "[]"), ", ") {
		lit, ok := literal(typ, e)
		if !ok {
			return nil, fmt.Sprintf("element %d: initial value %q is not a literal the Logix tag can carry", i, e)
		}
		lits = append(lits, lit)
	}
	return lits, ""
}

// blockTypes are the standard blocks with a Logix structure behind them.
// TONR is the Logix dialect's resettable timer (internal/dialect): a TIMER
// with a RES rung ahead of the timer's.
var blockTypes = map[string]string{"TON": "TIMER", "TOF": "TIMER", "TONR": "TIMER", "CTU": "COUNTER", "READ": "MESSAGE", "WRITE": "MESSAGE"}

func (lw *lowered) declare(v ld.VarDecl) {
	scope := ""
	switch strings.ToUpper(v.Section) {
	case "VAR_EXTERNAL":
	case "VAR":
		scope = lw.opts.Program
		if lw.controllerScoped(v.Name) {
			scope = ""
		}
	default:
		lw.diag(ruleVarSection, v.Line, "", "%s %s: only VAR (program tags) and VAR_EXTERNAL (controller tags) have a Logix home; a program takes no parameters", v.Section, v.Name)
		return
	}
	// The manifest seeds a controller tag the program declares
	// VAR_EXTERNAL, never a program variable written at controller scope.
	external := strings.EqualFold(v.Section, "VAR_EXTERNAL")
	if lw.pulseInstance(v) {
		// Not a tag, so no tag name either: its call is an ONS on the
		// storage bit its rung's header names (pulse.go).
		if v.Init != "" {
			lw.diag(ruleInit, v.Line, "", "%s: an R_TRIG written as an ONS takes no initializer; its storage bit is the header's", v.Name)
		}
		return
	}
	if !lw.checkTagName(v.Name, external, v.Line) {
		return
	}
	typ := strings.TrimSpace(v.Type)
	if !external && !lw.inAOI && v.POU == "" && lw.src != "" {
		// A program tag's @logix pragma (ExternalAccess, Radix, Constant).
		if pf, has := lw.pragmaAt(lw.src, v.Line); has && lw.takeReset(&pf, v) {
			if !lw.checkPragmaFor(pf, v.Type, "tag "+v.Name, false, true, "external-access", "radix", "constant", "pre-of") {
				return
			}
			if pf.PreOf != "" {
				lw.notePreOf(v, pf)
				return
			}
			if scope == "" {
				lw.diag(rulePragma, pf.Line, "", "%s: a controller-scoped tag takes its Logix attributes from the tag file's logix: key, not from a @logix pragma on a VAR (one source per tag); move the attributes there", v.Name)
				return
			}
			lw.declAttrs = &pf
			defer func() { lw.declAttrs = nil }()
		}
	}
	if external && lw.blockType(strings.ToUpper(typ)) == "MESSAGE" {
		// A global block instance (a tag holding a block, called by one
		// program, #1661) is a controller-scoped tag of the block's
		// Logix type: a TIMER, a COUNTER or the Add-On Instruction, below.
		// A MESSAGE's parameters are its sending rung's, so it stays in
		// the program that sends it.
		lw.diag(ruleGlobalInstance, v.Line, "", "%s : %s is a global READ/WRITE instance; the Logix writer writes a message as a tag of the program that sends it: declare it VAR there", v.Name, typ)
		return
	}
	dim := 0
	if m := arrayRe.FindStringSubmatch(typ); m != nil {
		lo, _ := strconv.Atoi(m[1])
		hi, _ := strconv.Atoi(m[2])
		if m[3] != "" {
			lw.diag(ruleArrayShape, v.Line, "", "%s: multi-dimensional arrays are not in the v1 subset; declare one array per dimension", v.Name)
			return
		}
		if lo != 0 {
			lw.diag(ruleArrayShape, v.Line, "", "%s: Logix arrays start at 0, this one starts at %d; declare ARRAY [0..%d]", v.Name, lo, hi-lo)
			return
		}
		if v.Init != "" && (external || lw.inAOI || scalarTypes[strings.ToUpper(m[4])] == "") {
			lw.diag(ruleArrayInit, v.Line, "", "%s: %s", v.Name, arrayInitRefused)
			return
		}
		dim = hi + 1
		typ = m[4]
	}
	u := strings.ToUpper(typ)
	if dim > 0 && u == "BOOL" && dim%32 != 0 {
		lw.diag(ruleArrayShape, v.Line, "", "%s: a Logix BOOL array's size must be a multiple of 32; declare ARRAY [0..%d] OF BOOL", v.Name, (dim/32+1)*32-1)
		return
	}
	init := v.Init
	var elems []any
	var mval any // the manifest's init: as YAML gave it
	manifest := false
	if init == "" && external {
		if iv, _, ok := ir.Lookup(lw.opts.Inits, v.Name); ok && iv != nil {
			if list, isList := iv.([]any); isList && dim > 0 {
				elems = list // an array's manifest init: its elements
			} else {
				init, manifest, mval = fmt.Sprint(iv), true, iv
			}
		}
	}
	if _, isStr := lw.stringType(typ); isStr {
		// A manifest's init: is the text itself, a declaration's a
		// literal ('' empty).
		text := init
		if _, isText := mval.(string); manifest && !isText {
			// A number, a bool, a date or a map is not text: spelled with
			// fmt it would not be the value written (007 reads 7).
			lw.top().strInits++
			lw.diag(ruleInit, v.Line, "", "%s: init: %s is a %T, not text; a string tag's init: is quoted text (init: \"…\")", v.Name, clipText(init), mval)
			return
		}
		if !manifest && strings.TrimSpace(init) != "" {
			var ok bool
			if text, ok = stringLiteralText(init); !ok {
				lw.top().strInits++
				lw.diag(ruleInit, v.Line, "", "%s: initial value %s is not a '…' string literal the Logix tag can carry", v.Name, strings.TrimSpace(init))
				return
			}
		}
		if text != "" && lw.inAOI {
			// An Add-On Instruction's local: its DefaultData is not
			// measured on a controller, so its value is refused, never
			// dropped.
			lw.top().strInits++
			lw.diag(ruleInit, v.Line, "", "%s: a string starts empty on this target (#1842); an initial value is not written", v.Name)
			return
		}
		dt, ok := lw.useStringType(typ, dim, v.Line, v.Name)
		if !ok {
			return
		}
		if why := lw.stringInitFits(typ, text); why != "" {
			lw.top().strInits++
			lw.diag(ruleInit, v.Line, "", "%s: initial value %s: %s", v.Name, clipText(text), why)
			return
		}
		lw.addTag(tagDef{Name: v.Name, DataType: dt, Scope: scope, Line: v.Line, Str: true, StrText: text})
		return
	}
	var lits []string // a declaration's [...], as literals
	if dim > 0 && init != "" {
		var why string
		if lits, why = lw.arrayLits(v, scalarTypes[u]); why != "" {
			lw.diag(ruleInit, v.Line, "", "%s: %s", v.Name, why)
			return
		}
	}
	switch {
	case lits != nil:
		lw.addTag(tagDef{Name: v.Name, DataType: scalarTypes[u], Dim: dim, Elems: lits, Scope: scope, Line: v.Line})
	case scalarTypes[u] != "" && elems != nil:
		if len(elems) > dim {
			lw.diag(ruleInit, v.Line, "", "%s: %d initial values for an array of %d", v.Name, len(elems), dim)
			return
		}
		vals := make([]string, len(elems))
		for i, e := range elems {
			val, ok := literal(u, fmt.Sprint(e))
			if !ok {
				lw.diag(ruleInit, v.Line, "", "%s[%d]: initial value %q is not a literal the Logix tag can carry", v.Name, i, fmt.Sprint(e))
				return
			}
			vals[i] = val
		}
		lw.addTag(tagDef{Name: v.Name, DataType: scalarTypes[u], Dim: dim, Elems: vals, Scope: scope, Line: v.Line})
	case scalarTypes[u] != "":
		val, ok := literal(u, init)
		if !ok {
			lw.diag(ruleInit, v.Line, "", "%s: initial value %q is not a literal the Logix tag can carry", v.Name, init)
			return
		}
		lw.addTag(tagDef{Name: v.Name, DataType: scalarTypes[u], Dim: dim, Value: val, Scope: scope, Line: v.Line})
	case u == "TIME":
		if !lw.presetVars[strings.ToLower(v.Name)] && !lw.st {
			lw.diag(ruleTime, v.Line, "", "%s: TIME has no Logix type; a TIME variable is carried as DINT milliseconds only where it feeds a timer preset (PT := %s)", v.Name, v.Name)
			return
		}
		if dim > 0 {
			lw.diag(ruleTime, v.Line, "", "%s: an array of TIME is not in the v1 subset", v.Name)
			return
		}
		ms := int64(0)
		if v.Init != "" {
			var ok bool
			if ms, ok = parseTime(v.Init); !ok {
				if why := timeWhy(v.Init); why != "" {
					lw.diag(ruleInit, v.Line, "", "%s: %s", v.Name, why)
					return
				}
				lw.diag(ruleInit, v.Line, "", "%s: initial value %q is not a TIME literal (T#10S, T#1h30m, T#500ms)", v.Name, v.Init)
				return
			}
		}
		lw.addTag(tagDef{Name: v.Name, DataType: "DINT", Value: strconv.FormatInt(ms, 10), Scope: scope, Line: v.Line})
	case u == setClockType:
		// Not a tag: every call folds into an SSV (setclock.go).
		if dim > 0 || v.Init != "" || lw.st {
			lw.diag(ruleFB, v.Line, "", "%s: SET_CLOCK is one instance, called on a ladder rung, where it is written as an SSV", v.Name)
		}
	case u == localTimeType:
		if dim > 0 {
			lw.diag(ruleArrayShape, v.Line, "", "%s: an array of LOCAL_TIME is not in the subset; one instance reads the clock for every use", v.Name)
			return
		}
		lw.clocks[strings.ToLower(v.Name)] = true
		lw.addTag(tagDef{Name: v.Name, DataType: "DINT", Dim: 7, Scope: scope, Line: v.Line})
	case lw.blockType(u) == "MESSAGE" && lw.inAOI:
		lw.diag(ruleMessage, v.Line, "", "%s: a READ or WRITE inside a FUNCTION_BLOCK; an Add-On Instruction cannot hold a MESSAGE tag, so call it from the program", v.Name)
	case lw.st && (u == "READ" || u == "WRITE"):
		lw.diag(ruleMessage, v.Line, "", "%s: a READ or WRITE is written as an MSG on a ladder rung; call it from a .ld program", v.Name)
	case lw.blockType(u) != "":
		if v.Init != "" {
			lw.diag(ruleInit, v.Line, "", "%s: a %s instance takes no initializer; the preset comes from the rung (PT := / PV :=)", v.Name, u)
			return
		}
		td := tagDef{Name: v.Name, DataType: lw.blockType(u), Dim: dim, Scope: scope, Line: v.Line}
		if external {
			if iv, _, ok := ir.Lookup(lw.opts.Inits, v.Name); ok && iv != nil {
				if td.DataType != "TIMER" || dim > 0 || lw.st {
					lw.diag(ruleInit, v.Line, "", "%s: a %s instance takes no init:; the preset comes from the rung (PT := / PV :=)", v.Name, u)
					return
				}
				ts, pre, err := timerFromInit(iv)
				if err != nil {
					lw.diag(ruleInit, v.Line, "", "%s: %v", v.Name, err)
					return
				}
				td.Timer, td.Preset = ts, pre
			}
		}
		lw.addTag(td)
	case lw.enumOf(typ) != nil:
		val, ok := lw.enumInit(lw.enumOf(typ), init)
		if !ok {
			lw.diag(ruleInit, v.Line, "", "%s: initial value %q is not a member of %s (members: %s)", v.Name, init, lw.enumOf(typ).Name, enumMembers(lw.enumOf(typ)))
			return
		}
		lw.addTag(tagDef{Name: v.Name, DataType: "DINT", Dim: dim, Value: val, Scope: scope, Line: v.Line})
	case lw.rawTypes[strings.ToLower(u)] != nil:
		udt, ok := lw.resolveType(typ, v.Line, v.Name)
		if !ok {
			return
		}
		if v.Init != "" {
			lw.diag(ruleInit, v.Line, "", "%s: a structure's initial values come from the manifest (init: {member: value}), not the declaration", v.Name)
			return
		}
		var init any
		if external {
			init, _, _ = ir.Lookup(lw.opts.Inits, v.Name)
		}
		if !lw.checkStructInit(v.Name, udt, dim, init, v.Line) {
			return
		}
		lw.addTag(tagDef{Name: v.Name, DataType: udt.Name, Dim: dim, Scope: scope, Line: v.Line, Struct: udt, Init: init})
	case lw.blockSourceExists(typ):
		if dim > 0 {
			lw.diag(ruleArrayShape, v.Line, "", "%s: an array of %s instances is not in the subset; declare one instance per element", v.Name, typ)
			return
		}
		if external && isPIDType(typ) {
			lw.diag(ruleGlobalInstance, v.Line, "", "%s : PID is a global instance, which the Logix writer does not translate yet; declare it VAR in the program that calls it", v.Name)
			return
		}
		a, ok := lw.resolveAOI(typ, v.Line)
		if !ok {
			return
		}
		data, err := lw.instanceData(a, v, external)
		if err != nil {
			lw.diag(ruleInit, v.Line, "", "%s: %v", v.Name, err)
			return
		}
		lw.addTag(tagDef{Name: v.Name, DataType: a.Name, Scope: scope, Line: v.Line, AOI: true, AOIData: data})
	default:
		alt := "the v1 subset is BOOL, SINT, INT, DINT, REAL, LREAL, TON, TOF, CTU, STRUCT types and enumerations (as DINT) declared in a library, and FUNCTION_BLOCKs (as Add-On Instructions)"
		switch u {
		case "TP", "CTD", "CTUD":
			alt = "its IEC load/reset semantics differ from the Logix instruction; " + alt
		case "R_TRIG":
			alt = pulseAlt(v.Name)
		case "F_TRIG":
			alt = "use an edge contact (+Name / -Name) in the rung instead"
		case "WORD", "DWORD", "LWORD", "BYTE", "UINT", "UDINT", "USINT", "ULINT", "LINT":
			alt = "Logix has no unsigned or bit-string atomics; declare the signed width (SINT, INT, DINT)"
		}
		lw.diag(ruleType, v.Line, "", "%s: type %s is not in the Logix v1 subset; %s", v.Name, v.Type, alt)
	}
}

// instanceData is an AOI instance's data from its declaration's
// initializer, or for a controller tag the program declares VAR_EXTERNAL
// (a global instance), the manifest's init:.
func (lw *lowered) instanceData(a *aoiDef, v ld.VarDecl, external bool) ([]aoiMember, error) {
	return instanceInit(a, v.Name, v.Init, external, lw.opts.Inits)
}

// instanceInit is instanceData for either writer: the declaration's
// initializer text, else a global instance's manifest init:.
func instanceInit(a *aoiDef, name, text string, external bool, inits map[string]any) ([]aoiMember, error) {
	var init map[string]string
	var err error
	switch {
	case strings.TrimSpace(text) != "":
		init, err = ParseInit(text)
	case external:
		iv, _, _ := ir.Lookup(inits, name)
		init, err = manifestInit(iv)
	}
	if err != nil {
		return nil, err
	}
	return aoiData(a, init)
}

func (lw *lowered) addTag(t tagDef) {
	if t.Desc == "" && !lw.inAOI { // the manifest's descriptions are the controller tags'
		t.Desc, _, _ = ir.Lookup(lw.opts.Descs, t.Name)
	}
	if t.Desc == "" && lw.declName != "" && strings.ToLower(t.Name) == lw.declName {
		t.Desc = lw.declDesc
	}
	if lw.declAttrs != nil {
		t.ext, t.radixOv = lw.declAttrs.ExternalAccess, lw.declAttrs.Radix
		if t.Constant = lw.declAttrs.Constant != nil && *lw.declAttrs.Constant; t.Constant {
			t.constSrc = fmt.Sprintf("@logix constant: true on line %d", lw.declAttrs.Line)
		}
	}
	if t.Scope == "" {
		t.Alias, _, _ = ir.Lookup(lw.opts.Aliases, t.Name)
		if a, _, ok := ir.Lookup(lw.opts.LogixAttrs, t.Name); ok && lw.declAttrs == nil && !lw.inAOI {
			t.ext, t.radixOv, t.Constant, t.dxid = a.ExternalAccess, a.Radix, a.Constant, a.DataExchangeID
			if a.Constant {
				t.constSrc = "tag file logix: key"
			}
		}
		lw.ctrlTags = append(lw.ctrlTags, t)
	} else {
		lw.progTags = append(lw.progTags, t)
	}
}

// checkName enforces Logix tag naming: 40 characters at most, a letter or
// underscore first, and no consecutive or trailing underscores.
func (lw *lowered) checkName(name string, line int, rung string) bool {
	return lw.checkNameAs(name, name, "", line, rung)
}

// checkTagName is checkName for a tag the program declares. A tag that is a
// Logix program's own (Options.ProgramTags) is judged by its name there:
// <Program>_<Tag> is nautilus's name for it, and never reaches Logix.
func (lw *lowered) checkTagName(name string, external bool, line int) bool {
	if external {
		for _, tags := range []map[string]ProgramTag{lw.opts.ProgramTags, lw.opts.checkTags} {
			if pt, ok := tags[strings.ToLower(name)]; ok {
				return lw.checkNameAs(programTagShown(name, pt), pt.Name, strings.TrimSuffix(name, pt.Name), line, "")
			}
		}
	}
	return lw.checkName(name, line, "")
}

// checkNameAs judges name, the one Logix gets, and reports it as shown.
// prefix is what nautilus's name has ahead of it.
func (lw *lowered) checkNameAs(shown, name, prefix string, line int, rung string) bool {
	return lw.checkNameKind(shown, name, prefix, line, rung, false)
}

// checkMemberName is checkName for a member of a type, which takes every
// word of the language but TRUE and FALSE.
func (lw *lowered) checkMemberName(name string, line int) bool {
	return lw.checkNameKind(name, name, "", line, "", true)
}

func (lw *lowered) checkNameKind(shown, name, prefix string, line int, rung string, member bool) bool {
	operator, logixName := l5x.OperatorName, l5x.LogixName
	if member {
		operator, logixName = l5x.MemberOperatorName, l5x.LogixMemberName
	}
	if word, ok := operator(name); ok {
		lw.diag(ruleName, line, rung, "%s", operatorWhy(shown, word))
		return false
	}
	name = logixName(name)
	// A program's own tag is judged by its name on the controller too: a
	// Logix program has no tag called If, so an imported project has none,
	// and one written by hand is refused whoever names it.
	if !member && l5x.ReservedWord(name) {
		lw.diag(ruleName, line, rung, "%s", reservedWhy(shown, strings.ToUpper(name)))
		return false
	}
	switch {
	case !nameRe.MatchString(name):
		lw.diag(ruleName, line, rung, "%s: a Logix tag name is letters, digits and underscores, starting with a letter or underscore; rename it", shown)
	case len(name) > 40:
		lw.diag(ruleName, line, rung, "%s: a Logix tag name is at most 40 characters, this one is %d; rename it shorter", shown, len(name))
	case strings.Contains(name, "__") || strings.HasSuffix(name, "_"):
		lw.diag(ruleName, line, rung, "%s: a Logix tag name cannot have consecutive or trailing underscores; rename it, e.g. %s", shown, prefix+tidyUnderscores(name))
	default:
		return true
	}
	return false
}

// tidyUnderscores is name with each run of underscores collapsed to one and
// the trailing ones dropped: the rename a logix/name diagnostic suggests.
func tidyUnderscores(name string) string {
	for strings.Contains(name, "__") {
		name = strings.ReplaceAll(name, "__", "_")
	}
	if t := strings.TrimRight(name, "_"); t != "" {
		return t
	}
	return name
}

// enumMembers lists an enumeration's members, for a diagnostic.
func enumMembers(e *ir.EnumDef) string {
	names := make([]string, len(e.Members))
	for i, m := range e.Members {
		names[i] = m.Name
	}
	return strings.Join(names, ", ")
}

// genTag declares a generated program tag (edge storage, edge output). The
// name is a pure function of the rung and reference, so a regeneration of
// unchanged source yields the same tags and the project does not drift.
func (lw *lowered) genTag(name string, line int, rung string) {
	lw.genTagMarked(name, line, rung, "")
}

// genTagMarked is genTag for a bit of a rung whose header names the rung
// its generated bits are named after, marker that marker's text
// (pragma.EdgeRungMarker, pragma.EnRungMarker), "" for none: a clash then
// names the marker, which a copied rung carries.
func (lw *lowered) genTagMarked(name string, line int, rung, marker string) {
	key := strings.ToLower(name)
	if first, ok := lw.genNames[key]; ok {
		// Two one-shots (or two enable helpers) on one storage bit would
		// each see the other's edge; the names collide when a rung name
		// and a reference run together (rung r with a_X, rung r_a with
		// X) or a reference ends in a counter suffix (X and X_2), or when
		// a marker names a rung with the same edge or call (a copied rung
		// keeps its marker).
		var marks, kinds []string
		for _, m := range []struct{ rung, text string }{{first, lw.genMarkers[key]}, {rung, marker}} {
			if m.text == "" {
				continue
			}
			marks = append(marks, fmt.Sprintf("rung %s's (* %s *)", m.rung, m.text))
			if f := strings.Fields(m.text); len(f) > 1 && !slices.Contains(kinds, f[1]) {
				kinds = append(kinds, f[1])
			}
		}
		fix := "rename a rung or a reference"
		if len(marks) > 0 {
			fix = "rename a rung or a reference, or change or remove the " + strings.Join(kinds, " or ") + " marker that names the bit, " + strings.Join(marks, " or ")
		}
		lw.diag(ruleName, line, rung, "generated tag %s is already the storage of another instruction (rung %s): two instructions would share one bit; %s", name, first, fix)
		return
	}
	lw.genNames[key] = rung
	if marker != "" {
		if lw.genMarkers == nil {
			lw.genMarkers = map[string]string{}
		}
		lw.genMarkers[key] = marker
	}
	if len(name) > 40 {
		lw.diag(ruleName, line, rung, "generated tag %s is %d characters (Logix allows 40); shorten the rung name or the reference", name, len(name))
		return
	}
	if _, clash := lw.vars[strings.ToLower(name)]; clash {
		lw.diag(ruleName, line, rung, "generated tag %s clashes with a declared variable; rename one", name)
		return
	}
	lw.addTag(tagDef{Name: name, DataType: "BOOL", Scope: lw.opts.Program, Line: line})
}

// ── literals ────────────────────────────────────────────────────────────────

var (
	numRe = regexp.MustCompile(`^-?\d+(\.\d+)?([eE][-+]?\d+)?$`)
)

// timeLiteral reads an IEC TIME literal (T#10S, TIME#1h30m, T#500ms,
// T#1.5s; LT# and LTIME# alike, as nautilus holds an LTIME as a TIME) as
// whole milliseconds, exactly, with nautilus's own reader
// (ir.ParseDurationWhole, #1811). isTime is whether s has a time prefix
// at all; why says why one is refused, as a phrase ("finer than the
// millisecond a TIME holds"): finer than a millisecond, not a duration,
// negative (Logix keeps a TIME as a timer preset, which cannot be), or
// beyond the DINT of milliseconds Logix keeps a TIME in (about 24.8 days).
func timeLiteral(s string) (ms int64, isTime bool, why string) {
	s = strings.TrimSpace(s)
	pre, payload, ok := strings.Cut(s, "#")
	switch strings.ToUpper(pre) {
	case "T", "TIME", "LT", "LTIME":
	default:
		return 0, false, ""
	}
	if !ok || payload == "" || strings.Contains(payload, "#") {
		return 0, true, "not a duration" // T#, T#T#5s
	}
	if strings.Trim(strings.ReplaceAll(payload, "_", ""), "0123456789") == "" {
		return 0, true, "without a unit: write T#" + payload + "ms"
	}
	ms, err := ir.ParseDurationWhole(payload)
	if err != nil {
		return 0, true, err.Error()
	}
	if ms < 0 {
		return 0, true, "negative, which a Logix timer preset cannot be"
	}
	if ms > math.MaxInt32 {
		return 0, true, "beyond the DINT of milliseconds Logix keeps a TIME in (about 24.8 days)"
	}
	return ms, true, ""
}

// parseTime is timeLiteral for a caller that refuses what it does not
// read: ok only for a time literal Logix holds exactly.
func parseTime(s string) (int64, bool) {
	ms, isTime, why := timeLiteral(s)
	return ms, isTime && why == ""
}

// timeWhy says why a time literal is refused, as a sentence, or ""
// (not one, or one Logix holds).
func timeWhy(s string) string {
	if _, _, why := timeLiteral(s); why != "" {
		return "the time literal " + strings.TrimSpace(s) + " is " + why
	}
	return ""
}

// literal renders a nautilus initializer in the spelling the Logix tag's
// Decorated value takes. Empty means the type's zero.
func literal(typ, init string) (string, bool) {
	init = strings.TrimSpace(init)
	if init == "" {
		return "", true
	}
	if i := strings.Index(init, "#"); i > 0 && !strings.ContainsAny(init[:i], "0123456789") {
		// a typed literal: INT#5, REAL#1.5, BOOL#TRUE; a time literal is
		// not one (T#500 is no DINT 500).
		if _, isTime, _ := timeLiteral(init); isTime {
			return "", false
		}
		init = init[i+1:]
	}
	switch typ {
	case "BOOL":
		switch strings.ToUpper(init) {
		case "TRUE", "1":
			return "1", true
		case "FALSE", "0":
			return "0", true
		}
		return "", false
	case "REAL", "LREAL":
		f, err := strconv.ParseFloat(init, 64)
		if err != nil || realWhy(f, typ) != "" {
			return "", false // NaN, Inf, past a REAL: no Logix value
		}
		return formatReal(f), true
	default:
		n, ok := parseInt(init)
		if !ok {
			return "", false
		}
		if lo, hi, ok := ir.IntRange(typ); ok && (n < lo || n > hi) {
			return "", false // past the tag's SINT/INT/DINT
		}
		return strconv.FormatInt(n, 10), true
	}
}

// parseInt reads a decimal or base#digits integer literal (16#FF, 2#1010),
// underscores allowed.
func parseInt(s string) (int64, bool) {
	s = strings.ReplaceAll(s, "_", "")
	base := 10
	if i := strings.Index(s, "#"); i > 0 {
		b, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, false
		}
		base, s = b, s[i+1:]
	}
	n, err := strconv.ParseInt(s, base, 64)
	return n, err == nil
}

// formatReal spells a float the way a Decorated REAL Value does: shortest
// round-trip digits, always with a decimal point.
func formatReal(f float64) string {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

// sortedKeys is a test aid for deterministic diagnostics.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Language names the source language of a program file, by extension.
func Language(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ld":
		return "ld"
	case ".st":
		return "st"
	case ".fbd":
		return "fbd"
	}
	return ""
}

// WriteProgram lowers a program in whichever language its path says.
func WriteProgram(path, src string, opts Options) ([]byte, []Diag, error) {
	switch Language(path) {
	case "ld":
		return Write(src, opts)
	case "st":
		return WriteST(src, opts)
	case "fbd":
		// An FBD routine goes to the controller as an online routine
		// edit (WriteRoutine); a whole-program download of one is not
		// written yet.
		return nil, nil, fmt.Errorf("%s: an FBD program is written to the controller routine by routine (an online edit); downloading it as a whole program is not in the Logix subset yet", path)
	}
	return nil, nil, fmt.Errorf("%s: only ladder (.ld) and structured text (.st) programs are in the Logix subset", path)
}

// CheckProgramWarnings is CheckProgram plus the warnings a write would give
// (Options.Warn), each on its line: what the writer writes on purpose but
// not as nautilus would. A warning refuses nothing.
func CheckProgramWarnings(path, src string, tags map[string]ProgramTag, libs ...string) (diags, warnings []Diag, err error) {
	diags, warnings, _, err = CheckProgramAll(path, src, tags, libs...)
	return diags, warnings, err
}

// CheckProgramAll is CheckProgramWarnings that also hands back the warnings
// an @allow pragma switched off.
func CheckProgramAll(path, src string, tags map[string]ProgramTag, libs ...string) (diags, warnings, off []Diag, err error) {
	var all []Diag
	diags, all, err = checkProgramWarnings(path, src, tags, libs...)
	for _, d := range all {
		if d.Off {
			off = append(off, d)
		} else {
			warnings = append(warnings, d)
		}
	}
	return diags, warnings, off, err
}

func checkProgramWarnings(path, src string, tags map[string]ProgramTag, libs ...string) (diags, warnings []Diag, err error) {
	if Language(path) == "fbd" {
		w, err := lowerFBD(src, Options{Libs: libs})
		if err != nil {
			return nil, nil, err
		}
		return w.diags, w.warns, nil
	}
	if Language(path) == "st" {
		lw, err := lowerST(src, Options{Libs: libs, checkTags: tags})
		if err != nil {
			return nil, nil, err
		}
		_, notes := logixAllows(src)
		return lw.diags, append(notes, lw.warns...), nil
	}
	if Language(path) == "ld" {
		// A ladder program's own rules do not warn; the blocks it calls
		// do (strings.go). A pragma that names one of the target's
		// errors, or no rule, still says so.
		lw, err := checkLD(src, tags, libs...)
		if err != nil {
			return nil, nil, err
		}
		_, notes := logixAllows(src)
		return lw.diags, append(notes, lw.warns...), nil
	}
	diags, err = CheckProgram(path, src, libs...)
	_, warnings = logixAllows(src)
	return diags, warnings, err
}

// CheckProgram runs the rules for a program in whichever language its
// path says.
func CheckProgram(path, src string, libs ...string) ([]Diag, error) {
	switch Language(path) {
	case "ld":
		return Check(src, libs...)
	case "st":
		return CheckST(src, libs...)
	case "fbd":
		w, err := lowerFBD(src, Options{Libs: libs})
		if err != nil {
			return nil, err
		}
		return w.diags, nil
	}
	return nil, fmt.Errorf("%s: only ladder (.ld) and structured text (.st) programs are in the Logix subset", path)
}

func (lw *lowered) blockSourceExists(name string) bool {
	src, _ := lw.blockSource(name)
	return src != ""
}

// TagAttrs are a tag's Logix-only attributes, as the manifest carries them.
type TagAttrs struct {
	ExternalAccess string // "Read/Write" (default), "Read Only", "None"
	Radix          string // display radix; "" is the type's usual one
	Constant       bool   // Constant="true": logic may not write the tag
	// DataExchangeID is an alias tag's DataExchangeId as uploaded, emitted
	// on the alias tag ("" emits none; a base tag never has one).
	DataExchangeID string
	// Message is a MESSAGE tag's <MessageParameters/> as carried (tag file
	// logix: message:), written back attribute for attribute (carriedmsg.go).
	Message string
}

// ControllerAttributeDefaults are the <Controller> attributes of
// target.logix.controller-attributes the writer emits for a processor at a
// major revision when the manifest says nothing: AutoDiagsEnabled "true"
// and WebServerEnabled "false" where the family's export has them (not a
// CompactLogix 5370's), InhibitAutomaticFirmwareUpdate "0", and no
// DataExchangeId (Logix Designer makes one on import). naut logix import
// writes a key only where the upload differs from these.
func ControllerAttributeDefaults(processor, major string) map[string]string {
	lm, _ := localModuleFor(processor, major)
	return controllerAttrs(lm.Family, nil)
}

// ControllerAttributeRule is the check's ID for a key of
// target.logix.controller-attributes the processor's family has no
// attribute for.
const ControllerAttributeRule = "logix/controller-attributes"

// ControllerAttributeProblem is "" when the processor's <Controller> has
// every attribute attrs names (its family's defaults, or DataExchangeId),
// and otherwise says which one it lacks: a CompactLogix 5370's export has
// neither AutoDiagsEnabled nor WebServerEnabled, so neither is written to
// one. An empty processor is the default, the 1756-L85E; revision is
// major.minor or the major alone.
func ControllerAttributeProblem(processor, revision string, attrs map[string]string) string {
	major, _, _ := strings.Cut(revision, ".")
	def := ControllerAttributeDefaults(processor, major)
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := def[k]; ok || k == "DataExchangeId" {
			continue
		}
		p := strings.TrimSpace(processor)
		if p == "" {
			p = "1756-L85E"
		}
		return fmt.Sprintf("target.logix.controller-attributes: %s: a %s's controller has no such attribute (Logix Designer's export of one carries none); remove it", k, p)
	}
	return ""
}

// errControllerAttrs refuses a write whose controller-attributes name one
// the processor's family does not have (ControllerAttributeProblem).
func errControllerAttrs(o Options) error {
	if p := ControllerAttributeProblem(o.ProcessorType, o.MajorRev, o.ControllerAttrs); p != "" {
		return errors.New(p)
	}
	return nil
}

// controllerAttrs are a family's default <Controller> attributes with
// over laid on them, for the keys the writer carries.
func controllerAttrs(fam *family, over map[string]string) map[string]string {
	out := map[string]string{"InhibitAutomaticFirmwareUpdate": "0"}
	if !fam.TimeSlice {
		out["AutoDiagsEnabled"], out["WebServerEnabled"] = "true", "false"
	}
	for _, k := range []string{"AutoDiagsEnabled", "WebServerEnabled", "InhibitAutomaticFirmwareUpdate", "DataExchangeId"} {
		if v, ok := over[k]; ok {
			out[k] = v
		}
	}
	return out
}
