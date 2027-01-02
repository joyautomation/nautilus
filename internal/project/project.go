// Package project loads a manifest-defined nautilus controller: a directory
// (or embedded archive) holding nautilus.yaml plus IEC program files — the
// no-Go authoring surface. The manifest is pure data and covers what a
// hand-written main.go wires up: tasks, tags by role, the server, and a
// configured field driver. Anything beyond it (custom buses, simulation
// physics, native-Go blocks) is the Go extension tier — the library API
// stays the canonical seam, and this package only transcribes onto it.
package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/alarm/channel"
	"github.com/joyautomation/nautilus/alarm/escalate"
	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/dialect"
	"github.com/joyautomation/nautilus/internal/floatip"
	"github.com/joyautomation/nautilus/internal/plant"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/internal/writable"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// ManifestName is the file that marks a directory as a manifest project.
const ManifestName = "nautilus.yaml"

// Manifest mirrors nautilus.yaml. Field-for-field it is runtime.Options +
// server.Options as data; the yaml decoder runs with KnownFields so a typo
// is an error, not silence.
type Manifest struct {
	Name string `yaml:"name"`
	// Dialect opts the project into a vendor-semantics block library
	// (internal/dialect): "logix" adds TONR and friends, written in
	// nautilus so the runtime, the Logix writer and the L5X importer share
	// one definition. Empty or "nautilus" adds nothing; "siemens" and
	// "codesys" are reserved.
	Dialect string       `yaml:"dialect"`
	Server  ServerConfig `yaml:"server"`
	// PWA names and themes the installed HMI (#722); every field is
	// optional, and an HMI is installable without the section.
	PWA *PWAConfig `yaml:"pwa"`
	// pwaIcon is PWA.Icon's bytes, read by ReadManifest.
	pwaIcon []byte
	// Checkout is the I/O checkout (#719): the sheet's file and the
	// sign-off rule. checkoutSheet is the sheet, read by ReadManifest.
	Checkout      *CheckoutConfig `yaml:"checkout"`
	checkoutSheet any             // the sheet (*checkout.Sheet), read by checkout.go: not in the browser build
	// Cameras are the plant's cameras (#724): each bound to an asset the
	// plant.yaml names; the controller relays them. Checked as rows by
	// ReadManifest, against the plant by CheckCameras.
	Cameras CameraRows `yaml:"cameras"`
	// CameraSnapshots is how long and how much of the pictures kept when an
	// alarm activates (#724): keep-days, max-count, max-mb.
	CameraSnapshots CameraSnapshotsCfg `yaml:"camera-snapshots"`
	// CameraStreams bounds the memory of all live video streams together (#724).
	CameraStreams CameraStreamsCfg `yaml:"camera-streams"`
	Tasks         []TaskConfig     `yaml:"tasks"`
	// TagFiles names files holding additional tags — each a bare YAML
	// sequence of the same tag entries as Tags. This is how a GENERATED
	// tag set stays a separate reviewable artifact instead of a 500-line
	// smear through the file a person edits, and how one project ships to
	// several sites: the site's manifest picks which tag files it wants.
	// Resolved by ReadManifest, so every consumer (Load, the language
	// server, check) sees one composed tag list.
	TagFiles []string    `yaml:"tag-files"`
	Tags     []TagConfig `yaml:"tags"`
	// Wirings, Instances and WiringFiles are struct wiring (#1458,
	// docs/design/one-struct-model.md): where each member of a plain TYPE
	// comes from, and the tags of those types (composeWiring). WiringFiles
	// is the include file: each holds wirings: and instances: and is
	// resolved inside the project like tag-files:.
	Wirings     []wiring.Wiring   `yaml:"wirings"`
	Instances   []wiring.Instance `yaml:"instances"`
	WiringFiles []string          `yaml:"wiring-files"`
	// TagMeta layers HMI documentation onto tags declared elsewhere — keyed
	// by tag name, or by a dotted path (`P101.Speed`) for one field of a
	// UDT tag. Documentation only; it cannot change a tag's role or seed.
	TagMeta map[string]MetaConfig `yaml:"tag-meta"`
	Driver  DriverConfig          `yaml:"driver"`
	// Drivers configures SEVERAL field drivers on one scan — a Modbus bus
	// plus an MQTT feed on the same controller. Each entry is the same
	// shape as driver:, plus an optional name; setting both driver: and
	// drivers: is an error. One entry behaves exactly like driver:.
	Drivers []DriverConfig `yaml:"drivers"`
	// Devices declares field devices by profile (docs/design/device-library.md):
	// each row derives a struct tag typed by its vendored profile, a command
	// tag per writable point and its driver bindings, at load.
	// Plant names the plant model file (plant.yaml, docs/design/plant-model.md):
	// what is in the plant, what feeds what. Mimics and scenes reference its
	// ids with `plant:`. Absent, nothing changes.
	PlantFile string `yaml:"plant"`
	// Style names the style file (style.yaml, internal/hmistyle): what the
	// project set for the things its symbols and screens let it change.
	// naut check and naut hmi build read it; the runtime never does.
	Style string `yaml:"style"`
	// IOList names the I/O list (io.yaml, docs/design/io-list.md): one row
	// per field signal and the modules they land on. Its rows declare their
	// tags and, unless bind: false, bind them to their modules' drivers.
	IOList *IOListConfig `yaml:"io-list"`
	// Requirements names the requirements file (requirements.yaml,
	// docs/design/requirements.md): the numbered statements of what the
	// system must do, which tests cite by ID. naut check reads it; the
	// runtime never does, and naut build leaves it out like the tests.
	Requirements string `yaml:"requirements"`
	// Docs is the header and introduction `naut docs` adds to the generated
	// documents (docsmeta.go). Absent, the documents are unchanged.
	Docs    *DocsConfig      `yaml:"docs"`
	Devices []devbind.Device `yaml:"devices"`
	// DeviceCommands is how the rows make a writable point's command:
	// "tags" (the default for now) a command tag beside the device's struct
	// tag (PUMP_ControlWord), "members" a member of the struct (PUMP.Cmd.
	// ControlWord) with the read-back beside it, the rows produced as
	// struct wiring (docs/design/one-struct-model.md §12).
	DeviceCommands string `yaml:"device-commands"`
	// devices is Devices resolved against profiles/ (ReadManifest).
	devices *devbind.Set `yaml:"-"`
	// wired is the struct wiring resolved (composeWiring); nil when the
	// manifest has none.
	wired *wirebind.Set `yaml:"-"`
	// ioList is the I/O list resolved (composeIOList); nil without io-list:.
	ioList *iobind.Set `yaml:"-"`
	// exprShadows are the expr: members that read a sibling where a
	// project tag of the same name exists (composeWiring): warnings.
	exprShadows []string `yaml:"-"`
	// wiringWarnings: what naut check says about the instances'
	// connections (wiredWarnings).
	wiringWarnings []string `yaml:"-"`
	// wiredAlarms are the instances' alarms and comms-loss alarms
	// (wiredAlarmsOf); nil without instances.
	wiredAlarms *wiredAlarmSet   `yaml:"-"`
	plant       *plant.Plant     `yaml:"-"`
	Sparkplug   *SparkplugConfig `yaml:"sparkplug"`
	OPCUA       *OPCUAConfig     `yaml:"opcua"`
	// Channels are the communication channels the programs' READ and
	// WRITE blocks name by ID (IEC 61131-5): one peer each, reached by one
	// protocol. A driver moves the same tags every scan; a channel moves
	// one variable when a program asks.
	Channels []ChannelConfig `yaml:"channels"`
	// Retain persists operator state (setpoints, online edits) across
	// restarts; Redundancy elects one scanning leader among replicas.
	// Both are wired by `naut run` — check/build/LSP only validate.
	Retain     *RetainConfig     `yaml:"retain"`
	Redundancy *RedundancyConfig `yaml:"redundancy"`
	// Parameters is how operator-tuned setpoint values get back to the
	// repo (#718 slice 2). Absent, nothing is ever written to it.
	Parameters *ParametersConfig `yaml:"parameters"`
	// Audit places the runtime audit journal `naut run` always keeps
	// (#709); absent takes the defaults.
	Audit *AuditConfig `yaml:"audit"`
	// Auth is who may do what (#708): roles, areas, users and service
	// tokens. Absent, writes keep today's rule (the auth token when one is
	// set, else a same-origin request).
	Auth *AuthConfig `yaml:"auth"`
	// authPolicy is Auth compiled (ReadManifest).
	authPolicy *auth.Policy `yaml:"-"`
	// sim is what sim-only took out of this manifest (simManifest).
	sim []SimReplaced
	// Alarms turns BOOL tags into ISA-18.2 alarm state — the active list,
	// acknowledge, shelve, and the journal behind /api/alarms. Absent (the
	// default): no engine, and behaviour identical to before it existed.
	// AlarmFiles mirrors TagFiles exactly, for the same reason: a
	// GENERATED alarm set belongs in its own reviewable artifact, not
	// smeared through the file a person edits. Both are composed by
	// ReadManifest, so check, run and the language server see one set.
	Alarms     *AlarmsConfig `yaml:"alarms"`
	AlarmFiles []string      `yaml:"alarm-files"`
	// Substitutes names the driver-fed inputs a person may run the
	// program on a chosen value for, while the real sensor is bad or
	// wrong (#707): the value, the longest grant, the role.
	Substitutes *SubstitutesConfig `yaml:"substitutes"`
	// Target names a controller this project is DEPLOYED to instead of
	// being run by the nautilus runtime: an Allen-Bradley Logix
	// controller (docs/design/logix-authoring.md) or a Siemens S7-1500
	// (docs/design/siemens-ide.md). With a target set,
	// `naut check` also runs that target's rules, so a construct the
	// target cannot take is a diagnostic on the keystroke that wrote it.
	Target *TargetConfig `yaml:"target"`
	// Check tunes the diagram structure warnings `naut check` and the
	// editor report for ladder, FBD and SFC (lang/lint): thresholds, and
	// rules switched off for the whole project. One POU opts out of a rule
	// with an `(* @allow ID *)` pragma in its header instead.
	Check *CheckConfig `yaml:"check"`
}

// CheckConfig is the manifest's check: section. A field left out keeps its
// default (lang/lint).
//
//	check:
//	  disable: [LD005]      # rules not reported in this project
//	  # a deploy target's warnings too: logix/local-module, logix/pair-state,
//	  # logix/restart, logix/downloads-no-agent, logix/downloads-no-serial,
//	  # logix/st-source, logix/string-unmeasured, logix/verbatim-rung (its writer refuses to switch
//	  # off one of its errors)
//	  # a warning about the project, by its ID: tags/declared-unbound
//	  # or about a screen's look: render/sideways (hmi/render-warning: all)
//	  max-series: 6         # LD003: elements in series on one rung
//	  max-branch-depth: 1   # LD002: how deep ladder branches nest
//	  max-nesting: 2        # FBD001: how deep FBD calls nest
type CheckConfig struct {
	Disable        []string `yaml:"disable"`
	MaxSeries      *int     `yaml:"max-series"`
	MaxBranchDepth *int     `yaml:"max-branch-depth"`
	MaxNesting     *int     `yaml:"max-nesting"`
}

// RenderBlockedRule is the check rule that warns of a request the render
// refused because it left the page's own origin; check.disable takes it
// (naut check reads it).
const RenderBlockedRule = "hmi/render-blocked"

// ManifestWarnings is the naut check warnings about a project as a whole,
// which no @allow pragma reaches: check: disable: takes them. It never
// switches off an error of the same ID.
var ManifestWarnings = map[string]bool{
	"agents/stale":                  true,
	"alarms/ack-link":               true,
	"alarms/warning":                true,
	"auth/warning":                  true,
	"cameras/warning":               true,
	"checkout/warning":              true,
	"comms/untyped-input":           true,
	"devices/command-tags-migrate":  true,
	"devices/no-alarms-section":     true,
	"devices/tags-mode-event":       true,
	"devices/twin-write":            true,
	"diagram/empty-chart":           true,
	"driver/peer-tls":               true,
	"driver/send-budget":            true,
	"driver/shared-host":            true,
	"driver/warning":                true,
	"hmi/render-warning":            true,
	"hmi/stale-build":               true,
	"hmi/warning":                   true,
	"instances/no-alarms-section":   true,
	"manifest/first-task-name":      true,
	"mimics/port-outside":           true,
	"mimics/unpiped":                true,
	"mimics/warning":                true,
	"opcua/anonymous-writes":        true,
	"opcua/writable":                true,
	"plant/asset-base":              true,
	"plant/no-alarms":               true,
	"plant/warning":                 true,
	"lint/allow-no-reason":          true,
	"redundancy/lease":              true,
	"render/allow-unused":           true,
	"render/below-fold":             true,
	"render/contrast":               true,
	"render/crossed-pipe":           true,
	"render/drawing-scrolls":        true,
	"render/outside-drawing":        true,
	"render/overlap":                true,
	"render/pipe-through-text":      true,
	"render/sideways":               true,
	"render/small-drawing":          true,
	"render/small-text":             true,
	"render/unrouted-pipe":          true,
	"scenes/warning":                true,
	"sim/screen-not-judged":         true,
	"retain/global-instance-unkept": true,
	"retain/unkept":                 true,
	"sparkplug/member-unread":       true,
	"sparkplug/writable":            true,
	"sparkplug/write-grant-missing": true,
	"streams/warning":               true,
	"style/contrast":                true,
	"style/dead-option":             true,
	"style/look-alike":              true,
	"style/warning":                 true,
	"substitutes/ack-unread":        true,
	"tag-meta/unknown-tag":          true,
	"tags/alias-undelivered":        true,
	"tags/declared-unbound":         true,
	"tags/time-bare-number":         true,
	"tags/output-untyped-maybe":     true,
	"tags/written-undeclared":       true,
	"tests/skip-expired":            true,
	"wiring/expr-shadows-tag":       true,
	"wiring/retained-memory-unkept": true,
	"wiring/warning":                true,
}

var targetRuleRe = regexp.MustCompile(`(?i)^(logix|siemens)/[a-z0-9-]+$`)

// WarningsDisabled is the ManifestWarnings that check: disable: switches
// off, by ID.
func (c *CheckConfig) WarningsDisabled() map[string]bool {
	out := map[string]bool{}
	if c == nil {
		return out
	}
	for _, id := range c.Disable {
		if l := strings.ToLower(strings.TrimSpace(id)); ManifestWarnings[l] {
			out[l] = true
		}
	}
	return out
}

// TargetDisabled is the rules of one deploy target (logix, siemens) that
// check: disable: switches off, by lower-case ID.
func (c *CheckConfig) TargetDisabled(target string) map[string]bool {
	out := map[string]bool{}
	if c == nil {
		return out
	}
	for _, id := range c.Disable {
		if l := strings.ToLower(id); strings.HasPrefix(l, target+"/") {
			out[l] = true
		}
	}
	return out
}

// Structure is the project's structure-rule settings: the defaults, with
// what check: changes. A nil section is the defaults.
func (c *CheckConfig) Structure() (lint.Config, error) {
	cfg := lint.Defaults()
	if c == nil {
		return cfg, nil
	}
	for _, id := range c.Disable {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(id)), "IO0") {
			// An I/O list rule: naut check reads it (IODisabled).
			if why := ioRuleProblem(id); why != "" {
				return cfg, errors.New(why)
			}
			continue
		}
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(id)), "REQ") {
			// A requirements file rule: naut check reads it (ReqDisabled).
			if why := reqRuleProblem(id); why != "" {
				return cfg, errors.New(why)
			}
			continue
		}
		if strings.TrimSpace(id) == DocsIntroRule || strings.TrimSpace(id) == RenderBlockedRule {
			// A docs: introduction warning: naut check reads it (DocsIntroDisabled).
			continue
		}
		if ManifestWarnings[strings.ToLower(strings.TrimSpace(id))] {
			// A warning about the project: naut check reads it (WarningsDisabled).
			continue
		}
		if strings.Contains(id, "/") {
			// A deploy target's rule: its writer reads it (TargetDisabled),
			// and naut check says when it is not one of its warnings.
			if !targetRuleRe.MatchString(id) {
				return cfg, fmt.Errorf("check.disable: %q is not a rule ID (a structure rule such as LD005, a target's such as logix/local-module or siemens/time-range, or a project warning such as tags/declared-unbound)", id)
			}
			continue
		}
		if !lint.Known(id) {
			ids := make([]string, len(lint.Rules))
			for i, r := range lint.Rules {
				ids[i] = r.ID
			}
			return cfg, fmt.Errorf("check.disable: %q is not a structure rule (the rules are %s)", id, strings.Join(ids, ", "))
		}
		if cfg.Disabled == nil {
			cfg.Disabled = map[string]bool{}
		}
		cfg.Disabled[strings.ToUpper(id)] = true
	}
	for _, t := range []struct {
		key string
		v   *int
		dst *int
	}{
		{"max-series", c.MaxSeries, &cfg.MaxSeries},
		{"max-branch-depth", c.MaxBranchDepth, &cfg.MaxBranchDepth},
		{"max-nesting", c.MaxNesting, &cfg.MaxNesting},
	} {
		if t.v == nil {
			continue
		}
		if *t.v < 0 {
			return cfg, fmt.Errorf("check.%s: %d is negative", t.key, *t.v)
		}
		*t.dst = *t.v
	}
	return cfg, nil
}

// TargetConfig is the deploy target. One kind at a time.
type TargetConfig struct {
	Logix   *LogixTarget   `yaml:"logix"`
	Siemens *SiemensTarget `yaml:"siemens"` // siemens.go
}

