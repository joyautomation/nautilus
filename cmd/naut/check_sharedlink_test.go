package main

import (
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/modbus"
)

const sharedLinkProgram = `PROGRAM Main
VAR_EXTERNAL A_V : INT; B_V : INT; END_VAR
END_PROGRAM`

// Sources on one host:port that set different retrymin/retrymax are
// warned about by naut check, naming both sources (#1531).
func TestCheckWarnsWhenRetryBoundsDifferOnOneLink(t *testing.T) {
	out, code := checkIn(t, map[string]string{
		"nautilus.yaml": "tasks:\n  - program: program.st\ndriver:\n  type: modbus\n  manifest: m.yaml\ntags:\n  - { name: A_V, role: input, type: INT }\n  - { name: B_V, role: input, type: INT }\n",
		"m.yaml": `sources:
  - { id: A, host: plc.example, unitid: 1, retrymin: 500ms, retrymax: 10s }
  - { id: B, host: PLC.example, unitid: 2, retrymin: 2s, retrymax: 10s }
tags:
  - { name: A_V, source: A, table: holding, address: 0, format: int16 }
  - { name: B_V, source: B, table: holding, address: 0, format: int16 }
`,
		"program.st": sharedLinkProgram,
	})
	if code != 0 {
		t.Fatalf("a warning failed the check (%d):\n%s", code, out)
	}
	for _, want := range []string{"warning:", "sources A (retrymin 500ms) and B (retrymin 2s) share one connection to plc.example:502"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "retrymax") {
		t.Errorf("equal retrymax warned:\n%s", out)
	}
}

func modbusAt(t *testing.T, id, host string) *modbus.Driver {
	t.Helper()
	d, err := modbus.New(modbus.Manifest{
		Sources: []modbus.Source{{ID: id, Host: host, Port: 502, UnitID: 1}},
		Tags:    []modbus.TagBinding{{Name: "V" + id, Source: id, Table: modbus.TableHolding, Format: "int16"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A host two drivers: entries both use is named: sources of one driver
// share a connection, drivers do not.
func TestSharedHostWarningNamesTwoDriversOneHost(t *testing.T) {
	multi, err := nio.NewMulti(
		nio.NamedDriver{Name: "left", Driver: modbusAt(t, "L", "gw.example")},
		nio.NamedDriver{Name: "right", Driver: modbusAt(t, "R", "GW.example")},
	)
	if err != nil {
		t.Fatal(err)
	}
	got := sharedHostWarnings(multi)
	if len(got) != 1 || !strings.Contains(got[0], "gw.example:502 is used by 2 drivers (left: L, right: R)") {
		t.Fatalf("warnings %q", got)
	}
	other, err := nio.NewMulti(
		nio.NamedDriver{Name: "left", Driver: modbusAt(t, "L", "a.example")},
		nio.NamedDriver{Name: "right", Driver: modbusAt(t, "R", "b.example")},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := sharedHostWarnings(other); len(got) != 0 {
		t.Fatalf("two hosts warned: %q", got)
	}
}

// On a pair, a source whose connection is shared with a source whose
// request timeout is over the send budget is named: its write can wait
// that long behind the neighbour's unanswered request.
func TestSendBudgetWarnsOfASlowNeighbourOnTheLink(t *testing.T) {
	mk := func(neighbour time.Duration) nio.Driver {
		d, err := modbus.New(modbus.Manifest{
			Sources: []modbus.Source{
				{ID: "A", Host: "gw.example", Port: 502, UnitID: 1, Timeout: 500 * time.Millisecond},
				{ID: "B", Host: "gw.example", Port: 502, UnitID: 2, Timeout: neighbour},
			},
			Tags: []modbus.TagBinding{
				{Name: "VA", Source: "A", Table: modbus.TableHolding, Format: "int16", Writable: true},
				{Name: "VB", Source: "B", Table: modbus.TableHolding, Format: "int16"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	proj := &project.Project{Redundancy: &project.RedundancyConfig{Peers: map[string]string{"a": "a:1", "b": "b:1"}, Witness: "w:1", Experimental: true, Lease: "2s"}}
	proj.Runtime.Driver = mk(3 * time.Second)
	w := sendBudgetWarnings(proj)
	found := false
	for _, l := range w {
		found = found || (strings.Contains(l, "source A: it shares one connection with a source whose request timeout is 3s") && strings.Contains(l, "1.45s"))
	}
	if !found {
		t.Fatalf("no warning for A behind a 3 s neighbour: %q", w)
	}
	proj.Runtime.Driver = mk(time.Second) // under the 1.45 s budget
	for _, l := range sendBudgetWarnings(proj) {
		if strings.Contains(l, "shares one connection") {
			t.Fatalf("a neighbour under the budget warned: %q", l)
		}
	}
}
