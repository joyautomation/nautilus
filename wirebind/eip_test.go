//go:build !js

package wirebind

import (
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// The EtherNet/IP bindings of struct wiring (#1458 slice 12): a fill reads
// the tag whole, a both: member it brings writes the tag's member path
// (write-only, the fill's read delivers it), a member outside a fill names
// its tag, and a both: with write: writes there and reads its read:.

func eipPeer() eip.Manifest {
	return eip.Manifest{Types: []eip.TypeDef{
		{Name: "Status_UDT", Fields: []eip.FieldDef{{Name: "Speed", Type: "REAL"}, {Name: "Mode", Type: "DINT"}}},
		{Name: "Motor:UDT", Fields: []eip.FieldDef{
			{Name: "Run", Type: "BOOL"},
			{Name: "retain_", Device: "retain", Type: "REAL"},
			{Name: "Status", Type: "Status_UDT"},
			{Name: "Lim", Type: "REAL", ArrayLen: 3},
		}},
	}}
}

func eipTypes() (motor, status *ir.Type) {
	status = &ir.Type{Kind: ir.TypeStruct, Struct: &ir.StructDef{Name: "Status_UDT", Fields: []ir.StructField{{Name: "Speed", Type: ir.RealT}, {Name: "Mode", Type: ir.IntNamed("DINT")}}}}
	lim := &ir.Type{Kind: ir.TypeArray, Elem: ir.RealT, ArrLen: 3}
	motor = &ir.Type{Kind: ir.TypeStruct, Struct: &ir.StructDef{Name: "Motor_UDT", Fields: []ir.StructField{
		{Name: "Run", Type: ir.BoolT}, {Name: "retain_", Type: ir.RealT}, {Name: "Status", Type: status}, {Name: "Lim", Type: lim},
	}}}
	return motor, status
}

func status2Motor() *ir.Type { m, _ := eipTypes(); return m }

func eipSet() *Set {
	motor, status := eipTypes()
	conn := Conn{Source: "plc", Driver: "line-plc", DriverType: "eip", Shared: true}
	m1 := &Instance{Name: "M1", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Base: "Motor_UDT", Count: 4, Keys: map[string]any{"tag": "Line1_M1"}},
		Members: []Member{
			{Path: "Run", Kind: wiring.From, Source: "plc", Type: ir.BoolT, InFill: true},
			{Path: "retain_", Kind: wiring.Both, Source: "plc", Type: ir.RealT, InFill: true},
			{Path: "Status", Kind: wiring.Both, Source: "plc", Type: status, InFill: true},
			{Path: "Lim", Kind: wiring.From, Source: "plc", Type: motor.Struct.Fields[3].Type, InFill: true},
			{Path: "Lim[1]", Kind: wiring.Both, Source: "plc", Type: ir.RealT, InFill: true},
		}}
	w2 := &Instance{Name: "W2", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Member: "Plc", Base: "Motor_UDT", Keys: map[string]any{"tag": "Line1_M2", "scan-class": "slow"}},
		Members: []Member{
			{Path: "Plc", Kind: wiring.From, Source: "plc", Type: motor, InFill: true},
			{Path: "Plc.Run", Kind: wiring.Both, Source: "plc", Type: ir.BoolT, InFill: true},
		}}
	d1 := &Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
		{Path: "Fb", Kind: wiring.From, Source: "plc", Type: ir.RealT, Addr: map[string]any{"tag": "Drive.Fb"}},
		{Path: "Go", Kind: wiring.To, Source: "plc", Type: ir.BoolT, Addr: map[string]any{"tag": "Drive.Go"}},
		{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Read: map[string]any{"": "Drive.SPFb"}, Write: map[string]any{"tag": "Drive.SP"}},
		{Path: "St", Kind: wiring.From, Source: "plc", Type: status, Addr: map[string]any{"tag": "Drive.St"}},
		{Path: "Ref", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Addr: map[string]any{"tag": "Drive.Ref"}, Read: map[string]any{"tag": "Drive.RefFb"}},
	}}
	w3 := &Instance{Name: "W3", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Member: "Plc", Base: "Motor_UDT", Keys: map[string]any{"tag": "Line1_M3"}},
		Members: []Member{{Path: "Plc", Kind: wiring.Both, Source: "plc", Type: status2Motor(), InFill: true}}}
	return &Set{Instances: []*Instance{m1, w2, d1, w3}}
}

