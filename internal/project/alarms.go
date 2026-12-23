package project

// The manifest tier's half of the alarm subsystem: `alarms:` and
// `alarm-files:` in nautilus.yaml, composed into the definition set the
// alarm package's Engine runs.
//
// Nothing here decides alarm philosophy — that is alarm/'s job. This file
// only transcribes YAML onto alarm.Config, builds the TagInfo list Expand
// needs out of the composed tag set, and wires the engine to the runtime
// it was built over: Read through Tags.ReadPath, Now through the runtime's
// clock (so a virtual clock in an acceptance test walks a five-minute
// on-delay in a microsecond), Evaluate through OnScan.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/alarm/channel"
	"github.com/joyautomation/nautilus/alarm/escalate"
	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// AlarmsConfig is the manifest's `alarms:` section — the whole alarm
// subsystem as data.
//
// Rules cover the UDT members (fourteen of them cover a fleet, because a
// fleet is the same handful of types repeated); Defs are the standalone
// BOOLs that name themselves. Both may also live in `alarm-files:`, which
// mirrors `tag-files:` exactly, so a GENERATED alarm set stays a separate
// reviewable artifact.
type AlarmsConfig struct {
	// Defaults is what a definition gets when it does not say for itself.
	Defaults alarm.Defaults `yaml:"defaults"`
	// ShelveTimes is the shelf durations an HMI offers (served on
	// /api/meta). Empty takes alarm.DefaultShelveTimes.
	ShelveTimes []alarm.Duration `yaml:"shelve-times"`
	// Journal is the in-memory ring's depth plus an optional durable sink.
	Journal AlarmJournalConfig `yaml:"journal"`
	// Notify is the notification pipeline: log lines, webhooks. Notifiers
	// run off the scan goroutine on a bounded queue.
	Notify []AlarmNotifyConfig `yaml:"notify"`

	// Oncall and Escalation page people about alarms nobody has
	// acknowledged (#715): rosters of who is on call, and policies of
	// levels (who, by which channel, how long after the alarm began
	// waiting). Addresses never live here: a level names people (a user
	// name, oidc:<name>) or roster:<id>.
	Oncall     escalate.Oncall   `yaml:"oncall"`
	Escalation []escalate.Policy `yaml:"escalation"`
	// Channels configures the ways a level's `via:` pages a person beyond
	// the log (#715 PR 3): email, sms, voice and webhook. Nothing secret:
	// credentials sit in the secrets file and addresses in the contacts
	// file, both on the box (`naut alarms secrets|contacts`).
	Channels *channel.Config `yaml:"channels"`

	// Chatter and Flood tune live detection (#1249): an alarm chatters at
	// count activations within window (default 3 in 60 s), the plant is
	// in a flood at MORE than threshold activations of all alarms within
	// window (default 10 in 10 min). Detection marks and journals only:
	// it shelves, suppresses and pages nothing by itself.
	Chatter alarm.ChatterConfig `yaml:"chatter"`
	Flood   alarm.FloodConfig   `yaml:"flood"`

	// Tuning names the overlay file of delays a chattering alarm should run
	// with (alarmtuning.go), applied at start. TuningRows are its rows, read
	// at load.
	Tuning     string        `yaml:"tuning"`
	TuningRows []AlarmTuning `yaml:"-"`

	Rules []alarm.Rule `yaml:"rules"`
	Defs  []alarm.Def  `yaml:"defs"`

	// SiteFrom and AreaFrom derive a definition's site and area from the
	// TAG NAME, by regexp: the first capture group of a match becomes the
	// value, and a tag the pattern does not match simply has none. This is
	// how `RTU9_ZONE15_FIT_001` becomes site RTU9, area ZONE15 without a
	// generator writing `site:` on two thousand entries — and why the
	// rules' `{site}` / `{area}` placeholders have anything to
	// interpolate. Empty (the default) leaves both blank.
	SiteFrom string `yaml:"site-from"`
	AreaFrom string `yaml:"area-from"`
}

// AlarmJournalConfig is `alarms.journal:`: how deep the always-on
// in-memory ring is, and whether events also go somewhere durable.
//
// The ring is in front of every sink, so the journal view works on a box
// with no database at all, and it is bounded by construction — which is
// the answer to a flapping storm across a couple of thousand alarms.
type AlarmJournalConfig struct {
	// Keep is the ring depth. 0 = alarm.DefaultKeep.
	Keep int `yaml:"keep"`
	// Sink is "" (ring only), "file", or "postgres".
	Sink string `yaml:"sink"`
	// Path is the file sink's JSONL path, inside the project.
	Path string `yaml:"path"`
	// DSNEnv names the ENVIRONMENT VARIABLE holding the postgres sink's
	// connection string. Not the DSN itself: a manifest is committed, and
	// a database password in git is a password you have to rotate. Default
	// NAUTILUS_ALARM_DB_URL, falling back to DATABASE_URL — the historian's
	// own variable, since alarm_events and samples belong in one place.
	DSNEnv string `yaml:"dsn-env"`
}

// AlarmNotifyConfig is one entry of `alarms.notify:`. Exactly one of the
// two forms per entry: `- log: true` or `- webhook: https://…`.
type AlarmNotifyConfig struct {
	// Log writes every event to the structured log — often the only
	// notifier a site needs, since an alarm journal that also lands in the
	// log stream is searchable by whatever already collects logs.
	Log bool `yaml:"log"`
	// Webhook POSTs each event as JSON to this URL.
	Webhook string `yaml:"webhook"`
	// HeaderEnv names an environment variable holding an API key, sent as
	// the header named by Header (default "Authorization"). Same rule as
	// the DSN: the secret is never in the file.
	Header    string `yaml:"header"`
	HeaderEnv string `yaml:"header-env"`
}

// DefaultAlarmDSNEnv / FallbackAlarmDSNEnv are where a postgres journal
// looks for its connection string when the manifest names no variable.
const (
	DefaultAlarmDSNEnv  = "NAUTILUS_ALARM_DB_URL"
	FallbackAlarmDSNEnv = "DATABASE_URL"
)