// LogixTarget is an Allen-Bradley Logix controller as a deploy target:
// what the L5X writer puts in the project envelope, where logixd reaches
// the controller, and where live values come from.
type LogixTarget struct {
	// Controller is the Logix controller (project) name. Default: the
	// task program's POU name.
	Controller string `yaml:"controller"`
	// Processor is the catalog number (1756-L85E); Revision the firmware
	// "major.minor" (38.11). Defaults match ECHO1.
	Processor string `yaml:"processor"`
	Revision  string `yaml:"revision"`
	// CommPath is the FactoryTalk Linx path logixd uses to reach the
	// controller (AB_ETH-1\10.0.0.5\Backplane\0). Required to deploy.
	CommPath string `yaml:"comm-path"`
	// Serial, when set, pins the controller a download may go to: its
	// serial number (16#00C0_FFEE or decimal) must be the one the
	// controller answers ListIdentity with, or the download is refused.
	// Only a controller the comm path reaches directly can be checked.
	Serial string `yaml:"serial"`
	// Host and Slot are the controller's EtherNet/IP address for live
	// values (`naut logix serve`); Port 0 is 44818.
	Host string `yaml:"host"`
	Slot int    `yaml:"slot"`
	Port int    `yaml:"port"`
	// Agent is the logixd URL. NAUTILUS_LOGIXD_URL overrides it, and the
	// token is NEVER in the manifest — set NAUTILUS_LOGIXD_TOKEN.
	Agent string `yaml:"agent"`
	// Program, Routine and Task name the Logix program, its ladder
	// routine and the task it is scheduled in. Defaults: the POU name,
	// MainRoutine, MainTask.
	Program string `yaml:"program"`
	Routine string `yaml:"routine"`
	Task    string `yaml:"task"`
	// Programs records which program files are which Logix program's
	// routines, when one Logix program became several nautilus programs
	// (`naut logix import` of a program with more than one routine):
	// logixprograms.go. Exclusive with Program and Routine.
	Programs []LogixProgram `yaml:"programs"`
	// Continuous schedules the program in a CONTINUOUS Logix task, as
	// the controller it was imported from did; the task's scan: is then
	// only nautilus's own rate. Default false: a PERIODIC task at scan:.
	Continuous bool `yaml:"continuous"`
	// AllTags writes every manifest tag as a controller tag, whether or
	// not a program names it, as `naut logix import` sets for a project
	// whose tag file is the controller's tag set: a tag only an external
	// client reads or writes is still the controller's. Default false: a
	// tag no program names is not written. A tag with neither type: nor
	// init: has no type to write either way, and an unnamed one whose type
	// the Logix subset lacks (a STRING) is left out.
	AllTags bool `yaml:"all-tags"`
	// ControllerScoped lists program variables written as controller
	// tags rather than program tags, each with the Logix tag's
	// description: a timer or counter the export had at controller scope
	// is a block instance in nautilus, so program-scoped, and the import
	// records it here so the write-back keeps its tag path
	// (AcceptTmr.ACC, not Program:MainProgram.AcceptTmr.ACC).
	ControllerScoped []LogixScoped `yaml:"controller-scoped"`
	// Messages carries, per READ or WRITE instance, what a Logix MSG holds
	// that the block and its channel do not, so the write-back gives the
	// MESSAGE tag back as the import found it. Only what differs from the
	// writer's defaults is listed.
	Messages []LogixMessage `yaml:"messages"`
	// Hardware is an L5X, relative to the project, whose <Modules> section
	// is the controller's I/O configuration: the chassis, its modules, and
	// the adapters and modules beyond it that alias: tags name. The writer
	// carries it into the project verbatim. `naut logix import --project`
	// writes one (hardware.L5X) from an export with I/O modules; a Logix
	// Designer export of the whole project works as it is. Default: none,
	// and the project has the controller's own Local module only.
	Hardware string `yaml:"hardware"`
	// Definitions are the controller's types and Add-On Instructions that
	// no program of the project uses, kept as the controller has them.
	Definitions *LogixDefinitions `yaml:"definitions"`
	// ControllerAttributes are <Controller> attributes the writer cannot
	// know, as `naut logix import` found them: AutoDiagsEnabled and
	// WebServerEnabled ("true" or "false"), InhibitAutomaticFirmwareUpdate
	// ("0" or "1") and DataExchangeId (a GUID in braces). A key is written
	// only where the upload differs from the processor family's default;
	// an absent key is that default. Any other key is refused.
	ControllerAttributes map[string]string `yaml:"controller-attributes"`
	// Side is the side code nautilus adds beside the program, in a Logix
	// program of its own: testing, verification and metrics logic that
	// never touches the user's routine.
	Side *LogixSide `yaml:"side"`
	// Downloads says whether a download confirmed by flags (`naut logix
	// deploy --download --yes --confirm NAME --plan TOKEN`, a script or a
	// pipeline, not a name a person types at a prompt) may go to this controller:
	// "allowed", or "refused", the default. The editor's download and its
	// Run button (naut logix serve) need it too (#1795): its HTTP API can
	// be scripted. Allowed never weakens the download's own checks. Read
	// it with DownloadsAllowed.
	Downloads string `yaml:"downloads"`
	// Writes says whether nautilus may change this controller while it
	// runs: an online edit (the editor's, `naut logix deploy --online`,
	// `naut logix push --comm-path`), a mode change (`naut logix mode
	// run|program|test`) or a tag value (`naut logix serve --project`'s
	// set-value, `naut test --target logix`, #1894). "allowed", or
	// "refused", the default. Independent of Downloads: a download, its
	// Program-mode step and the editor's Run button after it are
	// Downloads'. Reading the controller needs neither. Read it with
	// WritesAllowed.
	Writes string `yaml:"writes"`
}

// LogixDefinitions is target.logix.definitions, as `naut logix import`
// writes it. The Logix writer makes a definition from its nautilus source
// only when a program uses it, so a download would take the others off the
// controller: they go back from File instead, unchanged.
type LogixDefinitions struct {
	// File is an L5X, relative to the project, that holds them as the
	// controller has them, and the definitions they use themselves.
	File string `yaml:"file"`
	// SHA256 is File's hash (line ends as LF). A file that was edited or
	// cut short does not match, and a write is refused.
	SHA256 string `yaml:"sha256"`
	// Sources names each definition that goes back, with the hash of its
	// nautilus source at the import ("" for one that has none): after an
	// edit of the source the file's copy is no longer what the project
	// says. A definition whose line is taken out is no longer carried.
	Sources map[string]string `yaml:"sources"`
	// Tags names each tag whose data goes back as the import's upload had
	// it, the <Data> File keeps of it, with the hash of what the project
	// states of the tag and of its type's sources at the import: after an
	// edit of either the project's value goes. A tag whose line is taken
	// out starts at the project's value.
	Tags map[string]string `yaml:"tags"`
}

func (d *LogixDefinitions) problem() string {
	switch {
	case d == nil:
		return ""
	case strings.TrimSpace(d.File) == "":
		return "file: is missing: it names the L5X `naut logix import` wrote (definitions.L5X)"
	case strings.TrimSpace(d.SHA256) == "":
		return "sha256: is missing: it is the hash of " + d.File + " that `naut logix import` wrote; run the import again"
	}
	return ""
}

// DownloadsAllowed says whether target.logix.downloads lets a download
// confirmed by flags go to this controller. Only "allowed" does; absent
// and "refused" do not, and any other value is an error, never allowed.
func (t *LogixTarget) DownloadsAllowed() (bool, error) {
	switch t.Downloads {
	case "allowed":
		return true, nil
	case "", "refused":
		return false, nil
	}
	return false, fmt.Errorf("target.logix.downloads: %q is neither allowed nor refused (the default)", t.Downloads)
}

// WritesAllowed says whether target.logix.writes lets nautilus change
// the program, the mode or a tag value of the running controller. Only "allowed"
// does; absent and "refused" do not, and any other value is an error,
// never allowed.
func (t *LogixTarget) WritesAllowed() (bool, error) {
	switch t.Writes {
	case "allowed":
		return true, nil
	case "", "refused":
		return false, nil
	}
	return false, fmt.Errorf("target.logix.writes: %q is neither allowed nor refused (the default)", t.Writes)
}

// LogixScoped is one target.logix.controller-scoped entry: a program
// variable and the description its controller tag carries.
type LogixScoped struct {
	Name string `yaml:"name"`
	Desc string `yaml:"desc"`
	// Logix is the tag's ExternalAccess (a block instance has no radix): the
	// tag file does not carry a tag a program declares, so it rides here.
	Logix *LogixTagConfig `yaml:"logix"`
}

// LogixMessage is one target.logix.messages entry: MessageParameters
// attributes, verbatim, for the MESSAGE tag a READ or WRITE instance is
// written back as.
type LogixMessage struct {
	Name             string `yaml:"name"`
	ConnectedFlag    string `yaml:"connected-flag"`    // default "2"
	CacheConnections string `yaml:"cache-connections"` // default: absent
	ConnectionPath   string `yaml:"connection-path"`   // default: from the channel
}

// LogixSide selects the side code.
type LogixSide struct {
	// Heartbeat names a controller DINT incremented once per task scan,
	// which `naut test --target logix` waits on for an exact `scans: n`.
	Heartbeat string `yaml:"heartbeat"`
}

// RetainConfig says where retained state lives. In a cluster the ConfigMap
// is used; anywhere else the file. `retain: {}` takes both defaults.
type RetainConfig struct {
	// File is the JSON file path outside a cluster (default retain.json,
	// beside the controller's working directory).
	File string `yaml:"file"`
	// ConfigMap is the in-cluster store's name (default <name>-retain).
	ConfigMap string `yaml:"configmap"`
}

// ParametersConfig is the manifest's parameters: section (#718).
type ParametersConfig struct {
	// WriteBack: "off" (the default) keeps drift to a report; "patch" has
	// GET /api/parameters/patch hand the plant-ahead values out as a patch
	// to apply by hand; "commit" also has a controller that runs from a git
	// checkout commit them to the repo, a commit per editor, after a quiet
	// period.
	WriteBack string `yaml:"writeBack"`
}

// WriteBack modes.
const (
	WriteBackOff    = "off"
	WriteBackPatch  = "patch"
	WriteBackCommit = "commit"
)

// WriteBackMode is the manifest's write-back mode, "off" when absent.
func (m *Manifest) WriteBackMode() string {
	if m.Parameters == nil || m.Parameters.WriteBack == "" {
		return WriteBackOff
	}
	return m.Parameters.WriteBack
}

// AuditConfig places the runtime audit journal (#709). `naut run` always
// keeps one: every action that changes something, accepted or refused,
// one fsynced line, hash-chained (docs/design/identity-audit.md §4). This
// section only moves it or changes how long its files are kept.
type AuditConfig struct {
	// Path is the journal's directory (default audit, in the working
	// directory, as retain.json is).
	Path string `yaml:"path"`
	// KeepDays is how many days of files are kept (default 365); a
	// negative number keeps every file.
	KeepDays int `yaml:"keep-days"`
	// Sink keeps a copy of the journal elsewhere. "postgres" tails the
	// files into the audit_entries table, catching up after any outage;
	// the files stay the source of truth (#709 PR 9).
	Sink string `yaml:"sink"`
	// DSNEnv names the ENVIRONMENT VARIABLE holding the copy's connection
	// string, never the DSN itself (a manifest is committed). Default
	// NAUTILUS_AUDIT_DB_URL, falling back to DATABASE_URL, the
	// historian's.
	DSNEnv string `yaml:"dsn-env"`
	// AnchorEvery is how often the copy writes an anchor (the journal's
	// head, where the controller's service user cannot rewrite it) when
	// the copy has moved (default 5m). It also anchors at start, after
	// every prune, and at a clean stop (#709 PR 9b).
	AnchorEvery Duration `yaml:"anchor-every"`
}

// DefaultAuditAnchorEvery is audit.anchor-every's default.
const DefaultAuditAnchorEvery = 5 * time.Minute

// AuditAnchorEvery is how often the copy anchors the journal's head.
func (p *Project) AuditAnchorEvery() time.Duration {
	if p.Audit == nil || p.Audit.AnchorEvery == 0 {
		return DefaultAuditAnchorEvery
	}
	return time.Duration(p.Audit.AnchorEvery)
}

// DefaultAuditDSNEnv / FallbackAuditDSNEnv are where the audit journal's
// Postgres copy looks for its connection string when the manifest names
// no variable.
const (
	DefaultAuditDSNEnv  = "NAUTILUS_AUDIT_DB_URL"
	FallbackAuditDSNEnv = "DATABASE_URL"
)

func checkAudit(a *AuditConfig) error {
	if a == nil {
		return nil
	}
	switch a.Sink {
	case "", "postgres":
	default:
		return fmt.Errorf("audit.sink %q: want postgres (omit it for the journal's files alone)", a.Sink)
	}
	if a.DSNEnv != "" && a.Sink == "" {
		return errors.New("audit.dsn-env is set but audit.sink is not: add sink: postgres")
	}
	if a.AnchorEvery != 0 && a.Sink == "" {
		return errors.New("audit.anchor-every is set but audit.sink is not: the anchor is written to the copy; add sink: postgres")
	}
	if a.AnchorEvery != 0 && time.Duration(a.AnchorEvery) < time.Second {
		return fmt.Errorf("audit.anchor-every %s: want at least 1s", time.Duration(a.AnchorEvery))
	}
	return nil
}

// AuditCopyDSN is the connection string of the journal's Postgres copy:
// "" when audit.sink is not postgres, and an error naming the variable
// when it is and the variable is empty.
func (p *Project) AuditCopyDSN(getenv func(string) string) (string, error) {
	if p.Audit == nil || p.Audit.Sink != "postgres" {
		return "", nil
	}
	env := p.Audit.DSNEnv
	if env == "" {
		env = DefaultAuditDSNEnv
	}
	dsn := getenv(env)
	if dsn == "" && p.Audit.DSNEnv == "" {
		dsn = getenv(FallbackAuditDSNEnv)
		env += " (or " + FallbackAuditDSNEnv + ")"
	}
	if dsn == "" {
		return "", fmt.Errorf("audit.sink: postgres, but %s is empty: the connection string is an environment variable, never the manifest", env)
	}
	return dsn, nil
}

// AuditJournal resolves the audit section's defaults: the journal's
// directory and how long its files are kept (negative: forever).
func (p *Project) AuditJournal() (dir string, keep time.Duration) {
	dir, keep = "audit", 365*24*time.Hour
	if p.Audit == nil {
		return dir, keep
	}
	if p.Audit.Path != "" {
		dir = p.Audit.Path
	}
	switch {
	case p.Audit.KeepDays < 0:
		keep = -1
	case p.Audit.KeepDays > 0:
		keep = time.Duration(p.Audit.KeepDays) * 24 * time.Hour
	}
	return dir, keep
}

// RedundancyConfig turns on leader election: replicas of this controller
// elect one scanning leader, the rest stand by. It has two modes:
//
//   - The Kubernetes Lease (no peers:): replicas in a cluster elect through
//     a coordination.k8s.io Lease. Outside a cluster the elector is
//     standalone and always leader, so the same manifest runs on a bench
//     and in the cluster. `redundancy: {}` takes the default lease name.
//   - A redundant pair with a witness (peers: and witness:,
//     docs/design/redundancy.md §2): two controllers and a third voter,
//     without Kubernetes. NAUTILUS_NODE says which of the two this one is.
type RedundancyConfig struct {
	// Lease is the coordination.k8s.io Lease's name without peers:
	// (default: the project name). With peers: it is the lease time
	// (default 1s), a duration: a name there is
	// refused. A pair with a lease of its own gives its witness the same
	// --lease: the witness refuses a lease longer than its own.
	Lease string `yaml:"lease"`
	// Peers names the pair's two controllers, a and b, by their peer
	// listeners (host:port). Both controllers run the same file.
	Peers map[string]string `yaml:"peers"`
	// Witness is the third voter's peer listener (host:port, `naut
	// witness`). Required with peers:.
	Witness string `yaml:"witness"`
	// StateDir is where a pair member keeps its voter state (an absolute
	// path). Default: $STATE_DIRECTORY, which systemd's StateDirectory=
	// sets (naut deploy's /var/lib/nautilus). Never the project tree: a
	// deploy replaces the project.
	StateDir string `yaml:"state-dir"`
	// NetDelay (d_net) is the plant network's assumed one-way delivery
	// bound and SendMargin (m_send) the gap allowed between a send path's
	// gate check and its send (design §3.4): the write gate closes their
	// sum, the fence margin, before the lease ends, and every field write
	// gets the lease left minus NetDelay as its deadline. Unset, both
	// scale with the lease (50 ms and 20 ms at the default 1 s lease). Set,
	// their sum must stay under a quarter of the lease. Pair only.
	NetDelay   Duration `yaml:"net-delay"`
	SendMargin Duration `yaml:"send-margin"`
	// Experimental was the pair's opt-in while #710 was open. A pair no
	// longer needs it; it is still read, so a manifest that has it loads.
	Experimental bool `yaml:"experimental"`
	// PublicURLs are the pair's controllers as a browser reaches them, by
	// node name ({a: https://plc-a.plant.lan, b: …}): where a standby
	// refers a signed-in browser (#708). Without them it names no
	// address: the peer addresses are the pair's, never a browser's.
	PublicURLs map[string]string `yaml:"public-urls"`
	// FloatingIP is an address the leader holds (#716, design §8): added
	// after its write gate opens, with gratuitous ARP, and dropped when the
	// gate closes. Optional for clients (they follow public-urls and the
	// OPC UA ServiceLevel); a PROFINET device will need it. Pair only.
	FloatingIP *FloatingIPConfig `yaml:"floating-ip"`
	// PeerTLS is the pair's peer TLS (#710): on (the default, "" too) or
	// off. On, every call on a peer port runs TLS 1.3, both ends keyed by
	// the peer token. Off is for a lab bench: votes, the operator-intent
	// log and the peer token cross the network in the clear, and the pair
	// says so at every start and on /api/cluster. The witness takes the
	// same setting as `naut witness --peer-tls`.
	PeerTLS string `yaml:"peer-tls"`
	// StreamBudget is the state stream's bytes a second (#710 S1b, design
	// §4.1): the leader sends a full image at most every 100 ms, and an
	// image too big for that at this budget stretches the interval, never
	// drops images. A number of bytes a second, or with kB/s, MB/s, KiB/s
	// or MiB/s (default 1MB/s). Pair only.
	StreamBudget string `yaml:"stream-budget"`
	// HotMaxAge is the oldest state image a takeover goes on from (#710
	// S2, design §4.2): an image older at the election makes the takeover
	// cold. Default 3 × lease + 2 × the stream's interval, which covers a
	// crash, a kill and an isolation of the leader; 0 makes every takeover
	// cold. Pair only.
	HotMaxAge *Duration `yaml:"hot-max-age"`
	// TakeoverHold holds the new leader's outputs after a takeover until
	// the program sets its release tag (#710 (b2), design §4.6). Pair only.
	TakeoverHold *TakeoverHoldConfig `yaml:"takeover-hold"`
	// Failback fails back to the preferred controller once it has been
	// ready for a while (#710 d2, design §4.8). Pair only; off when absent.
	Failback *FailbackConfig `yaml:"failback"`
}

// TakeoverHoldConfig is redundancy.takeover-hold.
type TakeoverHoldConfig struct {
	// Release is the BOOL state tag the program sets TRUE to release the
	// hold. Required. The hold sets it FALSE when it starts; only the
	// program may write it.
	Release string `yaml:"release"`
	// Max is how long the hold holds before it raises its alarm (default
	// 5s, at most 1m).
	Max *Duration `yaml:"max"`
	// On is when the hold holds: cold (the default) on a cold takeover, and
	// on a hot one from a leader that was holding; always on every
	// takeover.
	On string `yaml:"on"`
	// OnMax is what happens at max: hold (the default) keeps holding with
	// the alarm raised until the program or an operator releases; release
	// releases with the alarm raised.
	OnMax string `yaml:"on-max"`
	// Safe are values written to output tags when the hold starts, by tag.
	Safe map[string]any `yaml:"safe"`
}

