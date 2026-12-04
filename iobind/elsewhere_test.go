package iobind

import (
	"strings"
	"testing"
)

// fakeMembers stands in for the manifest's devices: rows and wiring
// instances (internal/project boundMember): device P101 polls Speed (REAL,
// writable), Running (BOOL) and derived Faulted; wiring instance Line1 has
// Motor.Run (to:), Motor.Fb (from:), Peer.Level (both:) and Count (memory).
func fakeMembers(members bool) func(x, path string) (Bound, bool) {
	return func(x, path string) (Bound, bool) {
		switch strings.ToLower(x) {
		case "p101":
			b := Bound{What: "devices: row P101", Driver: "modbus", Members: []string{"Speed", "Running", "Faulted"}}
			switch strings.ToLower(path) {
			case "speed":
				b.Member, b.Read, b.Type = "P101.Speed", "P101.Speed", "REAL"
				b.Command = "P101_Speed"
				if members {
					b.Command = "P101.Cmd.Speed"
				}
			case "running":
				b.Member, b.Read, b.Type = "P101.Running", "P101.Running", "BOOL"
			case "faulted":
				b.Member, b.NotIO = "P101.Faulted", "a derived member, computed from the device's points"
			}
			return b, true
		case "line1":
			b := Bound{What: "wiring instance Line1", Driver: "opcua-client", Members: []string{"Motor.Run", "Motor.Fb", "Peer.Level", "Count"}}
			switch strings.ToLower(path) {
			case "motor.run":
				b.Member, b.Command, b.Type = "Line1.Motor.Run", "Line1.Motor.Run", "BOOL"
			case "motor.fb":
				b.Member, b.Read, b.Type = "Line1.Motor.Fb", "Line1.Motor.Fb", "BOOL"
			case "peer.level":
				b.Member, b.Read, b.Command, b.Type = "Line1.Peer.Level", "Line1.Peer.Level", "Line1.Peer.Level", "REAL"
			case "count":
				b.Member, b.NotIO = "Line1.Count", "a memory: member, which the program keeps (no driver reads or writes it)"
			}
			return b, true
		}
		return Bound{}, false
	}
}

const elsewhereHead = "modules:\n  - { id: RIO, driver: modbus, endpoint: 10.0.0.1, groups: { DI: { channels: 2, table: discrete } } }\nsignals:\n"

func elsewhereEnv() Env {
	e := env(true)
	e.Plant = plantOf("P101", "Line1", "WetWell")
	e.Member = fakeMembers(false)
	return e
}

// A row bound elsewhere takes the name a program uses (§2), its kind from
// the member when it gives none, declares no tag and adds no binding.
func TestElsewhereRowsResolve(t *testing.T) {
	rows := `  - { signal: P101.Speed, at: P101.Speed, range: [0, 60], unit: Hz }
  - { signal: P101.SpeedFb, kind: AI, at: p101.speed }
  - { signal: P101.Running, at: P101.Running }
  - { signal: Line1.Run, at: Line1.Motor.Run, fail: off }
  - { signal: Line1.Fb, tag: line1.motor.fb, at: Line1.Motor.Fb }
  - { signal: WetWell.Hi, at: RIO.DI0 }
`
	// P101.Speed twice (command and read-back) is IO004, so the read-back
	// row is tested on its own below.
	e := elsewhereEnv()
	e.Declared = map[string]string{"P101_SPEED": "the devices: row P101", "P101.SPEED": "the devices: row P101"}
	set, probs := resolve(t, elsewhereHead+strings.Replace(rows, "  - { signal: P101.SpeedFb, kind: AI, at: p101.speed }\n", "", 1), e)
	if probs != "" {
		t.Fatal(probs)
	}
	type row struct{ tag, kind string }
	want := []row{{"P101_Speed", "AO"}, {"P101.Running", "DI"}, {"Line1.Motor.Run", "DO"}, {"Line1.Motor.Fb", "DI"}, {"WetWell_Hi", "DI"}}
	for i, w := range want {
		if got := (row{set.TagOf(i), set.Kind(i)}); got != w {
			t.Errorf("row %d: %+v, want %+v", i, got, w)
		}
	}
	if b := set.BoundBy(0); b == nil || b.What != "devices: row P101" {
		t.Errorf("BoundBy(0) = %+v", b)
	}
	if set.BoundBy(4) != nil {
		t.Errorf("a channel row is bound by the list, not elsewhere")
	}
	if len(set.Tags) != 1 || set.Tags[0].Name != "WetWell_Hi" {
		t.Errorf("only the channel row declares a tag: %+v", set.Tags)
	}
	mm, mp := set.ModbusManifest(func(string) bool { return true })
	if len(mp) != 0 || len(mm.Tags) != 1 || mm.Tags[0].Name != "WetWell_Hi" {
		t.Errorf("only the channel row binds: %+v %v", mm.Tags, mp)
	}
	if s := set.Signalled(); !s["p101"] || !s["line1"] {
		t.Errorf("rows bound elsewhere signal their equipment: %v", s)
	}

	// kind: AI on a writable point reads its read-back member.
	set, probs = resolve(t, elsewhereHead+"  - { signal: P101.SpeedFb, kind: AI, at: p101.speed }\n", elsewhereEnv())
	if probs != "" || set.TagOf(0) != "P101.Speed" || set.Kind(0) != "AI" {
		t.Fatalf("read-back row: %q %q %s", set.TagOf(0), set.Kind(0), probs)
	}

	// device-commands: members writes through Cmd.<point>.
	e = elsewhereEnv()
	e.Member = fakeMembers(true)
	set, probs = resolve(t, elsewhereHead+"  - { signal: P101.Speed, at: P101.Speed }\n", e)
	if probs != "" || set.TagOf(0) != "P101.Cmd.Speed" {
		t.Fatalf("members mode: %q %s", set.TagOf(0), probs)
	}
}

