package logixd

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/eip/cip"
	"github.com/joyautomation/nautilus/eip/logixserver"
)

// rrReply wraps a CIP reply as SendRRData's reply: header, CPF with a
// null address item and the unconnected data item.
func rrReply(mr []byte) []byte {
	le := binary.LittleEndian
	body := make([]byte, 6, 16+len(mr))
	body = le.AppendUint16(body, 2)
	body = append(body, 0, 0, 0, 0, 0xB2, 0)
	body = le.AppendUint16(body, uint16(len(mr)))
	body = append(body, mr...)
	h := make([]byte, 24)
	le.PutUint16(h, 0x006F)
	le.PutUint16(h[2:], uint16(len(body)))
	return append(h, body...)
}

// attrsAll is a Get_Attributes_All reply of the Identity object.
func attrsAll(vendor, devType, product uint16, serial uint32, name string) []byte {
	le := binary.LittleEndian
	d := []byte{0x81, 0, 0, 0}
	d = le.AppendUint16(d, vendor)
	d = le.AppendUint16(d, devType)
	d = le.AppendUint16(d, product)
	d = append(d, 38, 11)
	d = le.AppendUint16(d, 0x3060)
	d = le.AppendUint32(d, serial)
	d = append(d, byte(len(name)))
	return append(d, name...)
}

func TestParseRouteIdentity(t *testing.T) {
	id, err := ParseRouteIdentity(rrReply(attrsAll(1, 14, 260, liveSerial, "Emulate 5380 Controller")))
	if err != nil {
		t.Fatal(err)
	}
	want := Identity{Vendor: 1, DeviceType: 14, ProductCode: 260, Revision: "38.11", Serial: liveSerial, ProductName: "Emulate 5380 Controller"}
	if id != want {
		t.Errorf("got %+v, want %+v", id, want)
	}
}

// The parser walks the items by their lengths and skips extended
// status by its size: an address item with content before the data item,
// and a reply carrying extended status words, read the same identity.
func TestParseRouteIdentityWalksItemsAndExtendedStatus(t *testing.T) {
	want := Identity{Vendor: 1, DeviceType: 14, ProductCode: 260, Revision: "38.11", Serial: liveSerial, ProductName: "Emulate 5380 Controller"}
	ok := attrsAll(1, 14, 260, liveSerial, "Emulate 5380 Controller")

	le := binary.LittleEndian
	body := make([]byte, 6)
	body = le.AppendUint16(body, 2)
	body = append(body, 0xA1, 0, 4, 0, 0xDE, 0xAD, 0xBE, 0xEF) // an address item with 4 bytes
	body = append(body, 0xB2, 0)
	body = le.AppendUint16(body, uint16(len(ok)))
	body = append(body, ok...)
	h := make([]byte, 24)
	le.PutUint16(h, 0x006F)
	le.PutUint16(h[2:], uint16(len(body)))
	withItem := append(h, body...)

	ext := append([]byte{0x81, 0, 0, 1, 0x34, 0x12}, ok[4:]...) // one extended status word

	for name, b := range map[string][]byte{"address item with content": withItem, "extended status": rrReply(ext)} {
		id, err := ParseRouteIdentity(b)
		if err != nil || id != want {
			t.Errorf("%s: got %+v, %v; want %+v", name, id, err, want)
		}
	}
}

// Cross-check against an independent encoder: the Get_Attributes_All
// reply nautilus's own Logix server gives for its Identity object.
func TestParseRouteIdentityReadsTheLogixServersReply(t *testing.T) {
	mr := logixserver.NewIdentityObject().HandleService(cip.ServiceGetAttributesAll, 1, 0, nil).Encode()
	id, err := ParseRouteIdentity(rrReply(mr))
	if err != nil {
		t.Fatal(err)
	}
	if id.Vendor != 1 || id.DeviceType != DeviceTypeController || id.Serial != 0x1337C0DE || id.ProductName == "" {
		t.Errorf("got %+v", id)
	}
}

