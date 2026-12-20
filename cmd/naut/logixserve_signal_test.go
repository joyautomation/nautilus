package main

import (
	"context"
	"errors"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// A plan's or a download's change signal is the manifest's as it is now,
// not the one the server started with: target.logix.host set or taken
// away while serve runs is what the next plan and download read.
func TestServeDownloadOptionsReadTheChangeSignalFromTheManifestNow(t *testing.T) {
	base := deploy.Options{Mode: deploy.Online}
	withHost := &logixProject{host: "192.0.2.1", target: deploy.Target{CommPath: `EmulateEthernet\192.0.2.1`}}
	without := &logixProject{target: deploy.Target{CommPath: `EmulateEthernet\192.0.2.1`}}
	do := facade.DownloadOptions{ProgramMode: true, Confirm: "Plant", Plan: "tok"}
	for _, mode := range []deploy.Mode{deploy.BuildOnly, deploy.Download} {
		if o := downloadOptions(base, withHost, mode, do); o.ChangeSignal == nil || o.Mode != mode || !o.ProgramMode {
			t.Errorf("%v with a host: signal %v, mode %v", mode, o.ChangeSignal != nil, o.Mode)
		}
		b := base
		b.ChangeSignal = logixChangeSignal(withHost)
		if o := downloadOptions(b, without, mode, do); o.ChangeSignal != nil {
			t.Errorf("%v: the host is gone from the manifest, and the signal is still read", mode)
		}
	}
	if o := downloadOptions(base, withHost, deploy.Download, do); o.Confirm != "Plant" || o.Plan != "tok" {
		t.Errorf("download: confirm %q plan %q", o.Confirm, o.Plan)
	}
	if o := downloadOptions(base, withHost, deploy.BuildOnly, do); o.Confirm != "" || o.Plan != "" {
		t.Errorf("plan: confirm %q plan %q, want none", o.Confirm, o.Plan)
	}
}

// The online session reads the change counters at the manifest's
// target.logix.host (#1757), follows a host set, moved or taken away
// while serve runs, and is opened again when it does.
func TestServeSessionFollowsTheChangeSignal(t *testing.T) {
	cp := deploy.Target{CommPath: `EmulateEthernet\192.0.2.1`}
	withHost := &logixProject{dir: "./plant", host: "192.0.2.1", target: cp}
	o, at := sessionOptions(logixd.New("http://192.0.2.9:8188", ""), withHost, nil), signalHost(withHost)
	// A download from the editor keeps the command that puts the controller
	// back in Run, through the logixd this serve uses.
	if d := downloadOptions(o, withHost, deploy.Download, facade.DownloadOptions{}); d.RunCommand != "naut logix mode --yes --agent http://192.0.2.9:8188 run ./plant" {
		t.Errorf("the command that puts it back in Run: %q", d.RunCommand)
	}
	if o.ChangeSignal == nil || o.Mode != deploy.Online {
		t.Fatalf("session options with a host: signal %v, mode %v", o.ChangeSignal != nil, o.Mode)
	}
	same := &logixProject{host: "192.0.2.1", target: cp}
	if followManifest(&o, &at, same) || o.ChangeSignal == nil {
		t.Errorf("the same manifest reopened the session or lost the signal")
	}
	moved := &logixProject{host: "192.0.2.1", slot: 2, target: cp}
	if !followManifest(&o, &at, moved) || o.ChangeSignal == nil {
		t.Errorf("a moved slot did not reopen the session")
	}
	gone := &logixProject{target: cp}
	if !followManifest(&o, &at, gone) || o.ChangeSignal != nil {
		t.Errorf("the host is gone from the manifest: reopen %v, signal still read %v", false, o.ChangeSignal != nil)
	}
	if !followManifest(&o, &at, withHost) || o.ChangeSignal == nil {
		t.Errorf("a host set again is not read")
	}
	retarget := &logixProject{host: "192.0.2.1", target: deploy.Target{CommPath: `EmulateEthernet\192.0.2.1`, Program: "P"}}
	if !followManifest(&o, &at, retarget) || o.Target.Program != "P" {
		t.Errorf("a changed target did not reopen the session")
	}
}

type fakeChangeReader struct {
	vendor uint16
	serial uint32
	err    error
}

func (f fakeChangeReader) IdentityVendor(context.Context) (uint16, error) { return f.vendor, f.err }
func (f fakeChangeReader) IdentitySerial(context.Context) (uint32, error) { return f.serial, nil }
func (f fakeChangeReader) ChangeSignature(context.Context) (string, error) {
	return "0500", nil
}

// The signal carries the vendor as well as the serial: the deploy binds
// the counters on both (#1762), so a signal without its vendor would
// leave every plan NOT CHECKED.
func TestChangeSignalCarriesVendorAndSerial(t *testing.T) {
	got, err := readChangeSignal(context.Background(), fakeChangeReader{vendor: 1, serial: 0xC0FFEE})
	if want := (deploy.Signal{Vendor: 1, Serial: 0xC0FFEE, Counters: "0500"}); err != nil || got != want {
		t.Errorf("signal = %+v, %v; want %+v", got, err, want)
	}
	if _, err := readChangeSignal(context.Background(), fakeChangeReader{err: errors.New("no answer")}); err == nil {
		t.Error("a vendor that cannot be read gave a signal")
	}
}