// alarmConfig is the section as the alarm package wants it.
func (c *AlarmsConfig) alarmConfig() *alarm.Config {
	return &alarm.Config{
		Defaults:    c.Defaults,
		ShelveTimes: c.ShelveTimes,
		Rules:       c.Rules,
		Defs:        c.Defs,
	}
}

// ShelveDurations is the offered shelf durations, defaulted.
func (c *AlarmsConfig) ShelveDurations() []time.Duration {
	return c.alarmConfig().ShelveDurations()
}

// validate rejects at LOAD time what would otherwise be silence at run
// time: an unusable glob, a mistyped placeholder, a site-from that is not
// a regexp. Expand does the first two; this does the third and is called
// from ReadManifest so `naut check` and the language server see it
// without compiling anything.
func (c *AlarmsConfig) validate() error {
	for _, p := range [][2]string{{"site-from", c.SiteFrom}, {"area-from", c.AreaFrom}} {
		if p[1] == "" {
			continue
		}
		re, err := regexp.Compile(p[1])
		if err != nil {
			return fmt.Errorf("alarms.%s: %w", p[0], err)
		}
		if re.NumSubexp() < 1 {
			return fmt.Errorf("alarms.%s: %q has no capture group — the FIRST group is "+
				"what becomes the value, e.g. \"^([A-Z]+[0-9]+)_\"", p[0], p[1])
		}
	}
	switch strings.ToLower(c.Journal.Sink) {
	case "", "ring", "file", "postgres":
	default:
		return fmt.Errorf("alarms.journal.sink %q: want file or postgres (omit it for the "+
			"in-memory ring, which is always on regardless)", c.Journal.Sink)
	}
	if strings.EqualFold(c.Journal.Sink, "file") && c.Journal.Path == "" {
		return errors.New("alarms.journal: sink: file needs path: (where the JSONL goes)")
	}
	if err := c.Channels.Validate(); err != nil {
		return err
	}
	if _, err := c.escalation(); err != nil {
		return err
	}
	for i, n := range c.Notify {
		if !n.Log && n.Webhook == "" {
			return fmt.Errorf("alarms.notify[%d]: an entry is either `log: true` or `webhook: <url>`", i)
		}
		if n.Log && n.Webhook != "" {
			return fmt.Errorf("alarms.notify[%d]: log and webhook are separate entries, not one", i)
		}
	}
	return nil
}

// JournalAlarmID is the system alarm raised while the alarm journal's file
// (journal: sink: file) cannot be written.
const JournalAlarmID = "nautilus.alarm-journal"

// EscalationAlarmID is the system alarm raised while a notification
// channel keeps failing (#715): sends to it fail FailAfter times in a row.
const EscalationAlarmID = "nautilus.alarm-notify"

// EscalationChannels are the channel kinds a level's `via:` may name:
// log always, and each kind alarms.channels configures (email, sms, voice,
// webhook).
func (c *AlarmsConfig) EscalationChannels() []string {
	return append([]string{"log"}, c.Channels.Kinds()...)
}

// EscalationConfig is the section's escalation config (#715), validated and
// prepared: what `naut alarms oncall` and `naut alarms escalation` read.
// Nil, nil when it declares no policies.
func (c *AlarmsConfig) EscalationConfig() (*escalate.Config, error) { return c.escalation() }

// escalation is the section's escalation config, validated and prepared;
// nil when it declares no policies.
func (c *AlarmsConfig) escalation() (*escalate.Config, error) {
	if len(c.Escalation) == 0 && len(c.Oncall.Rosters) == 0 && c.Oncall.Timezone == "" {
		return nil, nil
	}
	ec := &escalate.Config{Oncall: c.Oncall, Policies: slices.Clone(c.Escalation)}
	ec.Oncall.Rosters = slices.Clone(c.Oncall.Rosters)
	if err := ec.Prepare(c.EscalationChannels()); err != nil {
		return nil, err
	}
	if len(ec.Policies) == 0 {
		return nil, nil
	}
	return ec, nil
}

// composeAlarms folds alarm-files into the manifest's own `alarms:`
// section, exactly the way composeTags folds tag-files into tags:.
//
// Files are read in listed order and the manifest's own rules and defs
// come last, so a hand-written entry is the final word on ordering — and,
// as with tags, a duplicate id is an ERROR naming both sources rather than
// last-wins, which reads fine on the day it is written and rots silently
// once the generator that emitted one side changes.
func composeAlarms(fsys fs.FS, m *Manifest) error {
	if len(m.AlarmFiles) == 0 && m.Alarms == nil {
		return nil
	}
	if m.Alarms == nil {
		// `alarm-files:` with no `alarms:` is a complete configuration: the
		// files carry everything. Materialize the section so defaults,
		// journal and shelve times exist to be read.
		m.Alarms = &AlarmsConfig{}
	}
	for _, f := range m.AlarmFiles {
		p, err := projectPath(f)
		if err != nil {
			return fmt.Errorf("alarm-files: %w", err)
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("alarm-files: %w", err)
		}
		file, err := alarm.Load(strings.NewReader(string(raw)))
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%s: %w", p, err)
		}
		file.Path = p
		for i := range file.Rules {
			file.Rules[i].Source = p
		}
		for i := range file.Defs {
			file.Defs[i].Source = p
		}
		// Prepended, not appended: a file's rules and defs are read BEFORE
		// the manifest's own, so `alarms:` is the last word — the same
		// order composeTags uses.
		m.Alarms.Rules = append(file.Rules, m.Alarms.Rules...)
		m.Alarms.Defs = append(file.Defs, m.Alarms.Defs...)
	}
	return m.Alarms.validate()
}

// ── composing definitions ──────────────────────────────────────────────

