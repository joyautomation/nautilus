package facade

import (
	"net/http"
	"time"
)

// The facade's own landing page. `naut logix serve` used to show the
// runtime's dashboard, "Your control logic is running" with scan
// diagnostics, but the runtime behind a facade runs no logic: its scan
// time and logic-execute figures describe the serve's empty pass-through
// loop on this machine, and a reader takes them for the controller's. So
// the facade answers "/" itself with what is true: a gateway to a Logix
// controller, the controller it reads, how often, how long a read takes
// and how old the last one is. GET /api/logix/gateway is the same, as
// JSON. The controller's own task scan time is not shown: nothing here
// reads it.

// gatewayInfo is GET /api/logix/gateway.
type gatewayInfo struct {
	Kind       string `json:"kind"` // "logix-gateway"
	Controller string `json:"controller,omitempty"`
	CommPath   string `json:"commPath,omitempty"`
	Host       string `json:"host"`
	Slot       int    `json:"slot"`
	PollMs     int64  `json:"pollMs"`
	State      string `json:"state"`
	Message    string `json:"message"`
	LastError  string `json:"lastError,omitempty"`
	Tags       int    `json:"tags"`
	Polls      uint64 `json:"polls"`
	PollErrors uint64 `json:"pollErrors"`
	Reconnects uint64 `json:"reconnects"`
	// LastPollMs is when the last successful poll ended (epoch ms),
	// LastPollAgeMs how long ago that was, and LastReadUs how long its
	// reads took: EtherNet/IP latency, not the controller's scan.
	LastPollMs    int64 `json:"lastPollMs"`
	LastPollAgeMs int64 `json:"lastPollAgeMs"`
	LastReadUs    int64 `json:"lastReadUs"`
	CanUpload     bool  `json:"canUpload"`
	CanDeploy     bool  `json:"canDeploy"`
	// CodeWatch says whether serve watches for changes to the
	// controller's code made elsewhere, "" when it was not asked to, and
	// CodeChange is the last one it saw.
	CodeWatch  string      `json:"codeWatch,omitempty"`
	CodeChange *CodeChange `json:"codeChange,omitempty"`
	// PresetChange is the presets the controller holds at other values
	// than the project's, changed there (presetwatch.go).
	PresetChange *PresetChange `json:"presetChange,omitempty"`
}

func (f *Facade) gatewayInfo() gatewayInfo {
	set := f.current()
	h := set.drv.Health()
	ds := f.statusOf(set)[0]
	poll := f.opts.Poll
	if poll <= 0 {
		poll = 250 * time.Millisecond // the eip driver's default
	}
	g := gatewayInfo{
		Kind: "logix-gateway", Host: h.Host, Slot: h.Slot, PollMs: poll.Milliseconds(),
		State: ds.State, Message: ds.Message, LastError: ds.LastError,
		Tags: h.Tags, Polls: h.Polls, PollErrors: h.PollErrors, Reconnects: h.Reconnects,
		LastPollMs: h.LastPollMs, LastReadUs: h.LastPollUs,
		CanUpload: f.l5x != nil, CanDeploy: f.prog != nil,
	}
	if h.LastPollMs > 0 {
		g.LastPollAgeMs = time.Now().UnixMilli() - h.LastPollMs
	}
	code := f.codeState()
	g.CodeWatch, g.CodeChange = code.Watch, code.Change
	g.PresetChange = f.presetChange()
	if p := f.opts.Program; p != nil {
		g.Controller, g.CommPath = p.Controller, p.CommPath
	}
	if g.CommPath == "" && f.opts.L5X != nil {
		g.CommPath = f.opts.L5X.CommPath
	}
	return g
}

func (f *Facade) gatewayJSON(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAny(w, http.StatusOK, f.gatewayInfo())
}

func gatewayPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(gatewayHTML))
}

