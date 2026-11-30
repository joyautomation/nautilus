//go:build !js

package project

import (
	"io/fs"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/stproject"
	"gopkg.in/yaml.v3"
)

// The device types stproject composes for a file's prelude (naut check, the
// language server) are the manifest's own (devbind), IO-Link port types
// included: stproject alone reads only the profiles. On a controller only:
// the playground keeps stproject's own (profiles) types, out of its wasm.
func init() { stproject.DeviceTypes = deviceTypesOf }

// deviceTypesOf composes the devices: types of nautilus.yaml in fsys, read
// leniently (the rows and the device-commands: key only, as stproject reads
// them): it must not load the manifest, whose own load composes the
// prelude.
func deviceTypesOf(fsys fs.FS) (string, bool) {
	raw, err := fs.ReadFile(fsys, ManifestName)
	if err != nil {
		return "", false
	}
	var m struct {
		DeviceCommands string           `yaml:"device-commands"`
		Devices        []devbind.Device `yaml:"devices"`
	}
	if err := yaml.Unmarshal(raw, &m); err != nil || len(m.Devices) == 0 {
		return "", false
	}
	set, err := devbind.Resolve(fsys, m.Devices)
	if err != nil {
		return "", false
	}
	if m.DeviceCommands == devbind.CommandsMembers {
		if err := set.UseMembers(); err != nil {
			return "", false
		}
	}
	src, err := set.TypesST()
	if err != nil {
		return "", false
	}
	return src, true
}