// AlarmDefs materializes the manifest's rules and definitions against the
// project's tags, over a compiled runtime — the count `naut check`
// prints and `naut alarms list` dumps.
//
// It needs the runtime because a rule matches a struct TYPE and a member,
// and a tag's shape is only knowable once the project's ST TYPE table has
// been compiled. It changes nothing and opens nothing, so `check` can call
// it as safely as `run` can.
func (p *Project) AlarmDefs(rt *runtime.Runtime) ([]alarm.Def, error) {
	if p.Alarms == nil {
		return nil, nil
	}
	defs, _, _, _, err := p.alarmDefsTuned(rt)
	return defs, err
}

// alarmDefsTuned is AlarmDefs with the overlay's account: the rows applied
// and the ids no alarm has (CheckAlarms refuses those; a start logs them).
//
// The system alarms beside them (the devices' and the instances' comms-loss
// alarms, the input read; composeAlarmSet) are tuned by the same overlay: sys
// returns them with their delays applied, and an overlay row naming one is
// not a missing id.
func (p *Project) alarmDefsTuned(rt *runtime.Runtime) (defs []alarm.Def, sys []SystemAlarm, applied []AlarmTuning, missing []string, err error) {
	if p.Alarms == nil {
		return nil, nil, nil, nil, nil
	}
	set, err := p.composeAlarmSet(rt)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	all := append([]alarm.Def(nil), set.defs...)
	for _, s := range set.sys {
		all = append(all, s.Def)
	}
	all, applied, missing = p.Alarms.tuneDefs(all)
	sys = make([]SystemAlarm, len(set.sys))
	for i, s := range set.sys {
		sys[i] = SystemAlarm{Def: all[len(set.defs)+i], Active: s.Active} // with the overlay's delays
	}
	return all[:len(set.defs)], sys, applied, missing, nil
}

// deviceAlarmFiles are the alarms the project's devices raise by default
// (alarms still have to be on: an `alarms:` section). Today: an IO-Link
// port device's identity fault, high priority, qualified by its master
// answering so a master that is down does not hold it in alarm. A manifest
// definition with the same id is a duplicate-id error, as for any two files.
func (p *Project) deviceAlarmFiles() []alarm.File {
	if p.devices.Members() {
		return nil // the port's wiring raises it, on its IdentityFault member
	}
	var defs []alarm.Def
	for _, port := range p.devices.Ports() {
		defs = append(defs, alarm.Def{
			ID:       devbind.IdentityFaultTag(port.Name),
			Tag:      devbind.IdentityFaultTag(port.Name),
			Name:     fmt.Sprintf("%s: wrong, missing or unconfirmed device on %s port %d", port.Name, port.Master, port.Num),
			Priority: alarm.High,
			Class:    "iolink",
			Enable:   port.Master + "__Online",
			Notes:    "The IO-Link identity check: the device on the port is not the one its IODD describes, or the port has not been re-armed since the controller started or the device went wrong (docs/design/iolink.md §6.2). Its process data out is held back; pulse the port's __Rearm once the device is confirmed.",
		})
	}
	if len(defs) == 0 {
		return nil
	}
	return []alarm.File{{Path: "devices:", Defs: defs}}
}

// deviceAlarmRules are the alarms the devices' profiles declare, as rules
// over each device type, after the manifest's own so that a project rule on
// the same member wins. Each is enabled while its device answers: a device
// that went quiet suppresses its alarms (designed suppression), and the
// device's comms-loss alarm (deviceCommsAlarms) is what says so.
func (p *Project) deviceAlarmRules() []alarm.File {
	var rules []alarm.Rule
	for _, r := range p.devices.AlarmRows() {
		rule := alarm.Rule{
			Match:  alarm.Match{Type: r.Type, Member: r.Member},
			Name:   r.Name,
			Class:  r.Class,
			Notes:  r.Notes,
			Enable: "{tag}__Online",
		}
		if r.Priority != "" {
			if pr, err := alarm.ParsePriority(r.Priority); err == nil { // the profile was validated
				rule.Priority = &pr
			}
		}
		if r.OnDelay != "" {
			if d, err := time.ParseDuration(r.OnDelay); err == nil {
				ad := alarm.Duration(d)
				rule.OnDelay = &ad
			}
		}
		rules = append(rules, rule)
	}
	if len(rules) == 0 {
		return nil
	}
	return []alarm.File{{Path: "devices:", Rules: rules}}
}

// DeviceOfflineAlarmID is the id of a device's comms-loss alarm.
func DeviceOfflineAlarmID(device string) string { return device + "__Offline" }

// deviceCommsAlarms raise one alarm per devices: row while the device does
// not answer (its <Device>__Online is false): the other half of the
// suppression in deviceAlarmRules, so a device that drops off the network
// is never a quiet screen. It is never enabled-off by the device, and a
// system alarm because an alarm's condition is true-is-alarm and the
// driver's companion is true-is-healthy.
func (p *Project) deviceCommsAlarms(rt *runtime.Runtime) []SystemAlarm {
	var out []SystemAlarm
	if p.devices.Members() {
		return nil // the wiring raises each connection's comms-loss alarm
	}
	for _, row := range p.devices.Rows() {
		online := row.Name + "__Online"
		def := alarm.Def{
			ID: DeviceOfflineAlarmID(row.Name), Tag: "__device-offline." + row.Name,
			Name:     row.Name + ": not answering (its alarms are suppressed until it answers)",
			Priority: alarm.High, Class: "comms", Equipment: row.Name,
			OnDelay:     5 * time.Second,
			AckRequired: true, AutoClear: true, Shelvable: true,
			Notes: "The device's driver reports it unreachable (" + online + " is false). Its own alarms are held off meanwhile, so what they would say is unknown until it answers again.",
		}
		if o := row.OfflineAlarm; o != nil {
			if o.Off {
				continue // the row's choice; CheckAlarms warns about it
			}
			if o.Priority != "" {
				if pr, err := alarm.ParsePriority(o.Priority); err == nil { // checked when the row resolved
					def.Priority = pr
				}
			}
			if o.OnDelay != "" {
				if dur, err := time.ParseDuration(o.OnDelay); err == nil {
					def.OnDelay = dur
				}
			}
		}
		out = append(out, commsAlarm(rt, def.ID, def.Tag, online, def.Name, def.Equipment, def.Priority, def.OnDelay, def.Notes))
	}
	return out
}

