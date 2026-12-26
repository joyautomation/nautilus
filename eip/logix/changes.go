package logix

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/joyautomation/nautilus/eip/cip"
)

// changeAttrs are the change counters ChangeSignature reads (class 0xAC
// instance 1), each with the size of its value in the reply: UINT, UINT,
// UDINT, UDINT, UDINT, as Echo answers them (v38, 2026-12-06).
var changeAttrs = []struct {
	id   uint16
	size int
}{{1, 2}, {2, 2}, {3, 4}, {4, 4}, {10, 4}}

// ErrNoCounters is an answer without the change counters asked for: this
// controller does not have them, or not as Echo does.
var ErrNoCounters = errors.New("this controller does not give its change counters")

// ChangeSignature reads the controller's change counters: class 0xAC
// instance 1, attributes 1, 2, 3, 4 and 10, by GetAttributeList, as hex.
// Measured on Echo (v38, 2026-12-06): stable while tag values move, a
// download changes attributes 3 and 4, an online edit attribute 1. A
// deploy compares two reads to know that nothing edited or downloaded
// to the controller in between.
//
// Every attribute must answer: one the controller does not support (a
// non-zero status in the reply) makes the whole read fail, never a
// constant that would hide a change. That error is ErrNoCounters; a
// request refused as a whole is a *CIPError.
func (c *Controller) ChangeSignature(ctx context.Context) (string, error) {
	req := []byte{byte(len(changeAttrs)), 0}
	for _, a := range changeAttrs {
		req = binary.LittleEndian.AppendUint16(req, a.id)
	}
	resp, err := c.sendConnected(ctx, cip.ServiceGetAttributeList, cip.BuildPath(0xAC, 1, 0), req)
	if err != nil {
		return "", err
	}
	if resp.GeneralStatus != 0 {
		return "", statusError("read", "change counters", resp)
	}
	sig, err := parseChangeSignature(resp.Data)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoCounters, err)
	}
	return sig, nil
}

// parseChangeSignature checks a GetAttributeList reply for the change
// counters: [u16 count] then, per attribute, [u16 id][u16 status][value].
func parseChangeSignature(b []byte) (string, error) {
	if len(b) < 2 {
		return "", fmt.Errorf("logix: change counters: a %d-byte answer", len(b))
	}
	if n := int(binary.LittleEndian.Uint16(b)); n != len(changeAttrs) {
		return "", fmt.Errorf("logix: change counters: %d attribute(s) answered, %d asked", n, len(changeAttrs))
	}
	at := 2
	for _, a := range changeAttrs {
		if len(b) < at+4 {
			return "", fmt.Errorf("logix: change counters: the answer ends before attribute %d", a.id)
		}
		id, st := binary.LittleEndian.Uint16(b[at:]), binary.LittleEndian.Uint16(b[at+2:])
		if id != a.id {
			return "", fmt.Errorf("logix: change counters: attribute %d answered where %d was asked", id, a.id)
		}
		if st != 0 {
			return "", fmt.Errorf("logix: change counters: attribute %d: status 0x%02x (not supported by this controller)", a.id, st)
		}
		at += 4 + a.size
		if len(b) < at {
			return "", fmt.Errorf("logix: change counters: attribute %d's value is cut short", a.id)
		}
	}
	if at != len(b) {
		return "", fmt.Errorf("logix: change counters: %d byte(s) past the last attribute", len(b)-at)
	}
	return hex.EncodeToString(b), nil
}

// IdentitySerial reads the serial number of the device the connection
// reaches (the Identity object, class 1 instance 1 attribute 6), over
// the same connected route as ChangeSignature: the controller in the
// slot, not the Ethernet module ListIdentity answers for.
func (c *Controller) IdentitySerial(ctx context.Context) (uint32, error) {
	b, err := c.identityAttr(ctx, 6, 4, "serial")
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

// IdentityVendor reads the vendor ID of the same device (attribute 1):
// a serial number is unique within one vendor only (#1762).
func (c *Controller) IdentityVendor(ctx context.Context) (uint16, error) {
	b, err := c.identityAttr(ctx, 1, 2, "vendor")
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(b), nil
}

// identityAttr reads one Identity attribute of a fixed size.
func (c *Controller) identityAttr(ctx context.Context, attr uint16, size int, what string) ([]byte, error) {
	resp, err := c.sendConnected(ctx, cip.ServiceGetAttributeSingle, cip.BuildPath(uint32(cip.ClassIdentity), 1, attr), nil)
	if err != nil {
		return nil, err
	}
	if resp.GeneralStatus != 0 {
		return nil, fmt.Errorf("logix: identity %s: CIP status 0x%02x", what, resp.GeneralStatus)
	}
	if len(resp.Data) != size {
		return nil, fmt.Errorf("logix: identity %s: a %d-byte answer", what, len(resp.Data))
	}
	return resp.Data, nil
}
