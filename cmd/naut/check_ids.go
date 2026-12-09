package main

// checkIDs is every diagnostic ID naut check gives itself, with the fix it
// offers where one is obvious. A diagnostic that reaches check from another
// package keeps that package's own code (the structure rules LDnnn/FBDnnn/
// SFCnnn, the Logix and Siemens writers' rules, the I/O list's IOnnn); those
// are listed in testdata/check-ids.golden too. An ID that is in the golden
// file is never renamed or reused: an @allow in a user's project may key on
// it, and an agent may key on it from --json.
var checkIDs = []struct{ ID, Fix string }{
	{"agents/stale", ""},
	{"alarms/ack-link", ""},
	{"alarms/contact", ""},
	{"alarms/error", ""},
	{"alarms/invalid", ""},
	{"alarms/warning", ""},
	{"auth/warning", ""},
	{"cameras/error", ""},
	{"cameras/warning", ""},
	{"channels/undeclared", "declare the channel under channels:, or fix the ID"},
	{"checkout/error", ""},
	{"checkout/warning", ""},
	{"comms/untyped-input", "give the tag a type:"},
	{"devices/command-tags-migrate", "run `naut devices migrate`"},
	{"devices/no-alarms-section", "add `alarms: {}` to nautilus.yaml"},
	{"devices/port-out-write", ""},
	{"devices/tags-mode-event", ""},
	{"devices/twin-write", ""},
	{"devices/virtual-load", ""},
	{"devices/virtual-plant", ""},
	{"diagram/empty-chart", "open it as a diagram and click \"initialize\", or delete the file"},
	{"driver/binding-case", "spell the tag and its binding the same"},
	{"driver/peer-tls", ""},
	{"driver/send-budget", ""},
	{"driver/shared-host", ""},
	{"driver/warning", ""},
	{"fbd/transpile", ""},
	{"hmi/build-failed", ""},
	{"hmi/error", ""},
	{"hmi/not-rendered", ""},
	{"hmi/empty-package-json", ""},
	{"hmi/render-error", ""},
	{"hmi/render-warning", ""},
	{"hmi/stale-build", ""},
	{"hmi/warning", ""},
	{"instances/no-alarms-section", "add `alarms: {}` to nautilus.yaml"},
	{"io-list/problem", ""},
	{"ld/transpile", ""},
	{"logix/check-disable-unknown", ""},
	{"logix/check-failed", ""},
	{"logix/controller-scoped-undeclared", ""},
	{"logix/downloads", "set target.logix.downloads to allowed or refused (the default)"},
	{"logix/language-unsupported", "write the program in ST, ladder or FBD"},
	{"manifest/first-task-name", "drop the name: key on the first task"},
	{"manifest/load", ""},
	{"mimics/error", ""},
	{"mimics/warning", ""},
	{"opcua/anonymous-writes", ""},
	{"opcua/writable", ""},
	{"plant/error", ""},
	{"plant/warning", ""},
	{"project/global-instance-gap", ""},
	{"project/library-dir-program", ""},
	{"redundancy/lease", ""},
	{"scenes/error", ""},
	{"scenes/invalid", ""},
	{"scenes/warning", ""},
	{"sfc/check", ""},
	{"sfc/parse", ""},
	{"sfc/transpile", ""},
	{"siemens/check-disable-unknown", ""},
	{"siemens/input", ""},
	{"siemens/output-warning", ""},
	{"siemens/write", ""},
	{"sparkplug/writable", ""},
	{"sparkplug/write-grant-missing", "set `sparkplug: operator` under auth:"},
	{"st/compile", ""},
	{"st/external-write", ""},
	{"st/instance-shadows-function", ""},
	{"st/library-error", ""},
	{"st/library-write", ""},
	{"st/shadows-tag", "rename the local, or drop its declaration to use the tag"},
	{"st/warning", ""},
	{"streams/warning", ""},
	{"substitutes/ack-unread", ""},
	{"substitutes/error", ""},
	{"tag-meta/unknown-tag", "remove the tag-meta entry, or declare the tag"},
	{"tags/alias-undelivered", "add an I/O driver that delivers the alias point"},
	{"tags/declared-unbound", "remove the tag, or bind it in a program"},
	{"tags/invalid", ""},
	{"tags/output-untyped", "give the output an init: or a type:"},
	{"tags/output-untyped-maybe", "give the output an init: or a type:"},
	{"tags/read-undeclared", ""},
	{"tags/written-undeclared", ""},
	{"target/devices-unsupported", ""},
	{"target/station-problem", ""},
	{"target/wired-unsupported", ""},
	{"tests/skip-expired", ""},
	{"wiring/expr-shadows-tag", ""},
	{"wiring/implicit-memory", ""},
	{"wiring/retained-memory-unkept", ""},
	{"wiring/warning", ""},
}

// checkFixes is checkIDs' fixes by ID.
var checkFixes = func() map[string]string {
	m := map[string]string{}
	for _, c := range checkIDs {
		if c.Fix != "" {
			m[c.ID] = c.Fix
		}
	}
	return m
}()
