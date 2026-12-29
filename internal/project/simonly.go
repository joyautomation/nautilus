//go:build !js

package project

import (
	"reflect"
	"strings"
)

// Sim-only: a mode of naut run and naut check in which nothing real is
// touched, whatever the project says. These two tables are its decisions;
// simmode.go applies them.
//
// Both are allowlists. A manifest key or a driver kind that is not here is
// refused in that mode, at any depth, and a test fails until somebody has
// decided what it may do (simonly_test.go). To decide, ask where the value
// goes: a key that only describes the control program is kept; one that
// names an address, a process, a path on the machine or a credential is not.

// simDecision is what sim-only does with a manifest key that is set.
type simDecision int

const (
	// simKeep: the key means what it always does. Files it names are read
	// inside the project only.
	simKeep simDecision = iota + 1
	// simDriver: the entry is a driver, and simDrivers decides by its type.
	simDriver
	// simChannel: the channel exists and reaches no peer.
	simChannel
	// simState: naut keeps this state, in the directory the person who
	// starts it names, never where the project says.
	simState
	// simOff: the key, and everything under it, has no effect.
	simOff
)

// simRow decides keys of one mapping of the manifest: at is its path (""
// is the top level; list items and map entries add no step), keys are the
// key names. A kept key that holds a mapping needs rows of its own for what
// is inside, so a key added there is undecided too. Any other decision
// covers all that is under the key.
//
// The key "*" is any key that is not named: the mapping is free-form there, a
// driver's addresses and settings, which simDrivers decides.
type simRow struct {
	at   string
	do   simDecision
	keys string
}

