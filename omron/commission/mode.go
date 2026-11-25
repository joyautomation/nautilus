package commission

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joyautomation/nautilus/omron/fins"
)

type ModeChange struct {
	Before  Snapshot `json:"before"`
	After   Snapshot `json:"after"`
	Changed bool     `json:"changed"`
}

// ChangeCPUMode verifies a retained operator observation against direct TCP,
// requests the mode once, and verifies the resulting status on that connection.
// The CPU enforces existing access rights on the request.
func ChangeCPUMode(ctx context.Context, client *fins.Client, expected Snapshot, mode fins.CPUMode) (ModeChange, error) {
	var result ModeChange
	if !knownCPUMode(mode) {
		return result, errors.New("unsupported requested CPU mode")
	}
	cpu, err := fins.DecodeCPUUnitData(expected.CPU.Raw)
	if err != nil {
		return result, err
	}
	status, err := fins.DecodeStatusData(expected.Status.Raw)
	if err != nil {
		return result, err
	}
	if compilerModelForCPU(cpu.Model) == "" || !snapshotSummaryMatches(expected, cpu, status) || !stableModeStatus(status) {
		return result, errors.New("target snapshot requires a supported CJ1 CPU and valid mode without CPU errors")
	}
	binding := client.Binding()
	if binding.Transport != "tcp" || binding.Route.Destination.Network != 0 || binding.Route.Destination.Unit != 0 ||
		binding.Route.Source.Network != 0 || binding.Route.Source.Unit != 0 {
		return result, errors.New("CPU mode change requires direct FINS/TCP")
	}
	client, err = client.TakeExclusive()
	if err != nil {
		return result, err
	}
	defer client.Close()

	result.Before.CPU, err = client.Identity(ctx)
	if err != nil {
		return result, err
	}
	if !bytes.Equal(result.Before.CPU.Raw, expected.CPU.Raw) {
		return result, errors.New("CPU identity changed since target observation")
	}
	result.Before.Status, err = client.Status(ctx)
	if err != nil {
		return result, err
	}
	if !stableModeStatus(result.Before.Status) || result.Before.Status.Mode != status.Mode {
		return result, errors.New("CPU mode changed or CPU reported an error since target observation")
	}
	if status.Mode == byte(mode) {
		result.After = result.Before
		return result, nil
	}

	if err = client.RequestCPUMode(ctx, mode); err != nil {
		return result, fmt.Errorf("CPU mode change not confirmed. Read CPU status before trying again. %w", err)
	}
	result.After.Status, err = readRequestedCPUMode(ctx, client, mode)
	if err != nil {
		return result, fmt.Errorf("CPU mode change not confirmed: %w", err)
	}
	result.After.CPU, err = client.Identity(ctx)
	if err != nil {
		return result, fmt.Errorf("identity after mode change: %w", err)
	}
	if !bytes.Equal(result.After.CPU.Raw, expected.CPU.Raw) {
		return result, errors.New("CPU identity changed during mode verification")
	}
	result.Changed = true
	return result, nil
}

func knownCPUMode(mode fins.CPUMode) bool {
	return mode == fins.CPUModeProgram || mode == fins.CPUModeMonitor || mode == fins.CPUModeRun
}

func stableModeStatus(status fins.Status) bool {
	mode := fins.CPUMode(status.Mode)
	return knownCPUMode(mode) && status.Fatal == 0 && status.NonFatal == 0 &&
		status.Executing() == (mode != fins.CPUModeProgram)
}

func readRequestedCPUMode(ctx context.Context, client *fins.Client, mode fins.CPUMode) (fins.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := client.Status(ctx)
		if err != nil {
			return status, err
		}
		if status.Fatal != 0 || status.NonFatal != 0 {
			return status, errors.New("CPU reported an error")
		}
		if stableModeStatus(status) && status.Mode == byte(mode) {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-ticker.C:
		}
	}
}