// HotMaxAgeOr is redundancy.hot-max-age, or def when the manifest sets
// none.
func (r *RedundancyConfig) HotMaxAgeOr(def time.Duration) time.Duration {
	if r == nil || r.HotMaxAge == nil {
		return def
	}
	return time.Duration(*r.HotMaxAge)
}

// FloatingIPConfig is redundancy.floating-ip. The process needs
// CAP_NET_ADMIN and CAP_NET_RAW to add the address and announce it.
type FloatingIPConfig struct {
	// Address is the address with its prefix length, e.g. 10.0.0.50/24.
	Address string `yaml:"address"`
	// Interface is the network interface that carries it, e.g. eth0.
	Interface string `yaml:"interface"`
}

// LeaderURLs is public-urls with no trailing slash, for the server.
func (r *RedundancyConfig) LeaderURLs() map[string]string {
	if r == nil || len(r.PublicURLs) == 0 {
		return nil
	}
	out := map[string]string{}
	for n, u := range r.PublicURLs {
		out[n] = strings.TrimSuffix(u, "/")
	}
	return out
}

// checkPublicURLs: each a or b, an absolute http(s) URL of a host, with
// no path, query or credentials (it is an origin a browser is sent to).
func checkPublicURLs(urls map[string]string) error {
	for name, raw := range urls {
		if name != "a" && name != "b" {
			return fmt.Errorf("redundancy.public-urls: %q is not a controller of the pair: name them a and b", name)
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("redundancy.public-urls.%s %q: want the controller's address as a browser opens it, e.g. https://plc-%s.plant.lan:8443 (no path)", name, raw, name)
		}
	}
	return nil
}

// DefaultStreamBudget is the state stream's bytes a second when the
// manifest names none (1 MB/s).
const DefaultStreamBudget = 1_000_000

// StreamBudgetBytes is the state stream's budget in bytes a second
// (DefaultStreamBudget when unset). Load has checked it.
func (r *RedundancyConfig) StreamBudgetBytes() int64 {
	if r == nil || r.StreamBudget == "" {
		return DefaultStreamBudget
	}
	n, err := parseByteRate(r.StreamBudget)
	if err != nil {
		return DefaultStreamBudget
	}
	return n
}

// parseByteRate reads a bytes-a-second figure: a number, or one with
// B/s, kB/s, MB/s, KiB/s or MiB/s (the /s optional).
func parseByteRate(s string) (int64, error) {
	t := strings.TrimSuffix(strings.TrimSpace(s), "/s")
	units := []struct {
		suffix string
		mul    float64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"kB", 1e3}, {"KB", 1e3}, {"MB", 1e6}, {"B", 1}}
	mul := 1.0
	for _, u := range units {
		if strings.HasSuffix(t, u.suffix) {
			t, mul = strings.TrimSpace(strings.TrimSuffix(t, u.suffix)), u.mul
			break
		}
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || f <= 0 || f*mul > 1e12 {
		return 0, fmt.Errorf("want a positive rate such as 1MB/s, 500kB/s or 2000000")
	}
	return int64(f * mul), nil
}

// minStreamBudget is the lowest budget a pair takes: below it, even a
// small image goes out seconds apart.
const minStreamBudget = 10_000

// Pair reports whether the section names a redundant pair (peers:)
// rather than the Kubernetes Lease.
func (r *RedundancyConfig) Pair() bool { return r != nil && len(r.Peers) > 0 }

// DefaultPairLease is a pair's lease time when the manifest names none
// (design §2): 1 s (#710; it was 2 s). It equals quorum/node's
// DefaultLease, the witness's default --lease (cmd/naut tests it).
const DefaultPairLease = time.Second

// Bounds on a pair's lease: shorter, and a vote round with its fsync
// (deadline lease/8) does not fit; longer, and a takeover waits minutes.
const (
	minPairLease = 200 * time.Millisecond
	maxPairLease = time.Minute
)

// LeaseTime is a pair's lease (DefaultPairLease when unset). Load has
// checked it.
func (r *RedundancyConfig) LeaseTime() time.Duration {
	d, err := time.ParseDuration(r.Lease)
	if r.Lease == "" || err != nil {
		return DefaultPairLease
	}
	return d
}

// checkRedundancy validates a pair's section: two named controllers, a
// witness, a lease time, an absolute state directory. The Kubernetes mode
// takes only lease:, so a witness or a state directory without peers: is
// refused rather than ignored.
func checkRedundancy(r *RedundancyConfig) error {
	if r == nil {
		return nil
	}
	if !r.Pair() {
		switch {
		case r.Peers != nil:
			return errors.New("redundancy.peers is empty: a redundant pair names its two controllers, a and b (host:port of each peer listener)")
		case r.Witness != "":
			return errors.New("redundancy.witness needs peers: (the pair's two controllers, a and b); without peers: the section selects the Kubernetes Lease, which has no witness")
		case r.StateDir != "":
			return errors.New("redundancy.state-dir needs peers:; the Kubernetes Lease mode keeps no voter state")
		case r.Experimental:
			return errors.New("redundancy.experimental applies to a redundant pair (peers:), which no longer needs it either: remove the key")
		case r.NetDelay != 0 || r.SendMargin != 0:
			return errors.New("redundancy.net-delay and send-margin apply to a redundant pair (peers:): they set its write gate's fence margin")
		case r.PublicURLs != nil:
			return errors.New("redundancy.public-urls applies to a redundant pair (peers:): the pair's controllers as a browser reaches them")
		case r.FloatingIP != nil:
			return errors.New("redundancy.floating-ip applies to a redundant pair (peers:): the address the leader holds")
		case r.PeerTLS != "":
			return errors.New("redundancy.peer-tls applies to a redundant pair (peers:): the TLS of its controllers' and witness's peer ports")
		case r.StreamBudget != "":
			return errors.New("redundancy.stream-budget applies to a redundant pair (peers:): the bytes a second its leader streams its state to the standby at")
		case r.HotMaxAge != nil:
			return errors.New("redundancy.hot-max-age applies to a redundant pair (peers:): the oldest state image its takeover goes on from")
		case r.TakeoverHold != nil:
			return errors.New("redundancy.takeover-hold applies to a redundant pair (peers:): it holds the outputs after a takeover from the peer")
		case r.Failback != nil:
			return errors.New("redundancy.failback is for a redundant pair (peers:): there is no other controller to fail back to")
		}
		return nil
	}
	for name := range r.Peers {
		if name != "a" && name != "b" {
			return fmt.Errorf("redundancy.peers: %q is not a controller of the pair: name them a and b (NAUTILUS_NODE says which one runs)", name)
		}
	}
	for _, name := range []string{"a", "b"} {
		if err := checkPeerAddr("redundancy.peers."+name, r.Peers[name]); err != nil {
			return err
		}
	}
	if r.Peers["a"] == r.Peers["b"] {
		return fmt.Errorf("redundancy.peers: a and b are both %s: each controller has its own peer listener", r.Peers["a"])
	}
	switch r.PeerTLS {
	case "", "on", "off":
	default:
		return fmt.Errorf("redundancy.peer-tls %q: want on (the default) or off (a lab bench only: peer traffic in the clear)", r.PeerTLS)
	}
	if r.Witness == "" {
		return errors.New("redundancy.witness is required with peers:: the pair's third voter (host:port of `naut witness`)")
	}
	if err := checkPeerAddr("redundancy.witness", r.Witness); err != nil {
		return err
	}
	if r.Lease != "" {
		d, err := time.ParseDuration(r.Lease)
		switch {
		case err != nil:
			return fmt.Errorf("redundancy.lease %q: with peers: the lease is a time (e.g. 2s), not a name; a Lease name belongs to the Kubernetes mode, which has no peers:", r.Lease)
		case d < minPairLease || d > maxPairLease:
			return fmt.Errorf("redundancy.lease %s: want between %s and %s", d, minPairLease, maxPairLease)
		}
	}
	if r.FloatingIP != nil {
		if fc, err := floatip.Parse(r.FloatingIP.Address, r.FloatingIP.Interface); err != nil {
			return fmt.Errorf("redundancy.floating-ip: %w", err)
		} else {
			// peers: names each box's own address; the floating one moves
			for name, ep := range r.Peers {
				host := ep
				if h, _, err := net.SplitHostPort(ep); err == nil {
					host = h
				}
				if ip, err := netip.ParseAddr(host); err == nil && ip == fc.Address.Addr() {
					return fmt.Errorf("redundancy.floating-ip %s is peers.%s: peers: names each box's own address, never the floating one (the standby could not bind it, and the leader's peer socket would go dark when it drops the address)", ip, name)
				}
			}
		}
	}
	if err := checkFence(r); err != nil {
		return err
	}
	if r.StreamBudget != "" {
		n, err := parseByteRate(r.StreamBudget)
		switch {
		case err != nil:
			return fmt.Errorf("redundancy.stream-budget %q: %v", r.StreamBudget, err)
		case n < minStreamBudget:
			return fmt.Errorf("redundancy.stream-budget %s: want at least 10kB/s", r.StreamBudget)
		}
	}
	if r.HotMaxAge != nil && *r.HotMaxAge < 0 {
		return fmt.Errorf("redundancy.hot-max-age %s: want 0 (every takeover cold) or more", time.Duration(*r.HotMaxAge))
	}
	if err := checkPublicURLs(r.PublicURLs); err != nil {
		return err
	}
	if err := checkTakeoverHoldConfig(r.TakeoverHold); err != nil {
		return err
	}
	if err := checkFailbackConfig(r); err != nil {
		return err
	}
	// A controller's path, judged the same wherever Load runs (naut check
	// on a Windows laptop): pair members are Linux-only.
	if r.StateDir != "" && !strings.HasPrefix(r.StateDir, "/") {
		return fmt.Errorf("redundancy.state-dir %q: want an absolute path (from /) outside the project (the voter state must outlive a deploy)", r.StateDir)
	}
	return nil
}

// checkFence refuses a fence margin set in the manifest that is negative,
// or not under a quarter of the lease (design §3.4): the gate would close
// for good between two renewals. Unset parts scale with the lease, under
// it by construction (the elector's FenceDefaults).
func checkFence(r *RedundancyConfig) error {
	if r.NetDelay == 0 && r.SendMargin == 0 {
		return nil
	}
	if r.NetDelay < 0 || r.SendMargin < 0 {
		return fmt.Errorf("redundancy.net-delay %s, send-margin %s: want durations of zero or more", time.Duration(r.NetDelay), time.Duration(r.SendMargin))
	}
	dn, ms := r.FenceParts()
	lease := r.LeaseTime()
	if dn+ms >= lease/4 {
		return fmt.Errorf("redundancy.net-delay %s + send-margin %s = %s: the fence margin must be under a quarter of the lease (%s), or the write gate closes before each renewal; lengthen the lease or shorten them", dn, ms, dn+ms, lease)
	}
	return nil
}

// FenceParts are a pair's net delay and send margin: the manifest's, or
// the defaults scaled to the lease (quorum/node's FenceDefaults: at most
// 50 ms and lease/8, 20 ms and lease/16).
func (r *RedundancyConfig) FenceParts() (netDelay, sendMargin time.Duration) {
	lease := r.LeaseTime()
	netDelay, sendMargin = time.Duration(r.NetDelay), time.Duration(r.SendMargin)
	if netDelay == 0 {
		netDelay = min(50*time.Millisecond, lease/8)
	}
	if sendMargin == 0 {
		sendMargin = min(20*time.Millisecond, lease/16)
	}
	return netDelay, sendMargin
}

// SendBudget is the least time a pair's write may take in normal running
// (design §3.4): the leader renews every quarter lease, so the lease left
// falls to about three quarters of it before each renewal, and a write's
// deadline is that minus the net delay.
func (r *RedundancyConfig) SendBudget() time.Duration {
	dn, _ := r.FenceParts()
	return r.LeaseTime()*3/4 - dn
}

// checkPeerAddr wants host:port with both parts.
func checkPeerAddr(key, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return fmt.Errorf("%s %q: want host:port", key, addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%s %q: want a port from 1 to 65535", key, addr)
	}
	return nil
}

// maxDeviceDeathDelay bounds sparkplug.device-death-delay: a held death
// hides a lost link from every host for that long.
const maxDeviceDeathDelay = time.Minute

// SparkplugConfig republishes the tag store as a Sparkplug B edge node —
// the manifest form of sparkplug.Config + its options. The MQTT password
// is NEVER in the file: set NAUTILUS_MQTT_PASSWORD.
type SparkplugConfig struct {
	Broker          string   `yaml:"broker"`    // tcp://host:1883, ssl://host:8883
	GroupID         string   `yaml:"group-id"`  // Sparkplug group_id
	EdgeNode        string   `yaml:"edge-node"` // default: the project name
	ClientID        string   `yaml:"client-id"`
	Username        string   `yaml:"username"`
	PrimaryHost     string   `yaml:"primary-host"` // gate births on a SCADA host's STATE
	PublishInterval Duration `yaml:"publish-interval"`
	BdSeqFile       string   `yaml:"bdseq-file"` // persists bdSeq across restarts
	// Keepalive is the MQTT keepalive, as the host's key of the same name
	// (default 30s). The broker publishes the node's NDEATH will once it
	// has heard nothing for one and a half of these.
	Keepalive *Duration `yaml:"keepalive"`
	// PrimaryHostOffline is what the node does when the primary host's
	// STATE goes offline: "buffer" (the default) keeps the session and
	// stops data, which store-forward buffers; "disconnect" ends the
	// session as Sparkplug 3.0 has it (NDEATH, disconnect, reconnect, and
	// birth once the host is back). Needs primary-host.
	PrimaryHostOffline string `yaml:"primary-host-offline"`
	// Device was the one Sparkplug device every driver's tags rode on. It
	// is gone: each field connection is now its own device (see
	// sparkplugDevices). Kept so Load can say so instead of "unknown field".
	Device string `yaml:"device"`
	// Writable opens NCMD/DCMD writes for the tags (or UDT members) these
	// globs match. Empty, the default, refuses every write: the node is
	// read-only and only Node Control/Rebirth is honoured.
	Writable []string `yaml:"writable"`
	// StoreForward buffers up to this many data messages while the broker
	// (or the primary host) is unreachable and replays them, marked
	// historical, on reconnect. Zero disables (the default).
	StoreForward int `yaml:"store-forward"`
	// StoreForwardFile journals that buffer to a file, so a process exit
	// during an outage does not lose it: the next start loads it and
	// replays it, as historical, after its first birth. Relative to the
	// working directory, like bdseq-file. Empty (the default): memory only.
	// Needs store-forward.
	StoreForwardFile string `yaml:"store-forward-file"`
	// DeviceDeathDelay holds a device's DDEATH until it has been unhealthy
	// this long; a recovery inside it sends nothing (sparkplug.Config).
	// Zero (the default) sends DDEATH at once.
	DeviceDeathDelay Duration `yaml:"device-death-delay"`
	// FlattenUDTs publishes each UDT member as a plain metric
	// ("P101/Running") instead of the tag as one Sparkplug Template, for
	// hosts that do not read Templates. Default false: Templates.
	FlattenUDTs bool `yaml:"flatten-udts"`
	// RBE tuning: a default class, named classes, and glob assignments.
	DefaultClass  *RBEConfig           `yaml:"default-class"`
	Classes       map[string]RBEConfig `yaml:"classes"`
	MetricClasses map[string][]string  `yaml:"metric-classes"`
}

// RBEConfig is one publish class's report-by-exception tuning.
type RBEConfig struct {
	Deadband    float64  `yaml:"deadband"`
	MinInterval Duration `yaml:"min-interval"`
	MaxInterval Duration `yaml:"max-interval"`
	// EveryChange publishes every transition unconditionally (alarms,
	// counters) — deadband/min-interval ignored.
	EveryChange bool `yaml:"every-change"`
}

type ServerConfig struct {
	// Addr is the tag-API listen address (default DefaultAddr);
	// NAUTILUS_ADDR overrides at start. The write token is NEVER in the
	// manifest — set NAUTILUS_TOKEN in the environment.
	Addr        string   `yaml:"addr"`
	OnlineEdits bool     `yaml:"online-edits"`
	Interval    Duration `yaml:"interval"`
	// Historian is the base URL of a `naut historian` daemon; when set,
	// the API proxies GET /api/history* there so the HMI keeps one origin.
	// NAUTILUS_HISTORIAN_URL overrides at start.
	Historian string `yaml:"historian"`
	// HMI is a built HMI's directory, relative to the project (e.g. the
	// SvelteKit `adapter-static` output, "./hmi/build") — same rule as
	// every other manifest-referenced path (tag-files, driver.manifest):
	// it must resolve inside the project (see projectPath), so what
	// `naut build` ships is what a reviewer can see in the checkout.
	// When set, the controller serves that directory at "/" (SPA fallback
	// to its index.html for a client-side route), and the built-in
	// dashboard moves to "/_nautilus/" — see server.Options.HMI. Empty (the
	// default): unchanged, the dashboard keeps "/".
	//
	// The HMI must call the tag API same-origin (a relative "/api/..."
	// base URL) — server.hmi and the API are one process on one address,
	// so there is no cross-origin URL to configure.
	HMI string `yaml:"hmi"`
	// TLS is the certificate the tag API serves (#708): PEM files the
	// operator puts on the box, at absolute paths outside the project (a
	// private key never belongs in git). NAUTILUS_TLS_CERT and
	// NAUTILUS_TLS_KEY override them at start.
	TLS *TLSConfig `yaml:"tls"`
	// TrustedProxies are the addresses (or prefixes) of a TLS-terminating
	// proxy in front of the controller (tailscale serve, nginx) whose
	// X-Forwarded-Proto and X-Forwarded-For are believed. Empty: none.
	TrustedProxies []string `yaml:"trusted-proxies"`
}

// TLSConfig is server.tls: the certificate and key files, or the scalar
// self-signed: a certificate the controller makes itself, in its state
// directory, on its first start (#708).
type TLSConfig struct {
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
	// SelfSigned is server.tls: self-signed.
	SelfSigned bool `yaml:"-"`
}

// TLSSelfSigned is server.tls's one scalar value.
const TLSSelfSigned = "self-signed"

// UnmarshalYAML takes self-signed or {cert, key}. It walks the mapping
// itself, so a misspelt key is refused here as the strict decoder would.
func (t *TLSConfig) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value != TLSSelfSigned {
			return fmt.Errorf("line %d: server.tls is %s, or {cert: <file>, key: <file>}, not %q", n.Line, TLSSelfSigned, n.Value)
		}
		t.SelfSigned = true
		return nil
	case yaml.MappingNode:
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if seen[k.Value] {
				return fmt.Errorf("line %d: %s is given twice in server.tls", k.Line, k.Value)
			}
			seen[k.Value] = true
			switch k.Value {
			case "cert":
				if err := v.Decode(&t.Cert); err != nil {
					return err
				}
			case "key":
				if err := v.Decode(&t.Key); err != nil {
					return err
				}
			default:
				return fmt.Errorf("line %d: field %s not found in server.tls (cert, key; or server.tls: %s)", k.Line, k.Value, TLSSelfSigned)
			}
		}
		return nil
	}
	return fmt.Errorf("line %d: server.tls is %s, or {cert: <file>, key: <file>}", n.Line, TLSSelfSigned)
}

