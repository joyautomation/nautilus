//go:build !js

package project

import "strings"

// Sim-only: a mode of naut run and naut check in which nothing real is
// touched, whatever the project says. These two tables are its decisions;
// nothing acts on them yet.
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
// A type that reads its YAML by hand (wirings:, instances:, io-list:) has no
// key names to reflect on; there the names are the Go fields', in lower case.
type simRow struct {
	at   string
	do   simDecision
	keys string
}

var simKeys = []simRow{
	{"", simKeep, "name dialect server pwa tasks tag-files tags wirings instances wiring-files tag-meta plant io-list requirements devices device-commands audit auth alarms alarm-files substitutes target check"},
	{"", simDriver, "driver drivers"},
	{"", simChannel, "channels"},
	{"", simState, "retain"},
	// parameters: writes project files and commits. checkout: would seal
	// simulated I/O as the real plant's.
	{"", simOff, "sparkplug opcua redundancy parameters checkout cameras camera-snapshots camera-streams"},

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
	{"wirings.sources", simKeep, "driver keys offlinealarm"},
	{"wirings.sources.offlinealarm", simKeep, "off priority ondelay class name notes"},
	{"wirings.fill", simKeep, "from member keys"},
	{"wirings.members", simKeep, "kind source memorymode expr readback event read write unit desc addr line"},
	{"wirings.alarms", simKeep, "member name priority on-delay class notes"},
	{"instances", simKeep, "name type wiring desc params set wire alarms offline-alarm"},
	{"instances.wire", simKeep, "kind source memorymode expr readback event read write unit desc addr line"},
	{"instances.alarms", simKeep, "off priority ondelay class name notes"},
	{"instances.offline-alarm", simKeep, "off all bysource"},
	{"instances.offline-alarm.all", simKeep, "off priority ondelay class name notes"},
	{"instances.offline-alarm.bysource", simKeep, "off priority ondelay class name notes"},
	{"io-list", simKeep, "file bind"},

	// A device row becomes a driver of its profile's kind, which simDrivers
	// decides; its endpoint goes nowhere else.
	{"devices", simKeep, "name profile endpoint unit-id points params desc driver validate ports offline-alarm"},
	{"devices.ports", simKeep, "name iodd"},
	{"devices.offline-alarm", simKeep, "off priority ondelay"},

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
	{"alarms.defs", simKeep, "id tag name priority class site area display notes enable suppress-when suppress-reason equipment"},
	{"alarms.rules", simKeep, "id name priority class site area display notes on-delay off-delay ack-required auto-clear shelve enable suppress-when suppress-reason equipment consequence response match rationalization"},
	{"alarms.rules.match", simKeep, "type member tag"},
	{"alarms.rules.rationalization", simKeep, "state by at"},
	{"substitutes", simKeep, "defaults rules"},
	{"substitutes.defaults", simKeep, "max role ack-on-start operator-value"},
	{"substitutes.rules", simKeep, "match substitute max role ack-on-start operator-value"},

	// The real controller a project is written for: naut run and naut check
	// only validate it. The commands that reach one read it themselves.
	{"target", simKeep, "logix siemens"},
	{"target.logix", simKeep, "controller processor revision comm-path serial host slot port agent program routine task programs continuous all-tags controller-scoped messages hardware controller-attributes side downloads writes"},
	{"target.logix.programs", simKeep, "name main dispatcher routines"},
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
// and false for a key nobody has decided on.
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