func TestEIPBindings(t *testing.T) {
	got, probs := eipSet().EIPManifest(func(string) bool { return true }, eipPeer())
	if len(probs) > 0 {
		t.Fatalf("problems: %v", probs)
	}
	want := map[string]eip.TagBinding{
		"M1":                  {Name: "M1", Device: "Line1_M1", Type: "Motor:UDT"},
		"M1.retain_":          {Name: "M1.retain_", Device: "Line1_M1.retain", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"M1.Status.Speed":     {Name: "M1.Status.Speed", Device: "Line1_M1.Status.Speed", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"M1.Status.Mode":      {Name: "M1.Status.Mode", Device: "Line1_M1.Status.Mode", Type: "DINT", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"M1.Lim[1]":           {Name: "M1.Lim[1]", Device: "Line1_M1.Lim[1]", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W2.Plc":              {Name: "W2.Plc", Device: "Line1_M2", Type: "Motor:UDT", ScanClass: "slow"},
		"W2.Plc.Run":          {Name: "W2.Plc.Run", Device: "Line1_M2.Run", Type: "BOOL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"D1.Fb":               {Name: "D1.Fb", Device: "Drive.Fb", Type: "REAL"},
		"D1.Go":               {Name: "D1.Go", Device: "Drive.Go", Type: "BOOL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"D1.SP":               {Name: "D1.SP", Device: "Drive.SPFb", Type: "REAL", Writable: true, WriteDevice: "Drive.SP"},
		"D1.St":               {Name: "D1.St", Device: "Drive.St", Type: "Status_UDT"},
		"D1.Ref":              {Name: "D1.Ref", Device: "Drive.RefFb", Type: "REAL", Writable: true, WriteDevice: "Drive.Ref"},
		"W3.Plc":              {Name: "W3.Plc", Device: "Line1_M3", Type: "Motor:UDT"},
		"W3.Plc.Run":          {Name: "W3.Plc.Run", Device: "Line1_M3.Run", Type: "BOOL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W3.Plc.retain_":      {Name: "W3.Plc.retain_", Device: "Line1_M3.retain", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W3.Plc.Status.Speed": {Name: "W3.Plc.Status.Speed", Device: "Line1_M3.Status.Speed", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W3.Plc.Status.Mode":  {Name: "W3.Plc.Status.Mode", Device: "Line1_M3.Status.Mode", Type: "DINT", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W3.Plc.Lim[0]":       {Name: "W3.Plc.Lim[0]", Device: "Line1_M3.Lim[0]", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W3.Plc.Lim[1]":       {Name: "W3.Plc.Lim[1]", Device: "Line1_M3.Lim[1]", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
		"W3.Plc.Lim[2]":       {Name: "W3.Plc.Lim[2]", Device: "Line1_M3.Lim[2]", Type: "REAL", Writable: true, ScanClass: eip.NoPoll, WriteOnly: true},
	}
	if len(got) != len(want) {
		t.Errorf("%d bindings, want %d: %+v", len(got), len(want), got)
	}
	for _, b := range got {
		if w, ok := want[b.Name]; !ok || b != w {
			t.Errorf("binding %+v, want %+v", b, w)
		}
	}
	if _, err := eip.New("127.0.0.1", eip.Manifest{Types: eipPeer().Types, Tags: got}, eip.WithScanClass("slow", time.Second)); err != nil {
		t.Errorf("the driver refuses the bindings: %v", err)
	}
}

func TestEIPBindingRefusals(t *testing.T) {
	_, status := eipTypes()
	conn := Conn{Source: "plc", Driver: "line-plc", DriverType: "eip", Shared: true}
	for name, c := range map[string]struct {
		in   *Instance
		have eip.Manifest
		want string
	}{
		"fill type not imported": {&Instance{Name: "M1", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Base: "Pump_UDT", Keys: map[string]any{"tag": "T"}}}, eipPeer(), "Pump_UDT, is no UDT of the driver's manifest"},
		"fill without tag":       {&Instance{Name: "M1", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Base: "Motor_UDT", Keys: map[string]any{}}}, eipPeer(), "give its controller tag"},
		"fill key":               {&Instance{Name: "M1", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Base: "Motor_UDT", Keys: map[string]any{"tag": "T", "node": "x"}}}, eipPeer(), "takes tag and scan-class, not node"},
		"whole array both": {&Instance{Name: "M1", Conns: []Conn{conn}, Fill: &Fill{Source: "plc", Base: "Motor_UDT", Keys: map[string]any{"tag": "T"}}, Members: []Member{
			{Path: "Lim", Kind: wiring.Both, Source: "plc", Type: &ir.Type{Kind: ir.TypeArray, Elem: ir.RealT, ArrLen: 3}, InFill: true}}}, eipPeer(), ""},
		"struct to:": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "St", Kind: wiring.To, Source: "plc", Type: status, Addr: map[string]any{"tag": "X"}}}}, eipPeer(), "written one elementary value at a time"},
		"no tag": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "Fb", Kind: wiring.From, Source: "plc", Type: ir.RealT}}}, eipPeer(), "give its controller tag"},
		"read key": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Addr: map[string]any{"tag": "A"}, Write: map[string]any{"address": 4}}}}, eipPeer(), "write: on EtherNet/IP gives the controller tag"},
		"class none on a both:": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Addr: map[string]any{"tag": "A", "scan-class": "none"}}}}, eipPeer(), "scan-class: none never reads the tag"},
		"unknown key beside read and write": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Addr: map[string]any{"adress": 1}, Read: map[string]any{"": "A"}, Write: map[string]any{"": "B"}}}}, eipPeer(), "not adress"},
		"read: alone with no tag": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Read: map[string]any{"": "A"}}}}, eipPeer(), "give its controller tag"},
		"a struct and its member both written": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Addr: map[string]any{"tag": "M1Tag.SpeedSP"}}}},
			eip.Manifest{Types: eipPeer().Types, Tags: []eip.TagBinding{{Name: "M1Tag", Device: "M1Tag", Type: "Status_UDT", Writable: true}}}, "M1Tag and D1.SP both write the controller tag M1Tag.SpeedSP"},
		"second writer": {&Instance{Name: "D1", Conns: []Conn{conn}, Members: []Member{
			{Path: "SP", Kind: wiring.Both, Source: "plc", Type: ir.RealT, Addr: map[string]any{"tag": "Drive.SP"}}}},
			eip.Manifest{Types: eipPeer().Types, Tags: []eip.TagBinding{{Name: "DriveSP", Device: "Drive.SP", Type: "REAL", Writable: true}}}, "DriveSP and D1.SP both write the controller tag Drive.SP"},
	} {
		t.Run(name, func(t *testing.T) {
			_, probs := (&Set{Instances: []*Instance{c.in}}).EIPManifest(func(string) bool { return true }, c.have)
			got := wiring.Err(probs)
			if c.want == "" {
				// A whole array both: is split into its elements.
				if got != nil {
					t.Errorf("refused: %v", got)
				}
				return
			}
			if got == nil || !strings.Contains(got.Error(), c.want) {
				t.Errorf("got %v, want %q", got, c.want)
			}
		})
	}
}