// errSelfSignedPair is the load's refusal of server.tls: self-signed on a
// redundant pair: each controller would make its own certificate, and a
// standby forwards to the leader only when the leader serves the
// certificate it does (server.CertSource.Pinned).
var errSelfSignedPair = errors.New("server.tls: self-signed cannot be used with redundancy: a pair serves ONE certificate (a standby forwards to the leader only when it serves the same one), and each controller would make its own. Make one certificate and key, copy both files to both controllers, and name them: server.tls: {cert: /abs/cert.pem, key: /abs/key.pem}")

// TaskConfig is one program on its own scan. The FIRST task is the main
// task: it owns field I/O and is the default online-edit target.
type TaskConfig struct {
	Name    string   `yaml:"name"`
	Program string   `yaml:"program"` // .st, .fbd, or .ld file in the project
	Scan    Duration `yaml:"scan"`
	DtTag   string   `yaml:"dt-tag"`
	// LateThreshold is how late a scan may start before the diagnostics
	// count it as late (runtime.Lateness). Default: a tenth of scan.
	LateThreshold Duration `yaml:"late-threshold"`
	// CPU pins this task's thread to one CPU (Linux); Priority > 0 asks
	// for SCHED_FIFO at that priority (needs CAP_SYS_NICE). A pointer so
	// that cpu: 0 is a request and an absent key is not.
	CPU      *int `yaml:"cpu"`
	Priority int  `yaml:"priority"`
	// PriorityGuard bounds the task while it runs at Priority: past either
	// bound it loses the priority until a restart (runtime/prioguard.go).
	PriorityGuard *PriorityGuardConfig `yaml:"priority-guard"`
	// ShareCPU pins to cpu: even where another program already runs a
	// real-time thread above priority:, which is otherwise refused at start
	// (a vendor runtime or I/O shim's core; runtime/preflight_linux.go).
	ShareCPU bool `yaml:"share-cpu"`
}

// PriorityGuardConfig is a task's priority-guard: block. Zero takes the
// default (overruns 50, scan-multiple 20).
type PriorityGuardConfig struct {
	Overruns     int     `yaml:"overruns"`      // scans in a row longer than the period
	ScanMultiple float64 `yaml:"scan-multiple"` // one scan longer than this many periods
	// RTLimit tightens the kernel's bound (RLIMIT_RTTIME) on a real-time
	// thread running without blocking; one per process, the strictest
	// asked for wins (runtime.PriorityGuard.RTLimit, #907).
	RTLimit Duration `yaml:"rt-limit"`
}

// The priority-guard bounds a manifest may set: generous, but finite, so a
// guard cannot be switched off by a huge number.
const (
	maxGuardOverruns     = 100000
	maxGuardScanMultiple = 10000
)

// guard checks a task's priority-guard: block and converts it.
func (t TaskConfig) guard() (runtime.PriorityGuard, error) {
	g := t.PriorityGuard
	if g == nil {
		return runtime.PriorityGuard{}, nil
	}
	if g.Overruns < 0 || g.Overruns > maxGuardOverruns {
		return runtime.PriorityGuard{}, fmt.Errorf("task %s: priority-guard: overruns %d: a count of scans from 1 to %d (or leave it out for %d)", t.Program, g.Overruns, maxGuardOverruns, runtime.DefaultGuardOverruns)
	}
	// NaN fails every comparison, so it is named; Inf fails the cap.
	if m := g.ScanMultiple; m != 0 && (math.IsNaN(m) || m < 2 || m > maxGuardScanMultiple) {
		return runtime.PriorityGuard{}, fmt.Errorf("task %s: priority-guard: scan-multiple %g: from 2 (below that, ordinary jitter would trip it) to %d (or leave it out for %g)", t.Program, m, maxGuardScanMultiple, runtime.DefaultGuardScanMultiple)
	}
	if d := time.Duration(g.RTLimit); d != 0 {
		if d < runtime.MinRTLimit {
			return runtime.PriorityGuard{}, fmt.Errorf("task %s: priority-guard: rt-limit %s: at least %s (shorter, an ordinary page fault would demote the task)", t.Program, d, runtime.MinRTLimit)
		}
		if d > runtime.DefaultRTLimit {
			return runtime.PriorityGuard{}, fmt.Errorf("task %s: priority-guard: rt-limit %s: at most %s: rt-limit only tightens the default bound, never loosens it (NAUTILUS_RT_LIMIT_MS on the service does that)", t.Program, d, runtime.DefaultRTLimit)
		}
		if t.Priority <= 0 {
			return runtime.PriorityGuard{}, fmt.Errorf("task %s: priority-guard: rt-limit bounds a task at a priority, and this task has no priority:", t.Program)
		}
	}
	return runtime.PriorityGuard{Overruns: g.Overruns, ScanMultiple: g.ScanMultiple, RTLimit: time.Duration(g.RTLimit)}, nil
}

// TagConfig declares one tag by role — the manifest form of runtime.TagDef.
type TagConfig struct {
	Name string `yaml:"name"`
	Role string `yaml:"role"` // input | output | setpoint | state
	// Type names a UDT the project's ST declares, for a tag whose value is
	// a struct rather than a scalar. It replaces both the prose desc: that
	// used to describe such a tag and the type-from-seed inference: a tag
	// with a type has a knowable shape even with no init.
	Type string `yaml:"type"`
	Init any    `yaml:"init"`
	Unit string `yaml:"unit"`
	Desc string `yaml:"desc"`
	// Alias binds the tag to a controller's I/O point or another tag on a
	// vendor target — on Logix, the alias tag's AliasFor
	// ("Local:1:I.Data.3"). The nautilus runtime ignores it: the tag is a
	// tag. It is the one place a hardware address lives in a project.
	Alias string `yaml:"alias"`
	// Retain keeps the tag's value across a restart in the retain store,
	// beside the setpoints (which are always kept): for state the logic
	// owns, such as run hours or a start count. Needs a retain: section.
	// An input or an output cannot be retained.
	Retain bool `yaml:"retain"`
	// Logix is what a Logix tag has that the language does not: the Logix
	// writer emits it, nothing else reads it. Unset is Logix's own default
	// (Read/Write, the type's usual radix).
	Logix *LogixTagConfig `yaml:"logix"`
	// Min and Max bound what an external write may set on a setpoint (an
	// HMI, the API, Sparkplug, OPC UA): a value outside is refused. A
	// program's own writes are never refused. A setpoint only; its init
	// must be inside (#718).
	Min *float64 `yaml:"min"`
	Max *float64 `yaml:"max"`

	// instance makes the tag an instance of a wired type (composeWiring):
	// its members' kinds. Not a manifest key; a tags: row cannot set it.
	instance *runtime.InstanceDef `yaml:"-"`
}

// LogixTagConfig is a tag's Logix-only attributes (tags: and tag files).
type LogixTagConfig struct {
	// ExternalAccess is "Read/Write", "Read Only" or "None": what an HMI or
	// another controller may do with the tag on the Logix controller.
	ExternalAccess string `yaml:"external-access"`
	// Radix is the display radix Studio shows (Decimal, Hex, Binary, Octal,
	// ASCII, ...), never the value.
	Radix string `yaml:"radix"`
	// Constant is the tag's Logix Constant flag: the controller will not
	// let logic write it. The Logix writer refuses a program that does.
	Constant bool `yaml:"constant"`
	// Program says the tag is that Logix program's own tag, not a
	// controller tag: `naut logix import` names a program's tags
	// <Program>_<Tag> when the program became several nautilus programs,
	// and the writer gives each back as the program's tag Tag
	// (target.logix.programs).
	Program string `yaml:"program"`
	// DataExchangeID is an alias tag's DataExchangeId, as `naut logix
	// import` found it ({8-4-4-4-12 hex}): the writer gives it back, so
	// the tag keeps the identity Logix Designer gave it. An alias tag
	// only: Logix Designer drops one from any other tag when it imports
	// the project.
	DataExchangeID string `yaml:"data-exchange-id"`
	// Message is a MESSAGE tag's <MessageParameters …/> element as `naut
	// logix import` found it, for a message with no READ/WRITE form (a CIP
	// Generic message, or one no MSG sends): the writer gives it back
	// attribute for attribute, in order, and refuses it when it cannot spell it back exactly.
	// On a tag with no type: only.
	Message string `yaml:"message"`
}

// controllerAttributes are the <Controller> attributes
// target.logix.controller-attributes may carry, each with the values Logix
// has for it (nil: a DataExchangeId).
var controllerAttributes = map[string][]string{
	"AutoDiagsEnabled":               {"true", "false"},
	"WebServerEnabled":               {"true", "false"},
	"InhibitAutomaticFirmwareUpdate": {"0", "1"},
	"DataExchangeId":                 nil,
}

// checkControllerAttributes refuses a target.logix.controller-attributes
// key the writer does not carry, and a value Logix has no such setting for.
func checkControllerAttributes(attrs map[string]string, manifestName string) error {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := attrs[k]
		ok, known := controllerAttributes[k]
		switch {
		case !known:
			return fmt.Errorf("%s: target.logix.controller-attributes: %q is not one the writer carries: use AutoDiagsEnabled, WebServerEnabled, InhibitAutomaticFirmwareUpdate or DataExchangeId", manifestName, k)
		case ok == nil && !reDataExchangeID.MatchString(v):
			return fmt.Errorf("%s: target.logix.controller-attributes: %s %q: a GUID in braces, {8-4-4-4-12 hex digits}, as naut logix import writes it", manifestName, k, v)
		case ok != nil && !slices.Contains(ok, v):
			return fmt.Errorf("%s: target.logix.controller-attributes: %s %q: use %s", manifestName, k, v, strings.Join(ok, " or "))
		}
	}
	return nil
}

// reDataExchangeID is a DataExchangeId: a GUID in braces.
var reDataExchangeID = regexp.MustCompile(`^\{[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\}$`)

// check refuses a value Logix has no such setting for, or one the tag's
// type cannot take. src is where the tag was declared (a tag file or the
// manifest), so the error names the file to edit.
func (l *LogixTagConfig) check(t TagConfig, src string) error {
	if l == nil {
		return nil
	}
	switch l.ExternalAccess {
	case "", "Read/Write", "Read Only", "None":
	default:
		return fmt.Errorf("%s: tag %s: logix.external-access %q: use Read/Write, Read Only or None", src, t.Name, l.ExternalAccess)
	}
	if l.DataExchangeID != "" {
		if t.Alias == "" {
			return fmt.Errorf("%s: tag %s: logix.data-exchange-id is for an alias tag (one with alias:) only: Logix Designer drops it from any other tag when it imports the project, so it would be lost; remove it", src, t.Name)
		}
		if !reDataExchangeID.MatchString(l.DataExchangeID) {
			return fmt.Errorf("%s: tag %s: logix.data-exchange-id %q: a GUID in braces, {8-4-4-4-12 hex digits}, as naut logix import writes it", src, t.Name, l.DataExchangeID)
		}
	}
	if l.Message != "" {
		switch {
		case t.Type != "" || t.Init != nil || t.Alias != "":
			return fmt.Errorf("%s: tag %s: logix.message is for a MESSAGE tag nautilus has no type for: the tag has no type:, init: or alias:; remove one or the other", src, t.Name)
		case !strings.HasPrefix(l.Message, "<MessageParameters ") || !strings.HasSuffix(l.Message, "/>"):
			return fmt.Errorf("%s: tag %s: logix.message %q: a <MessageParameters …/> element, as naut logix import writes it", src, t.Name, l.Message)
		}
	}
	if l.Radix == "" {
		return nil
	}
	if t.Type == "" && t.Init == nil {
		// Nothing says what the tag is, so nothing can be checked against it.
		return nil
	}
	ok := logixRadixes(t)
	if len(ok) == 0 {
		return fmt.Errorf("%s: tag %s: logix.radix is for a number tag (BOOL, SINT, INT, DINT, LINT, REAL or an array of one); a %s tag has no display radix: remove it", src, t.Name, logixTypeName(t))
	}
	for _, r := range ok {
		if l.Radix == r {
			return nil
		}
	}
	return fmt.Errorf("%s: tag %s: logix.radix %q: a %s tag takes %s", src, t.Name, l.Radix, logixTypeName(t), strings.Join(ok, ", "))
}

// logixElemType is the scalar type a tag's value has, upper case: its type:
// (an array's element type), else the type its init implies. "" when it is
// not a plain scalar (a structure, a block instance, text) or unknown.
func logixElemType(t TagConfig) string {
	ty := strings.ToUpper(strings.TrimSpace(t.Type))
	if i := strings.LastIndex(ty, " OF "); i >= 0 && strings.HasPrefix(ty, "ARRAY") {
		ty = strings.TrimSpace(ty[i+4:])
	}
	if ty == "" {
		var v any = t.Init
		if l, isList := v.([]any); isList && len(l) > 0 {
			v = l[0]
		}
		switch v.(type) {
		case bool:
			return "BOOL"
		case float32, float64:
			return "REAL"
		case int, int64, uint64:
			return "DINT"
		}
		return ""
	}
	return ty
}

func logixTypeName(t TagConfig) string {
	if ty := logixElemType(t); ty != "" {
		return ty
	}
	if t.Type != "" {
		return t.Type
	}
	return "this"
}

// logixRadixes are the radixes Logix lets a tag of this type show: none for
// a structure, timer, string or alias of one.
func logixRadixes(t TagConfig) []string {
	switch logixElemType(t) {
	case "BOOL", "SINT", "INT", "DINT", "USINT", "UINT", "UDINT":
		// BOOL too: an export can carry a radix on one, and the import must
		// never write a tag file its own loader refuses.
		return []string{"Decimal", "Hex", "Binary", "Octal", "ASCII"}
	case "LINT", "ULINT":
		return []string{"Decimal", "Hex", "Binary", "Octal", "ASCII", "Date/Time", "Date/Time (ns)"}
	case "REAL", "LREAL":
		return []string{"Float", "Exponential"}
	}
	return nil
}

// MetaConfig is HMI documentation for a tag, kept separate from the tag's
// declaration so it can be attached to a GENERATED tag without redeclaring
// it. This is not an override mechanism in disguise: it reaches only unit
// and desc, so its worst failure is a stale sentence, where an override on
// role or init would silently change what the controller does.
//
// It exists because some generators cannot supply documentation at all —
// `naut eip import` is the case that forced it, since Logix keeps tag
// descriptions in the offline project file rather than anywhere the CIP tag
// browse can reach. A generator that HAS descriptions should emit them into
// its tag file instead.
type MetaConfig struct {
	Unit string `yaml:"unit"`
	Desc string `yaml:"desc"`
}

