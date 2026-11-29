package eip

import nio "github.com/joyautomation/nautilus/io"

// ForgetOutputs is the driver's io.OutputsForgetter (#710 (b2), the
// takeover hold): it forgets what it wrote and what it has queued, so no
// command from an earlier leadership goes out while the hold holds.
func (d *Driver) ForgetOutputs() { d.forgetWritten() }

var _ nio.OutputsForgetter = (*Driver)(nil)

// ForgetOutput is the driver's io.OutputForgetter: what was last written
// to one output is forgotten, so the next value handed over is sent even
// if it repeats it. The runtime calls it for a struct wiring both:
// member's new command (#1458 slice 12), which the controller may have
// moved off since.
func (d *Driver) ForgetOutput(name string) {
	d.wmu.Lock()
	delete(d.written, name)
	d.wmu.Unlock()
}
