package devbind

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// #1545: the valid flag goes true only over an image the master shows. An
// image write the master refused (sent in one request with the flag, in any
// order) keeps the flag false, and after a few reads the port's quality
// says so; once the master shows the image, the flag follows and the
// quality is Good again.
func TestPortFlagWaitsForTheMasterToShowItsImage(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	read := func(pdo any) {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		if pdo != nil {
			v["M.Port1_PdoBytes"] = pdo
		}
		ps.take(v)
	}
	push := func() nio.Values {
		t.Helper()
		if err := ps.write(drv, same); err != nil {
			t.Fatal(err)
		}
		return drv.got[len(drv.got)-1]
	}
	quality := func() nio.Quality { return ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"] }

	read("00") // the first check is Ok: armed; the master holds 00
	push()     // the driver's baseline
	for i := 0; i < 6; i++ {
		got := push() // the image (8b) goes, and the flag beside it
		if got["M_Port1_PdoBytes"] != "8b" {
			t.Fatalf("push %d: pdo %v", i, got["M_Port1_PdoBytes"])
		}
		if got["M_Port1_PdoValid"] != false {
			t.Fatalf("push %d: the flag went true over the master's old image (it shows 00)", i)
		}
		read("00") // the master refused the image: it still shows 00
	}
	if q := quality(); q == nio.Good {
		t.Errorf("an image the master never showed: the port's quality %v, want not Good", q)
	}
	read("8B") // it shows the image now (any case)
	if got := push(); got["M_Port1_PdoValid"] != true {
		t.Errorf("the master shows the image: the flag %v, want true", got["M_Port1_PdoValid"])
	}
	if q, said := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; said && q != nio.Good {
		t.Errorf("confirmed: quality %v", q)
	}
	// The program changes a value while the flag is up, and the master
	// refuses the new image (it keeps showing 8b): the quality says so.
	changed := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(2), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	for i := 0; i < 4; i++ {
		_ = ps.write(drv, changed)
		read("8b")
	}
	if q := quality(); q == nio.Good {
		t.Errorf("a changed image the master never showed: quality %v, want not Good", q)
	}
}

// A slow master, or one whose session is down (no read of its pd-out at all):
// the flag never goes true before the image is shown, however many pushes;
// a new image while the flag is down needs its own confirmation, and an old
// read showing the previous image is not it.
func TestPortFlagNeverPrecedesItsImage(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	vals := func(mode int64, rearm bool) nio.Values {
		return nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": mode, "LEVEL1_Lock": false, "LEVEL1__Rearm": rearm}
	}
	push := func(v nio.Values) nio.Values {
		t.Helper()
		_ = ps.write(drv, v)
		return drv.got[len(drv.got)-1]
	}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true)) // no pd-out read: the session is down
	push(vals(2, false))
	for i := 0; i < 5; i++ {
		if got := push(vals(2, false)); got["M_Port1_PdoValid"] != false {
			t.Fatalf("push %d with no read of the master's pd-out: the flag %v", i, got["M_Port1_PdoValid"])
		}
	}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M.Port1_PdoBytes"] = "04"
	ps.take(v)
	if got := push(vals(2, false)); got["M_Port1_PdoValid"] != true {
		t.Fatalf("shown: the flag %v", got["M_Port1_PdoValid"])
	}
	// A swap takes the flag down at once; re-armed with new values (Mode 3,
	// 06), the master still showing the old 04 confirms nothing.
	ps.take(masterVals(levelVendor, levelDevice+100, levelImage, true))
	if got := push(vals(3, false)); got["M_Port1_PdoValid"] != false {
		t.Fatalf("a wrong device: the flag %v", got["M_Port1_PdoValid"])
	}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	push(vals(3, false))
	if got := push(vals(3, true)); got["M_Port1_PdoBytes"] != "06" {
		t.Fatalf("re-armed: pdo %v, want 06", got["M_Port1_PdoBytes"])
	}
	ps.take(v) // still 04
	if got := push(vals(3, true)); got["M_Port1_PdoValid"] != false {
		t.Errorf("the master shows the previous image (04), not 06: the flag %v", got["M_Port1_PdoValid"])
	}
	// Re-armed with the same image it had before a break: the master cleared
	// its pd-out during the break (00), so the old confirmation is no
	// confirmation; the flag waits for a read showing 06 again.
	v["M.Port1_PdoBytes"] = "06"
	ps.take(v)
	if got := push(vals(3, false)); got["M_Port1_PdoValid"] != true {
		t.Fatalf("06 shown: the flag %v", got["M_Port1_PdoValid"])
	}
	ps.take(masterVals(levelVendor, levelDevice+100, levelImage, true)) // a break
	push(vals(3, false))
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	push(vals(3, false))
	push(vals(3, false))
	if got := push(vals(3, true)); got["M_Port1_PdoBytes"] != "06" || got["M_Port1_PdoValid"] != false {
		t.Fatalf("re-armed with the same values: pdo %v flag %v, want 06 / false", got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"])
	}
	v["M.Port1_PdoBytes"] = "00" // what the master holds after the break
	ps.take(v)
	if got := push(vals(3, true)); got["M_Port1_PdoValid"] != false {
		t.Errorf("the same image as before the break, unshown since: the flag %v", got["M_Port1_PdoValid"])
	}
}