// DriverConfig selects and configures the field driver. "memory" (the
// default) is the loopback used for bring-up; "eip" polls an
// Allen-Bradley Logix controller; "sparkplug-host" consumes a Sparkplug B
// group as a host application; "modbus" polls a set of Modbus TCP sources;
// "opcua-client" polls one OPC UA server; "siemens" reads an S7 CPU over
// its PLC Web API. Custom buses are the Go tier.
//
// One flat struct serves every driver type, so `manifest` is shared: for
// eip it is the imported Logix tag manifest, for sparkplug-host the
// imported Sparkplug manifest, for modbus the imported modbus manifest.
// modbus deliberately adds NO keys of its own — it reuses manifest,
// scan-rate, scan-classes and tag-classes wholesale. buildDriver validates
// per type, so a key belonging to another driver is inert rather than an
// error.
type DriverConfig struct {
	Type string `yaml:"type"`
	// Name tells drivers in a drivers: list apart — in status rows, error
	// messages, and logs. Defaults to the driver's type, deduped as
	// "eip-2" when a type repeats. On a lone driver: section it names only
	// the Sparkplug device and eip's <name>__Online companion.
	Name string `yaml:"name"`

	// eip (manifest/scan-rate/scan-classes/tag-classes shared with modbus)
	Host        string              `yaml:"host"`
	Slot        int                 `yaml:"slot"`
	Manifest    string              `yaml:"manifest"` // YAML eip / host / modbus manifest file
	ScanRate    Duration            `yaml:"scan-rate"`
	ScanClasses map[string]Duration `yaml:"scan-classes"`
	TagClasses  map[string][]string `yaml:"tag-classes"`
	// Validate is how a live I/O configuration change checks this
	// driver's devices (#706): live probes each changed one on a
	// connection of its own before the apply, static checks the
	// configuration only. A devices: row's own validate: overrides it.
	// Default: the device profile's (static when it documents Modbus
	// max-connections of 2 or fewer), else live.
	Validate string `yaml:"validate"`

	// sparkplug-host. The MQTT password is NEVER in the file — set
	// NAUTILUS_MQTT_PASSWORD, the same rule the sparkplug: section keeps.
	Broker   string   `yaml:"broker"`    // tcp://host:1883, ssl://host:8883
	GroupID  string   `yaml:"group-id"`  // the Sparkplug group_id to consume
	GroupIDs []string `yaml:"group-ids"` // several groups; overrides group-id
	HostID   string   `yaml:"host-id"`   // STATE topic spBv1.0/STATE/<host-id>
	ClientID string   `yaml:"client-id"`
	Username string   `yaml:"username"`
	// Primary publishes the STATE certificate (default true). false makes
	// this a passive consumer: it subscribes and reads, but never announces
	// itself and never sends NCMD/DCMD.
	Primary   *bool  `yaml:"primary"`
	StateForm string `yaml:"state-form"` // "3.0" (default) | "2.x" | "both"
	// ReorderTimeout is how long an unfilled sequence gap waits before the
	// host gives up and asks the node to rebirth (default 5s).
	ReorderTimeout Duration `yaml:"reorder-timeout"`
	// StaleAfter marks a silent node stale (0 = off).
	StaleAfter Duration `yaml:"stale-after"`
	// CommandMaxAge is how long after the program's value changed its
	// NCMD/DCMD may still go out (default 10s, 1s to 1h). One the host held
	// longer, for any reason, is never sent. A pointer, so an absent key is
	// the default and an explicit 0 is refused: there is no "never expire".
	CommandMaxAge *Duration `yaml:"command-max-age"`
	// Keepalive is the MQTT keepalive (default 30s, 1s to 65535s): see
	// checkKeepalive.
	Keepalive *Duration `yaml:"keepalive"`
	// OnUnknown is the policy for metrics on the wire that the manifest does
	// not bind: "log" (default), "ignore", or "strict".
	OnUnknown string `yaml:"on-unknown"`
	// RebirthOnStart asks every manifest node to rebirth on connect
	// (default true) — births are not retained, so a host starting
	// mid-stream sees nothing until it asks.
	RebirthOnStart *bool `yaml:"rebirth-on-start"`
	// RebirthRequests lets the host send NCMD Rebirth requests at all
	// (default true): at connect, on reconnect, on data before a birth,
	// after a sequence gap. false sends none, so with primary: false the
	// host publishes nothing and runs on a read-only broker account; it
	// still adopts the births another host asks for.
	RebirthRequests *bool `yaml:"rebirth-requests"`

	// opcua-client: the OPC UA client driver, polling one server (manifest,
	// scan-rate, scan-classes and tag-classes shared with eip and modbus;
	// username with sparkplug-host). Not the top-level opcua: section,
	// which SERVES the tag store. The password is NEVER in the file — set
	// NAUTILUS_OPCUA_PASSWORD.
	Endpoint     string `yaml:"endpoint"`      // opc.tcp://host:4840
	Security     string `yaml:"security"`      // policy: None, Basic256Sha256, … (default: strongest offered)
	SecurityMode string `yaml:"security-mode"` // None, Sign, SignAndEncrypt (default: strongest of the policy)
	PKIDir       string `yaml:"pki-dir"`       // client certificate dir, needed for any policy but None
	// ReadMode is how values arrive: poll (default; one batched Read per
	// scan class per tick) or subscribe (one subscription per scan class,
	// notified on change). Both keep the same quality and reconnect rules.
	ReadMode string `yaml:"read-mode"`
	// ReassertOnReconnect: after the session is re-established every
	// output is commanded once more, changed or not, since a server that
	// restarted holds its reset values (default true). siemens: when the
	// CPU answers again after an outage (entering RUN always re-sends).
	ReassertOnReconnect *bool `yaml:"reassert-on-reconnect"`

	// siemens: an S7 CPU read over its PLC Web API (#1500; host, manifest,
	// scan-rate, scan-classes and tag-classes shared, username with
	// opcua-client: the web server user). cert-sha256 pins the CPU's
	// self-signed certificate (`naut siemens cert --host <cpu>` prints
	// it). The password is NEVER in the file: password-env names the
	// variable holding it, password-file a file; with neither, it is
	// NAUTILUS_SIEMENS_WEB_PASSWORD_<USERNAME> (or _FILE), the variable
	// naut siemens deploy reads for that web user.
	CertSHA256   string `yaml:"cert-sha256"`
	PasswordEnv  string `yaml:"password-env"`
	PasswordFile string `yaml:"password-file"`

	// devices are the project's devices this driver carries (Load sets
	// it on the Modbus driver, and on each OPC UA device's own driver);
	// not a manifest key.
	devices *devbind.Set `yaml:"-"`
	// wired are the project's instances; the Modbus driver their sources
	// name carries their bindings (withWired). Not a manifest key.
	wired *wirebind.Set `yaml:"-"`
	// ioList is the project's I/O list; the Modbus driver its modules name
	// carries their bindings (withIOList). Not a manifest key.
	ioList *iobind.Set `yaml:"-"`
	// wiredByType: this is the driver a source's driver: modbus or
	// opcua-client (the type, not an entry's name) resolves to; an I/O
	// list module's driver: modbus resolves the same way.
	wiredByType bool `yaml:"-"`
	// commandInterval is a sparkplug-host driver's coalesce window for
	// NCMD/DCMD (the host's own default when zero), which also sets a
	// both: member's in-flight hold (host.AcceptWithin). No manifest key
	// sets it: a test does, to move the hold off the 3 s floor.
	commandInterval time.Duration `yaml:"-"`
	// wiredConn is the instance connection an opcua-client driver Load made
	// for a source with its own endpoint (wirebind.Conn.ID), and
	// wiredFrom names the drivers: section it was made from ("" for none);
	// not manifest keys.
	wiredConn string `yaml:"-"`
	wiredFrom string `yaml:"-"`
	// opcuaDevice is the OPC UA device an opcua-client driver Load made
	// for a devices: row is; not a manifest key.
	opcuaDevice string `yaml:"-"`

	// Tags binds a `type: runtime` status driver's inputs to the
	// runtime's own health (runtimestatus.go, #850).
	Tags []RuntimeStatusConfig `yaml:"tags"`
}

// ChannelConfig is one entry of channels:. Type cip is a Logix controller
// over EtherNet/IP; host is its address and slot, when set, routes to a
// processor in that backplane slot behind it.
type ChannelConfig struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"`
	Host    string   `yaml:"host"`
	Slot    *int     `yaml:"slot"`
	Port    int      `yaml:"port"`    // default 44818
	Timeout Duration `yaml:"timeout"` // per request (default 5s)
	Queue   int      `yaml:"queue"`   // waiting requests before STATUS -5 (default 64)
}

// buildChannels checks channels: and builds each one's transport.
func buildChannels(m Manifest) ([]runtime.Channel, error) {
	seen := map[string]bool{}
	out := make([]runtime.Channel, 0, len(m.Channels))
	for i, c := range m.Channels {
		where := fmt.Sprintf("channels[%d]", i)
		if c.Name != "" {
			where += " (" + c.Name + ")"
		}
		switch {
		case c.Name == "":
			return nil, fmt.Errorf("%s: name is required (it is what a READ or WRITE's ID names)", where)
		case seen[strings.ToLower(c.Name)]:
			return nil, fmt.Errorf("%s: another channel has this name", where)
		case c.Timeout < 0 || c.Queue < 0 || c.Port < 0 || (c.Slot != nil && *c.Slot < 0):
			return nil, fmt.Errorf("%s: timeout, queue, port and slot cannot be negative", where)
		}
		seen[strings.ToLower(c.Name)] = true
		switch strings.ToLower(c.Type) {
		case "cip":
			if c.Host == "" {
				return nil, fmt.Errorf("%s: host is required", where)
			}
		case "":
			return nil, fmt.Errorf("%s: type is required (cip)", where)
		default:
			return nil, fmt.Errorf("%s: unknown type %q (cip is the one kind so far)", where, c.Type)
		}
		io, err := buildChannel(c)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		out = append(out, runtime.Channel{Name: c.Name, Channel: io, Timeout: time.Duration(c.Timeout), Queue: c.Queue})
	}
	return out, nil
}

// Duration parses "100ms" / "2s" yaml scalars.
type Duration time.Duration

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	v, err := time.ParseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("bad duration %q (want e.g. 100ms, 2s)", node.Value)
	}
	*d = Duration(v)
	return nil
}

// The bounds of an MQTT keepalive, which the protocol carries as 16 bits of
// whole seconds.
const (
	minKeepalive = time.Second
	maxKeepalive = 65535 * time.Second
)

// checkKeepalive refuses a keepalive MQTT cannot carry, for the edge node
// and the host alike. Under a second the client sends 0, which turns
// keepalive off: a hung peer's death would never be seen.
func checkKeepalive(v *Duration) error {
	if v == nil {
		return nil
	}
	if k := time.Duration(*v); k < minKeepalive || k > maxKeepalive {
		return fmt.Errorf("keepalive: %v is out of range: from 1s to 65535s (default 30s); under 1s MQTT keepalive would be off", k)
	}
	return nil
}

// orZero is an optional duration for a config whose zero is its default.
func (d *Duration) orZero() time.Duration {
	if d == nil {
		return 0
	}
	return time.Duration(*d)
}

// cpuList is the runtime's affinity set for a manifest's single cpu: key.
func cpuList(cpu *int) []int {
	if cpu == nil {
		return nil
	}
	return []int{*cpu}
}

// DefaultAddr is where the tag API listens when nobody says.
const DefaultAddr = "localhost:8080"

// Project is a loaded manifest: everything runtime.New and server.New need.
type Project struct {
	Name      string
	Addr      string
	Runtime   runtime.Options
	Server    server.Options
	sparkplug *SparkplugConfig
	drivers   []nio.NamedDriver // the configured drivers, named; nil for the implicit memory loopback
	devices   *devbind.Set      // devices: resolved; nil when none
	wired     *wirebind.Set     // struct wiring resolved; nil when none
	ioList    *iobind.Set       // the I/O list resolved; nil when none
	// ioDisabled: the I/O list warnings check.disable switches off.
	ioDisabled map[string]bool
	// exprShadows: an expr: member's sibling hides a project tag (warnings).
	exprShadows []string
	// wiringWarnings: how the instances' connections connect (warnings).
	wiringWarnings []string
	// wiredAlarms: the instances' alarms and comms-loss alarms.
	wiredAlarms *wiredAlarmSet
	// Plant is the plant model (plant:), nil when the manifest has none.
	Plant *plant.Plant
	// Requirements is the requirements file's path in the project
	// (requirements:), "" when none. naut check reads it; nothing else does.
	Requirements string
	// Style is the manifest's style: as written, "" when none. cmd/naut reads
	// and judges it: a check here costs the browser build 2 KB.
	Style string
	// Docs is the manifest's docs: key (nil when absent).
	Docs *DocsConfig
	// DocsIntroDisabled: check.disable switches the introduction warnings off.
	DocsIntroDisabled bool
	// ReqDisabled: the requirements warnings check.disable switches off.
	ReqDisabled map[string]bool

	// ioDiffers, set by NewIOConfig, says whether a driver runs a live I/O
	// configuration other than the manifest's (the status row's differs).
	ioDiffers func(driver string) bool

	// SimReplaced is what does something else than the project says, because
	// this process runs in sim-only (EnterSimOnly); nil outside it.
	SimReplaced []SimReplaced
	// Notices are what the platform changed about the project to run it:
	// in the browser playground, the field drivers it simulated and the
	// network servers it left off. Always empty on a real controller.
	Notices []string

	// HMIDir is server.hmi's path, cleaned and relative to the project
	// (e.g. "hmi/build") — "" when unset. `naut build` uses it to warn
	// on a large embed; Server.HMI (above) is the fs.FS actually served.
	HMIDir string

	// HMIMissing is true when server.hmi names a directory (HMIDir) that
	// does not exist on fsys — the normal state of a fresh clone, since
	// an HMI's own build output is gitignored. Load leaves Server.HMI nil
	// in that case, so the built-in dashboard keeps "/" instead of the
	// server 404ing every request once the HMI it can't find claims the
	// route; `naut run` and `naut build` each check this to print their
	// own one-line "not built yet" warning naming HMIDir.
	HMIMissing bool

	// HMIApp is an app naut builds itself (the caller does, with the
	// project's directory: internal/hmibuild): server.hmi names it (its
	// src/routes in it), or names its build output, which isn't there.
	HMIApp string

	// HMIScreens is a project with no server.hmi and *.mimic.json in it:
	// the caller builds the default app, a page per mimic.
	HMIScreens bool
	// HMIPlant is a project with no server.hmi and no mimic, whose plant
	// model has equipment: naut builds the asset and area pages from it.
	HMIPlant bool

	// PWA and PWAIcon are the manifest's pwa: section and its icon file's
	// bytes (nil without one); the caller that builds the HMI gives them
	// to the build.
	PWA     *PWAConfig
	PWAIcon []byte

	// Checkout is the manifest's checkout: section (#719), nil without one;
	// CheckoutSheet is the sheet it names.
	Checkout *CheckoutConfig
	// Cameras are the manifest's cameras: section (#724).
	Cameras CameraRows
	// CameraSnapshots is the manifest's camera-snapshots: policy (#724).
	CameraSnapshots CameraSnapshotsCfg
	// CameraStreams is the manifest's camera-streams: policy (#724).
	CameraStreams CameraStreamsCfg
	// AlarmNotifiers are heard by the alarm engine besides the manifest's
	// alarms.notify: ones: what a controller composes in (the cameras'
	// snapshot on alarm, #724).
	AlarmNotifiers []alarm.Notifier
	// PairAlarm, set by `naut run` on a pair member, is the no-leader
	// alarm it raises on an engine of its own (#1436, alarms_pair.go).
	PairAlarm *PairAlarm
	// LeadMovingAlarm, likewise, is the alarm it raises while slow scans
	// keep taking the lead from it (#2103).
	LeadMovingAlarm *PairAlarm
	checkout        any // the sheet, see CheckoutSheet

	// Retain/Redundancy carry the manifest's sections for `naut run`
	// to wire; Load itself constructs nothing — check, build, and the LSP
	// load projects too, and must not touch a cluster to do it.
	Retain     *RetainConfig
	Redundancy *RedundancyConfig
	// WriteBack is parameters.writeBack: off, patch or commit (#718).
	WriteBack string
	Audit     *AuditConfig
	// Auth is the compiled auth: block, or nil when the manifest has none.
	Auth *auth.Policy
	// AuthStateDir is the auth: block's state-dir (where the users file
	// lives), "" when it names none.
	AuthStateDir string
	// AuthOIDC is the auth: block's oidc: (#708 PR 6), nil without one:
	// naut run builds the provider's client from it.
	AuthOIDC *AuthOIDC
	tls      *TLSConfig // server.tls (TLSFiles)

	// Alarms is the composed `alarms:` section (alarm-files folded in),
	// or nil when the manifest declares none. Load composes and validates
	// it; building the engine over a compiled runtime is a separate call
	// (see alarms.go) for the same reason Sparkplug is: Load must stay
	// side-effect-free so check, build and the LSP can use it.
	Alarms *AlarmsConfig

	// substitutes is the manifest's `substitutes:` resolved against the
	// input tags (Substitutes).
	substitutes []SubstituteSpec

	//OPCUA
	OPCUA *OPCUAConfig

	// WriteGate, when set, is asked before a protocol server accepts a
	// write from outside: false on a standby replica, whose store is stale.
	// `naut run` sets it with the elector (wireRedundancy); OPCUAServer
	// hands it to the OPC UA server. Nil: always writable (no redundancy).
	WriteGate func() bool
	// Member names this controller within a redundant pair (a or b), set
	// by `naut run`; "" outside a pair. The OPC UA server's ApplicationUri
	// carries it, so the two controllers are two servers to a client
	// (#716).
	Member string

	// AlarmDirectory is where escalation's channels find each person's
	// address and their own credentials (#715): the contacts and secrets
	// files in the controller's state directory (alarm/oncall). `naut run`
	// sets it before NewAlarms when alarms.channels names a channel; nil
	// with one configured is an error there.
	AlarmDirectory channel.Directory

	// PushSend pages a person's phones for alarms.channels.push (#722).
	// `naut run` sets it before NewAlarms: it forwards to the server's
	// sender, which does not exist yet when the alarms are built.
	PushSend func(ctx context.Context, m escalate.Message) error
	// AckLink mints the ack link a page carries (#715,
	// escalate.Options.AckLink): naut run hands in the server's, since the
	// server holds the key and answers the link. Nil: pages carry none.
	AckLink func(m escalate.Message, via string) string
	// AckCode makes an SMS page's reply code (#715 inbound,
	// escalate.Options.AckCode), handed in by naut run as AckLink is.
	AckCode func(m escalate.Message, via string) string
}

// RetainNames resolves the retain section's defaults against the project
// name: (configMapName, filePath), ready for retain.New.
// Drivers are the project's configured drivers, each with its name, as
// Load built them (none dials until started): what a test that answers
// them in process, with virtual devices, resolves its bindings from. Nil
// for the implicit memory loopback.
func (p *Project) Drivers() []nio.NamedDriver { return p.drivers }

// Devices is the project's devices: resolved against profiles/; nil when
// it declares none.
func (p *Project) Devices() *devbind.Set { return p.devices }

// Wired is the project's struct wiring resolved: its instances; nil when it
// has none.
func (p *Project) Wired() *wirebind.Set { return p.wired }

// ExprShadows are the warnings for expr: members whose bare name reads a
// sibling member where a project tag of the same name exists: the sibling
// wins (one-struct-model §6), as a local does over a tag.
func (p *Project) ExprShadows() []string { return p.exprShadows }

// WiringWarnings are what naut check says about the instances'
// connections: security None, a node read by namespace index alone.
func (p *Project) WiringWarnings() []string { return p.wiringWarnings }

func (p *Project) RetainNames() (configMap, file string) {
	configMap, file = p.Name+"-retain", "retain.json"
	if p.Retain.ConfigMap != "" {
		configMap = p.Retain.ConfigMap
	}
	if p.Retain.File != "" {
		file = p.Retain.File
	}
	return configMap, file
}

// LeaseName resolves the redundancy section's default lease name.
func (p *Project) LeaseName() string {
	if p.Redundancy.Lease != "" {
		return p.Redundancy.Lease
	}
	return p.Name
}

// Sparkplug builds the manifest's edge node over a compiled runtime, or
// (nil, nil) when the manifest has no sparkplug section.
// SparkplugWritable is the manifest's sparkplug.writable, nil without a
// sparkplug section.
func (p *Project) SparkplugWritable() []string {
	if p.sparkplug == nil {
		return nil
	}
	return p.sparkplug.Writable
}

// declaredNames is every tag name the project declares, in any role, spelled
// exactly as declared: the store keys a tag by its declared spelling and a
// driver delivers by exact name, so a name that differs only in case never
// arrives either. A global a program binds through VAR_EXTERNAL with no tag
// declaration is not in the store, so it is not declared here.
func declaredNames(o runtime.Options, rt *runtime.Runtime) map[string]bool {
	out := map[string]bool{}
	for _, d := range o.Tags {
		out[d.Name] = true
	}
	for _, list := range [][]string{o.Inputs, o.Outputs, rt.Inputs(), rt.Outputs()} {
		for _, name := range list {
			out[name] = true
		}
	}
	for name := range o.Seed {
		out[name] = true
	}
	return out
}

// hasProgramDecl reports whether src contains a PROGRAM declaration,
// deciding by lexical token rather than raw text: a comment or string
// literal containing the word "program" (e.g. a block comment that reads
// "program; the site program owns...") must not count, or a library file
// gets misidentified as a program and silently dropped from the composed
// library set — surfacing later as spurious "unknown type" errors for
// whatever it declared. lang/st's lexer already strips (* ... *) and //
// comments and tokenizes string literals separately from keywords, so a
// single PROGRAM token scan is both cheap and correct without a full parse.
func hasProgramDecl(src []byte) bool {
	return stproject.DeclaresProgram(string(src))
}

// ReadManifest decodes a manifest and stops there — no programs compiled, no
// driver constructed, nothing opened beyond the manifest and its tag files.
// Tooling that only needs the declarations uses this instead of Load: the
// language server reads a project's tags this way to answer completion and
// hover, and must stay cheap enough to do it on a keystroke.
//
// name selects the manifest; "" means nautilus.yaml. A project may hold
// several — one per site — sharing the same programs and differing in which
// tag files they compose.
func ReadManifest(fsys fs.FS, name string) (*Manifest, error) {
	return readManifest(fsys, name, false)
}