var simKeys = []simRow{
	{"", simKeep, "name dialect server pwa tasks tag-files tags wirings instances wiring-files tag-meta plant style io-list requirements docs devices device-commands audit auth alarms alarm-files substitutes target check"},
	{"", simDriver, "driver drivers"},
	{"", simChannel, "channels"},
	{"", simState, "retain"},
	// parameters: writes project files and commits. checkout: would seal
	// simulated I/O as the real plant's.
	{"", simOff, "sparkplug opcua redundancy parameters checkout cameras camera-snapshots camera-streams"},

	// docs: only shapes documents naut docs renders; the runtime never reads it.
	{"docs", simKeep, "company customer number revision date title intro io spec fat"},
	{"docs.io", simKeep, "number revision date title intro"},
	{"docs.spec", simKeep, "number revision date title intro"},
	{"docs.fat", simKeep, "number revision date title intro"},
	{"server", simKeep, "online-edits interval hmi"},
	// Where naut listens, and what stands in front of it, is the starter's.
	{"server", simOff, "addr tls trusted-proxies historian"},
	{"pwa", simKeep, "name short-name theme-color icon"},

	{"tasks", simKeep, "name program scan dt-tag late-threshold"},
	// The machine's CPUs and its real-time priorities.
	{"tasks", simOff, "cpu priority priority-guard share-cpu"},

	{"tags", simKeep, "name role type init unit desc alias retain min max logix"},
	{"tags.logix", simKeep, "external-access radix constant program data-exchange-id message"},
	{"tag-meta", simKeep, "unit desc"},

	// Wiring names drivers, which simDrivers decides.
	{"wirings", simKeep, "name type version params sources fill members alarms"},
	{"wirings.params", simKeep, "default publish"},
	{"wirings.sources", simKeep, "driver offline-alarm *"},
	{"wirings.sources.offline-alarm", simKeep, "priority on-delay class name notes"},
	{"wirings.fill", simKeep, "from member *"},
	{"wirings.members", simKeep, "from to both memory expr readback event read write unit desc *"},
	{"wirings.alarms", simKeep, "member name priority on-delay class notes"},
	{"instances", simKeep, "name type wiring desc params set wire alarms offline-alarm"},
	{"instances.wire", simKeep, "from to both memory expr readback event read write unit desc *"},
	{"instances.alarms", simKeep, "priority on-delay class name notes"},
	{"instances.offline-alarm", simKeep, "priority on-delay class name notes"},
	{"io-list", simKeep, "file bind"},

	// A device row becomes a driver of its profile's kind, which simDrivers
	// decides; its endpoint goes nowhere else.
	{"devices", simKeep, "name profile endpoint unit-id points params desc driver validate ports offline-alarm"},
	{"devices.ports", simKeep, "name iodd"},
	{"devices.offline-alarm", simKeep, "priority on-delay"},

	{"audit", simKeep, "keep-days anchor-every"},
	{"audit", simState, "path"},
	{"audit", simOff, "sink dsn-env"},

	{"auth", simKeep, "anonymous token-role areas roles users service-tokens opcua-certificates sparkplug session elevation"},
	{"auth", simState, "state-dir"},
	{"auth", simOff, "oidc"},
	{"auth.areas", simKeep, "tags"},
	{"auth.roles", simKeep, "inherits allow deny"},
	{"auth.users", simKeep, "role areas"},
	{"auth.service-tokens", simKeep, "role areas"},
	{"auth.opcua-certificates", simKeep, "thumbprint subject grants"},
	{"auth.opcua-certificates.grants", simKeep, "role areas"},
	{"auth.sparkplug", simKeep, "role areas"},

	{"alarms", simKeep, "defaults shelve-times journal notify chatter flood tuning site-from area-from rules defs"},
	// On call and escalation exist to page people.
	{"alarms", simOff, "oncall escalation channels"},
	{"alarms.defaults", simKeep, "priority class site area on-delay off-delay ack-required auto-clear shelve enable"},
	// The journal is kept in memory.
	{"alarms.journal", simKeep, "keep"},
	{"alarms.journal", simOff, "sink path dsn-env"},
	{"alarms.notify", simKeep, "log"},
	{"alarms.notify", simOff, "webhook header header-env"},
	{"alarms.chatter", simKeep, "window count page"},
	{"alarms.flood", simKeep, "window threshold group-pages individual"},
	{"alarms.flood.individual", simKeep, "priorities classes"},
	{"alarms.defs", simKeep, "id tag name priority class site area display notes on-delay off-delay ack-required auto-clear shelve enable suppress-when suppress-reason equipment consequence response rationalization"},
	{"alarms.defs.rationalization", simKeep, "state by at"},
	{"alarms.rules", simKeep, "id name priority class site area display notes on-delay off-delay ack-required auto-clear shelve enable suppress-when suppress-reason equipment consequence response match rationalization"},
	{"alarms.rules.match", simKeep, "type member tag"},
	{"alarms.rules.rationalization", simKeep, "state by at"},
	{"substitutes", simKeep, "defaults rules"},
	{"substitutes.defaults", simKeep, "max role ack-on-start operator-value"},
	{"substitutes.rules", simKeep, "match substitute max role ack-on-start operator-value"},

	// The real controller a project is written for. naut run does not read it;
	// naut check runs the target's rules and reads the files it names. Only
	// the commands that reach a controller use its address.
	{"target", simKeep, "logix siemens"},
	{"target.logix", simKeep, "controller processor revision comm-path serial host slot port agent program routine task programs continuous all-tags controller-scoped messages hardware definitions controller-attributes side downloads writes"},
	{"target.logix.definitions", simKeep, "file sha256 sources tags"},
	{"target.logix.programs", simKeep, "name main dispatcher routines protected"},
	{"target.logix.programs.dispatcher", simKeep, "sheets sheet-descriptions sheet-size sheet-orientation text-boxes"},
	{"target.logix.programs.dispatcher.sheet-descriptions", simKeep, "sheet text"},
	{"target.logix.programs.dispatcher.text-boxes", simKeep, "sheet x y text"},
	{"target.logix.programs.routines", simKeep, "name file unscheduled at"},
	{"target.logix.programs.routines.at", simKeep, "sheet x y"},
	{"target.logix.controller-scoped", simKeep, "name desc logix"},
	{"target.logix.controller-scoped.logix", simKeep, "external-access radix constant program data-exchange-id message"},
	{"target.logix.messages", simKeep, "name connected-flag cache-connections connection-path"},
	{"target.logix.side", simKeep, "heartbeat"},
	{"target.siemens", simKeep, "agent group block-prefix station online"},
	{"target.siemens.station", simKeep, "cpu web-server modules profinet"},
	{"target.siemens.station.cpu", simKeep, "name order firmware address subnet-mask router profinet-name configuration-protection access-control"},
	{"target.siemens.station.web-server", simKeep, "enabled users"},
	{"target.siemens.station.web-server.users", simKeep, "name rights"},
	{"target.siemens.station.modules", simKeep, "slot order firmware input-start output-start"},
	{"target.siemens.station.profinet", simKeep, "update-time devices"},
	{"target.siemens.station.profinet.devices", simKeep, "profinet-manifest gsdml dap name address update-time modules"},
	{"target.siemens.station.profinet.devices.modules", simKeep, "slot subslot module input-start output-start"},
	{"target.siemens.online", simKeep, "user cert-sha256"},

	{"check", simKeep, "disable max-series max-branch-depth max-nesting"},
}

