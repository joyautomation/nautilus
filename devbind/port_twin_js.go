//go:build js

package devbind

import nio "github.com/joyautomation/nautilus/io"

// A port's twin command tags (#1550) are a controller's master adapter and
// naut check's: the playground has neither, so none of it is in its wasm
// (port_twin_full.go).
type twinState struct{}

func (ps *ports) twinQualities(out map[string]nio.Quality) map[string]nio.Quality { return out }
func (ps *ports) twinPush(nio.Values, nio.Values)                                 {}