// ReadManifestForCheckoutInit is ReadManifest without reading the checkout
// sheet (its settings are still checked): `naut checkout init` writes the sheet a manifest's checkout: section
// asks for, so it must read a manifest whose sheet is not there yet.
func ReadManifestForCheckoutInit(fsys fs.FS) (*Manifest, error) {
	return readManifest(fsys, "", true)
}

func readManifest(fsys fs.FS, name string, noSheet bool) (*Manifest, error) {
	if name == "" {
		name = ManifestName
	}
	name, err := projectPath(name)
	if err != nil {
		return nil, fmt.Errorf("manifest %w", err)
	}
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("no %s: %w", name, err)
	}
	var m Manifest
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			// The decoder reports a file with no document as a bare EOF,
			// which says nothing a person can act on.
			return nil, fmt.Errorf("%s: the file is empty — a manifest needs at least a name: and a tasks: list (naut new writes one)", name)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := simManifest(&m, name); err != nil {
		return nil, err
	}
	if !dialect.Known(m.Dialect) {
		return nil, fmt.Errorf("%s: dialect %q is not one of %s", name, m.Dialect, strings.Join(dialect.Names, ", "))
	}
	if _, err := m.Check.Structure(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(m.Devices) > 0 {
		set, err := devbind.Resolve(fsys, m.Devices)
		if err != nil {
			return nil, fmt.Errorf("%s: devices: %w", name, err)
		}
		switch m.DeviceCommands {
		case "", devbind.CommandsTags:
		case devbind.CommandsMembers:
			if err := set.UseMembers(); err != nil {
				return nil, fmt.Errorf("%s: device-commands: members: %w", name, err)
			}
		default:
			return nil, fmt.Errorf("%s: device-commands %q is not one of %s, %s", name, m.DeviceCommands, devbind.CommandsTags, devbind.CommandsMembers)
		}
		m.devices = set
	} else if m.DeviceCommands != "" {
		return nil, fmt.Errorf("%s: device-commands: %s, and the project has no devices:", name, m.DeviceCommands)
	}
	if m.PlantFile != "" {
		pf, err := projectPath(m.PlantFile)
		if err != nil {
			return nil, fmt.Errorf("%s: plant: %w", name, err)
		}
		pl, err := plant.Read(fsys, pf)
		if err != nil {
			return nil, fmt.Errorf("%s: plant: %w", name, err)
		}
		if err := validatePlantAlarms(pl); err != nil {
			return nil, fmt.Errorf("%s: plant: %w", name, err)
		}
		m.plant = pl
	}
	if m.Requirements != "" {
		rf, err := projectPath(m.Requirements)
		if err != nil {
			return nil, fmt.Errorf("%s: requirements: %w", name, err)
		}
		m.Requirements = rf
	}
	if err := validateDocs(fsys, m.Docs); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := m.readPWA(fsys); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := m.readCheckout(fsys, !noSheet); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := validateCameras(m.Cameras, m.CameraSnapshots, m.CameraStreams); err != nil {
		return nil, fmt.Errorf("%s: cameras: %w", name, err)
	}
	if m.Parameters != nil {
		switch m.Parameters.WriteBack {
		case "", WriteBackOff, WriteBackPatch, WriteBackCommit:
		default:
			return nil, fmt.Errorf("%s: parameters.writeBack %q is not one of off, patch, commit", name, m.Parameters.WriteBack)
		}
	}
	if err := composeTags(fsys, &m, name); err != nil {
		return nil, err
	}
	if err := composeWiring(fsys, &m, name, raw); err != nil {
		return nil, err
	}
	if err := composeIOList(fsys, &m, name); err != nil {
		return nil, err
	}
	if err := composeAlarms(fsys, &m); err != nil {
		return nil, err
	}
	if err := composeTuning(fsys, &m); err != nil {
		return nil, err
	}
	// Again, with what the tag, wiring and alarm files brought in.
	if err := simManifest(&m, name); err != nil {
		return nil, err
	}
	if m.Auth == nil && authKeyNull(raw) {
		return nil, fmt.Errorf("%s: %w", name, errAuthNull)
	}
	if m.authPolicy, err = compileAuth(m.Auth); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if m.Auth != nil && m.Auth.OIDC != nil && m.Redundancy != nil && !m.Redundancy.Pair() {
		return nil, fmt.Errorf("%s: %w", name, errOIDCLease)
	}
	if m.Server.TLS != nil && m.Server.TLS.SelfSigned && m.Redundancy != nil {
		return nil, fmt.Errorf("%s: %w", name, errSelfSignedPair)
	}
	if m.Auth != nil && m.OPCUA != nil && m.OPCUA.AnonymousWrites {
		// Under auth: an OPC UA session writes as a user or as a mapped
		// certificate; an anonymous session on None is neither, so the
		// switch would open nothing. Refused rather than silently ignored.
		return nil, fmt.Errorf("%s: opcua.anonymous-writes cannot be used with an auth: block: an OPC UA client writes as a user (a UserName token) or as a certificate mapped in auth.opcua-certificates", name)
	}
	return &m, nil
}

// DeviceSet is the manifest's devices: resolved against profiles/; nil
// when it declares none.
func (m *Manifest) DeviceSet() *devbind.Set { return m.devices }

// AuthPolicy is the manifest's auth: block compiled (#708), or nil when
// it has none: what a command serving the project without Load (naut
// logix serve --project) enforces.
func (m *Manifest) AuthPolicy() *auth.Policy { return m.authPolicy }

// PWAConfig is the manifest's pwa: section (#722).
type PWAConfig struct {
	// Name is the installed app's name; "" is the project's name.
	Name string `yaml:"name"`
	// ShortName is the label under the icon; "" is Name.
	ShortName string `yaml:"short-name"`
	// ThemeColor is "#rrggbb": the browser chrome and splash color.
	ThemeColor string `yaml:"theme-color"`
	// Icon is a square PNG of 512 pixels or more, in the project.
	Icon string `yaml:"icon"`
}

var pwaColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// CheckoutConfig is the manifest's checkout: section (#719).
type CheckoutConfig struct {
	// File is the sheet, relative to the project; checkout.yaml when empty.
	File string `yaml:"file"`
	// Signoff is who may seal a run: "two-person" (the default) needs a
	// signer who recorded none of the run's results; "single" lets the
	// person who recorded them sign. naut check warns on single, and the
	// sealed record says so.
	Signoff string `yaml:"signoff"`
	// RealIO names the drivers and devices (as `naut check` and the sealed
	// record name them) that reach real field I/O although the controller
	// cannot tell from the endpoint: a driver that keeps its hosts in a manifest
	// file, a local gateway on a loopback address. The controller refuses to
	// sign off a run against what looks like virtual devices, or endpoints it
	// cannot read, except for these names; the sealed record lists them. It
	// waives nothing else: a project with no driver, or with another simulator
	// beside them, is still refused.
	RealIO []string `yaml:"real-io"`
}

// Checkout sign-off rules.
const (
	SignoffTwoPerson = "two-person"
	SignoffSingle    = "single"
)

// Attested is the drivers and devices the manifest says reach real field I/O
// (checkout: real-io).
func (c *CheckoutConfig) Attested() []string {
	if c == nil {
		return nil
	}
	return c.RealIO
}

// SignoffRule is the sign-off rule in force: two-person unless the manifest
// says single.
func (c *CheckoutConfig) SignoffRule() string {
	if c != nil && c.Signoff == SignoffSingle {
		return SignoffSingle
	}
	return SignoffTwoPerson
}

// DefaultCheckoutFile is the sheet's name when the manifest names none.
const DefaultCheckoutFile = "checkout.yaml"

// readCheckout validates the checkout: section (the sign-off rule, the sheet's
// path, which stays inside the project) and, when readSheet, reads and
// validates the sheet.
func (m *Manifest) readCheckout(fsys fs.FS, readSheet bool) error {
	c := m.Checkout
	if c == nil {
		return nil
	}
	switch c.Signoff {
	case "", SignoffTwoPerson, SignoffSingle:
	default:
		return fmt.Errorf("checkout.signoff %q is not one of two-person, single", c.Signoff)
	}
	file := c.File
	if file == "" {
		file = DefaultCheckoutFile
	}
	fp, err := projectPath(file)
	if err != nil {
		return fmt.Errorf("checkout.file: %w", err)
	}
	if !readSheet {
		return nil
	}
	sh, err := loadCheckoutSheet(fsys, fp)
	if err != nil {
		return err
	}
	m.checkoutSheet = sh
	return nil
}

// maxPWAIcon bounds the icon file read at load.
const maxPWAIcon = 4 << 20

func (m *Manifest) readPWA(fsys fs.FS) error {
	p := m.PWA
	if p == nil {
		return nil
	}
	if p.ThemeColor != "" && !pwaColor.MatchString(p.ThemeColor) {
		return fmt.Errorf("pwa.theme-color %q is not a color like \"#0f1419\"", p.ThemeColor)
	}
	if p.Icon == "" {
		return nil
	}
	ip, err := projectPath(p.Icon)
	if err != nil {
		return fmt.Errorf("pwa.icon: %w", err)
	}
	b, err := fs.ReadFile(fsys, ip)
	if err != nil {
		return fmt.Errorf("pwa.icon: no %s in the project (a square PNG of 512 pixels or more), or remove pwa.icon to get a drawn one", ip)
	}
	if len(b) > maxPWAIcon {
		return fmt.Errorf("pwa.icon: %s is over %d MB: use a 512 or 1024 pixel PNG", ip, maxPWAIcon>>20)
	}
	m.pwaIcon = b
	return nil
}

// projectPath keeps a manifest-referenced file inside the project. The
// deployable artifact is the directory (or the archive built from it), so a
// path that escapes it would load in development and vanish once built.
func projectPath(p string) (string, error) {
	c := path.Clean(p)
	if !fs.ValidPath(c) {
		return "", fmt.Errorf("path %q is outside the project", p)
	}
	return c, nil
}

// HMIBuildHint names where to run the HMI's own build for a "not built
// yet" warning (see Project.HMIMissing): server.hmi points at a build's
// OUTPUT (e.g. "hmi/build"), one level under the HMI's own project
// ("hmi/"), which is where `npm run build` actually runs. Falls back to
// "its project" when hmiDir has no parent to name (server.hmi at the
// project root, an unusual layout).
func HMIBuildHint(hmiDir string) string {
	if parent := path.Dir(hmiDir); parent != "." && parent != "" && parent != "/" {
		return parent + "/"
	}
	return "its project"
}

// composeTags folds tag-files into m.Tags: each file in listed order, then
// the manifest's own tags last.
//
// A name declared twice is an ERROR naming both sources, never last-wins.
// Last-wins reads fine on the day it is written and rots silently: regenerate
// a tag file, and an override that no longer matches anything keeps applying,
// or stops applying, with no diff to show for it. The remedies stay legible —
// fix the generator, or narrow its scope so the tag is never generated.
func composeTags(fsys fs.FS, m *Manifest, manifestName string) error {
	if m.Target != nil && m.Target.Logix != nil {
		if why := m.Target.Logix.Definitions.problem(); why != "" {
			return fmt.Errorf("%s: target.logix.definitions: %s", manifestName, why)
		}
		if err := checkControllerAttributes(m.Target.Logix.ControllerAttributes, manifestName); err != nil {
			return err
		}
		for _, cs := range m.Target.Logix.ControllerScoped {
			if err := cs.Logix.check(TagConfig{Name: cs.Name, Type: "BLOCK"}, manifestName+" target.logix.controller-scoped"); err != nil {
				return err
			}
		}
	}
	// Keyed by ir.NameKey: tag names are IEC identifiers, so Level and
	// LEVEL are one tag declared twice (#197).
	type decl struct{ name, src string }
	from := make(map[string]decl, len(m.Tags))
	out := make([]TagConfig, 0, len(m.Tags))
	add := func(tags []TagConfig, src string) error {
		for _, t := range tags {
			// An unnamed tag is tagDefs' error to report, with its own
			// wording; skipping it here keeps one message per problem.
			if t.Name == "" {
				continue
			}
			if err := t.Logix.check(t, src); err != nil {
				return err
			}
			if ir.IsSystemFunction(t.Name) {
				return fmt.Errorf("tag %q (%s) has the name of a nautilus system function (%s()): rename the tag", t.Name, src, ir.NameKey(t.Name))
			}
			if prev, dup := from[ir.NameKey(t.Name)]; dup {
				if prev.name != t.Name {
					return fmt.Errorf("tag %q (%s) and tag %q (%s) are one tag — "+
						"tag names are case-insensitive, like every IEC identifier; "+
						"rename one, or declare it once", prev.name, prev.src, t.Name, src)
				}
				return fmt.Errorf("tag %q is declared in both %s and %s — "+
					"a tag may be declared once (fix the generator, or narrow "+
					"its scope so the tag is not generated)", t.Name, prev.src, src)
			}
			from[ir.NameKey(t.Name)] = decl{t.Name, src}
		}
		out = append(out, tags...)
		return nil
	}
	for _, f := range m.TagFiles {
		p, err := projectPath(f)
		if err != nil {
			return fmt.Errorf("tag-files: %w", err)
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("tag-files: %w", err)
		}
		var tags []TagConfig
		dec := yaml.NewDecoder(strings.NewReader(string(raw)))
		dec.KnownFields(true)
		if err := dec.Decode(&tags); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%s: %w (a tag file is a bare YAML list of tags, "+
				"with no top-level keys)", p, err)
		}
		if err := add(tags, p); err != nil {
			return err
		}
	}
	for _, dt := range m.devices.TagsByDevice() {
		var tags []TagConfig
		for _, t := range dt.Tags {
			tags = append(tags, TagConfig{Name: t.Name, Role: t.Role, Type: t.Type, Unit: t.Unit, Desc: t.Desc})
		}
		if err := add(tags, "devices: "+dt.Device); err != nil {
			return err
		}
	}
	if err := add(m.Tags, manifestName); err != nil {
		return err
	}
	m.Tags = out
	return nil
}

