package commission_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/omron/commission"
	"github.com/joyautomation/nautilus/omron/fins"
)

func TestChangeCPUMode(t *testing.T) {
	for _, tc := range []struct {
		name           string
		before, target fins.CPUMode
		scenario       string
		command        uint16
		wantError      string
	}{
		{"stop", fins.CPUModeRun, fins.CPUModeProgram, "", 0x0402, ""},
		{"run", fins.CPUModeProgram, fins.CPUModeRun, "", 0x0401, ""},
		{"monitor-direct", fins.CPUModeRun, fins.CPUModeMonitor, "", 0x0401, ""},
		{"already-in-mode", fins.CPUModeMonitor, fins.CPUModeMonitor, "", 0, ""},
		{"stale-mode", fins.CPUModeProgram, fins.CPUModeRun, "stale", 0, "CPU mode changed"},
		{"wrong-cpu", fins.CPUModeProgram, fins.CPUModeRun, "identity", 0, "CPU identity changed"},
		{"busy", fins.CPUModeProgram, fins.CPUModeRun, "busy", 0x0401, "3001"},
		{"ack-without-change", fins.CPUModeProgram, fins.CPUModeRun, "ignore", 0x0401, "not confirmed"},
		{"lost-ack", fins.CPUModeProgram, fins.CPUModeRun, "drop", 0x0401, "not confirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProgramPeer(t)
			p.mu.Lock()
			p.controlEnabled = true
			p.allowUnownedModeChange = true
			p.status[1] = byte(tc.before)
			if tc.before != fins.CPUModeProgram {
				p.status[0] |= 1
			}
			expected := observation(t, "cj1h")
			status, err := fins.DecodeStatusData(slices.Clone(p.status))
			if err != nil {
				p.mu.Unlock()
				t.Fatal(err)
			}
			expected.Status = status
			switch tc.scenario {
			case "stale":
				p.status[0], p.status[1] = 1, byte(fins.CPUModeMonitor)
			case "identity":
				p.cpu = observation(t, "cj1m").CPU.Raw
			case "busy":
				p.owner = 42
			case "ignore":
				p.ignoreMode = true
			case "drop":
				p.dropControl = tc.command
			}
			p.mu.Unlock()
			client := p.dial(t)
			defer client.Close()
			report, err := commission.ChangeCPUMode(context.Background(), client, expected, tc.target)
			if tc.wantError == "" {
				if err != nil || report.Changed != (tc.command != 0) || report.After.Status.Mode != byte(tc.target) {
					t.Fatalf("report=%+v error=%v", report, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("wanted error containing %q, got %v", tc.wantError, err)
			}
			if tc.scenario == "busy" {
				var end *fins.EndError
				if !errors.As(err, &end) || end.Code != 0x3001 {
					t.Fatalf("lost the refusal: %v", err)
				}
			}
			var want []uint16
			if tc.command != 0 {
				want = append(want, tc.command)
			}
			if got := controlList(p); !slices.Equal(got, want) || p.writeCount() != 0 {
				t.Fatalf("control commands=%04x, want %04x; program writes=%d", got, want, p.writeCount())
			}
		})
	}
}
