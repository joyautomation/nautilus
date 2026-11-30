//go:build js

package project

import (
	"io/fs"

	"github.com/joyautomation/nautilus/wirebind"
)

// withWiredIT: in the browser every driver is simulated, so an IT-hardware
// instance's tag needs no driver to join.
func withWiredIT(out []DriverConfig, _ *wirebind.Set) ([]DriverConfig, error) { return out, nil }

// itTagLookup: no manifests to read in the browser; a fill is not checked
// against one.
func (m *Manifest) itTagLookup(fs.FS) func(driver, tag string) (wirebind.ITTag, bool) { return nil }

// itWritesLookup: nor a to: member's write.
func (m *Manifest) itWritesLookup(fs.FS) func(driver string) (map[string]wirebind.ITWrite, bool) {
	return nil
}

// itCompanion: the playground has no manifest naming the polling source, so
// the instance has no companion of its own there.
func itCompanion(wirebind.Conn) string { return "" }

// itScalarWarnings: no IT-hardware driver runs in the browser.
func itScalarWarnings(*Manifest) []string { return nil }