// Load reads a manifest and the project's IEC sources from fsys (a directory
// via os.DirFS, or a built binary's embedded archive). name selects the
// manifest; "" means nautilus.yaml.
func Load(fsys fs.FS, name string) (*Project, error) {
	mp, err := ReadManifest(fsys, name)
	if err != nil {
		return nil, err
	}
	m := *mp
	if len(m.Tasks) == 0 {
		return nil, fmt.Errorf("%s: at least one task (a program file) is required", ManifestName)
	}

	// Libraries: every PROGRAM-less .st/.ld/.fbd in the project root and
	// under lib/ — the same rule the editor, LSP, and pull use, so tooling
	// agrees.
	libFiles, err := stproject.Libraries(fsys, nil)
	if err != nil {
		return nil, err
	}
	libFiles = withDeviceTypes(libFiles, m.devices)
	libs := make([]string, len(libFiles))
	for i, l := range libFiles {
		libs[i] = l.ST
	}
	if err := checkSourcesParse(fsys, m, libFiles); err != nil {
		return nil, err
	}

	readProgram := func(t TaskConfig) (string, error) {
		if t.Program == "" {
			return "", fmt.Errorf("%s: every task needs a program file", ManifestName)
		}
		src, err := fs.ReadFile(fsys, path.Clean(t.Program))
		if err != nil {
			return "", fmt.Errorf("task program %q: %w", t.Program, err)
		}
		if !hasProgramDecl(src) {
			return "", fmt.Errorf("%s has no PROGRAM declaration", t.Program)
		}
		return string(src), nil
	}

	opts := runtime.Options{Libraries: libs}
	main := m.Tasks[0]
	if opts.Program, err = readProgram(main); err != nil {
		return nil, err
	}
	opts.Scan = time.Duration(main.Scan)
	opts.DtTag = main.DtTag
	opts.LateThreshold = time.Duration(main.LateThreshold)
	opts.CPUs, opts.Priority = cpuList(main.CPU), main.Priority
	if opts.Guard, err = main.guard(); err != nil {
		return nil, err
	}
	opts.ShareCPU = main.ShareCPU
	for _, t := range m.Tasks[1:] {
		src, err := readProgram(t)
		if err != nil {
			return nil, err
		}
		g, err := t.guard()
		if err != nil {
			return nil, err
		}
		name := t.Name
		if name == "" {
			name = strings.TrimSuffix(path.Base(t.Program), path.Ext(t.Program))
		}
		opts.Tasks = append(opts.Tasks, runtime.Task{
			Name:      name,
			Program:   src,
			Libraries: libs,
			Scan:      time.Duration(t.Scan),
			DtTag:     t.DtTag,
			// A task without its own threshold inherits the main task's
			// setting in runtime.New (Options.LateThreshold).
			LateThreshold: time.Duration(t.LateThreshold),
			CPUs:          cpuList(t.CPU),
			Priority:      t.Priority,
			Guard:         g,
			ShareCPU:      t.ShareCPU,
		})
	}

	if opts.Tags, err = tagDefs(m.Tags); err != nil {
		return nil, err
	}
	opts.Tags = append(opts.Tags, gvlTags(libs, opts.Tags)...)
	opts.Meta = applyTagMeta(opts.Tags, m.TagMeta)
	var drivers []nio.NamedDriver
	if opts.Driver, drivers, err = buildDrivers(fsys, m); err != nil {
		return nil, err
	}
	if opts.Driver, err = pairRuntimeStatus(opts.Driver, taskNames(opts)); err != nil {
		return nil, err
	}
	// Protocol inputs read as their init (or zero) until first delivered;
	// local I/O keeps the loud fault. Per tag, by its driver — comms.go.
	simulateDrivers(opts.Tags, drivers, opts.Driver)
	markComms(opts.Tags, opts.Driver)
	if err := checkDriverOutputs(opts.Tags, opts.Driver); err != nil {
		return nil, err
	}
	markReplicas(opts.Driver, m.Redundancy != nil)
	substitutes, err := resolveSubstitutes(m.Substitutes, opts.Tags)
	if err != nil {
		return nil, err
	}
	opts.Substitutable = substitutableRoots(substitutes)
	if err := checkNetworkSections(m); err != nil {
		return nil, err
	}
	if err := checkAudit(m.Audit); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := checkRedundancy(m.Redundancy); err != nil {
		return nil, err
	}
	if m.Redundancy != nil {
		if err := checkTakeoverHold(m.Redundancy.TakeoverHold, m.Tags, drivers); err != nil {
			return nil, err
		}
		if m.Redundancy.Failback != nil && m.Retain == nil {
			// Its state (suspended, and by whom) lives in the retain store:
			// without one, a takeover could not know an operator's suspend.
			return nil, errors.New("redundancy.failback needs a retain: section: whether failback is suspended (and by whom) is kept in the retain store, so a takeover keeps an operator's suspend")
		}
	}
	if opts.Channels, err = buildChannels(m); err != nil {
		return nil, err
	}
	if m.OPCUA != nil {
		if err := writable.Patterns(m.OPCUA.Writable).Validate(); err != nil {
			return nil, fmt.Errorf("opcua.%w", err)
		}
	}
	// sparkplug.writable as well, here rather than at sparkplug.New: naut
	// check reports it, and naut run refuses it before anything starts.
	if m.Sparkplug != nil {
		if err := writable.Patterns(m.Sparkplug.Writable).Validate(); err != nil {
			return nil, fmt.Errorf("sparkplug.%w", err)
		}
	}
	if m.Sparkplug != nil {
		switch m.Sparkplug.PrimaryHostOffline {
		case "", "buffer":
		case "disconnect":
			if m.Sparkplug.PrimaryHost == "" {
				return nil, fmt.Errorf("sparkplug.primary-host-offline: disconnect needs primary-host: the node ends its session when that host goes offline")
			}
		default:
			return nil, fmt.Errorf("sparkplug.primary-host-offline: %q is not buffer or disconnect", m.Sparkplug.PrimaryHostOffline)
		}
		if m.Sparkplug.StoreForwardFile != "" && m.Sparkplug.StoreForward <= 0 {
			return nil, fmt.Errorf("sparkplug.store-forward-file needs store-forward: the file journals that buffer")
		}
		if err := checkKeepalive(m.Sparkplug.Keepalive); err != nil {
			return nil, fmt.Errorf("sparkplug.%w", err)
		}
		if d := time.Duration(m.Sparkplug.DeviceDeathDelay); d < 0 || d > maxDeviceDeathDelay {
			return nil, fmt.Errorf("sparkplug.device-death-delay: %s: from 0 (DDEATH at once, the default) to %s", d, maxDeviceDeathDelay)
		}
	}
	if m.Sparkplug != nil && m.Sparkplug.Device != "" {
		return nil, fmt.Errorf("sparkplug.device: removed — each field connection is now its own Sparkplug device, named after its driver (eip, sparkplug-host) or its source id (modbus, snmp, redfish, prometheus); delete device: %s, and give a driver a name: to choose its device id", m.Sparkplug.Device)
	}

	addr := m.Server.Addr
	proxies, err := server.ParseTrustedProxies(m.Server.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	if t := m.Server.TLS; t != nil && !t.SelfSigned {
		for _, f := range []struct{ what, path string }{{"cert", t.Cert}, {"key", t.Key}} {
			if f.path == "" || !filepath.IsAbs(f.path) {
				return nil, fmt.Errorf("server: tls: %s %q: give an absolute path on the box, outside the project (a private key never belongs in git)", f.what, f.path)
			}
		}
	}
	if addr == "" {
		addr = DefaultAddr
	}
	projName := m.Name
	if projName == "" {
		projName = "nautilus"
	}
	var hmiFS fs.FS
	var hmiDir, hmiApp string
	var hmiMissing bool
	if m.Server.HMI != "" {
		hmiPath, err := projectPath(m.Server.HMI)
		if err != nil {
			return nil, fmt.Errorf("server.hmi: %w", err)
		}
		hmiDir = hmiPath
		// Check existence up front (rather than deferring to serve time,
		// as an earlier version of this did) so the caller can decide
		// what "not built yet" means for it: `naut check`/the language
		// server say nothing (HMIMissing is just metadata to them);
		// `naut run` and `naut build` each print their own one-line
		// warning and fall back to the built-in dashboard instead of
		// leaving Server.HMI set to an fs.FS that 404s every request —
		// see server.handleHMI, which has no way to know "no files here"
		// means "give '/' back to the dashboard" instead of "the HMI's
		// own build is just an empty SPA."
		switch st, statErr := fs.Stat(fsys, hmiPath); {
		case statErr != nil && errors.Is(statErr, fs.ErrNotExist):
			hmiMissing = true
		case statErr != nil:
			return nil, fmt.Errorf("server.hmi: %w", statErr)
		case !st.IsDir():
			return nil, fmt.Errorf("server.hmi: %s: not a directory (run the HMI's own build first, e.g. `npm run build` in its project)", hmiPath)
		case isApp(fsys, hmiPath):
			// the app itself (src/routes in it): naut builds it
			hmiApp = hmiPath
		default:
			if hmiFS, err = fs.Sub(fsys, hmiPath); err != nil {
				return nil, fmt.Errorf("server.hmi: %w", err)
			}
		}
		// an app's own build output that isn't there (hmi/build before any
		// `npm run build`): naut builds the app it comes from instead
		if hmiMissing && isApp(fsys, path.Dir(hmiPath)) {
			hmiApp, hmiMissing = path.Dir(hmiPath), false
		}
	}
	// A controller `naut build` made carries its HMI already built.
	if st, err := fs.Stat(fsys, BuiltHMIDir+"/index.html"); err == nil && !st.IsDir() {
		if sub, err := fs.Sub(fsys, BuiltHMIDir); err == nil {
			hmiFS, hmiApp, hmiMissing = sub, "", false
		}
	}
	noApp := m.Server.HMI == "" && hmiFS == nil
	mimics := noApp && hasMimics(fsys)
	// a plant model with equipment is enough for the asset and area pages,
	// equipment with only I/O list signals included (io-list.md §9)
	signalled := m.ioList.Signalled()
	plantPages := noApp && !mimics && m.plant != nil && slices.ContainsFunc(m.plant.Equipment, func(e plant.Equipment) bool {
		return e.Tag != "" || e.Device != "" || signalled[strings.ToLower(e.ID)]
	})
	screens := mimics
	return &Project{
		Notices:     platformNotices(m),
		SimReplaced: simReplaced(&m, drivers),
		Name:        projName,
		Addr:        addr,
		Runtime:     opts,
		Server: server.Options{
			Interval:     time.Duration(m.Server.Interval),
			OnlineEdits:  m.Server.OnlineEdits,
			HistorianURL: m.Server.Historian,
			HMI:          hmiFS,
			Substitutes:  serverSubstitutes(substitutes),

			TrustedProxies: proxies,
		},
		sparkplug:         m.Sparkplug,
		substitutes:       substitutes,
		drivers:           drivers,
		devices:           m.devices,
		wired:             m.wired,
		ioList:            m.ioList,
		ioDisabled:        m.Check.IODisabled(),
		exprShadows:       m.exprShadows,
		wiringWarnings:    m.wiringWarnings,
		wiredAlarms:       m.wiredAlarms,
		Plant:             m.plant,
		Requirements:      m.Requirements,
		Style:             m.Style,
		Docs:              m.Docs,
		DocsIntroDisabled: m.Check.DocsIntroDisabled(),
		ReqDisabled:       m.Check.ReqDisabled(),
		OPCUA:             m.OPCUA,
		Retain:            m.Retain,
		WriteBack:         m.WriteBackMode(),
		Audit:             m.Audit,
		Auth:              m.authPolicy,
		Redundancy:        m.Redundancy,
		Alarms:            m.Alarms,
		HMIDir:            hmiDir,
		HMIMissing:        hmiMissing,
		HMIApp:            hmiApp,
		HMIScreens:        screens,
		HMIPlant:          plantPages,
		PWA:               m.PWA,
		PWAIcon:           m.pwaIcon,
		Checkout:          m.Checkout,
		Cameras:           m.Cameras,
		CameraSnapshots:   m.CameraSnapshots,
		CameraStreams:     m.CameraStreams,
		checkout:          m.checkoutSheet,

		AuthStateDir: m.authStateDir(),
		AuthOIDC:     m.authOIDC(),
		tls:          m.Server.TLS,
	}, nil
}

// authStateDir is the auth: block's state-dir, "" without one.
func (m *Manifest) authStateDir() string {
	if m.Auth == nil {
		return ""
	}
	return m.Auth.StateDir
}

// authOIDC is the auth: block's oidc:, nil without one.
func (m *Manifest) authOIDC() *AuthOIDC {
	if m.Auth == nil {
		return nil
	}
	return m.Auth.OIDC
}

// AuthStateDir is the auth: block's state-dir, "" without one: where the
// users file lives (naut users reads the manifest, not a Project).
func (m *Manifest) AuthStateDir() string { return m.authStateDir() }

// TLSSelfSigned reports server.tls: self-signed: the controller makes its
// own certificate in its state directory (cmd/naut selfSignedTLS).
func (p *Project) TLSSelfSigned() bool { return p.tls != nil && p.tls.SelfSigned }

// TLSFiles are server.tls's certificate and key paths, "" without it (and
// for self-signed).
func (p *Project) TLSFiles() (cert, key string) {
	if p.tls == nil {
		return "", ""
	}
	return p.tls.Cert, p.tls.Key
}

// BuiltHMIDir is where `naut build` puts the HMI it built into a
// controller's embedded project: served as it is, never rebuilt.
const BuiltHMIDir = ".naut/hmi"

// isApp reports whether dir is a SvelteKit-style app naut builds itself.
func isApp(fsys fs.FS, dir string) bool {
	st, err := fs.Stat(fsys, path.Join(dir, "src", "routes"))
	return err == nil && st.IsDir()
}

// isProject reports whether dir holds a project of its own (a
// nautilus.yaml): its screens are its own, not its parent's.
func isProject(fsys fs.FS, dir string) bool {
	_, err := fs.Stat(fsys, path.Join(dir, ManifestName))
	return err == nil
}

// hasMimics reports whether the project has a *.mimic.json outside
// node_modules, dot and build directories.
func hasMimics(fsys fs.FS) bool {
	found := false
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return fs.SkipAll
		}
		if d.IsDir() {
			n := d.Name()
			if p != "." && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "build" || n == "dist" || isProject(fsys, p)) {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".mimic.json") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// libraries composes the project's prelude: every root-level file with no
// PROGRAM, plus every `.st`/`.ld`/`.fbd` file under lib/ at any depth (see
// stproject.LibDir). `.st` files join verbatim, in path order; then `.ld`
// and `.fbd` files — libraries of ladder / netlist FUNCTION_BLOCKs, the IEC
// answer to a JSR — transpiled to ST, also in path order. See
// internal/stproject for why that tier order, and why it never decides
// whether a call resolves.
//
// Unlike the editor-side composition, a library that will not transpile is
// an ERROR here, and so is a PROGRAM under lib/: this is the path `naut
// check`, `run`, `build` and `test` take, and silently dropping a block
// would fail later as "unknown type" in whichever program used it. Errors
// name the file by its project-relative path (lib/motor.ld). The rule
// itself is stproject.Libraries, shared with `naut compose` (what the VS
// Code extension downloads), so the two can never disagree.
func libraries(fsys fs.FS) ([]string, error) {
	libs, err := stproject.Libraries(fsys, nil)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(libs))
	for i, l := range libs {
		out[i] = l.ST
	}
	return out, nil
}

// gvlTags turns a GVL — a library file's file-level VAR_GLOBAL block, the
// Codesys habit (#175) — into tags: each global the manifest does not
// already declare becomes a state tag, seeded with the zero of its
// declared type (runtime.expandTags), so it exists from scan one, is
// visible to every program (the block composes into each one's prelude),
// and reaches the HMI and the tag API like any other tag. A global the
// manifest also declares is that tag: the manifest supplies its role,
// init, unit and desc, and the GVL's declaration must agree with a type:
// it states. VAR_GLOBAL CONSTANT entries are constants, not tags.
func gvlTags(libs []string, declared []runtime.TagDef) []runtime.TagDef {
	have := make(map[string]bool, len(declared))
	at := make(map[string]int, len(declared))
	for i, d := range declared {
		have[ir.NameKey(d.Name)] = true
		at[ir.NameKey(d.Name)] = i
	}
	var out []runtime.TagDef
	for _, src := range libs {
		prog, err := st.Parse(src)
		if err != nil {
			continue // the library reports its own error when it compiles
		}
		for _, g := range st.FileGlobals(prog) {
			if i, ok := at[ir.NameKey(g.Name)]; ok && g.Retain && !g.Constant {
				// The manifest declares the global too: VAR_GLOBAL RETAIN
				// still keeps it (a manifest line cannot un-retain it).
				declared[i].Retain = true
			}
			if g.Constant || have[ir.NameKey(g.Name)] {
				continue
			}
			have[ir.NameKey(g.Name)] = true
			out = append(out, runtime.TagDef{Name: g.Name, Role: runtime.RoleState, GVL: true, Retain: g.Retain})
		}
	}
	return out
}

// TagDefs is the manifest's tags as the runtime declares them, plus each
// task's dt-tag (a REAL the runtime writes every scan): the table a
// program compiles against without declaring its tags. Tooling that
// compiles one file at a time — `naut check`, the language server —
// resolves it with runtime.ResolveTagScope, exactly as runtime.New does.
func TagDefs(m *Manifest) ([]runtime.TagDef, error) {
	defs, err := tagDefs(m.Tags)
	if err != nil {
		return nil, err
	}
	for _, t := range m.Tasks {
		if t.DtTag == "" {
			continue
		}
		dup := false
		for _, d := range defs {
			if ir.SameName(d.Name, t.DtTag) {
				dup = true
				break
			}
		}
		if !dup {
			defs = append(defs, runtime.State(t.DtTag, 0.0))
		}
	}
	return defs, nil
}

// TagDefsFor finds the manifest governing a source file (nautilus.yaml in
// its directory or the nearest one above it) and returns its TagDefs; nil
// when the file is in no project, or the manifest does not read.
func TagDefsFor(file string) []runtime.TagDef {
	defs, _, _, _ := TagDefsForErr(file, "")
	return defs
}

// TagDefsForErr is TagDefsFor with the reason it has nothing: the
// governing manifest's directory and name, and the error reading it or
// its tags (an unknown role, a setpoint with neither init nor type). No
// manifest above file is no error. `naut check` reports the error rather
// than compiling the programs against no tags, which only says each tag
// they use is undeclared.
//
// manifestName selects the manifest as `-m` does ("" is nautilus.yaml):
// the nearest directory holding it or nautilus.yaml is the project, and
// it is read through manifestName when it has that file — so `naut check
// -m field.yaml` scopes the programs by field.yaml's tags, and a nested
// project without a field.yaml still by its own nautilus.yaml.
func TagDefsForErr(file, manifestName string) (defs []runtime.TagDef, manifestDir, manifest string, err error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, "", "", nil
	}
	dir, name, ok := governingManifest(abs, manifestName)
	if !ok {
		return nil, "", "", nil
	}
	m, err := ReadManifest(DirFS(dir), name)
	if err != nil {
		return nil, dir, name, err
	}
	defs, err = TagDefs(m)
	if err != nil {
		return nil, dir, name, err
	}
	return WithSubstituteCompanions(m, defs), dir, name, nil
}

// GoverningManifest is the manifest that governs file: the directory that
// holds it and its name, the nearest in the file's directory or above
// (manifestName first, when given, then nautilus.yaml). ok is false outside
// a project. A program in a subfolder is governed by the root's manifest,
// so this, not stproject.ProjectRoot, is the project a file belongs to.
func GoverningManifest(file, manifestName string) (dir, name string, ok bool) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", "", false
	}
	return governingManifest(abs, manifestName)
}

// governingManifest finds the manifest that governs the file at abs: the
// nearest one in its directory or above (manifestName first, when given,
// then nautilus.yaml).
func governingManifest(abs, manifestName string) (dir, name string, ok bool) {
	names := []string{ManifestName}
	if manifestName != "" && manifestName != ManifestName {
		names = []string{manifestName, ManifestName}
	}
	dir = filepath.Dir(abs)
	for range 32 {
		for _, name := range names {
			if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil || fi.IsDir() {
				continue
			}
			return dir, name, true
		}
		parent := filepath.Dir(dir)
		if parent == dir || stproject.Stops(dir) {
			return "", "", false
		}
		dir = parent
	}
	return "", "", false
}

// StructureFor is the structure-rule settings (lang/lint) of the project
// governing file: its manifest's check: section, or the defaults outside a
// project or when the manifest does not read (that error is reported on
// the manifest, by whoever reads it for tags).
func StructureFor(file, manifestName string) lint.Config {
	abs, err := filepath.Abs(file)
	if err != nil {
		return lint.Defaults()
	}
	dir, name, ok := governingManifest(abs, manifestName)
	if !ok {
		return lint.Defaults()
	}
	m, err := ReadManifest(DirFS(dir), name)
	if err != nil {
		return lint.Defaults()
	}
	cfg, _ := m.Check.Structure()
	return cfg
}

// TargetQuietFor is the warning rules of a deploy target (logix) the
// project governing file switches off in check: disable:; empty when the
// file is in no project or the manifest does not read.
func TargetQuietFor(file, manifestName, target string) map[string]bool {
	if m := manifestGoverning(file, manifestName); m != nil {
		return m.Check.TargetDisabled(target)
	}
	return nil
}

// LogixProgramTagsFor is LogixProgramTags of the project governing file;
// nil when the file is in no project or the manifest does not read.
func LogixProgramTagsFor(file, manifestName string) map[string]LogixProgramTag {
	if m := manifestGoverning(file, manifestName); m != nil {
		return m.LogixProgramTags()
	}
	return nil
}

// manifestGoverning reads the manifest governing file, nil for none.
func manifestGoverning(file, manifestName string) *Manifest {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil
	}
	dir, name, ok := governingManifest(abs, manifestName)
	if !ok {
		return nil
	}
	m, err := ReadManifest(DirFS(dir), name)
	if err != nil {
		return nil
	}
	return m
}

// PeersFor is the programs of the project governing file — every task's
// program, by its task name (the first task is main) — for the compile
// options' Peers: the language server and `naut check` compile one file
// at a time, and with these a reference to another task's instance
// (`t1.Q`) is told that tasks share only tags (#327), as runtime.New
// tells it. override holds unsaved editor buffers by absolute path; libs
// are the project's library sources (a ladder rung needs a user block's
// pins). nil when the file is in no project.
func PeersFor(file string, override map[string]string, libs []string) []st.PeerProgram {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil
	}
	dir := filepath.Dir(abs)
	for range 32 {
		if fi, err := os.Stat(filepath.Join(dir, ManifestName)); err == nil && !fi.IsDir() {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir || stproject.Stops(dir) {
			return nil
		}
		dir = parent
	}
	m, err := ReadManifest(DirFS(dir), "")
	if err != nil || len(m.Tasks) < 2 {
		return nil
	}
	var peers []st.PeerProgram
	for i, t := range m.Tasks {
		if t.Program == "" {
			continue
		}
		if SimPath(dir, t.Program) != nil {
			continue // refused where the manifest is checked
		}
		p := filepath.Join(dir, filepath.FromSlash(path.Clean(t.Program)))
		src, ok := override[p]
		if !ok {
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			src = string(raw)
		}
		name := t.Name
		switch {
		case i == 0:
			name = runtime.MainTaskName
		case name == "":
			name = strings.TrimSuffix(path.Base(t.Program), path.Ext(t.Program))
		}
		if peer, ok := runtime.PeerOf(src, name, libs...); ok {
			peers = append(peers, peer)
		}
	}
	return peers
}