// simHandKeys is the types of the manifest that read their YAML by hand into
// fields that do not say which key they came from: for each such field, the
// keys. "" is a field that is no key's (false for a whole mapping, a line
// number), and "inline" one whose own fields' keys stand in its place.
// TestSimOnlyKnowsTheHandDecoders holds it to the decoders' source.
var simHandKeys = map[string]map[string]string{
	"alarm.Def": {
		"OnDelay": "on-delay", "OffDelay": "off-delay", "AckRequired": "ack-required", "AutoClear": "auto-clear", "Shelvable": "shelve",
		"Consequence": "consequence", "Response": "response", "Rationalization": "rationalization",
	},
	"devbind.OfflineAlarm": {"Off": "", "Priority": "priority", "OnDelay": "on-delay"},
	"project.IOListConfig": {"File": "file", "Bind": "bind"},
	"project.TLSConfig":    {"SelfSigned": ""},
	"wiring.Fill":          {"From": "from", "Member": "member", "Keys": "*"},
	"wiring.Member": {
		"Kind": "from to both memory expr", "Source": "from to both", "MemoryMode": "memory", "Expr": "expr", "Readback": "readback",
		"Event": "event", "Read": "read", "Write": "write", "Unit": "unit", "Desc": "desc", "Addr": "*", "Line": "",
	},
	"wiring.Offline": {"Off": "", "All": "inline", "BySource": "inline"},
	"wiring.Param":   {"Default": "default", "Publish": "publish"},
	"wiring.Source":  {"Driver": "driver", "OfflineAlarm": "offline-alarm", "Keys": "*"},
	"wiring.Tuning":  {"Off": "", "Name": "name", "Priority": "priority", "OnDelay": "on-delay", "Class": "class", "Notes": "notes"},
}

// simNoKey is the fields of manifest types that no key sets and that hold
// something once a manifest is read: what naut worked out from it, or from the
// files it names. They are derived from keys the table decides.
var simNoKey = map[string]string{
	"alarm.Def":            "Source set",
	"alarm.Rule":           "Source",
	"project.AlarmsConfig": "TuningRows",
	"project.Manifest":     "pwaIcon checkoutSheet devices wired ioList exprShadows wiringWarnings wiredAlarms plant authPolicy sim",
	"project.TagConfig":    "instance",
	"wiring.Instance":      "Pos",
	"wiring.Wiring":        "Pos",
}

// simFreeValues is the kept keys whose value is whatever the project writes,
// so that nothing in it is a key to decide: a tag's or a param's value, a
// driver's addresses and settings, which simDrivers decides (a device's params
// become those of its driver), and attributes the Logix writer puts in its file.
const simFreeValues = "tags.init wirings.params.default wirings.sources.* wirings.fill.* wirings.members.read wirings.members.write wirings.members.* " +
	"instances.params instances.set instances.wire.read instances.wire.write instances.wire.* substitutes.rules.substitute " +
	"devices.params target.logix.controller-attributes target.logix.definitions.sources target.logix.definitions.tags"

// simFieldKeys is the manifest keys that set a field of a manifest type, or
// inline when the field's own fields stand in its place. Neither: the field
// is no key's.
func simFieldKeys(typ reflect.Type, f reflect.StructField) (keys []string, inline bool) {
	if !f.IsExported() {
		return nil, false
	}
	if k, ok := simHandKeys[typ.String()][f.Name]; ok {
		if k == "inline" {
			return nil, true
		}
		return strings.Fields(k), false
	}
	name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	switch {
	case name == "-":
		return nil, false
	case strings.Contains(opts, "inline"):
		return nil, true
	case name == "":
		name = strings.ToLower(f.Name) // yaml.v3's own rule
	}
	return []string{name}, false
}

// simDriverDecision is what sim-only does with a driver kind.
type simDriverDecision int

const (
	// simRun: the driver itself runs. It reaches nothing outside the process
	// but files of the project.
	simRun simDriverDecision = iota + 1
	// simReplace: a simulated driver takes its place, with the same tags.
	simReplace
)

// simDrivers decides by a driver's type:, as buildDriver knows them.
var simDrivers = map[string]simDriverDecision{
	"":                simRun, // memory
	"memory":          simRun,
	"runtime":         simRun,
	"replay":          simRun,
	"eip":             simReplace,
	"modbus":          simReplace,
	"opcua-client":    simReplace,
	"optommp":         simReplace,
	"plcnext":         simReplace,
	"profinet-device": simReplace,
	"prometheus":      simReplace,
	"redfish":         simReplace,
	"siemens":         simReplace,
	"snmp":            simReplace,
	"sparkplug-host":  simReplace,
}

// simDriverFor is the decision for a driver type, and false for a kind
// nobody has decided on.
func simDriverFor(typ string) (simDriverDecision, bool) {
	d, ok := simDrivers[strings.ToLower(typ)]
	return d, ok
}

// simKeyFor is the decision for a manifest key by its path ("server.addr"),
// and false for a key nobody has decided on. It does not know "*": a name in a
// free-form mapping is undecided here (the walk, simWalk, has those).
func simKeyFor(path string) (simDecision, bool) {
	at, rest := "", path
	for {
		key, more, deeper := strings.Cut(rest, ".")
		do, ok := simRowKey(at, key)
		if !ok {
			return 0, false
		}
		if do != simKeep || !deeper {
			return do, true
		}
		if at != "" {
			at += "."
		}
		at, rest = at+key, more
	}
}

func simRowKey(at, key string) (simDecision, bool) {
	for _, r := range simKeys {
		if r.at != at {
			continue
		}
		for _, k := range strings.Fields(r.keys) {
			if k == key {
				return r.do, true
			}
		}
	}
	return 0, false
}