// alarmTagInfo describes every declared tag to the rule expander: its
// name, its type, its struct shape when it has one, and the metadata a
// name template interpolates.
//
// The universe is the MANIFEST's tags, not the runtime's whole global
// namespace: a rule's job is to claim declared conditions, and a scratch
// global a program happens to create is not one. Struct shape comes from
// the live value when the tag is seeded and from the compiled TYPE table
// when it is not (a typed INPUT is deliberately unseeded).
func (p *Project) alarmTagInfo(rt *runtime.Runtime) []alarm.TagInfo {
	site := captureFunc(p.Alarms.SiteFrom)
	area := captureFunc(p.Alarms.AreaFrom)
	types := rt.Types()
	tags := rt.Tags()

	out := make([]alarm.TagInfo, 0, len(p.Runtime.Tags))
	for _, d := range p.Runtime.Tags {
		info := alarm.TagInfo{
			Name:     d.Name,
			TypeName: d.Type,
			Desc:     d.Meta.Desc,
			Site:     site(d.Name),
			Area:     area(d.Name),
		}
		if v, err := tags.ReadGlobal(d.Name); err == nil && v.Kind == ir.TypeStruct {
			info.Struct = v.Struct
		} else if t, ok := types[d.Type]; ok && d.Type != "" && t.Kind == ir.TypeStruct {
			info.Struct = t.Struct
		}
		if info.TypeName == "" && info.Struct != nil {
			info.TypeName = info.Struct.Name
		}
		out = append(out, info)
	}
	return out
}

// captureFunc turns a site-from/area-from pattern into the function that
// applies it. A pattern that does not compile was already rejected by
// validate; here it degrades to "no site", never a panic.
func captureFunc(pattern string) func(string) string {
	if pattern == "" {
		return func(string) string { return "" }
	}
	re, err := regexp.Compile(pattern)
	if err != nil || re.NumSubexp() < 1 {
		return func(string) string { return "" }
	}
	return func(name string) string {
		if m := re.FindStringSubmatch(name); m != nil {
			return m[1]
		}
		return ""
	}
}

