package driverconformance

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

// siemens (siemens/live, #1500) against webapitest, the PLC Web API fake,
// over HTTPS through a TCP relay (the certificate is pinned by its hash,
// so the relay's address does not matter). The input is a REAL, the
// output a DINT, both data block members; the output is read back from
// the fake's variable, and every value the fake took is its sent history.
// A failed read on a live link is the variable gone from the CPU (a
// per-call error in an answered bulk request). The scan rate is the
// driver's floor (100 ms), not the 5 ms other rows use: New refuses less.
func init() {
	register(subject{
		name: "siemens",
		gate: dropAndAsk,
		start: func(t tb, o startOpts) *rig {
			const in, out = `"Conf".In`, `"Conf".Out`
			cpu := webapitest.New()
			cpu.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value", "write_value", "read_diagnostics"}}
			cpu.Put(in, &webapitest.Var{Datatype: "real", Value: 4.5})
			cpu.Put(out, &webapitest.Var{Datatype: "dint", Value: 0})
			url, cert := cpu.Start(t)

			l := newTCPLink(t, strings.TrimPrefix(url, "https://"), o.cut)
			m := live.Manifest{Tags: []live.Tag{
				{Name: "In", Symbol: in, Type: "REAL", Area: "DB"},
				{Name: "Out", Symbol: out, Type: "DINT", Area: "DB", Writable: true},
			}}
			d, err := live.New("https://"+l.ln.Addr().String(), m,
				live.WithAuth("naut", "pw"), live.WithCertSHA256(cert), live.WithName("conf"),
				live.WithScanRate(100*time.Millisecond),
				live.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
			if err != nil {
				t.Fatalf("live.New: %v", err)
			}
			if o.install != nil {
				o.install(d)
			}
			ctx, cancel := context.WithCancel(context.Background())
			d.Start(ctx)
			stopOnCleanup(t, cancel, d.Stop)

			// The fake hands its write log over once (Writes forgets it):
			// keep the whole history here.
			var mu sync.Mutex
			var sent []any
			history := func() []any {
				mu.Lock()
				defer mu.Unlock()
				for _, w := range cpu.Writes() {
					sym, val, _ := strings.Cut(w, "=")
					if sym != out {
						continue
					}
					n, err := strconv.ParseInt(val, 10, 64)
					if err != nil {
						t.Errorf("the fake took %s, not a DINT", w)
						continue
					}
					sent = append(sent, n)
				}
				return append([]any(nil), sent...)
			}
			return &rig{
				drv: d, in: "In", out: "Out",
				outVals: [2]any{int64(11), int64(22)},
				field: func() any {
					switch v := cpu.Value(out).(type) {
					case int64:
						return v
					case float64:
						return int64(v)
					case int:
						return int64(v)
					}
					return cpu.Value(out)
				},
				sent:     history,
				polls:    func() uint64 { return d.Health().Polls },
				failRead: func() { cpu.Put(in, nil) },
				link:     l,
			}
		},
	})
}
