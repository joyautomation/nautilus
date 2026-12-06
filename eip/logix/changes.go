package logix

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/joyautomation/nautilus/eip/cip"
)

// ChangeSignature reads the controller's change counters: class 0xAC
// instance 1, attributes 1, 2, 3, 4 and 10, by GetAttributeList, as hex.
// Measured on Echo (v38, 2026-12-06): stable while tag values move, a
// download changes attributes 3 and 4, an online edit attribute 1. A
// deploy compares two reads to know that nothing edited or downloaded
// to the controller in between.
func (c *Controller) ChangeSignature(ctx context.Context) (string, error) {
	resp, err := c.sendConnected(ctx, cip.ServiceGetAttributeList, cip.BuildPath(0xAC, 1, 0),
		[]byte{5, 0, 1, 0, 2, 0, 3, 0, 4, 0, 10, 0})
	if err != nil {
		return "", err
	}
	if resp.GeneralStatus != 0 {
		return "", fmt.Errorf("logix: change counters: CIP status 0x%02x", resp.GeneralStatus)
	}
	if len(resp.Data) < 2 {
		return "", fmt.Errorf("logix: change counters: a %d-byte answer", len(resp.Data))
	}
	return hex.EncodeToString(resp.Data), nil
}
