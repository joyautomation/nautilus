package logixd

// Is the device FactoryTalk Linx saved at an address still the one that
// answers there?
//
// FT Linx's configuration is a saved topology. Swap the controller, or run a
// different emulator on the same address, and the old row stays, old chassis
// and old controller name included, until someone browses again in the FT
// Linx GUI. The agent asks the address with one EtherNet/IP ListIdentity
// (POST /v1/list-identity; tools/logixd/Identity.cs decides what it may ask)
// and returns the raw reply; this file reads it.
//
// ListIdentity reaches the FIRST HOP only: the device at the IP address in
// the path. For `AB_ETH-1\10.0.0.5\Backplane\2` an answer proves what sits at
// 10.0.0.5, never what sits in slot 2, and it carries no project name. So the
// controller name a row shows is always the one FT Linx saved. The
// controller in slot 2 is asked through the bridge with RouteIdentity
// (#1762), which the deploy uses to bind the change counters.

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Identity is what a device says about itself in a ListIdentity reply, or
// what FT Linx saved about it (then Revision and State may be empty).
type Identity struct {
	Vendor      uint16 `json:"vendor"`
	DeviceType  uint16 `json:"deviceType"`
	ProductCode uint16 `json:"productCode"`
	Revision    string `json:"revision,omitempty"`
	Serial      uint32 `json:"serial"`
	ProductName string `json:"productName,omitempty"`
}

// DeviceTypeController is the CIP device type of a programmable logic
// controller (Vol 1, Table 6-7.1).
const DeviceTypeController = 14

// Same is whether two identities name the same physical device: vendor,
// product code and serial. Revision is left out on purpose (a firmware
// flash is the same controller), and so is the name.
func (a Identity) Same(b Identity) bool {
	return a.Vendor == b.Vendor && a.ProductCode == b.ProductCode && a.Serial == b.Serial
}

// SameModel is whether two identities name the same vendor and product,
// whatever the unit.
func (a Identity) SameModel(b Identity) bool {
	return a.Vendor == b.Vendor && a.ProductCode == b.ProductCode
}

func (a Identity) String() string {
	name := a.ProductName
	if name == "" {
		name = fmt.Sprintf("vendor %d product %d", a.Vendor, a.ProductCode)
	}
	return fmt.Sprintf("%s, serial %d", name, a.Serial)
}

// ParseListIdentity reads a whole ListIdentity reply: the 24-byte
// encapsulation header, the common packet format count, and the identity
// item (type 0x000C; Vol 2, 2-4.3).
func ParseListIdentity(reply []byte) (Identity, error) {
	le := binary.LittleEndian
	if len(reply) < 24 {
		return Identity{}, fmt.Errorf("ListIdentity reply is %d bytes, shorter than its header", len(reply))
	}
	if cmd := le.Uint16(reply[0:]); cmd != 0x0063 {
		return Identity{}, fmt.Errorf("reply is command %#04x, not ListIdentity", cmd)
	}
	if st := le.Uint32(reply[8:]); st != 0 {
		return Identity{}, fmt.Errorf("ListIdentity refused: encapsulation status %#x", st)
	}
	body := reply[24:]
	if n := int(le.Uint16(reply[2:])); n != len(body) {
		return Identity{}, fmt.Errorf("ListIdentity reply says %d bytes and carries %d", n, len(body))
	}
	if len(body) < 2 || le.Uint16(body) == 0 {
		return Identity{}, fmt.Errorf("ListIdentity reply has no items")
	}
	body = body[2:]
	if len(body) < 4 {
		return Identity{}, fmt.Errorf("ListIdentity item is truncated")
	}
	typ, n := le.Uint16(body[0:]), int(le.Uint16(body[2:]))
	if typ != 0x000C {
		return Identity{}, fmt.Errorf("ListIdentity item is type %#04x, not 0x000c", typ)
	}
	item := body[4:]
	if n > len(item) {
		return Identity{}, fmt.Errorf("ListIdentity item says %d bytes and carries %d", n, len(item))
	}
	item = item[:n]
	// protocol version (2), socket address (16), then the identity proper.
	const fixed = 2 + 16 + 2 + 2 + 2 + 2 + 2 + 4 + 1
	if len(item) < fixed {
		return Identity{}, fmt.Errorf("ListIdentity item is %d bytes, too short for an identity", len(item))
	}
	d := item[18:]
	id := Identity{
		Vendor:      le.Uint16(d[0:]),
		DeviceType:  le.Uint16(d[2:]),
		ProductCode: le.Uint16(d[4:]),
		Revision:    fmt.Sprintf("%d.%d", d[6], d[7]),
		Serial:      le.Uint32(d[10:]),
	}
	nameLen := int(d[14])
	if 15+nameLen > len(d) {
		return Identity{}, fmt.Errorf("ListIdentity product name runs past the item")
	}
	id.ProductName = string(d[15 : 15+nameLen])
	return id, nil
}

