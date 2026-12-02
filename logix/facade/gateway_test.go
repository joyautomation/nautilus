package facade

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The runtime behind a facade runs no logic, so the runtime dashboard's
// scan figures would describe this machine's pass-through loop and read as
// the controller's. The landing page is a gateway's instead, at "/" and
// at the dashboard's other address, and never shows logic-execute or scan
// diagnostics.
func TestLandingPageIsAGatewayNotARuntime(t *testing.T) {
	url, _, _ := startFacade(t)
	for _, path := range []string{"/", "/_nautilus/"} {
		res, err := http.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		page := strings.ToLower(string(b))
		if res.StatusCode != 200 || !strings.Contains(page, "logix gateway") {
			t.Errorf("GET %s: %d, not the gateway page", path, res.StatusCode)
		}
		for _, claim := range []string{"logic execute", "scan diagnostics", "control logic is running", "scan target"} {
			if strings.Contains(page, claim) {
				t.Errorf("GET %s shows %q: a claim about a scan nothing here runs", path, claim)
			}
		}
	}
}

// GET /api/logix/gateway reports the poll: rate, a read latency and the
// age of the last poll, once the facade has polled.
func TestGatewayReportsThePoll(t *testing.T) {
	url, _, _ := startFacade(t)
	var g gatewayInfo
	waitFor(t, "a poll", func() bool {
		res, err := http.Get(url + "/api/logix/gateway")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		g = gatewayInfo{}
		_ = json.NewDecoder(res.Body).Decode(&g)
		return g.Polls > 0
	})
	if g.Kind != "logix-gateway" || g.Host != "127.0.0.1" || g.PollMs != 30 || g.State != "connected" {
		t.Errorf("gateway %+v", g)
	}
	if g.LastReadUs <= 0 || g.LastPollMs == 0 || g.LastPollAgeMs < 0 || g.LastPollAgeMs > 5000 {
		t.Errorf("poll figures %+v", g)
	}
	if g.CanUpload || g.CanDeploy {
		t.Errorf("a facade with no logixd claims upload/deploy: %+v", g)
	}
}
