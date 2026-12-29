// foreign_serial_test.go is foreign_test.go over a serial line: our RTU
// framing and CRC against pymodbus's, on the other end of a socat pty pair
// (our master against our own slave cannot catch a wrong CRC order). A pty
// has no baud rate, parity or bus direction, so none of those is tested.
//
// Gated on NAUTILUS_MODBUS_SIM_SERIAL=<our end of the pair> (the CI job).
package modbus

import (
	"context"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// Four units of the sim share one port: every seeded value decodes, each
// write function is taken and an exception reply is read as one.
func TestForeignSerialDriver(t *testing.T) {
	port := simAddr(t, "NAUTILUS_MODBUS_SIM_SERIAL")
	var m Manifest
	want := nio.Values{}
	for _, u := range simUnits {
		src := simSource("", u.unit, u.wordOrder, u.byteOrder)
		src.Host, src.Port, src.Serial, src.Timeout = "", 0, port, time.Second
		m.Sources = append(m.Sources, src)
		tags, w := simReadMap(src.ID)
		m.Tags = append(m.Tags, tags...)
		for k, v := range w {
			want[k] = v
		}
		want[src.OnlineTagName()] = true
		want[src.OutagesTagName()] = int64(0)
	}
	// FC6, FC16, FC5 and FC15, and one address the sim does not have.
	m.Tags = append(m.Tags,
		TagBinding{Name: "W_U16", Source: "U1", Table: TableHolding, Address: 201, Format: "uint16", Writable: true},
		TagBinding{Name: "W_F32", Source: "U2", Table: TableHolding, Address: 206, Format: "float32", Writable: true},
		TagBinding{Name: "W_C0", Source: "U3", Table: TableCoil, Address: 100, Writable: true},
		TagBinding{Name: "W_C4", Source: "U4", Table: TableCoil, Address: 104, Writable: true},
		TagBinding{Name: "W_C5", Source: "U4", Table: TableCoil, Address: 105, Writable: true},
		TagBinding{Name: "ABSENT_REG", Source: "U1", Table: TableHolding, Address: 1000, Format: "uint16"},
	)
	d, err := New(m, WithScanRate(100*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)

	waitWithin(t, 20*time.Second, "every seeded value from all four units", func() bool {
		v, _ := d.ReadInputs()
		for name, w := range want {
			if v[name] != w {
				return false
			}
		}
		return d.Quality()["ABSENT_REG"] == nio.Bad
	})

	// The first snapshot is a baseline, never sent. The values differ from
	// run to run, so a sim left from an earlier one cannot satisfy this.
	n := uint16(time.Now().UnixNano()%60000) + 1
	written := nio.Values{"W_U16": int64(n), "W_F32": float64(n) / 4, "W_C0": n%2 == 0, "W_C4": n%2 != 0, "W_C5": n%2 == 0}
	base := nio.Values{"W_U16": int64(0), "W_F32": float64(0), "W_C0": n%2 != 0, "W_C4": n%2 == 0, "W_C5": n%2 != 0}
	if err := d.WriteOutputs(base); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteOutputs(written); err != nil {
		t.Fatal(err)
	}
	waitWithin(t, 20*time.Second, "the writes read back", func() bool {
		v, _ := d.ReadInputs()
		for name, w := range written {
			if v[name] != w {
				return false
			}
		}
		return true
	})
}

// What `naut modbus browse --serial` uses.
func TestForeignSerialClient(t *testing.T) {
	port := simAddr(t, "NAUTILUS_MODBUS_SIM_SERIAL")
	cl, err := DialSerial(context.Background(), Source{ID: "sim", Serial: port, UnitID: 1}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	regs, err := cl.ReadRegisters(context.Background(), 1, TableHolding, 0, 2)
	if err != nil || regs[0] != 0xFB2E || regs[1] != 0xD431 {
		t.Fatalf("holding 0..1 = %04X, %v; want FB2E D431", regs, err)
	}
}
