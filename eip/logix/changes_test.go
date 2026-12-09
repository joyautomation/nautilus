package logix

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
)

// Replies captured on Echo (v38, 2026-12-06): before, after a download,
// after an online edit.
var changeReplies = []string{
	"050001000000000002000000010003000000d482fc5604000000d43de0430a000000ea3be043",
	"0500010000000200020000000100030000009a1f675704000000a65366570a000000ea3be043",
	"050001000000000002000000010003000000abe67b5704000000d43de0430a000000ea3be043",
}

func TestParseChangeSignatureTakesEchosReplies(t *testing.T) {
	for _, r := range changeReplies {
		b, _ := hex.DecodeString(r)
		got, err := parseChangeSignature(b)
		if err != nil || got != r {
			t.Errorf("%s: got %q, %v", r, got, err)
		}
	}
}

// An attribute the controller does not support answers a status and no
// value: the read fails, never a constant signature that hides a change.
func TestParseChangeSignatureRefusesAnUnsupportedAttribute(t *testing.T) {
	cases := map[string]string{
		// attribute 1 answers status 0x14 (attribute not supported), no value
		"unsupported": "05000100140002000000010003000000d482fc5604000000d43de0430a000000ea3be043",
		"count":       "040001000000000002000000010003000000d482fc5604000000d43de0430a000000ea3be043",
		"order":       "050002000000000001000000010003000000d482fc5604000000d43de0430a000000ea3be043",
		"short":       "050001000000000002000000010003000000d482fc5604000000d43de0430a000000ea3b",
		"trailing":    "050001000000000002000000010003000000d482fc5604000000d43de0430a000000ea3be04300",
		"empty":       "05",
	}
	for name, r := range cases {
		b, _ := hex.DecodeString(r)
		if got, err := parseChangeSignature(b); err == nil {
			t.Errorf("%s: read as %q, want a refusal", name, got)
		} else if name == "unsupported" && !strings.Contains(err.Error(), "not supported") {
			t.Errorf("unsupported: %v", err)
		}
	}
}

// The vendor and serial the change signal binds on (#1762) are the
// Identity object's, read over the connection: the emulator answers
// Allen-Bradley (1) and its own serial.
func TestIdentityVendorAndSerialOverTheConnection(t *testing.T) {
	addr, _ := startEmulator(t, testSpec())
	c := dialTest(t, addr)
	ctx := context.Background()
	v, err := c.IdentityVendor(ctx)
	if err != nil || v != 1 {
		t.Errorf("vendor = %d, %v; want 1", v, err)
	}
	s, err := c.IdentitySerial(ctx)
	if err != nil || s != 0x1337C0DE {
		t.Errorf("serial = %#x, %v; want 0x1337c0de", s, err)
	}
}
