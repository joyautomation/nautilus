package logixd

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/eip/logixserver"
)

// Addresses are documentation ranges. The topology mirrors the case that
// motivated Browse: FT Linx saved an emulated chassis (a bridge at the
// address, a controller in slot 0), and a chassis-less controller with a
// different serial now answers at the same address.

const (
	savedSerial = 1000001
	liveSerial  = 2000002
)

func linxXML(addr string, extra string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-16"?>
<RSLinx><Topology><device name="PC" type="cip=77:12:115:12.1">
  <port name="Ethernet 4"><bus name="EmulateEthernet">
    <port address="%s">
      <device name="Emulate 5580 Controller" type="cip=1:14:288:38.11" serialNumber="%d" CatalogNumber="9310-WED300ENT">
        <port name="Backplane" address="0"><bus name="Emulate 1756 Backplane">
          <port address="0"><device name="DemoLine" type="cip=1:14:288:38.11" serialNumber="%d" CatalogNumber="9310-WED300ENT"/></port>
        </bus></port>
      </device>
    </port>%s
  </bus></port>
</device></Topology></RSLinx>`, addr, savedSerial, savedSerial, extra)
}

// identityReply is a whole ListIdentity reply as a device sends it.
func identityReply(vendor, devType, product uint16, serial uint32, name string) []byte {
	item := make([]byte, 0, 64)
	le := binary.LittleEndian
	item = le.AppendUint16(item, 1)
	item = append(item, make([]byte, 16)...)
	item = le.AppendUint16(item, vendor)
	item = le.AppendUint16(item, devType)
	item = le.AppendUint16(item, product)
	item = append(item, 38, 11)
	item = le.AppendUint16(item, 0x3060)
	item = le.AppendUint32(item, serial)
	item = append(item, byte(len(name)))
	item = append(item, name...)
	item = append(item, 3)
	return wrapIdentityItem(item)
}

func wrapIdentityItem(item []byte) []byte {
	le := binary.LittleEndian
	body := le.AppendUint16(nil, 1)
	body = le.AppendUint16(body, 0x000C)
	body = le.AppendUint16(body, uint16(len(item)))
	body = append(body, item...)
	h := make([]byte, 24)
	le.PutUint16(h, 0x0063)
	le.PutUint16(h[2:], uint16(len(body)))
	return append(h, body...)
}

// browseAgent is a fake agent: an allowlist, FT Linx files, and per-address
// ListIdentity behaviour.
type browseAgent struct {
	allow   []string
	linx    []string
	linxErr bool
	// replies maps an address to its reply; a missing address is silence.
	replies map[string][]byte
	// forbid maps an address to the agent's refusal.
	forbid map[string]string
	// noRoute makes the agent predate POST /v1/list-identity.
	noRoute bool

	mu    sync.Mutex
	asked []string
}

func (a *browseAgent) start(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := func(data any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
		}
		fail := func(status int, kind, msg string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": kind, "message": msg}})
		}
		switch r.URL.Path {
		case "/v1/health":
			allow := a.allow
			if allow == nil {
				allow = []string{}
			}
			ok(map[string]any{"service": "logixd", "commAllowlist": allow})
		case "/v1/linx-config":
			if a.linxErr {
				fail(http.StatusNotFound, "not_found", "FactoryTalk Linx configuration not found")
				return
			}
			var files []map[string]string
			for i, x := range a.linx {
				files = append(files, map[string]string{"name": fmt.Sprintf("RSLinxNG%d.xml", i), "xml": x})
			}
			ok(map[string]any{"files": files})
		case "/v1/list-identity":
			if a.noRoute {
				w.WriteHeader(http.StatusNotFound) // ASP.NET: empty body
				return
			}
			var req struct{ Address string }
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &req)
			a.mu.Lock()
			a.asked = append(a.asked, req.Address)
			a.mu.Unlock()
			if why, no := a.forbid[req.Address]; no {
				fail(http.StatusForbidden, "forbidden", why)
				return
			}
			if rep, yes := a.replies[req.Address]; yes {
				ok(map[string]any{"address": req.Address, "answered": true, "reply": base64.StdEncoding.EncodeToString(rep)})
				return
			}
			ok(map[string]any{"address": req.Address, "answered": false, "reply": nil, "why": "no answer within 2 s"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "")
}

func browse(t *testing.T, a *browseAgent) Browsed {
	t.Helper()
	b, err := a.start(t).Browse(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range b.Rows {
		t.Logf("%-40s %-10s %v %s %s", r.Path, r.Status, r.Sources, r.Access, r.Detail)
	}
	return b
}

func row(t *testing.T, b Browsed, path string) BrowseRow {
	t.Helper()
	for _, r := range b.Rows {
		if r.Path == path {
			return r
		}
	}
	t.Fatalf("no row %q", path)
	return BrowseRow{}
}

// The case Browse exists for: FT Linx still lists the old chassis and its
// controller at an address where a different controller answers now. The
// allowlist names the chassis-less path, which FT Linx never listed.
func TestBrowseMarksASavedDeviceThatNoLongerAnswersStale(t *testing.T) {
	a := &browseAgent{
		allow:   []string{`EmulateEthernet\192.0.2.21`},
		linx:    []string{linxXML("192.0.2.21", "")},
		replies: map[string][]byte{"192.0.2.21": identityReply(1, 14, 260, liveSerial, "Emulate 5380 Controller")},
	}
	b := browse(t, a)
	if len(b.Rows) != 2 {
		t.Fatalf("rows = %d, want the allowlist path and the FT Linx path", len(b.Rows))
	}

	direct := row(t, b, `EmulateEthernet\192.0.2.21`)
	if direct.Status != StatusLive || direct.Access != AccessReadWrite || !slices.Equal(direct.Sources, []string{SourceAllowlist}) {
		t.Errorf("allowlist row = %+v, want live, read-write, from the allowlist", direct)
	}
	if direct.Answer == nil || direct.Answer.Serial != liveSerial || direct.Answer.ProductName != "Emulate 5380 Controller" {
		t.Errorf("allowlist row answer = %+v", direct.Answer)
	}

	old := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`)
	if old.Status != StatusStale {
		t.Fatalf("FT Linx row status = %q, want stale", old.Status)
	}
	// The agent has a list and this path is not on it: it refuses the
	// path outright, reads included (CommGuard rule 1).
	if old.Access != AccessRefused {
		t.Errorf("access = %q for a path outside a non-empty allowlist, want %q", old.Access, AccessRefused)
	}
	if old.Controller != "DemoLine" {
		t.Errorf("controller = %q: the saved name must still be shown (as saved)", old.Controller)
	}
	for _, want := range []string{fmt.Sprint(savedSerial), fmt.Sprint(liveSerial), "192.0.2.21"} {
		if !strings.Contains(old.Detail, want) {
			t.Errorf("detail %q does not name %s", old.Detail, want)
		}
	}
	// The direct path is already a row, so no hint to try it.
	if strings.Contains(old.Detail, "try ") {
		t.Errorf("detail suggests a path that is already listed: %q", old.Detail)
	}
	// One address, one ListIdentity, however many rows share it.
	if !slices.Equal(a.asked, []string{"192.0.2.21"}) {
		t.Errorf("asked %v, want the shared first hop once", a.asked)
	}
}

