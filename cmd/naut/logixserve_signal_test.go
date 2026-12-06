package main

import (
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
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