// Everything that is not a clean identity is an error, never a guess:
// the deploy then leaves the change counters unused (#1762).
func TestParseRouteIdentityRefusesWhatIsNotOne(t *testing.T) {
	good := rrReply(attrsAll(1, 14, 260, liveSerial, "Emulate 5380 Controller"))
	mut := func(f func([]byte) []byte) []byte { return f(slices.Clone(good)) }
	for name, tc := range map[string]struct {
		b    []byte
		want string
	}{
		"short":   {good[:20], "shorter than its header"},
		"command": {mut(func(b []byte) []byte { b[0] = 0x65; return b }), "not SendRRData"},
		"status":  {mut(func(b []byte) []byte { b[8] = 1; return b }), "encapsulation status"},
		"length":  {good[:len(good)-1], "says"},
		"no data item": {mut(func(b []byte) []byte {
			b[24+12] = 0xB1
			return b
		}), "no unconnected data item"},
		// The route failed at a hop: the Unconnected Send's own reply.
		"route failed": {rrReply([]byte{0xD2, 0, 0x01, 1, 0x04, 0x03}), "route through the first hop failed: CIP status 0x01 (extended 0x0304)"},
		// The device at the end refused the read.
		"refused":      {rrReply([]byte{0x81, 0, 0x08, 0}), "refused to give its identity: CIP status 0x08"},
		"other reply":  {rrReply([]byte{0x8E, 0, 0, 0, 1, 0}), "not Get_Attributes_All"},
		"too short":    {rrReply([]byte{0x81, 0, 0, 0, 1, 0, 14, 0}), "too short"},
		"name overrun": {mut(func(b []byte) []byte { b[len(b)-len("Emulate 5380 Controller")-1] = 200; return b }), "runs past"},
		"ext overrun":  {rrReply([]byte{0x81, 0, 0x08, 3}), "truncated"},
	} {
		if _, err := ParseRouteIdentity(tc.b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// The client sends the comm path and nothing else, and reads the reply,
// no answer, a failed route and an older agent.
func TestRouteIdentityClient(t *testing.T) {
	const path = `AB_ETH-1\192.0.2.10\Backplane\2`
	var got []map[string]any
	answer := func(w http.ResponseWriter, data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
	}
	mode := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/route-identity" || r.Method != http.MethodPost {
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		switch mode {
		case "old":
			w.WriteHeader(http.StatusNotFound)
		case "silent":
			answer(w, map[string]any{"commPath": path, "answered": false, "why": "no answer within 2 s"})
		case "route failed":
			answer(w, map[string]any{"commPath": path, "answered": true, "reply": base64.StdEncoding.EncodeToString(rrReply([]byte{0xD2, 0, 0x01, 0}))})
		default:
			answer(w, map[string]any{"commPath": path, "answered": true, "reply": base64.StdEncoding.EncodeToString(rrReply(attrsAll(1, 14, 166, 0xC0FFEE, "1756-L85E")))})
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "")
	ctx := context.Background()

	a, err := c.RouteIdentity(ctx, path)
	if err != nil || a.Identity == nil || a.Identity.Serial != 0xC0FFEE || a.Identity.Vendor != 1 || a.Address != path {
		t.Fatalf("answer = %+v, %v", a, err)
	}
	if len(got) != 1 || len(got[0]) != 1 || got[0]["commPath"] != path {
		t.Errorf("request body = %v, want only the comm path", got)
	}

	mode = "silent"
	if a, err := c.RouteIdentity(ctx, path); err != nil || a.Identity != nil || a.Why != "no answer within 2 s" {
		t.Errorf("silent: %+v, %v", a, err)
	}
	mode = "route failed"
	if a, err := c.RouteIdentity(ctx, path); err != nil || a.Identity != nil || !strings.Contains(a.Why, "route through the first hop failed") {
		t.Errorf("route failed: %+v, %v", a, err)
	}
	mode = "old"
	if _, err := c.RouteIdentity(ctx, path); !NoIdentityRoute(err) {
		t.Errorf("older agent: err = %v, want NoIdentityRoute", err)
	}
}