// With no allowlist the FT Linx row is all there is; a controller answering
// at the address itself is worth pointing at.
func TestBrowseSuggestsTheDirectPathWhenAControllerAnswersAtTheAddress(t *testing.T) {
	b := browse(t, &browseAgent{
		linx:    []string{linxXML("192.0.2.21", "")},
		replies: map[string][]byte{"192.0.2.21": identityReply(1, 14, 260, liveSerial, "Emulate 5380 Controller")},
	})
	old := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`)
	if old.Status != StatusStale || !strings.Contains(old.Detail, `try EmulateEthernet\192.0.2.21`) {
		t.Errorf("row = %+v, want stale with the direct path suggested", old)
	}
	if old.Access != AccessReadOnly {
		t.Errorf("access = %q: an agent with no allowlist reads any path and changes none", old.Access)
	}
}

func TestBrowseMarksTheSavedDeviceLiveWhenItAnswers(t *testing.T) {
	// Same vendor, product and serial; a different revision (a firmware
	// flash) is still the same device.
	rep := identityReply(1, 14, 288, savedSerial, "Emulate 5580 Controller")
	rep[24+6+18+6] = 39
	b := browse(t, &browseAgent{
		linx:    []string{linxXML("192.0.2.21", "")},
		replies: map[string][]byte{"192.0.2.21": rep},
	})
	if r := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`); r.Status != StatusLive {
		t.Errorf("row = %+v, want live", r)
	}
}