// Without a valid flag nothing can be held back, but an image the master
// never shows still makes the port's quality not Good.
func TestPortUnconfirmedImageWithoutAValidFlag(t *testing.T) {
	d := Device{Name: "M", Profile: "ifm-al1590", Endpoint: "h", Params: map[string]string{"location": "X"},
		Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
	s, err := Resolve(portFS(t, d.Profile), []Device{d})
	if err != nil {
		t.Fatal(err)
	}
	ps := portsOf(t, s)
	drv := &fakeDriver{}
	read := func(pdo string) {
		ps.take(nio.Values{"M.Port1_Pdin": "FE0DFFD1", "M.Port1_VendorID": int64(levelVendor), "M.Port1_DeviceID": int64(levelDevice), "M.Port1_Pdout": pdo})
	}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	read("00")
	for i := 0; i < 5; i++ {
		_ = ps.write(drv, same)
		read("00")
	}
	if q := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q == nio.Good {
		t.Errorf("an image the master never showed: quality %v, want not Good", q)
	}
	read("8B")
	if q, said := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; said && q != nio.Good {
		t.Errorf("shown: quality %v", q)
	}
}

// confirmRig is ports with the master's read count, forget and clock under
// the test's hand, as the OPC UA adapter gives them.
type confirmRig struct {
	ps      *ports
	drv     *fakeDriver
	reads   uint64 // the master's fresh answers for its pd-out point
	forgot  []string
	clock   time.Time
	showing any // what the master's pd-out read shows
	online  bool
}

func newConfirmRig(t *testing.T) *confirmRig {
	r := &confirmRig{drv: &fakeDriver{}, clock: time.Unix(1000, 0), showing: "00", online: true}
	r.ps = portsOf(t, pfMaster(t, nil))
	r.ps.reads = func(name string) uint64 {
		if name != "M.Port1_PdoBytes" {
			t.Errorf("read count asked for %s", name)
		}
		return r.reads
	}
	r.ps.forget = func(name string) { r.forgot = append(r.forgot, name) }
	r.ps.online = "M__Online"
	r.ps.now = func() time.Time { return r.clock }
	return r
}

// scan is one runtime scan: a read of the held snapshot (fresh when the
// master answered since), then a push.
func (r *confirmRig) scan(fresh bool, device int64, mode int64, rearm bool) nio.Values {
	if fresh {
		r.reads++
	}
	v := masterVals(levelVendor, device, levelImage, true)
	v["M.Port1_PdoBytes"], v["M__Online"] = r.showing, r.online
	r.ps.take(v)
	_ = r.ps.write(r.drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": mode, "LEVEL1_Lock": false, "LEVEL1__Rearm": rearm})
	r.clock = r.clock.Add(20 * time.Millisecond)
	return r.drv.got[len(r.drv.got)-1]
}

func (r *confirmRig) armed(t *testing.T) {
	t.Helper()
	r.scan(true, levelDevice, 2, false) // the baseline
	r.scan(false, levelDevice, 2, false)
	r.showing = "04"
	if got := r.scan(true, levelDevice, 2, false); got["M_Port1_PdoValid"] != true {
		t.Fatalf("the premise: armed and shown, the flag %v", got["M_Port1_PdoValid"])
	}
}

// Only a read taken after the image was handed confirms it: the held
// snapshot, shown every scan between the driver's polls, counts neither as
// a confirmation nor as a miss (no Stale in a healthy poll period).
func TestPortConfirmsOnlyFromAFreshRead(t *testing.T) {
	r := newConfirmRig(t)
	r.scan(true, levelDevice, 2, false) // baseline
	r.showing = "04"                    // a snapshot from before the write that happens to show it
	for i := 0; i < 10; i++ {
		if got := r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != false {
			t.Fatalf("scan %d: confirmed from a read taken before the image was handed", i)
		}
	}
	if q, said := r.ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; said && q != nio.Good {
		t.Errorf("held reads in a healthy poll period: quality %v", q)
	}
	r.scan(true, levelDevice, 2, false)
	if got := r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != true {
		t.Errorf("a fresh read shows it: the flag %v", got["M_Port1_PdoValid"])
	}
}

// The master's session going down unconfirms: the flag is handed false, and
// after the reconnect it waits for a fresh read showing the image, which is
// sent again (the driver forgot nothing of its own).
func TestPortReconnectUnconfirms(t *testing.T) {
	r := newConfirmRig(t)
	r.armed(t)
	r.online = false
	if got := r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != false {
		t.Fatalf("session down: the flag %v", got["M_Port1_PdoValid"])
	}
	r.online, r.showing = true, "00" // a master that restarted holding 00
	got := r.scan(false, levelDevice, 2, false)
	if got["M_Port1_PdoValid"] != false || got["M_Port1_PdoBytes"] != "04" {
		t.Fatalf("reconnected: pdo %v flag %v, want 04 / false", got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"])
	}
	if len(r.forgot) == 0 || r.forgot[0] != "M_Port1_PdoBytes" {
		t.Errorf("the image was not sent again after the reconnect: forgot %v", r.forgot)
	}
	if got = r.scan(true, levelDevice, 2, false); got["M_Port1_PdoValid"] != false {
		t.Errorf("the master shows 00: the flag %v", got["M_Port1_PdoValid"])
	}
	r.showing = "04"
	r.scan(true, levelDevice, 2, false)
	if got = r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != true {
		t.Errorf("shown again: the flag %v", got["M_Port1_PdoValid"])
	}
}

// An image that changes faster than the master is read still arms the port:
// a fresh read showing any image handed in the spell confirms.
func TestPortFastChangingImageStillArms(t *testing.T) {
	r := newConfirmRig(t)
	r.scan(true, levelDevice, 1, false)  // baseline
	r.scan(false, levelDevice, 1, false) // image 02 handed
	r.showing = "02"
	r.scan(false, levelDevice, 2, false) // 04 handed; the master still shows 02
	r.scan(true, levelDevice, 3, false)  // 06 handed; a fresh read shows 02, an image of the spell
	if got := r.scan(false, levelDevice, 3, false); got["M_Port1_PdoValid"] != true {
		t.Errorf("the master shows an image handed in the spell: the flag %v", got["M_Port1_PdoValid"])
	}
}

// A spell's bound is fresh reads or time, never reset by a new image: a
// program that changes its values every scan while the master refuses them
// still goes Stale, and the image is sent again; with no read at all, the
// time bound does it.
func TestPortStaleSpellOutlivesImageChanges(t *testing.T) {
	r := newConfirmRig(t)
	r.armed(t)
	r.forgot = nil
	for i, mode := range []int64{3, 4, 5, 6} { // the master keeps showing 04
		r.scan(true, levelDevice, mode, false)
		_ = i
	}
	if q := r.ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Stale {
		t.Errorf("changes refused for four fresh reads: quality %v, want Stale", q)
	}
	r.scan(false, levelDevice, 6, false)
	if len(r.forgot) == 0 {
		t.Error("a Stale spell does not send the image again")
	}

	n := newConfirmRig(t)
	n.armed(t)
	n.scan(false, levelDevice, 3, false) // a new image, and no read ever again
	n.clock = n.clock.Add(confirmWithin)
	n.scan(false, levelDevice, 3, false)
	if q := n.ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Stale {
		t.Errorf("no read for confirmWithin: quality %v, want Stale", q)
	}
}

// A break forgets the confirmation, and the re-armed image is sent again
// even when it is the one the driver last wrote (it dedups unchanged
// values): a master that cleared its pd-out during the break gets it.
func TestPortRearmSendsTheSameImageAgain(t *testing.T) {
	r := newConfirmRig(t)
	r.armed(t)
	r.scan(true, levelDevice+100, 2, false) // the break
	r.scan(true, levelDevice, 2, false)
	r.forgot = nil
	got := r.scan(false, levelDevice, 2, true) // the pulse: 04 again
	if got["M_Port1_PdoBytes"] != "04" || len(r.forgot) != 1 || r.forgot[0] != "M_Port1_PdoBytes" {
		t.Errorf("re-armed: pdo %v forgot %v, want 04 sent again", got["M_Port1_PdoBytes"], r.forgot)
	}
	if got["M_Port1_PdoValid"] != false {
		t.Errorf("re-armed, unconfirmed: the flag %v", got["M_Port1_PdoValid"])
	}
}

// A u32 carrier confirms as the bytes forms do.
func TestPortConfirmsAU32Carrier(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	o := ps.out[0]
	spec := *o.spec
	pdOut := *spec.PDOut
	pdOut.Form = "u32"
	spec.PDOut = &pdOut
	o.spec = &spec
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	_ = ps.write(drv, same)
	_ = ps.write(drv, same)
	if got := drv.got[len(drv.got)-1]["M_Port1_PdoBytes"]; got != uint32(0x8b) {
		t.Fatalf("the premise: a u32 carrier %v (%T)", got, got)
	}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M.Port1_PdoBytes"] = int64(0x8b)
	ps.take(v)
	_ = ps.write(drv, same)
	if got := drv.got[len(drv.got)-1]["M_Port1_PdoValid"]; got != true {
		t.Errorf("a u32 read showing the image: the flag %v", got)
	}
}

// An answer that lands between a scan's read and its push is not lost: only
// handing an image (or sending it again) moves what "fresh" is measured from.
func TestPortAnswerBetweenReadAndPushStillConfirms(t *testing.T) {
	r := newConfirmRig(t)
	r.scan(true, levelDevice, 2, false)  // baseline
	r.scan(false, levelDevice, 2, false) // 04 handed
	r.showing = "04"
	// The master answers after this scan's read, before its push (the same
	// image again: no hand-over).
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M.Port1_PdoBytes"], v["M__Online"] = r.showing, true
	r.ps.take(v)
	r.reads++
	_ = r.ps.write(r.drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(2), "LEVEL1_Lock": false, "LEVEL1__Rearm": false})
	r.scan(false, levelDevice, 2, false) // the next read: that answer is fresh
	if got := r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != true {
		t.Errorf("an answer between read and push was swallowed: the flag %v", got["M_Port1_PdoValid"])
	}
}

// A fresh read showing an older image of the spell lets the flag rise, but
// the spell stays open for the newest: refused, it goes Stale and is sent
// again, with the master holding the older one.
func TestPortOlderImageKeepsTheSpellOpen(t *testing.T) {
	r := newConfirmRig(t)
	r.scan(true, levelDevice, 2, false)  // baseline
	r.scan(false, levelDevice, 2, false) // 04 handed
	r.scan(false, levelDevice, 3, false) // 06 handed
	r.showing = "04"                     // the master took 04, refuses 06
	r.scan(true, levelDevice, 3, false)
	if got := r.scan(false, levelDevice, 3, false); got["M_Port1_PdoValid"] != true {
		t.Fatalf("an image of the spell shown: the flag %v", got["M_Port1_PdoValid"])
	}
	r.forgot = nil
	for i := 0; i < unconfirmedReads; i++ {
		r.scan(true, levelDevice, 3, false)
	}
	if q := r.ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Stale {
		t.Errorf("the newest image refused for %d answers: quality %v, want Stale", unconfirmedReads, q)
	}
	r.scan(false, levelDevice, 3, false)
	if len(r.forgot) == 0 {
		t.Error("the refused newest image is not sent again")
	}
}

// A new session unconfirms even when no scan saw the companion false (an
// outage shorter than a scan): the flag goes false until the image is shown
// in the new session.
func TestPortNewSessionUnconfirms(t *testing.T) {
	r := newConfirmRig(t)
	sessions := uint64(1)
	r.ps.session, r.ps.sessionAt = func() uint64 { return sessions }, 1
	r.armed(t)
	sessions++ // a reconnect between two scans
	if got := r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != false {
		t.Fatalf("a new session: the flag %v, want false", got["M_Port1_PdoValid"])
	}
	r.scan(true, levelDevice, 2, false)
	if got := r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != true {
		t.Errorf("shown in the new session: the flag %v", got["M_Port1_PdoValid"])
	}
}

// Every hold forgets the images at once, not at the next push (which a
// takeover hold or a program standing still may never make): a swapped
// device, then the right one back and the rearm pulse, never raise the flag
// over bytes the master shows that equal an image handed before the fault;
// only a fresh read after the rearm does.
func TestPortFaultForgetsTheImagesAtOnce(t *testing.T) {
	r := newConfirmRig(t)
	r.armed(t) // flag up over 04
	read := func(device int64, fresh bool) {
		if fresh {
			r.reads++
		}
		v := masterVals(levelVendor, device, levelImage, true)
		v["M.Port1_PdoBytes"], v["M__Online"] = r.showing, true
		r.ps.take(v)
	}
	read(levelDevice+100, true) // a swap, seen by reads alone: no push (a hold)
	if len(r.ps.out[0].images) != 0 {
		t.Fatalf("the fault kept the images %x", r.ps.out[0].images)
	}
	read(levelDevice, true)                    // the right device (or a new one) shows 04
	got := r.scan(false, levelDevice, 2, true) // the rearm pulse
	if got["M_Port1_PdoValid"] != false {
		t.Fatalf("re-armed: the flag %v over bytes from before the fault", got["M_Port1_PdoValid"])
	}
	r.scan(true, levelDevice, 2, false) // a fresh read after the rearm shows 04
	if got = r.scan(false, levelDevice, 2, false); got["M_Port1_PdoValid"] != true {
		t.Errorf("shown after the rearm: the flag %v", got["M_Port1_PdoValid"])
	}
}
