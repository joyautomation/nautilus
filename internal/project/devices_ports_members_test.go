package project

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
)

// #1458 slice 16: a master with an IO-Link port in both modes, loaded.

func portsFS(t *testing.T, members bool) fstest.MapFS {
	t.Helper()
	ice3, err := os.ReadFile("../../devprofile/profiles/pepperl-fuchs-ice3.yaml")
	if err != nil {
		t.Fatal(err)
	}
	level, err := os.ReadFile("../../iolink/iodd/testdata/acme-level100-20261118-IODD1.1.xml")
	if err != nil {
		t.Fatal(err)
	}
	key := ""
	if members {
		key = "device-commands: members\n"
	}
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte("name: p\ntasks: [{ program: main.st }]\nalarms: {}\n" + key +
			"devices:\n  - { name: PF1, profile: pepperl-fuchs-ice3, endpoint: 10.0.0.21, points: [\"Port1_*\"], ports: { 1: { name: LEVEL1, iodd: acme-level100-20261118-IODD1.1.xml } } }\n")},
		"main.st":                                 {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"profiles/pepperl-fuchs-ice3.yaml":        {Data: ice3},
		"iodd/acme-level100-20261118-IODD1.1.xml": {Data: level},
	}
}

// The identity fault is the same alarm in both modes: high, iolink, held off
// while the master does not answer (its __Online, the port having no
// connection of its own); the port's parameters are reached through the
// master's session in both.
func TestPortIdentityAlarmAndParamsBothModes(t *testing.T) {
	type seen struct {
		prio   alarm.Priority
		class  string
		enable string
		name   string
	}
	look := func(members bool) seen {
		proj, err := Load(portsFS(t, members), "")
		if err != nil {
			t.Fatalf("members %v: %v", members, err)
		}
		rt, err := runtime.New(proj.Runtime)
		if err != nil {
			t.Fatal(err)
		}
		defs, sys, _, _, err := proj.alarmDefsTuned(rt)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sys {
			if strings.Contains(s.Def.ID, "LEVEL1") || strings.Contains(s.Def.Name, "LEVEL1") || strings.Contains(s.Def.Name, "iolink-port") {
				t.Errorf("members %v: a comms-loss alarm of the port's own: %s %q (its master's covers it)", members, s.Def.ID, s.Def.Name)
			}
		}
		var ids []string
		for _, s := range sys {
			ids = append(ids, s.Def.ID)
		}
		sort.Strings(ids)
		if strings.Join(ids, " ") != "PF1__Offline nautilus.input-read" {
			t.Errorf("members %v: system alarms %v, want the master's comms-loss and the input-read alarm, nothing of the port's own", members, ids)
		}
		var out []seen
		for _, d := range defs {
			if strings.Contains(d.Tag, "IdentityFault") {
				out = append(out, seen{d.Priority, d.Class, d.Enable, d.Name})
			}
		}
		if len(out) != 1 {
			t.Fatalf("members %v: identity fault alarms %+v, want one", members, out)
		}
		hook := proj.ParamHook()
		if hook == nil {
			t.Fatalf("members %v: no parameter hook", members)
		}
		if list, ok := hook.List("LEVEL1"); !ok || list.Master != "PF1" || len(list.Params) == 0 {
			t.Errorf("members %v: the port's parameters are not reached through its master: %+v %v", members, list, ok)
		}
		if _, err := hook.Read(context.Background(), "LEVEL9", "V_Setpoint"); err == nil {
			t.Errorf("members %v: an unknown port answered", members)
		}
		return out[0]
	}
	tags, members := look(false), look(true)
	if tags != members {
		t.Errorf("the identity fault alarm differs:\n tags:    %+v\n members: %+v", tags, members)
	}
	if members.prio != alarm.High || members.class != "iolink" || members.enable != "PF1__Online" {
		t.Errorf("members: %+v, want high, iolink, enabled by PF1__Online", members)
	}
}

// A port declares no session and no companion of its own: the drivers are
// the master's one session in both modes, and members mode declares no
// LEVEL1__Online.
func TestPortRidesItsMastersSession(t *testing.T) {
	for _, members := range []bool{false, true} {
		m, err := ReadManifest(portsFS(t, members), "")
		if err != nil {
			t.Fatal(err)
		}
		cfgs, err := composeDriverConfigs(m)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range cfgs {
			names = append(names, c.Name)
		}
		if strings.Join(names, " ") != "PF1" {
			t.Errorf("members %v: drivers %v, want the master's one session", members, names)
		}
		for _, tg := range m.Tags {
			if tg.Name == "LEVEL1__Online" {
				t.Errorf("members %v: the port has a companion of its own", members)
			}
		}
	}
}

// templatePaths lists every member path of a Template, nested ones as
// Cmd.Item.
func templatePaths(tm *sparkplug.Template, prefix string, out map[string]*sparkplug.Metric) {
	for i := range tm.Metrics {
		m := &tm.Metrics[i]
		path := prefix + m.Name
		out[path] = m
		if sub, ok := m.Value.(*sparkplug.Template); ok {
			templatePaths(sub, path+".", out)
		}
	}
}

// Ruling 1b of slice 16: the hidden bindings the master's session writes a
// port's process data out through (PF1.Cmd.Port1_PdoBytes) are no member, so
// no NBIRTH carries them; the port is a node-level instance with its Cmd
// (Rearm included), and its members carry Quality (slice 13a).
func TestPortBirthHasNoHiddenBinding(t *testing.T) {
	p := firstNBirth(t, portsFS(t, true))
	master, port := map[string]*sparkplug.Metric{}, map[string]*sparkplug.Metric{}
	templatePaths(metricNamed(t, p, "PF1", false), "", master)
	templatePaths(metricNamed(t, p, "LEVEL1", false), "", port)
	for path := range master {
		if strings.HasPrefix(path, "Cmd.") && strings.Contains(path, "_Pdo") && !strings.Contains(path, "PdoU32") {
			t.Errorf("PF1's birth carries %s, a port's process data out as a master command", path)
		}
	}
	if _, ok := master["Port1_PdoBytes"]; !ok {
		t.Error("PF1's birth lost the read-back of port 1's process data out")
	}
	for _, m := range p.Metrics {
		if strings.Contains(m.Name, "Cmd.Port") && strings.Contains(m.Name, "_Pdo") {
			t.Errorf("the NBIRTH carries %s", m.Name)
		}
	}
	for _, want := range []string{"Level", "Identity", "IdentityFault", "Cmd.Teach", "Cmd.Rearm"} {
		if _, ok := port[want]; !ok {
			t.Errorf("LEVEL1's birth lacks %s: %v", want, metricKeys(port))
		}
	}
	quality := false
	for _, pr := range port["Level"].Properties {
		quality = quality || pr.Key == sparkplug.PropQuality
	}
	if !quality {
		t.Error("LEVEL1.Level carries no Quality though its master never answered")
	}
}

func metricKeys(m map[string]*sparkplug.Metric) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