// A replaced controller of the same model: only the serial differs.
func TestBrowseMarksStaleOnASerialChangeAlone(t *testing.T) {
	b := browse(t, &browseAgent{
		linx:    []string{linxXML("192.0.2.21", "")},
		replies: map[string][]byte{"192.0.2.21": identityReply(1, 14, 288, liveSerial, "Emulate 5580 Controller")},
	})
	if r := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`); r.Status != StatusStale {
		t.Errorf("row = %+v, want stale", r)
	}
}

// FT Linx writes serialNumber="0" where it saved none. That is no serial
// to compare, not a device every answer differs from; vendor and product
// are still compared.
func TestBrowseComparesTheModelWhenNoSerialWasSaved(t *testing.T) {
	xml := strings.Replace(linxXML("192.0.2.21", ""), fmt.Sprintf(`serialNumber="%d"`, savedSerial), `serialNumber="0"`, 1)
	for _, c := range []struct {
		name    string
		product uint16
		want    string
	}{
		{"same model", 288, StatusLive},
		{"another model", 260, StatusStale},
	} {
		b := browse(t, &browseAgent{
			linx:    []string{xml},
			replies: map[string][]byte{"192.0.2.21": identityReply(1, 14, c.product, liveSerial, "Emulate Controller")},
		})
		r := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`)
		if r.Status != c.want || r.Saved == nil || r.Saved.Serial != 0 {
			t.Errorf("%s: row = %+v, want %s", c.name, r, c.want)
		}
		if c.want == StatusLive && !strings.Contains(r.Detail, "saved no serial") {
			t.Errorf("%s: detail %q does not say the unit was not compared", c.name, r.Detail)
		}
	}
}