// gatewayHTML is self-contained: a plant network may reach no CDN.
const gatewayHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>nautilus · Logix gateway</title>
<link rel="icon" href="/assets/favicon.png">
<style>
  :root { color-scheme: light dark; --fg: #1b2430; --muted: #5b6573; --bg: #f6f7f9; --card: #fff; --line: #dde1e6; --ok: #1f7a4d; --bad: #b3261e; --warn: #9a6700; }
  @media (prefers-color-scheme: dark) { :root { --fg: #e6e9ee; --muted: #9aa4b1; --bg: #12161c; --card: #1a2028; --line: #2a323d; } }
  body { margin: 0; font: 15px/1.5 system-ui, sans-serif; color: var(--fg); background: var(--bg); }
  main { max-width: 760px; margin: 0 auto; padding: 32px 20px; }
  h1 { font-size: 22px; margin: 0 0 4px; }
  .tagline { color: var(--muted); margin: 0 0 24px; }
  .card { background: var(--card); border: 1px solid var(--line); border-radius: 10px; padding: 16px 20px; margin-bottom: 16px; }
  h2 { font-size: 13px; text-transform: uppercase; letter-spacing: .06em; color: var(--muted); margin: 0 0 12px; }
  dl { display: grid; grid-template-columns: max-content 1fr; gap: 6px 20px; margin: 0; }
  dt { color: var(--muted); }
  dd { margin: 0; font-family: ui-monospace, monospace; overflow-wrap: anywhere; }
  .state { font-weight: 600; }
  .state.connected { color: var(--ok); } .state.error { color: var(--bad); } .state.degraded, .state.connecting { color: var(--warn); }
  ul { margin: 0; padding-left: 18px; } li { margin: 2px 0; }
  code { font-family: ui-monospace, monospace; }
  .note { color: var(--muted); font-size: 13px; margin: 12px 0 0; }
</style>
</head>
<body>
<main>
  <h1>Logix gateway</h1>
  <p class="tagline">This serve reads a Logix controller over EtherNet/IP and offers its tags on the nautilus API. The controller runs the logic; nothing runs here.</p>
  <section class="card">
    <h2>Controller</h2>
    <dl>
      <dt>Controller</dt><dd id="controller">—</dd>
      <dt>Address</dt><dd id="address">—</dd>
      <dt>Comm path</dt><dd id="commPath">—</dd>
      <dt>Connection</dt><dd><span class="state" id="state">—</span> <span id="message"></span></dd>
      <dt>Last error</dt><dd id="lastError">—</dd>
      <dt>Code changes</dt><dd id="code">—</dd>
    </dl>
  </section>
  <section class="card">
    <h2>Polling (this gateway, not the controller's scan)</h2>
    <dl>
      <dt>Poll rate</dt><dd id="poll">—</dd>
      <dt>Last poll</dt><dd id="age">—</dd>
      <dt>Read latency</dt><dd id="latency">—</dd>
      <dt>Tags polled</dt><dd id="tags">—</dd>
      <dt>Polls / errors / reconnects</dt><dd id="counts">—</dd>
    </dl>
    <p class="note">Read latency is how long the last poll's EtherNet/IP reads took. The controller's own task scan time is not read here: see it in Logix Designer.</p>
  </section>
  <section class="card">
    <h2>API</h2>
    <ul>
      <li><a href="/api/state">/api/state</a>: the tag values as last polled (JSON)</li>
      <li><a href="/api/meta">/api/meta</a>: tag descriptions and units</li>
      <li id="l5x" hidden><a href="/api/logix/l5x">/api/logix/l5x</a>: the project in the controller, uploaded through logixd</li>
      <li><a href="/api/logix/gateway">/api/logix/gateway</a>: this page's figures (JSON)</li>
    </ul>
  </section>
</main>
<script>
  const $ = (id) => document.getElementById(id);
  const ms = (n) => n >= 1000 ? (n / 1000).toFixed(1) + " s" : Math.round(n) + " ms";
  async function tick() {
    try {
      const r = await fetch("/api/logix/gateway", { cache: "no-store" });
      if (!r.ok) throw new Error(r.status + " " + r.statusText);
      const g = await r.json();
      $("controller").textContent = g.controller || "(not named: no --project)";
      $("address").textContent = g.host + " · slot " + g.slot;
      $("commPath").textContent = g.commPath || "(none: no upload or deploy through logixd)";
      $("state").textContent = g.state;
      $("state").className = "state " + g.state;
      $("message").textContent = g.message;
      $("lastError").textContent = g.lastError || "—";
      $("code").textContent = g.codeChange ? "changed outside this project at " + new Date(g.codeChange.atMs).toLocaleString() : g.codeWatch || "—";
      $("poll").textContent = "every " + ms(g.pollMs);
      $("age").textContent = g.lastPollMs ? ms(g.lastPollAgeMs) + " ago" : "none yet";
      $("latency").textContent = g.lastPollMs ? ms(g.lastReadUs / 1000) : "—";
      $("tags").textContent = g.tags;
      $("counts").textContent = g.polls + " / " + g.pollErrors + " / " + g.reconnects;
      $("l5x").hidden = !g.canUpload;
    } catch (e) {
      $("state").textContent = "unreachable";
      $("state").className = "state error";
      $("message").textContent = String(e.message || e);
    }
  }
  tick();
  setInterval(tick, 1000);
</script>
</body>
</html>
`