func TestElsewhereRules(t *testing.T) {
	for _, c := range []struct{ name, rows, want string }{
		{"no member", "  - { signal: P101.Spead, at: P101.Spead }", "IO002: signal P101.Spead: at: P101.Spead: the devices: row P101 has no member Spead (did you mean Speed?)"},
		{"no such X", "  - { signal: P101.Speed, at: P102.Speed }", "IO002: signal P101.Speed: at: P102.Speed: P102 is no module, devices: row or wiring instance"},
		{"derived", "  - { signal: P101.Faulted, at: P101.Faulted }", "IO003: signal P101.Faulted: at: P101.Faulted is a derived member, computed from the device's points, not field I/O"},
		{"memory member", "  - { signal: Line1.Count, kind: AI, at: Line1.Count }", "IO003: signal Line1.Count: at: Line1.Count is a memory: member"},
		{"input on a command", "  - { signal: Line1.Run, kind: DI, at: Line1.Motor.Run }", "IO003: signal Line1.Run: kind DI, and Line1.Motor.Run is written only (a command), never read from the field: the row is a DO"},
		{"output on a reading", "  - { signal: P101.Running, kind: DO, at: P101.Running }", "IO003: signal P101.Running: kind DO, and P101.Running is read from the field, never written: the row is a DI"},
		{"digital on analog", "  - { signal: P101.Speed, kind: DO, at: P101.Speed }", "IO003: signal P101.Speed: kind DO, and P101.Speed is REAL"},
		{"type differs", "  - { signal: P101.Speed, type: INT, at: P101.Speed }", "IO003: signal P101.Speed: type INT, and P101.Speed is REAL"},
		{"tag differs", "  - { signal: P101.Speed, tag: SpeedCmd, at: P101.Speed }", "IO007: signal P101.Speed: tag: SpeedCmd, and a program writes P101.Speed as P101_Speed"},
		{"tag is the read-back on a command row", "  - { signal: P101.Speed, tag: P101.Speed, at: P101.Speed }", "IO007: signal P101.Speed: tag: P101.Speed, and a program writes P101.Speed as P101_Speed"},
		{"two rows on a member", "  - { signal: P101.Speed, at: P101.Speed }\n  - { signal: P101.SpeedFb, kind: AI, at: P101.Speed }", "IO004: signal P101.SpeedFb and signal P101.Speed (line 4) are both on P101.Speed: a signal is one row"},
		{"bad fail for the derived kind", "  - { signal: P101.Running, at: P101.Running, fail: off }", "signal P101.Running: fail: on a DI is the value the program should see, true or false (P101.Running is a DI)"},
		{"not in plant", "  - { signal: Tank.Speed, at: P101.Speed }", "IO001: signal Tank.Speed: Tank is not an equipment id in the plant"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, got := resolve(t, elsewhereHead+c.rows+"\n", elsewhereEnv())
			if !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}

// fail: on a row bound elsewhere is against the driver behind the member,
// with bindings on or off (§5): the list does not bind it.
func TestElsewhereFailIsTheMembersDriver(t *testing.T) {
	for _, bind := range []bool{true, false} {
		e := elsewhereEnv()
		e.Bind = bind
		set, probs := resolve(t, elsewhereHead+"  - { signal: Line1.Run, at: Line1.Motor.Run, fail: off }\n  - { signal: P101.Speed, at: P101.Speed, fail: hold }\n", e)
		if probs != "" {
			t.Fatal(probs)
		}
		if c := set.FailCase(0); c.Driver != "opcua-client" || c.Kind != "DO" {
			t.Errorf("bind %v: FailCase(0) = %+v", bind, c)
		}
		_, warns := set.Checks(func(string) bool { return true }, nil)
		if len(warns) != 2 || !strings.Contains(warns[0].Msg, "recorded, not enforced by opcua-client") || !strings.Contains(warns[1].Msg, "recorded, not enforced by modbus") {
			t.Errorf("bind %v: %+v", bind, warns)
		}
	}
}