// parseSavedType reads FT Linx's `type="cip=1:14:288:38.11"`: vendor, device
// type, product code, revision. Anything else (a PC's "cip=77:…" is fine;
// "misc=EtherNet" is not a device) gives ok=false.
func parseSavedType(typ, serial string) (Identity, bool) {
	rest, ok := strings.CutPrefix(typ, "cip=")
	if !ok {
		return Identity{}, false
	}
	f := strings.Split(rest, ":")
	if len(f) < 3 {
		return Identity{}, false
	}
	var v [3]uint16
	for i := range v {
		n, err := strconv.ParseUint(f[i], 10, 16)
		if err != nil {
			return Identity{}, false
		}
		v[i] = uint16(n)
	}
	// FT Linx writes 0 (or nothing) where it saved no serial: Serial 0
	// then means "unknown", and Browse compares vendor and product only.
	sn, err := strconv.ParseUint(serial, 10, 32)
	if err != nil {
		sn = 0
	}
	id := Identity{Vendor: v[0], DeviceType: v[1], ProductCode: v[2], Serial: uint32(sn)}
	if len(f) > 3 {
		id.Revision = f[3]
	}
	return id, true
}

// Answer is the agent's report for one address.
type Answer struct {
	Address string
	// Identity is set when a ListIdentity reply came back and parsed.
	Identity *Identity
	// Why says why there is no Identity: no answer, a refused connection,
	// or a reply that was not a ListIdentity.
	Why string
}

