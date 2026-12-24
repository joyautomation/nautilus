//go:build js

package runtime

import "time"

// The playground's wasm never runs a pair, so no image is asked for and no
// frame is copied for one (imagekeep.go is the controller's).

func (p *Program) imageScanBegins() time.Time { return time.Time{} }

func (p *Program) imageScanEnds(*Tags, time.Time) {}

func (p *Program) dropCopies() {}

func (p *Program) frameChangedLocked() {}

func (p *Program) keptStands() bool { return false }

func (p *Program) midScan() (running, current bool) { return false, false }

func (r *Runtime) copyRetainedLocked(*Image) {}
