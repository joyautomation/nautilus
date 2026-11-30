package devbind

import (
	"testing"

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