// ListIdentity asks the agent to send one ListIdentity to address (a
// literal IPv4 address the agent may probe; it refuses any other with a
// "forbidden" error). No answer is not an error: Answer.Why says so.
//
// An agent older than the route answers 404: NoIdentityRoute(err) is true.
func (c *Client) ListIdentity(ctx context.Context, address string) (Answer, error) {
	var r struct {
		Address  string  `json:"address"`
		Answered bool    `json:"answered"`
		Reply    *string `json:"reply"`
		Why      *string `json:"why"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/v1/list-identity", map[string]string{"address": address}, &r); err != nil {
		return Answer{Address: address}, err
	}
	a := Answer{Address: address}
	if r.Why != nil {
		a.Why = *r.Why
	}
	if !r.Answered || r.Reply == nil {
		if a.Why == "" {
			a.Why = "no answer"
		}
		return a, nil
	}
	raw, err := base64.StdEncoding.DecodeString(*r.Reply)
	if err != nil {
		return a, fmt.Errorf("logixd: list-identity reply: %w", err)
	}
	id, err := ParseListIdentity(raw)
	if err != nil {
		a.Why = "a reply came back that is not an identity: " + err.Error()
		return a, nil
	}
	a.Identity = &id
	return a, nil
}

// NoIdentityRoute is whether err is an agent that predates
// POST /v1/list-identity (or POST /v1/route-identity). ASP.NET answers an unknown route with an empty
// 404, which the client reports as a bad reply with Status 404.
func NoIdentityRoute(err error) bool {
	var e *Error
	return asError(err, &e) && e.Kind == "bad_reply" && e.Status == http.StatusNotFound
}

// RouteIdentity asks the agent for the identity of the controller at the
// END of a routed comm path (`AB_ETH-1\10.0.0.5\Backplane\2`): one
// Unconnected Send through the first hop carrying Get_Attributes_All on
// the Identity object (POST /v1/route-identity, #1762;
// tools/logixd/Identity.cs decides which paths it may take). Unlike
// ListIdentity this is the controller's own answer, not the bridge's.
// No answer, a failed route or a CIP error is not an error: Answer.Why
// says so, and Answer.Address is the comm path.
//
// An agent older than the route answers 404: NoIdentityRoute(err) is true.
func (c *Client) RouteIdentity(ctx context.Context, commPath string) (Answer, error) {
	var r struct {
		Answered bool    `json:"answered"`
		Reply    *string `json:"reply"`
		Why      *string `json:"why"`
	}
	a := Answer{Address: commPath}
	if _, err := c.do(ctx, http.MethodPost, "/v1/route-identity", map[string]string{"commPath": commPath}, &r); err != nil {
		return a, err
	}
	if r.Why != nil {
		a.Why = *r.Why
	}
	if !r.Answered || r.Reply == nil {
		if a.Why == "" {
			a.Why = "no answer"
		}
		return a, nil
	}
	raw, err := base64.StdEncoding.DecodeString(*r.Reply)
	if err != nil {
		return a, fmt.Errorf("logixd: route-identity reply: %w", err)
	}
	id, err := ParseRouteIdentity(raw)
	if err != nil {
		a.Why = err.Error()
		return a, nil
	}
	a.Identity = &id
	return a, nil
}

// ParseRouteIdentity reads the SendRRData reply to route-identity's one
// request: the 24-byte encapsulation header, the common packet format,
// its unconnected data item (0x00B2), and in it the Get_Attributes_All
// reply of the Identity object (Vol 1, 5A-2.2: vendor, device type,
// product code, revision, status, serial, product name). A failed route
// comes back as the Unconnected Send's own reply (service 0xD2); a
// refused read as 0x81 with a nonzero status. Both are errors here.
func ParseRouteIdentity(reply []byte) (Identity, error) {
	le := binary.LittleEndian
	if len(reply) < 24 {
		return Identity{}, fmt.Errorf("route-identity reply is %d bytes, shorter than its header", len(reply))
	}
	if cmd := le.Uint16(reply[0:]); cmd != 0x006F {
		return Identity{}, fmt.Errorf("reply is command %#04x, not SendRRData", cmd)
	}
	if st := le.Uint32(reply[8:]); st != 0 {
		return Identity{}, fmt.Errorf("SendRRData refused: encapsulation status %#x", st)
	}
	body := reply[24:]
	if n := int(le.Uint16(reply[2:])); n != len(body) {
		return Identity{}, fmt.Errorf("SendRRData reply says %d bytes and carries %d", n, len(body))
	}
	// Interface handle (4), timeout (2), item count (2), then the items.
	if len(body) < 8 {
		return Identity{}, fmt.Errorf("SendRRData reply is truncated")
	}
	count := int(le.Uint16(body[6:]))
	items := body[8:]
	var mr []byte
	for i := 0; i < count; i++ {
		if len(items) < 4 {
			return Identity{}, fmt.Errorf("SendRRData item %d is truncated", i)
		}
		typ, n := le.Uint16(items[0:]), int(le.Uint16(items[2:]))
		if n > len(items)-4 {
			return Identity{}, fmt.Errorf("SendRRData item %d says %d bytes and carries %d", i, n, len(items)-4)
		}
		if typ == 0x00B2 {
			mr = items[4 : 4+n]
		}
		items = items[4+n:]
	}
	if mr == nil {
		return Identity{}, fmt.Errorf("SendRRData reply has no unconnected data item")
	}
	if len(mr) < 4 {
		return Identity{}, fmt.Errorf("the controller's reply is %d bytes, shorter than a CIP reply", len(mr))
	}
	service, status, ext := mr[0], mr[2], int(mr[3])*2
	if 4+ext > len(mr) {
		return Identity{}, fmt.Errorf("the controller's reply is truncated")
	}
	switch {
	case service == 0xD2:
		return Identity{}, fmt.Errorf("the route through the first hop failed: CIP status %#02x%s", status, extStatus(mr[4:4+ext]))
	case service != 0x81:
		return Identity{}, fmt.Errorf("the reply is to service %#02x, not Get_Attributes_All", service&0x7F)
	case status != 0:
		return Identity{}, fmt.Errorf("the device at the end of the path refused to give its identity: CIP status %#02x%s", status, extStatus(mr[4:4+ext]))
	}
	d := mr[4+ext:]
	const fixed = 2 + 2 + 2 + 2 + 2 + 4 + 1
	if len(d) < fixed {
		return Identity{}, fmt.Errorf("the identity is %d bytes, too short", len(d))
	}
	id := Identity{
		Vendor:      le.Uint16(d[0:]),
		DeviceType:  le.Uint16(d[2:]),
		ProductCode: le.Uint16(d[4:]),
		Revision:    fmt.Sprintf("%d.%d", d[6], d[7]),
		Serial:      le.Uint32(d[10:]),
	}
	nameLen := int(d[14])
	if 15+nameLen > len(d) {
		return Identity{}, fmt.Errorf("the identity's product name runs past the reply")
	}
	id.ProductName = string(d[15 : 15+nameLen])
	return id, nil
}

func extStatus(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	return fmt.Sprintf(" (extended %#04x)", binary.LittleEndian.Uint16(b))
}