func tagDefs(tags []TagConfig) ([]runtime.TagDef, error) {
	var defs []runtime.TagDef
	for _, t := range tags {
		if t.Name == "" {
			return nil, fmt.Errorf("%s: a tag needs a name", ManifestName)
		}
		var meta []runtime.TagOpt
		if t.Unit != "" {
			meta = append(meta, runtime.Unit(t.Unit))
		}
		if t.Desc != "" {
			meta = append(meta, runtime.Desc(t.Desc))
		}
		if t.Min != nil || t.Max != nil {
			if strings.ToLower(t.Role) != "setpoint" {
				return nil, fmt.Errorf("tag %s: min/max bound a setpoint's external writes; this tag is role %q — remove them or make it a setpoint", t.Name, t.Role)
			}
			if t.Min != nil && t.Max != nil && *t.Min > *t.Max {
				return nil, fmt.Errorf("tag %s: min %v is above max %v — swap them", t.Name, *t.Min, *t.Max)
			}
			if _, isText := t.Init.(string); isText {
				return nil, fmt.Errorf("tag %s: min/max bound a number; init %q is text — give it a numeric init (a TIME in milliseconds) or remove the range", t.Name, t.Init)
			}
			if f, ok := numericInit(t.Init); ok &&
				((t.Min != nil && f < *t.Min) || (t.Max != nil && f > *t.Max)) {
				return nil, fmt.Errorf("tag %s: init %v is outside its range %s — change init: or the range", t.Name, f, runtime.TagRange{Min: t.Min, Max: t.Max})
			}
			meta = append(meta, runtime.Range(t.Min, t.Max))
		}
		var def runtime.TagDef
		if t.instance != nil {
			defs = append(defs, runtime.InstanceTag(t.Name, t.Type, *t.instance, meta...))
			continue
		}
		switch strings.ToLower(t.Role) {
		case "input":
			if t.Init != nil {
				meta = append(meta, runtime.Init(t.Init))
			}
			def = runtime.Input(t.Name, meta...)
		case "output":
			if t.Init != nil {
				meta = append(meta, runtime.Init(t.Init))
			}
			def = runtime.Output(t.Name, meta...)
		case "setpoint":
			// A typed tag needs no init: zero-of-type is a complete, correctly
			// shaped value, which is exactly what a seed is for. An untyped
			// one still does — without either, it has no value on scan one and
			// no knowable shape.
			if t.Init == nil && t.Type == "" {
				return nil, fmt.Errorf("tag %s: a setpoint needs init or type (its value from scan one)", t.Name)
			}
			def = runtime.Setpoint(t.Name, t.Init, meta...)
		case "state":
			if t.Init == nil && t.Type == "" {
				return nil, fmt.Errorf("tag %s: state needs init or type", t.Name)
			}
			def = runtime.State(t.Name, t.Init, meta...)
		default:
			return nil, fmt.Errorf("tag %s: role must be input, output, setpoint, or state (got %q)", t.Name, t.Role)
		}
		def.Type = t.Type
		def.Retain = t.Retain
		defs = append(defs, def)
	}
	return defs, nil
}

// numericInit reads a scalar init as a number, for the range check.
func numericInit(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

// applyTagMeta layers a tag-meta: block onto the tags. A key matching a tag
// by name is merged into that tag's own documentation and WINS over it: the
// block exists precisely to say what a generator could not, so a hand-written
// unit must beat a generated blank — or an out-of-date generated string.
//
// Keys matching no tag (a dotted field path, or a typo) pass through to
// Options.Meta as-is. The meta key space is plain strings, so per-field
// documentation needs no new type; `naut check` reports keys that name
// nothing, which is where a typo surfaces.
func applyTagMeta(defs []runtime.TagDef, tm map[string]MetaConfig) map[string]runtime.TagMeta {
	if len(tm) == 0 {
		return nil
	}
	byName := make(map[string]int, len(defs))
	for i, d := range defs {
		byName[ir.NameKey(d.Name)] = i
	}
	out := make(map[string]runtime.TagMeta, len(tm))
	for key, mc := range tm {
		i, ok := byName[ir.NameKey(key)]
		if !ok {
			out[key] = runtime.TagMeta{Unit: mc.Unit, Desc: mc.Desc}
			continue
		}
		if mc.Unit != "" {
			defs[i].Meta.Unit = mc.Unit
		}
		if mc.Desc != "" {
			defs[i].Meta.Desc = mc.Desc
		}
	}
	return out
}

// normalize maps yaml's integer literals onto float64 (yaml decodes 65 as
// int, 65.0 as float64). BOOL and string pass through. A tag's init is
// NOT normalized (#1432): a float64 holds no integer above 2^53 exactly,
// so the init reaches runtime.expandTags as YAML decoded it, and
// ir.SeedFromInit converts it to the type the tag has (`type:`, or a
// program's VAR_EXTERNAL) exactly; a tag nothing types seeds a REAL from
// an int as from a float64 (runtime irValue).
func normalize(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	}
	return v
}

// buildDrivers resolves the manifest's driver:/drivers: pair into one
// nio.Driver. The singular form is sugar for a one-element list, so one
// construction path serves both; two or more wrap in nio.Multi, which is
// where duplicate tag ownership across drivers is refused (a load-time
// error naming both drivers — the same no-last-wins rule tag files keep).
// A memory entry among them takes what the others do not bind (memrest.go).
// It also returns every configured driver with its name — a lone one
// included, since a Sparkplug device is named after its driver — and
// none for the implicit memory loopback.
func buildDrivers(fsys fs.FS, m Manifest) (nio.Driver, []nio.NamedDriver, error) {
	configs, err := composeDriverConfigs(&m)
	if err != nil {
		return nil, nil, err
	}
	names := driverNames(configs)
	if m.Redundancy != nil {
		if err := noSerialUnderRedundancy(fsys, configs); err != nil {
			return nil, nil, fmt.Errorf("drivers: %w", err)
		}
	}
	switch len(configs) {
	case 0:
		// No driver section at all: the memory loopback, as ever.
		d, err := buildDriver(fsys, DriverConfig{})
		return d, nil, err
	case 1:
		// The resolved name rides into buildDriver on the config: a driver
		// that names a companion tag after itself (eip's <name>__Online)
		// gets the same name its status row and Sparkplug device carry.
		c := configs[0]
		c.Name = names[0]
		d, err := buildDriver(fsys, c)
		if err != nil {
			return nil, nil, err
		}
		labelCuts(d, c.Name, false)
		return d, []nio.NamedDriver{{Name: c.Name, Driver: d}}, nil
	}
	named := make([]nio.NamedDriver, 0, len(configs))
	for i, c := range configs {
		name := names[i]
		c.Name = name
		d, err := buildDriver(fsys, c)
		if err != nil {
			return nil, nil, fmt.Errorf("drivers[%d] (%s): %w", i, name, err)
		}
		labelCuts(d, name, true)
		named = append(named, nio.NamedDriver{Name: name, Driver: d})
	}
	// One Modbus device, one driver (#1721): checked across the set, before
	// a simulated set collapses to one.
	if err := oneDriverPerModbusDevice(fsys, named, configs); err != nil {
		return nil, nil, fmt.Errorf("drivers: %w", err)
	}
	if err := memoryBeside(named, configs, m.Tags); err != nil {
		return nil, nil, fmt.Errorf("drivers: %w", err)
	}
	if d, ok, err := oneSimulated(named, m.Tags, m.wired); ok {
		if err != nil {
			return nil, nil, fmt.Errorf("drivers: %w", err)
		}
		return d, named, nil
	}
	multi, err := nio.NewMulti(named...)
	if err != nil {
		return nil, nil, fmt.Errorf("drivers: %w", err)
	}
	return multi, named, nil
}

// composeDriverConfigs is the drivers the manifest builds, before naming:
// its driver:/drivers: entries, with the devices: rows' drivers and the
// instances' connections composed in (an instance's own OPC UA session
// finds its template in the entries as written). buildDrivers builds from
// it and driverConfigs (the live I/O view, naut check's warnings) reads it,
// so the two cannot drift apart.
func composeDriverConfigs(m *Manifest) ([]DriverConfig, error) {
	configs := m.Drivers
	if !reflect.DeepEqual(m.Driver, DriverConfig{}) {
		if len(configs) > 0 {
			return nil, fmt.Errorf("%s: driver: and drivers: are both set — drivers: is the plural of the same section, so move the single driver into the list", ManifestName)
		}
		configs = []DriverConfig{m.Driver}
	}
	raw := configs
	if m.devices.Len() > 0 && !m.devices.Members() {
		var err error
		if configs, err = withDevices(configs, m.devices); err != nil {
			return nil, err
		}
	}
	out, err := withWired(configs, raw, m.wired)
	if err != nil {
		return nil, err
	}
	if out, err = withIOList(out, m.ioList); err != nil {
		return nil, err
	}
	if m.devices.Members() {
		// The rows' Modbus sources joined the driver as instances (withWired),
		// not through withDevices: the one-connection rule holds all the same.
		for i, c := range out {
			if c.wiredConn != "" && strings.EqualFold(c.Type, "opcua-client") {
				// A row's own OPC UA session: an IO-Link master's carries its
				// ports (devbind.WrapWiredOPCUA, PortOutBindings).
				out[i].devices = m.devices
			}
			if strings.EqualFold(c.Type, "modbus") && c.wired != nil {
				if err := liveOnOneConnection(c, m.devices); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// labelCuts tells a driver its name for the writes-cut counter (#710,
// fence.CutLabel): among several drivers a source is "driver/id".
func labelCuts(d nio.Driver, name string, multi bool) {
	if l, ok := d.(interface{ SetCutLabel(string, bool) }); ok {
		l.SetCutLabel(name, multi)
	}
}

// withDeviceTypes makes the composed device types this manifest's:
// stproject composes nautilus.yaml's devices:, and a project loaded with
// another manifest (-m field.yaml) declares its own.
func withDeviceTypes(libs []stproject.Library, set *devbind.Set) []stproject.Library {
	out := make([]stproject.Library, 0, len(libs)+1)
	for _, l := range libs {
		if l.Path != devprofile.TypesPath {
			out = append(out, l)
		}
	}
	if src, _ := set.TypesST(); src != "" {
		out = append(out, stproject.Library{Path: devprofile.TypesPath, ST: src})
	}
	return out
}

// withDevices hands the project's devices to their drivers: the Modbus
// devices to the project's Modbus driver, adding one when it declares none,
// and each OPC UA device to an opcua-client driver of its own, named after
// it (an OPC UA client talks to one server). The configs are copied, not
// changed.
func withDevices(configs []DriverConfig, set *devbind.Set) ([]DriverConfig, error) {
	out := append([]DriverConfig(nil), configs...)
	if set.Modbus() {
		at := -1
		for i, c := range out {
			if strings.EqualFold(c.Type, "modbus") {
				if at >= 0 {
					return nil, fmt.Errorf("devices: the project has more than one modbus driver; devices go to one, so keep one")
				}
				at = i
			}
		}
		if at < 0 {
			out = append(out, DriverConfig{Type: "modbus"})
			at = len(out) - 1
		}
		out[at].devices = set
		if err := liveOnOneConnection(out[at], set); err != nil {
			return nil, err
		}
	}
	taken := map[string]bool{}
	for _, n := range driverNames(out) {
		taken[strings.ToLower(n)] = true
	}
	// The opcua-client sections rows name in driver: are templates: each
	// device's own driver is made from one, and the section itself is
	// never built.
	template := map[int]bool{}
	for _, od := range set.OPCUARows() {
		if taken[strings.ToLower(od.Name)] {
			return nil, fmt.Errorf("devices: device %s is an OPC UA device, whose driver is named after it, and the project already has a driver %s: rename one", od.Name, od.Name)
		}
		c := DriverConfig{Type: "opcua-client", Security: od.Security, SecurityMode: od.SecurityMode}
		if od.Driver != "" {
			i, err := opcuaTemplate(out, od)
			if err != nil {
				return nil, err
			}
			template[i] = true
			c = out[i]
		}
		c.Name, c.Endpoint, c.devices, c.opcuaDevice = od.Name, od.Endpoint, set, od.Name
		out = append(out, c)
	}
	kept := out[:0:0]
	for i, c := range out {
		if !template[i] {
			kept = append(kept, c)
		}
	}
	return kept, nil
}

// templateKeys are the keys an opcua-client section a devices: row names
// in driver: may set: how the device's driver connects. The row gives the
// endpoint and the profile the manifest; a scan or tag class would match
// binding names the device derives (a row selects its points instead).
var templateKeys = map[string]bool{
	"type": true, "name": true, "security": true, "security-mode": true,
	"pki-dir": true, "username": true, "read-mode": true, "scan-rate": true,
}

// opcuaTemplate finds the section an OPC UA row's driver: names and
// checks it is one a device's driver can be made from.
func opcuaTemplate(configs []DriverConfig, od devbind.OPCUARow) (int, error) {
	at := -1
	for i, c := range configs {
		if c.Name != "" && strings.EqualFold(c.Name, od.Driver) {
			at = i
		}
	}
	if at < 0 {
		return 0, fmt.Errorf("devices: device %s: driver: %s is not a section of drivers: (an opcua-client section with the device's security, credentials and pki-dir)", od.Name, od.Driver)
	}
	c := configs[at]
	if !strings.EqualFold(c.Type, "opcua-client") {
		return 0, fmt.Errorf("devices: device %s: driver: %s is a %s driver; an OPC UA device's is an opcua-client section", od.Name, c.Name, c.Type)
	}
	var set []string
	v := reflect.ValueOf(c)
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if f.PkgPath != "" || key == "" || key == "-" || templateKeys[key] || v.Field(i).IsZero() {
			continue
		}
		set = append(set, key)
	}
	if len(set) > 0 {
		return 0, fmt.Errorf("devices: device %s: driver: %s is the section its connection is made from, which may set only security, security-mode, pki-dir, username, read-mode and scan-rate, not %s (the row gives the endpoint, the profile the manifest, and points: what is polled)", od.Name, c.Name, strings.Join(set, ", "))
	}
	return at, nil
}

// liveOnOneConnection refuses a driver's validate: live over a device whose
// profile documents a single Modbus connection: a live check's own
// connection would be the controller's (#706), as devbind refuses on the
// device's row.
func liveOnOneConnection(c DriverConfig, set *devbind.Set) error {
	if c.Validate != devbind.ValidateLive {
		return nil
	}
	profiles := map[string]*devprofile.Profile{}
	for _, p := range set.Profiles() {
		profiles[p.ID] = p
	}
	for _, r := range set.Rows() {
		p := profiles[r.Profile]
		if p == nil || p.Modbus == nil || p.Modbus.MaxConnections != 1 || r.Validate != "" {
			continue
		}
		name := c.Name
		if name == "" {
			name = c.Type // the Modbus driver the devices were given, unnamed
		}
		return fmt.Errorf("driver %s: validate: live, but device %s's profile %s documents max-connections 1 (%s): a live check's connection would be the controller's; set validate: static on the driver, or on the rows that allow a second connection", name, r.Name, p.ID, p.Modbus.MaxConnectionsDoc)
	}
	return nil
}

// driverNames resolves each configured driver's name: its name: when it has
// one, else its type, deduped "eip-2" — stable, predictable, and only needed
// once two drivers share a manifest. An explicit name that collides is
// caught by NewMulti, which checks the final set. Shared with
// EIPOnlineTag, so `naut eip import` names the companion exactly as Load
// will.
func driverNames(configs []DriverConfig) []string {
	counts := map[string]int{}
	out := make([]string, len(configs))
	for i, c := range configs {
		if c.Name != "" {
			out[i] = c.Name
			continue
		}
		base := strings.ToLower(c.Type)
		if base == "" {
			base = "memory"
		}
		counts[base]++
		if n := counts[base]; n > 1 {
			out[i] = fmt.Sprintf("%s-%d", base, n)
		} else {
			out[i] = base
		}
	}
	return out
}

// onlineTagFor is a single-connection driver's online companion name:
// "<name>__Online", its name reduced to an ST identifier ("eip-2" →
// eip_2__Online) — fallback when the driver has no name of its own.
// siemensRunTagFor is a siemens driver's <name>__Run companion (TRUE while
// the CPU is in RUN), beside its onlineTagFor companion: live.RunTagFor,
// spelled here too so the browser build need not import the driver.
func siemensRunTagFor(name string) string {
	return strings.TrimSuffix(onlineTagFor(name, "siemens"), "__Online") + "__Run"
}

func onlineTagFor(name, fallback string) string {
	if name == "" {
		name = fallback
	}
	b := []byte(name)
	for i, c := range b {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' && i > 0) {
			b[i] = '_'
		}
	}
	return string(b) + "__Online"
}

// OPCUAConfig is the manifest's `opcua:` section: serve the tag store as an
// OPC UA address space (see opcua/server), read-only unless writable opens
// tags to trusted clients. The section's presence turns the server on, like
// `sparkplug:`.
type OPCUAConfig struct {
	// Endpoint is the listen address, "opc.tcp://host:port" (or
	// "host:port"); the default is opc.tcp://localhost:4840 — loopback, so
	// exposing a controller to the network is a line an author writes.
	Endpoint string `yaml:"endpoint"`
	// ApplicationURI is the server's ApplicationUri, the name an OPC UA
	// client keys its connection on; the default is
	// urn:joyautomation:nautilus:<project>. Set it when two controllers
	// run a project of the same name on one network.
	ApplicationURI string `yaml:"application-uri"`
	// PKI is the certificate store directory: the server's own certificate
	// and key (generated on first start), and the client certificates it
	// trusts or has refused. Relative to the working directory; default
	// ./pki. With it the server offers the secure endpoints too
	// (Basic256Sha256, Aes128_Sha256_RsaOaep and Aes256_Sha256_RsaPss under
	// SignAndEncrypt), each open only to a trusted client certificate.
	PKI string `yaml:"pki"`
	// Writable opens the tags (or UDT members) these globs match to Write
	// from a trusted client: a session on a SignAndEncrypt channel whose
	// application certificate is in the PKI's trust list. Same globs and
	// same rule as sparkplug.writable (internal/writable), but its own
	// list. Inputs are never writable. Empty, the default, is read-only.
	Writable []string `yaml:"writable"`
	// AnonymousWrites lets an anonymous client on the None endpoint, with no
	// certificate, write what Writable opens too: for a lab, where
	// simulators (PLC-Lab, Factory I/O) connect anonymously and nobody
	// wants to manage certificates. Same tags, same checks, same front
	// door as a trusted client. Default false. `naut run` logs a warning at
	// start (an error when the endpoint is not loopback), and naut check
	// warns when writable opens nothing for it to open.
	AnonymousWrites bool `yaml:"anonymous-writes"`
}