// CheckAlarms is `naut check`'s alarm pass: compose the definitions
// and cross-check every condition path against the project's tags.
//
// It returns the composed set, the problems that must be fixed, and the
// ones that merely look wrong. The split is the same judgment call
// checkManifest makes about tags:
//
//   - a path into a DECLARED struct tag that names a member the type does
//     not have, or a member that is not a BOOL, is an ERROR. The type is
//     right here in the project; nothing at run time can make `.HHH`
//     appear, and the alarm would sit Suppressed forever looking like a
//     quiet plant.
//   - a path whose ROOT tag this manifest does not declare is a WARNING.
//     On a Sparkplug host most tags arrive from the field and a site that
//     has never birthed legitimately has none — that is exactly the case
//     the engine Suppresses rather than faults on.
//   - a rule that claims nothing is a WARNING: dead, or a generator that
//     moved out from under it.
func (p *Project) CheckAlarms(rt *runtime.Runtime) (defs []alarm.Def, errs, warns []string, err error) {
	if p.Alarms == nil {
		return nil, nil, nil, nil
	}
	tags := p.alarmTagInfo(rt)
	set, err := p.composeAlarmSet(rt)
	if err != nil {
		return nil, nil, nil, err
	}
	defs = set.defs
	// A device that raises no comms-loss alarm and suppresses its other
	// alarms when it drops is a quiet failure: the row asked for it, and
	// check says so every time.
	for _, row := range p.devices.Rows() {
		if p.devices.Members() {
			break // the wiring's own warnings (wiredAlarms.offWarns) say it
		}
		if row.OfflineAlarm != nil && row.OfflineAlarm.Off {
			warns = append(warns, fmt.Sprintf("device %s: offline-alarm is off: when it stops answering nothing is raised, and the device's own alarms are suppressed meanwhile", row.Name))
		}
	}
	if p.wiredAlarms != nil {
		warns = append(warns, p.wiredAlarms.offWarns...)
	}
	// The overlay: every row's id must be an alarm of the project (a renamed
	// alarm leaves a dead row that tunes nothing), and a delay shorter than
	// the alarm's own is said, because shortening one can fire pending
	// alarms on the first scan.
	byIDDef := make(map[string]alarm.Def, len(defs))
	for _, d := range defs {
		byIDDef[d.ID] = d
	}
	for _, sa := range set.sys { // the overlay tunes these too
		byIDDef[sa.Def.ID] = sa.Def
	}
	for _, t := range p.Alarms.TuningRows {
		d, ok := byIDDef[t.ID]
		if !ok && set.off[t.ID] {
			// The project turned the alarm off (an instance's alarms: or
			// offline-alarm: false): the row tunes nothing, and that is said.
			warns = append(warns, fmt.Sprintf("alarms.tuning %s: %s is turned off in the wiring, so its row tunes nothing", p.Alarms.Tuning, t.ID))
			continue
		}
		if !ok {
			errs = append(errs, fmt.Sprintf("alarms.tuning %s: no alarm has the id %q", p.Alarms.Tuning, t.ID))
			continue
		}
		on, off := t.delays()
		if on >= 0 && on < d.OnDelay {
			warns = append(warns, fmt.Sprintf("alarms.tuning %s: %s's on-delay %s is shorter than the alarm's own %s: shortening can fire pending alarms on the first scan", p.Alarms.Tuning, t.ID, on, d.OnDelay))
		}
		if off >= 0 && off < d.OffDelay {
			warns = append(warns, fmt.Sprintf("alarms.tuning %s: %s's off-delay %s is shorter than the alarm's own %s: shortening can fire pending alarms on the first scan", p.Alarms.Tuning, t.ID, off, d.OffDelay))
		}
	}
	for _, err := range []error{p.Alarms.Chatter.Validate(), p.Alarms.Flood.Validate()} {
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	// A class named to page individually in a flood that no alarm has is
	// a typo that would let the alarms it meant to name be grouped.
	if in := p.Alarms.Flood.Individual; in != nil {
		used := map[string]bool{}
		for _, d := range defs {
			used[strings.ToLower(d.Class)] = true
		}
		for i, c := range in.Classes {
			if c != "" && !used[strings.ToLower(c)] && !strings.EqualFold(c, alarm.SafetyClass) {
				errs = append(errs, fmt.Sprintf("alarms.flood.individual.classes[%d]: no alarm has class %q", i, c))
			}
		}
	}

	byName := make(map[string]alarm.TagInfo, len(tags))
	for _, t := range tags {
		byName[ir.NameKey(t.Name)] = t
	}
	check := func(what, path string) {
		root, member, dotted := strings.Cut(path, ".")
		info, declared := byName[ir.NameKey(root)]
		if !declared && p.substituteCompanion(root) {
			return // runtime-owned BOOL of a project that has substitutes: (#707)
		}
		if !declared {
			warns = append(warns, fmt.Sprintf("%s watches %q, which %s declares no tag for — "+
				"correct if the tag arrives from the field, dead otherwise", what, path, ManifestName))
			return
		}
		if !dotted {
			return // a flat tag: the engine reports a non-BOOL at run time
		}
		if info.Struct == nil {
			errs = append(errs, fmt.Sprintf("%s watches %q, but %s is not a struct tag, "+
				"so it has no member %q", what, path, root, member))
			return
		}
		i, ok := info.Struct.FieldOf(member)
		if !ok || i >= len(info.Struct.Fields) {
			errs = append(errs, fmt.Sprintf("%s watches %q, but %s has no member %q (%s has: %s)",
				what, path, root, member, info.Struct.Name, memberNames(info.Struct)))
			return
		}
		if f := info.Struct.Fields[i]; f.Type == nil || f.Type.Kind != ir.TypeBool {
			errs = append(errs, fmt.Sprintf("%s watches %q, which is not a BOOL — "+
				"an alarm condition is a bit that is true when the alarm is in", what, path))
		}
	}
	for _, d := range defs {
		check("alarm "+d.ID, d.Tag)
		if d.Enable != "" {
			check("alarm "+d.ID+"'s enable", d.Enable)
		}
		if d.SuppressWhen != "" {
			// Refused here rather than left to fail toward showing at run
			// time: a typo would mean the suppression never happens.
			check("alarm "+d.ID+"'s suppress-when", d.SuppressWhen)
			// A flat tag too: a condition may be a number (nonzero is in
			// alarm), a suppress-when may not (a speed named by mistake
			// would hide the alarm whenever it is nonzero).
			if !strings.ContainsAny(d.SuppressWhen, ".[") {
				if v, err := rt.Tags().ReadGlobal(d.SuppressWhen); err == nil && v.Kind != ir.TypeBool {
					errs = append(errs, fmt.Sprintf("alarm %s's suppress-when %q is not a BOOL: only a BOOL's TRUE suppresses", d.ID, d.SuppressWhen))
				}
			}
		}
	}

	// A rule claiming nothing: count what each one produced by re-running
	// it alone. Cheap (the tag list is already in hand) and it is the
	// question a reviewer asks first — "did my fourteen rules actually
	// match?"
	for i, r := range p.Alarms.Rules {
		got, rerr := alarm.Expand([]alarm.Rule{r}, nil, tags)
		if rerr != nil || len(got) > 0 {
			continue
		}
		warns = append(warns, fmt.Sprintf("alarms.rules[%d] (%s) matches no tag in this project — "+
			"dead, or a generator moved out from under it", i, ruleLabel(r)))
	}
	warns = append(warns, p.uncoveredAlarmWarnings(defs)...)
	return defs, errs, warns, nil
}

// maxUncoveredWarnings caps the one-line-per-alarm warnings of an alarm no
// escalation policy covers; the rest are counted.
const maxUncoveredWarnings = 20

// uncoveredAlarmWarnings warns of each alarm no escalation policy's match
// covers at any time of day: with escalation configured, such an alarm
// pages nobody. Silent when there are no policies (no escalation at all).
func (p *Project) uncoveredAlarmWarnings(defs []alarm.Def) []string {
	ec, err := p.Alarms.escalation()
	if err != nil || ec == nil || len(ec.Policies) == 0 {
		return nil
	}
	var warns []string
	missed := 0
	for _, d := range defs {
		covered := false
		for i := range ec.Policies {
			if ec.Policies[i].Match.Covers(d) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		if len(warns) >= maxUncoveredWarnings {
			missed++
			continue
		}
		warns = append(warns, fmt.Sprintf("alarm %s: no escalation policy covers it (class %q, priority %s, area %q), so it pages nobody",
			d.ID, d.Class, d.Priority, d.Area))
	}
	if missed > 0 {
		warns = append(warns, fmt.Sprintf("...and %d more alarms no escalation policy covers", missed))
	}
	return warns
}

func ruleLabel(r alarm.Rule) string {
	var parts []string
	for _, p := range [][2]string{{"type", r.Match.Type}, {"member", r.Match.Member}, {"tag", r.Match.Tag}} {
		if p[1] != "" {
			parts = append(parts, p[0]+": "+p[1])
		}
	}
	return "match " + strings.Join(parts, ", ")
}

func memberNames(sd *ir.StructDef) string {
	out := make([]string, 0, len(sd.Fields))
	for _, f := range sd.Fields {
		out = append(out, f.Name)
	}
	return strings.Join(out, ", ")
}

// ── building the engine ────────────────────────────────────────────────

// Alarms is a running alarm subsystem: the engine, what it was built from,
// and the sinks it owns. Close releases the durable ones and unregisters
// the scan hook; the engine itself keeps working (badly) without it, which
// is why Close is the caller's job and not a finalizer.
type Alarms struct {
	Engine      *alarm.Engine
	Defs        []alarm.Def
	ShelveTimes []time.Duration

	// Escalation runs the escalation policies; nil without any, and
	// always nil off `naut run` (a test never pages anyone).
	Escalation *escalate.Dispatcher

	// Pair is the pair member's no-leader alarm (#1436, alarms_pair.go):
	// its own engine and dispatcher, nil off a pair or off `naut run`.
	Pair *PairAlarms
	// LeadMoving is its lead-moving alarm (#2103), built the same way.
	LeadMoving *PairAlarms
	// shown lists both of them; nil when neither is built.
	shown *pairShown

	now func() time.Time // the engine's clock

	cancel  func()
	looks   chan struct{} // closed to stop lookOwed; nil when none runs
	closers []io.Closer
	file    *alarm.FileJournal // the journal's sink; nil without sink: file
}

// Shown is the engine a pair member's alarm list shows the pair's own
// alarms from, beside Engine's (server.Options.AlarmsBeside). It pages
// nobody. Nil off a pair or off `naut run`.
func (a *Alarms) Shown() *alarm.Engine {
	if a == nil || a.shown == nil {
		return nil
	}
	return a.shown.engine
}

// FileJournal is the journal's file sink, nil without `sink: file`.
func (a *Alarms) FileJournal() *alarm.FileJournal { return a.file }

// Close stops evaluation and releases the journal sinks.
func (a *Alarms) Close() error {
	if a == nil {
		return nil
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	if a.looks != nil {
		close(a.looks)
		a.looks = nil
	}
	if a.Escalation != nil {
		a.Escalation.Close()
	}
	var errs []error
	if a.Pair != nil {
		errs = append(errs, a.Pair.close())
		a.Pair = nil
	}
	if a.LeadMoving != nil {
		errs = append(errs, a.LeadMoving.close())
		a.LeadMoving = nil
	}
	if a.shown != nil {
		errs = append(errs, a.shown.close())
		a.shown = nil
	}
	if a.Engine != nil {
		errs = append(errs, a.Engine.Close())
	}
	for _, c := range a.closers {
		errs = append(errs, c.Close())
	}
	a.closers = nil
	return errors.Join(errs...)
}

// SystemAlarm is an alarm nautilus raises itself, beside the manifest's:
// Def describes it, and Active, read on every evaluation in place of a
// tag, says whether it is in alarm. Def.Tag names the condition and is
// never a tag in the store.
type SystemAlarm struct {
	Def    alarm.Def
	Active func() bool
}

// NewAlarms builds the manifest's alarm engine over a compiled runtime,
// opens the configured journal sink and notifiers, and registers
// evaluation on the runtime's post-scan hook. It returns (nil, nil) when
// the manifest declares no alarms — a project without them behaves
// exactly as it did before this existed. sys are added to the
// manifest's alarms, when it declares any.
//
// This is `naut run`'s call. It opens files and databases, so
// check/build/LSP use AlarmDefs instead, and the acceptance harness uses
// AlarmEngine.
func (p *Project) NewAlarms(rt *runtime.Runtime, sys ...SystemAlarm) (*Alarms, error) {
	return p.alarms(rt, true, nil, sys...)
}

// AlarmEngine is NewAlarms with nothing durable behind it: the in-memory
// ring journal, no notifiers, no files, no database. It is what `nautilus
// test` and the acceptance harness build, because a test that writes to
// the site's alarm database is not a test.
func (p *Project) AlarmEngine(rt *runtime.Runtime) (*alarm.Engine, error) {
	a, err := p.alarms(rt, false, nil)
	if err != nil || a == nil {
		return nil, err
	}
	return a.Engine, nil
}

func (p *Project) alarms(rt *runtime.Runtime, durable bool, log *slog.Logger, sys ...SystemAlarm) (*Alarms, error) {
	if p.Alarms == nil {
		return nil, nil
	}
	defs, comms, applied, missing, err := p.alarmDefsTuned(rt)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	for _, id := range missing {
		log.Warn("alarm tuning: no alarm has this id; its row is skipped (naut check refuses it, or warns when the wiring turned the alarm off)", "id", id)
	}
	tuned := make([]alarm.Tuned, 0, len(applied))
	for _, t := range applied {
		tuned = append(tuned, alarm.Tuned{ID: t.ID, Why: t.Why})
	}
	tags := rt.Tags()
	read := tags.ReadPath
	sys = append(comms, sys...) // comms carry the overlay's delays
	if len(sys) > 0 {
		conds := make(map[string]func() bool, len(sys))
		for _, a := range sys {
			defs = append(defs, a.Def)
			conds[a.Def.Tag] = a.Active
		}
		read = func(path string) (any, bool) {
			if f, ok := conds[path]; ok {
				return f(), true
			}
			return tags.ReadPath(path)
		}
	}
	// Escalation pages people, so only `naut run` builds it: the
	// acceptance harness and `nautilus test` (durable false) never send.
	var esc *escalate.Config
	var disp atomic.Pointer[escalate.Dispatcher]
	if durable {
		if esc, err = p.Alarms.escalation(); err != nil {
			return nil, err
		}
	}
	if esc != nil {
		failing := alarm.Def{
			ID: EscalationAlarmID, Tag: "__nautilus.alarm-notify-failing",
			Name:     "Alarm notifications are failing: people may not be paged (see the alarm journal's notify rows)",
			Priority: alarm.High, Class: "system", AckRequired: true, AutoClear: true,
		}
		defs = append(defs, failing)
		inner := read
		read = func(path string) (any, bool) {
			if path == failing.Tag {
				d := disp.Load()
				return d != nil && d.AnyFailing(), true
			}
			return inner(path)
		}
	}
	// The file journal's own alarm: it writes behind the scan, so a disk
	// that does not take its rows shows nowhere else.
	var file *alarm.FileJournal
	if durable && strings.EqualFold(p.Alarms.Journal.Sink, "file") {
		down := alarm.Def{
			ID: JournalAlarmID, Tag: "__nautilus.alarm-journal-down",
			Name:     "The alarm journal's file cannot be written: its newest rows are only in memory (see the drivers list)",
			Priority: alarm.Medium, Class: "system", AckRequired: true, AutoClear: true,
		}
		defs = append(defs, down)
		inner := read
		read = func(path string) (any, bool) {
			if path == down.Tag {
				return file != nil && file.Health().Failing, true
			}
			return inner(path)
		}
	}
	out := &Alarms{Defs: defs, ShelveTimes: p.Alarms.ShelveDurations()}

	journal := alarm.Journal(alarm.NewRing(p.Alarms.Journal.Keep))
	var sink alarm.Journal
	if durable {
		var closer io.Closer
		sink, closer, err = p.alarmSink()
		if err != nil {
			return nil, err
		}
		if sink != nil {
			journal = alarm.NewMulti(journal, sink)
			out.closers = append(out.closers, closer)
			file, _ = sink.(*alarm.FileJournal)
			out.file = file
		}
	}

	var notify []alarm.Notifier
	if durable {
		if notify, err = p.alarmNotifiers(log); err != nil {
			return nil, err
		}
	}

	manifestNotify := slices.Clone(notify)
	if durable {
		notify = append(notify, p.AlarmNotifiers...)
	}
	eng, err := alarm.New(alarm.Options{
		Defs: defs,
		Read: read,
		// The runtime's clock, not time.Now: NowMs follows an injected
		// VirtualClock, so an acceptance test's `advance: 5m` walks an
		// on-delay exactly rather than never.
		Now:     func() time.Time { return time.UnixMilli(tags.NowMs()) },
		Journal: journal,
		Keep:    p.Alarms.Journal.Keep,
		Notify:  notify,
		Log:     log,
		// An occurrence carried across a restart (#715) continues if the
		// field re-asserts its condition. A takeover waits for live inputs
		// first, so its first false reading ends one; a standalone start
		// does not, and may read a driver's defaults for its first scans.
		CarryGrace: carryGrace(p.WriteGate == nil),
		// An alarm on a substituted signal is suppressed (#715 PR 5, #707).
		Substituted: substitutedCache(tags),
		// An alarm on a member the controller refuses to serve is
		// suppressed, unreadable: its zero is no reading (#1629).
		Refused: refusedCache(rt.RefusedRevision, rt.RefusedMembers),
		Chatter: p.Alarms.Chatter,
		Flood:   p.Alarms.Flood,
		Tuned:   tuned,
	})
	if err != nil {
		out.Close()
		return nil, err
	}
	out.Engine = eng
	var chans map[string]escalate.Channel
	if esc != nil {
		chans = map[string]escalate.Channel{"log": escalate.LogChannel{Log: log}}
		if kinds := p.Alarms.Channels.Kinds(); len(kinds) > 0 {
			if p.AlarmDirectory == nil {
				out.Close()
				return nil, fmt.Errorf("alarms.channels: %s need the contacts and secrets files in the controller's state directory, "+
					"and this controller has none: set auth.state-dir, or run under systemd with StateDirectory=", strings.Join(kinds, ", "))
			}
			if alarmSenders == nil {
				out.Close()
				return nil, fmt.Errorf("alarms.channels: %s cannot send from this build of nautilus (the playground pages nobody); "+
					"run the controller (naut run) to page people", strings.Join(kinds, ", "))
			}
			built, err := alarmSenders(p.Alarms.Channels, p.AlarmDirectory, p.PushSend)
			if err != nil {
				out.Close()
				return nil, err
			}
			for k, ch := range built {
				chans[k] = ch
			}
		}
		o := escalate.Options{Config: esc, Engine: eng, Log: log, Channels: chans, AckLink: p.AckLink, AckCode: p.AckCode,
			Home: p.Alarms.Oncall.AckURL}
		o.Chatter, o.Flood = p.Alarms.paging()
		// The write gate itself (leader.Election.IsLeader on a pair or a
		// Kubernetes lease), asked by the sender before every send: never
		// a cached role, so a standby whose role is stale pages nobody.
		if p.WriteGate != nil {
			t, ok := p.Runtime.Coordinator.(runtime.Termed)
			if !ok {
				out.Close()
				return nil, errors.New("alarms.escalation: this controller's elector names no leadership term, " +
					"so a page queued under one leader could leave under the next; escalation needs a termed elector")
			}
			o.Gate, o.Term = p.WriteGate, t.Term
			if h, ok := p.Runtime.Coordinator.(interface{ HoldsLease() bool }); ok {
				o.Holds = h.HoldsLease
			}
		}
		d, err := escalate.New(o)
		if err != nil {
			out.Close()
			return nil, err
		}
		disp.Store(d)
		out.Escalation = d
	}
	// The browser runs no pair: a constant false there, so that its build
	// leaves the code out (the playground's size budget).
	pairs := durable && goruntime.GOOS != "js"
	for _, side := range []struct {
		alarm *PairAlarm
		to    **PairAlarms
	}{{p.PairAlarm, &out.Pair}, {p.LeadMovingAlarm, &out.LeadMoving}} {
		if !pairs || side.alarm == nil {
			continue
		}
		// Its own engine, never the scan's: a pair with no leader scans
		// nothing, and one whose lead moves on every scan pages nothing.
		// The same journal sink, notifiers and channels.
		pa, err := p.pairAlarms(side.alarm, sink, manifestNotify, esc, chans, log)
		if err != nil {
			out.Close()
			return nil, err
		}
		*side.to = pa
	}
	if pairs {
		var err error
		if out.shown, err = newPairShown(log, p.PairAlarm, p.LeadMovingAlarm); err != nil {
			out.Close()
			return nil, err
		}
	}
	if out.Escalation != nil && p.WriteGate != nil {
		out.looks = make(chan struct{})
		go lookOwed(out.Escalation, out.looks)
	}
	// Evaluate after each main scan, not on a ticker: the store is
	// consistent there, and a wall-clock ticker inside the engine would
	// never fire against a stopped virtual clock. Escalation looks after
	// the evaluation, on the same clock.
	d := out.Escalation
	out.now = func() time.Time { return time.UnixMilli(tags.NowMs()) }
	out.cancel = rt.OnScan(func(*runtime.Tags) {
		eng.Evaluate()
		if d != nil {
			d.Tick(out.now())
		}
	})
	return out, nil
}

// EvaluateNow evaluates alarm id alone and looks whether anything is to be
// paged, off the scan: while a scan does not end, nothing else does either
// (#2098). Escalation of the alarms already raised goes on with it. It
// takes the engine's and the dispatcher's locks and none of the runtime's.
func (a *Alarms) EvaluateNow(id string) error {
	err := a.Engine.EvaluateID(id)
	if a.Escalation != nil {
		a.Escalation.Tick(a.now())
	}
	return err
}

// lookOwedEvery is how often a gated dispatcher is asked for a look it
// owes: well within the time a scan may run before it shuts the gate, a
// quarter of the lease (from 200 ms) at least.
const lookOwedEvery = 20 * time.Millisecond

// lookOwed makes d's owed looks (escalate.Dispatcher.LookOwed) until stop.
func lookOwed(d *escalate.Dispatcher, stop <-chan struct{}) {
	t := time.NewTicker(lookOwedEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			d.LookOwed()
		}
	}
}

// paging is how chattering and floods change escalation (#1249): a
// chattering alarm pages once per level per episode, and a flood's pages
// are grouped, unless the project turns them off. Critical and safety
// always page on their own; alarms.flood.individual adds to them.
func (c *AlarmsConfig) paging() (chatter bool, flood escalate.FloodPaging) {
	flood.Group = c.Flood.Groups()
	flood.Priorities, flood.Classes = c.Flood.IndividualSet()
	return c.Chatter.Pages(), flood
}

// alarmSink opens the configured durable journal, or (nil, nil, nil) for
// the ring alone.
func (p *Project) alarmSink() (alarm.Journal, io.Closer, error) {
	j := p.Alarms.Journal
	switch strings.ToLower(j.Sink) {
	case "", "ring":
		return nil, nil, nil
	case "file":
		path, err := projectPath(j.Path)
		if err != nil {
			return nil, nil, fmt.Errorf("alarms.journal.path: %w", err)
		}
		if goruntime.GOOS == "js" {
			return nil, nil, nil // the ring alone (platformNotices says so)
		}
		f, err := alarm.NewFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("alarms.journal: %w", err)
		}
		return f, f, nil
	case "postgres":
		env := j.DSNEnv
		if env == "" {
			env = DefaultAlarmDSNEnv
		}
		dsn := os.Getenv(env)
		if dsn == "" && j.DSNEnv == "" {
			dsn = os.Getenv(FallbackAlarmDSNEnv)
		}
		if dsn == "" {
			return nil, nil, fmt.Errorf("alarms.journal: sink: postgres, but %s is empty — "+
				"the connection string is an environment variable, never the manifest", env)
		}
		if alarmPostgres == nil {
			return nil, nil, errors.New("alarms.journal: sink: postgres is not in this build of nautilus (the playground keeps " +
				"the journal in memory); use sink: ring, or run the controller (naut run)")
		}
		pg, closer, err := alarmPostgres(dsn)
		if err != nil {
			return nil, nil, fmt.Errorf("alarms.journal: %w", err)
		}
		return pg, closer, nil
	}
	return nil, nil, fmt.Errorf("alarms.journal.sink %q is not one of file, postgres", j.Sink)
}

// StandaloneCarryGrace is how long a standalone controller's engine waits
// past a false reading for a restored occurrence's condition (alarm.
// Options.CarryGrace): its first scans may read inputs no driver has read
// yet. Never an acknowledgement through it.
const StandaloneCarryGrace = time.Minute

func carryGrace(standalone bool) time.Duration {
	if standalone {
		return StandaloneCarryGrace
	}
	return 0
}

// refusedCache answers Options.Refused from the driver's refused members
// (io.RefusalReporter), re-read only when its revision moves. The driver
// moves it before it publishes a refused member's zero, so the scan that
// first reads the zero is evaluated knowing the member is refused: there
// is no window in which the zero could activate or clear an alarm. While
// nothing is refused it is one revision read: no allocation.
func refusedCache(revision func() uint64, members func() []string) func(string) (string, bool) {
	var (
		rev   uint64
		list  []string
		cache = map[string]string{}
	)
	return func(path string) (string, bool) {
		if r := revision(); r != rev {
			rev, list = r, members()
			clear(cache)
		}
		if len(list) == 0 {
			return "", false
		}
		if addr, ok := cache[path]; ok {
			return addr, addr != ""
		}
		addr, _ := runtime.CoveringRefusal(list, path)
		cache[path] = addr
		return addr, addr != ""
	}
}

// substitutedCache is alarm.Options.Substituted over the tag store: the
// answer for each condition path, kept until the substitute table changes
// (Tags.SubstituteRevision), so a scan allocates nothing while it does
// not. Called only from Evaluate, under the scan: no lock of its own.
func substitutedCache(tags *runtime.Tags) func(string) (string, bool) {
	type answer struct {
		addr string
		ok   bool
	}
	var (
		rev   uint64
		cache = map[string]answer{}
	)
	return func(path string) (string, bool) {
		if r := tags.SubstituteRevision(); r != rev {
			rev = r
			clear(cache)
		}
		if a, ok := cache[path]; ok {
			return a.addr, a.ok
		}
		addr, ok := tags.SubstituteCovering(path)
		cache[path] = answer{addr, ok}
		return addr, ok
	}
}