// Only a canonical dotted quad is an address: "010" is octal 8 to the
// agent's parser and 10 to a person, so neither side takes it.
func TestFirstHopIsACanonicalDottedQuad(t *testing.T) {
	for path, want := range map[string]string{
		`AB_ETH-1\192.0.2.10\Backplane\0`: "192.0.2.10",
		`AB_ETH-1\192.0.2.010`:            "",
		`AB_ETH-1\0300.0.0.1`:             "",
		`AB_ETH-1\0x0A.0.0.1`:             "",
		`AB_ETH-1\192.0.2.10.`:            "",
		`AB_ETH-1\::ffff:192.0.2.10`:      "",
		`AB_ETH-1\0.0.0.0`:                "0.0.0.0",
	} {
		if got := firstHop(path); got != want {
			t.Errorf("firstHop(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestBrowseSaysWhenNothingAnswers(t *testing.T) {
	b := browse(t, &browseAgent{linx: []string{linxXML("192.0.2.21", "")}})
	r := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`)
	if r.Status != StatusNoAnswer || !strings.Contains(r.Detail, "no answer within") {
		t.Errorf("row = %+v, want no-answer with the agent's reason", r)
	}
}

// With an allowlist, an FT Linx address outside it is not asked at all:
// the agent would refuse, and nautilus does not send what it knows the
// agent must refuse.
func TestBrowseDoesNotAskAnAddressOutsideTheAllowlist(t *testing.T) {
	a := &browseAgent{
		allow: []string{`EmulateEthernet\192.0.2.21`},
		linx:  []string{linxXML("192.0.2.30", "")},
		replies: map[string][]byte{
			"192.0.2.21": identityReply(1, 14, 260, liveSerial, "Emulate 5380 Controller"),
			"192.0.2.30": identityReply(1, 14, 288, savedSerial, "Emulate 5580 Controller"),
		},
	}
	b := browse(t, a)
	r := row(t, b, `EmulateEthernet\192.0.2.30\Backplane\0`)
	if r.Status != StatusNotProbed || !strings.Contains(r.Detail, "LOGIXD_COMM_ALLOW") {
		t.Errorf("row = %+v, want not-probed because of the allowlist", r)
	}
	if slices.Contains(a.asked, "192.0.2.30") {
		t.Errorf("asked %v: an address outside the allowlist was sent to the agent", a.asked)
	}
}

func TestBrowseReportsTheAgentsRefusal(t *testing.T) {
	b := browse(t, &browseAgent{
		linx:   []string{linxXML("192.0.2.21", "")},
		forbid: map[string]string{"192.0.2.21": "192.0.2.21 is not an address FactoryTalk Linx has saved"},
	})
	r := row(t, b, `EmulateEthernet\192.0.2.21\Backplane\0`)
	if r.Status != StatusNotProbed || !strings.Contains(r.Detail, "has saved") {
		t.Errorf("row = %+v, want not-probed with the agent's reason", r)
	}
}

// An agent older than the route still lists its paths, says none was
// checked, and gets asked once per address, not retried.
func TestBrowseOnAnOldAgentListsPathsUnchecked(t *testing.T) {
	b := browse(t, &browseAgent{
		allow:   []string{`EmulateEthernet\192.0.2.21`},
		linx:    []string{linxXML("192.0.2.21", "")},
		noRoute: true,
	})
	if len(b.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(b.Rows))
	}
	for _, r := range b.Rows {
		if r.Status != StatusNotProbed || !strings.Contains(r.Detail, "update logixd") {
			t.Errorf("row %s = %s %q, want not-probed asking for a newer agent", r.Path, r.Status, r.Detail)
		}
	}
	if len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "may be stale") {
		t.Errorf("warnings = %q", b.Warnings)
	}
}

func TestBrowseKeepsTheAllowlistWhenFTLinxCannotBeRead(t *testing.T) {
	a := &browseAgent{
		allow:   []string{`EmulateEthernet\192.0.2.21`},
		linxErr: true,
		replies: map[string][]byte{"192.0.2.21": identityReply(1, 14, 260, liveSerial, "Emulate 5380 Controller")},
	}
	b := browse(t, a)
	if r := row(t, b, `EmulateEthernet\192.0.2.21`); r.Status != StatusLive {
		t.Errorf("row = %+v, want live", r)
	}
	if len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "FactoryTalk Linx") {
		t.Errorf("warnings = %q", b.Warnings)
	}

	// With no allowlist there is nothing else to list: that is an error.
	a.allow = nil
	if _, err := a.start(t).Browse(context.Background()); err == nil {
		t.Error("no allowlist and no FT Linx configuration: want an error")
	}
}

func TestBrowseNeverProbesAPathWithoutAnAddress(t *testing.T) {
	a := &browseAgent{allow: []string{`USB\16`, `AB_ETH-1\plc.example\Backplane\0`}}
	b := browse(t, a)
	for _, r := range b.Rows {
		if r.Status != StatusNotProbed || !strings.Contains(r.Detail, "no IP address") {
			t.Errorf("row %s = %s %q", r.Path, r.Status, r.Detail)
		}
	}
	if len(a.asked) != 0 {
		t.Errorf("asked %v", a.asked)
	}
}

func TestBrowseMergesAPathBothSourcesName(t *testing.T) {
	b := browse(t, &browseAgent{
		allow:   []string{`emulateethernet\192.0.2.21\backplane\0\`},
		linx:    []string{linxXML("192.0.2.21", "")},
		replies: map[string][]byte{"192.0.2.21": identityReply(1, 14, 288, savedSerial, "Emulate 5580 Controller")},
	})
	if len(b.Rows) != 1 {
		t.Fatalf("rows = %d, want one merged row", len(b.Rows))
	}
	r := b.Rows[0]
	if !slices.Equal(r.Sources, []string{SourceAllowlist, SourceFTLinx}) || r.Access != AccessReadWrite || r.Controller != "DemoLine" || r.Status != StatusLive {
		t.Errorf("row = %+v", r)
	}
}

// --- the reply parser ------------------------------------------------------

func TestParseListIdentity(t *testing.T) {
	id, err := ParseListIdentity(identityReply(1, 14, 260, liveSerial, "Emulate 5380 Controller"))
	if err != nil {
		t.Fatal(err)
	}
	want := Identity{Vendor: 1, DeviceType: 14, ProductCode: 260, Revision: "38.11", Serial: liveSerial, ProductName: "Emulate 5380 Controller"}
	if id != want {
		t.Errorf("got %+v, want %+v", id, want)
	}
}

// Cross-check against an independent encoder: the one nautilus's own Logix
// server answers ListIdentity with.
func TestParseListIdentityReadsTheLogixServersReply(t *testing.T) {
	id, err := ParseListIdentity(wrapIdentityItem(logixserver.ListIdentityPayload(net.IPv4(192, 0, 2, 9), 44818)))
	if err != nil {
		t.Fatal(err)
	}
	if id.Vendor != 1 || id.DeviceType != DeviceTypeController || id.ProductName == "" {
		t.Errorf("got %+v", id)
	}
}

func TestParseListIdentityRefusesWhatIsNotOne(t *testing.T) {
	good := identityReply(1, 14, 260, liveSerial, "Emulate 5380 Controller")
	mut := func(f func([]byte) []byte) []byte { return f(slices.Clone(good)) }
	for name, b := range map[string][]byte{
		"short":        good[:20],
		"command":      mut(func(b []byte) []byte { b[0] = 0x65; return b }),
		"status":       mut(func(b []byte) []byte { b[8] = 1; return b }),
		"length":       good[:len(good)-1],
		"item type":    mut(func(b []byte) []byte { b[26] = 0x0D; return b }),
		"no items":     mut(func(b []byte) []byte { b[24], b[25] = 0, 0; return b }),
		"name overrun": mut(func(b []byte) []byte { b[24+6+18+14] = 200; return b }),
	} {
		if _, err := ParseListIdentity(b); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// --- what FT Linx saved at the first hop -----------------------------------

func TestParseLinxConfigRecordsTheFirstHopDevice(t *testing.T) {
	raw, err := os.ReadFile("testdata/RSLinxNG.xml")
	if err != nil {
		t.Fatal(err)
	}
	paths, err := ParseLinxConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if p.Controller != "DemoLine" {
			continue
		}
		if p.Address != "10.0.0.5" {
			t.Errorf("address = %q", p.Address)
		}
		// The device AT the address (the emulator), not the controller in
		// the slot: that is what ListIdentity at the address will describe.
		want := Identity{Vendor: 1, DeviceType: 14, ProductCode: 288, Revision: "38.11", Serial: 1612697999, ProductName: "Emulate 5580 Controller"}
		if p.Saved == nil || *p.Saved != want {
			t.Errorf("saved = %+v, want %+v", p.Saved, want)
		}
		return
	}
	t.Fatal("no DemoLine path")
}
