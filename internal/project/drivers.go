//go:build !js

package project

import (
	"fmt"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/eip"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/opcua"
	opcuaserver "github.com/joyautomation/nautilus/opcua/server"
	"github.com/joyautomation/nautilus/optommp"
	"github.com/joyautomation/nautilus/plcnext"
	"github.com/joyautomation/nautilus/profinet"
	"github.com/joyautomation/nautilus/prom"
	"github.com/joyautomation/nautilus/redfish"
	"github.com/joyautomation/nautilus/replay"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/snmp"
	"github.com/joyautomation/nautilus/sparkplug"
	sphost "github.com/joyautomation/nautilus/sparkplug/host"
)

// DriverStatus adapts the field driver's and Sparkplug node's health into the
// generic server.DriverStatus envelope the HMI components render. Wired as
// server.Options.Drivers so /api/drivers and the stream frame carry it, with
// the server package staying free of any driver dependency.
func (p *Project) DriverStatus(node *sparkplug.Node, opc *opcuaserver.Server) func() []server.DriverStatus {
	differs := func(name string) bool { return p.ioDiffers != nil && p.ioDiffers(name) }
	rows := driverStatusRows(p.Runtime.Driver, differs)
	if len(rows) == 1 && len(p.drivers) == 1 && !isMulti(p.Runtime.Driver) {
		// A lone driver is not wrapped in a Multi: its row is the one driver's.
		row, name := rows[0], p.drivers[0].Name
		rows[0] = func() server.DriverStatus {
			s := row()
			s.Differs = differs(name)
			return s
		}
	}
	rows = append(rows, simOfflineRows(p.SimReplaced)...)
	if len(rows) == 0 && node == nil && opc == nil {
		return nil
	}
	return func() []server.DriverStatus {
		var out []server.DriverStatus
		for _, row := range rows {
			out = append(out, row())
		}
		if node != nil {
			out = append(out, sparkplugStatus(node.Status()))
		}
		if opc != nil {
			out = append(out, opcuaStatus(opc.Status()))
		}
		return out
	}
}

// isMulti reports whether d is (or wraps) a composite of several drivers.
func isMulti(d nio.Driver) bool {
	for {
		if _, ok := d.(*nio.Multi); ok {
			return true
		}
		u, ok := d.(interface{ Unwrap() nio.Driver })
		if !ok {
			return false
		}
		d = u.Unwrap()
	}
}

// driverStatusFuncs maps a driver onto the per-kind adapters below — one
// row per driver, so a multi-driver set flattens to one row per CHILD and
// /api/drivers (already a list) needs no new shape. The memory loopback
// reports nothing, exactly as before.
func driverStatusFuncs(d nio.Driver) []func() server.DriverStatus {
	return driverStatusRows(d, nil)
}

// driverStatusRows is driverStatusFuncs with differs, which says whether the
// named configured driver runs an I/O configuration other than the
// manifest's: its row carries Differs (#706).
func driverStatusRows(d nio.Driver, differs func(name string) bool) []func() server.DriverStatus {
	if u, ok := d.(interface{ Unwrap() nio.Driver }); ok {
		// a driver carrying devices (devbind) reports as the driver it is
		return driverStatusRows(u.Unwrap(), differs)
	}
	switch drv := d.(type) {
	case *eip.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return eipStatus(drv.Health()) }}
	case *sphost.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return hostStatus(drv.Status()) }}
	case *modbus.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return modbusStatus(drv.Health()) }}
	case *snmp.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return hwStatus(drv.Health()) }}
	case *redfish.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return hwStatus(drv.Health()) }}
	case *prom.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return hwStatus(drv.Health()) }}
	case *plcnext.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return plcnextStatus(drv.Health()) }}
	case *optommp.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return optommpStatus(drv.Health()) }}
	case *opcua.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return opcuaClientStatus(drv.Health()) }}
	case *replay.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return replayStatus(drv.Health()) }}
	case *live.Driver:
		return []func() server.DriverStatus{func() server.DriverStatus { return siemensStatus(drv.Health()) }}
	case *profinet.DeviceDriver:
		return []func() server.DriverStatus{func() server.DriverStatus { return profinetDeviceStatus(drv.Health()) }}
	case *nio.Multi:
		var out []func() server.DriverStatus
		for _, c := range drv.Children() {
			rows := driverStatusRows(c.Driver, nil)
			if len(rows) != 1 {
				out = append(out, rows...)
				continue
			}
			// The child is looked up on every call, not kept from load: an
			// I/O configuration applied live (#706) replaces it, and the row
			// must report the driver that runs, not the one stopped.
			name, first := c.Name, rows[0]
			out = append(out, func() server.DriverStatus {
				st := first
				if cur, ok := drv.Child(name); ok && !sameDriver(cur, c.Driver) {
					if now := driverStatusFuncs(cur); len(now) == 1 {
						st = now[0]
					}
				}
				s := st()
				s.Differs = differs != nil && differs(name)
				return s
			})
		}
		return out
	}
	return nil
}

func eipStatus(h eip.Health) server.DriverStatus {
	s := server.DriverStatus{
		Kind:      "ethernet-ip",
		Name:      h.Host,
		Detail:    fmt.Sprintf("%s · slot %d", h.Host, h.Slot),
		LastError: h.LastError,
		SinceMs:   h.SinceMs,
	}
	switch {
	case h.Connected:
		s.State = "connected"
		s.Message = fmt.Sprintf("Polling %d tags", h.Tags)
	case h.LastError != "":
		s.State = "error"
		s.Message = "Connect failed — retrying"
	default:
		s.State = "connecting"
		s.Message = "Connecting to controller"
	}
	// A connected driver whose polls are all failing is degraded, not healthy.
	if h.Connected && h.Polls == 0 && h.PollErrors > 0 {
		s.State = "degraded"
		s.Message = "Connected, but reads are failing"
	}
	// Volatile marks the readouts that free-run with traffic rather than
	// with anything an operator would call a change: they ride the block
	// whenever it goes out, but do not by themselves push a driver status
	// onto a delta stream (see server.DriverStatus). Tag count is not one
	// of them — it changing means the subscription changed.
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags)},
		{Label: "polls", Value: float64(h.Polls), Volatile: true},
		{Label: "poll errors", Value: float64(h.PollErrors), Volatile: true},
		{Label: "reconnects", Value: float64(h.Reconnects), Volatile: true},
	}
	if h.LeafMode > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "leaf structs", Value: float64(h.LeafMode)})
	}
	if h.LastPollMs > 0 {
		// AtMs is the freshness a reader renders; Text is the same age
		// pre-rendered for readers that predate AtMs. The moment itself is
		// what travels, so a delta client can render "0.4s" against the
		// block's own AsOfMs instead of watching a healthy driver's age
		// creep up between blocks.
		s.Metrics = append(s.Metrics, server.DriverMetric{
			Label: "last poll",
			AtMs:  h.LastPollMs,
			Text:  agoText(h.LastPollMs),
		})
	}
	return s
}

// hostStatus adapts the Sparkplug host application's health. Its per-node
// rows land on Devices — the same shape a Sparkplug edge node's devices take
// — so DriverStatusPanel/DriverStatusCard render 60 sites' comms status with
// no HMI change at all. Device sub-rows flatten as "<edge>/<device>".
//
// # Why nothing in here is allowed to free-run
//
// For a 55-site host this status is ~13 kB, and a delta stream sends it only
// when it CHANGES — the server hashes the block and gates on that hash. So
// "what counts as a change" is this function's problem, and anything here
// that moves on its own defeats the whole mechanism: it puts 13 kB on four
// frames a second and buys nothing, because a value that is only refreshed
// when something ELSE changes was never live to begin with.
//
// Measured on the Riverbend host: this block rode every single frame (3.0 MB a
// minute to a client subscribed to no tags at all) because of exactly three
// free-runners — Extra carried each node's LastMsgMs and Seq, which move on
// every NDATA; the metrics grid carried a total message count and an age
// rendered from the clock; and each site's Devices row rendered "born 3m" /
// "stale 4s", which re-renders every second while a site is stale.
//
// The fix is to report the plant CATEGORICALLY. What an operator watches for
// — a site offline, a site gone stale, a rebirth, a sequence gap, a metric
// nobody manifested — all still bust the hash the moment it happens. What
// merely ticks is not reported here at all; moments (BirthMs) are, because
// a moment changes only when the event does, and a reader renders the age
// from it. See server.DriverStatus for the general contract, and its
// Volatile / VolatileExtra fields for how a status that genuinely needs a
// free-running readout declares one.
func hostStatus(st sphost.Status) server.DriverStatus {
	group := strings.Join(st.Groups, ", ")
	detail := st.Broker
	if group != "" {
		detail += " · " + group
	}
	if st.LinkLosses > 0 {
		detail += fmt.Sprintf(" · %d link losses", st.LinkLosses)
	}
	s := server.DriverStatus{
		Kind:      "sparkplug-host",
		Name:      st.HostID,
		Detail:    detail,
		SinceMs:   st.StateOnlineMs,
		LastError: st.LastError,
	}

	online, born, stale := 0, 0, 0
	for _, n := range st.Nodes {
		if n.Online {
			online++
		}
		if n.BirthMs > 0 {
			born++
		}
		// A site that is online but has stopped talking is the fault the
		// message counter used to hint at, named instead of inferred.
		if n.Online && n.Stale {
			stale++
		}
	}
	// error (broker down) → connecting (connected, nothing has birthed) →
	// degraded (a site is dark, or strict discovery saw an unbound metric)
	// → connected.
	switch {
	case !st.Connected:
		s.State = "error"
		s.Message = "Broker unreachable"
		s.SinceMs = 0
	case born == 0:
		s.State = "connecting"
		s.Message = "Connected, waiting for births"
	case st.Degraded:
		s.State = "degraded"
		s.Message = fmt.Sprintf("%d unmanifested metric(s) — re-run the import", st.Unknown)
	case online < len(st.Nodes):
		s.State = "degraded"
		s.Message = fmt.Sprintf("%d of %d sites offline", len(st.Nodes)-online, len(st.Nodes))
	default:
		s.State = "connected"
		s.Message = fmt.Sprintf("Consuming %d sites", len(st.Nodes))
	}

	// Every readout here steps on an EVENT — a site dropping, a rebirth, a
	// sequence gap, a metric nobody manifested — so each one moving is worth
	// a frame. The two that used to be here and are not any more (the total
	// message count, and the age of the last message) stepped on every
	// message instead: "is traffic flowing" is answered better, and at rest,
	// by how many sites have gone stale.
	s.Metrics = []server.DriverMetric{
		{Label: "sites online", Value: float64(online), Text: fmt.Sprintf("%d / %d", online, len(st.Nodes))},
		{Label: "sites stale", Value: float64(stale)},
		{Label: "rebirths", Value: float64(st.Rebirths)},
		{Label: "seq gaps", Value: float64(st.SeqGaps)},
		{Label: "unknown metrics", Value: float64(st.Unknown)},
	}
	if st.WriteDrops > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "write drops", Value: float64(st.WriteDrops)})
	}
	if st.WritesRefused > 0 {
		// Array members stripped from struct writes: Sparkplug array writes
		// are not supported, and an operator should see that they asked.
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "writes refused", Value: float64(st.WritesRefused)})
	}
	if st.QueuedWrites > 0 {
		// Commands waiting for a dark site to come back — a gauge, so it
		// clears itself when the site births and they go out, or they expire.
		s.Metrics = append(s.Metrics, server.DriverMetric{
			Label: "queued writes", Value: float64(st.QueuedWrites)})
	}
	if st.WriteExpired > 0 {
		// Commands held past command-max-age and so never sent.
		s.Metrics = append(s.Metrics, server.DriverMetric{
			Label: "expired writes", Value: float64(st.WriteExpired)})
	}
	for _, n := range st.Nodes {
		s.Devices = append(s.Devices, server.DriverDevice{
			ID:     n.EdgeNode,
			Online: n.Online,
			Detail: nodeDetail(n),
		})
		for _, dv := range n.Devices {
			detail := "offline"
			if dv.Online {
				detail = fmt.Sprintf("%d tags", dv.Metrics)
			}
			s.Devices = append(s.Devices, server.DriverDevice{
				ID:     n.EdgeNode + "/" + dv.ID,
				Online: dv.Online,
				Detail: detail,
			})
		}
	}
	s.Extra = map[string]any{"nodes": nodeRows(st.Nodes)}
	return s
}

// nodeRows projects the host's node table into Extra["nodes"] — the
// structured twin of the flattened Devices list, for the richer per-site
// page docs/design/sparkplug-host.md §11 anticipates.
//
// It is deliberately NOT sphost.NodeStatus itself. That struct carries Seq
// and LastMsgMs, which step on every message the host receives, and marshalling
// it whole was what kept this block on every frame of the Riverbend stream: 55
// nodes × two counters, nested one level down, where no top-level exclusion
// could reach them. Everything here either holds still or moves for a reason
// — the flags an operator acts on, the tag counts, and BirthMs, which is a
// moment rather than an age and so changes only when the site actually
// (re)births.
//
// If a page ever does need per-node freshness on the wire, the way to add it
// is server.DriverStatus.VolatileExtra with the nested path
// ("nodes.*.lastMsgMs"), not by putting a free-runner back in this shape.
func nodeRows(nodes []sphost.NodeStatus) []nodeRow {
	out := make([]nodeRow, 0, len(nodes))
	for _, n := range nodes {
		r := nodeRow{
			Group: n.Group, EdgeNode: n.EdgeNode,
			Online: n.Online, Stale: n.Stale, BdSeq: n.BdSeq,
			BirthMs: n.BirthMs, Metrics: n.Metrics, QueuedWrites: n.QueuedWrites,
			WriteExpired: n.WriteExpired,
		}
		for _, d := range n.Devices {
			r.Devices = append(r.Devices, deviceRow{
				ID: d.ID, Online: d.Online, BirthMs: d.BirthMs, Metrics: d.Metrics,
			})
		}
		out = append(out, r)
	}
	return out
}

// nodeRow is one site in Extra["nodes"]; deviceRow is one of its devices.
// Lower-camel JSON names, like every other field this API puts on the wire.
type nodeRow struct {
	Group        string      `json:"group,omitempty"`
	EdgeNode     string      `json:"edgeNode"`
	Online       bool        `json:"online"`
	Stale        bool        `json:"stale,omitempty"`
	BdSeq        int64       `json:"bdSeq"`
	BirthMs      int64       `json:"birthMs,omitempty"`
	Metrics      int         `json:"metrics"`
	QueuedWrites int         `json:"queuedWrites,omitempty"`
	WriteExpired uint64      `json:"writeExpired,omitempty"`
	Devices      []deviceRow `json:"devices,omitempty"`
}

type deviceRow struct {
	ID      string `json:"id"`
	Online  bool   `json:"online"`
	BirthMs int64  `json:"birthMs,omitempty"`
	Metrics int    `json:"metrics"`
}

// nodeDetail is one site's row text: how many tags it carries, and why it
// is not carrying them if it isn't. Stale is called out separately from
// offline — a node that stopped talking without an NDEATH is a different
// fault (network, broker) from one that said goodbye.
//
// No AGE in here, deliberately. This string is hashed to decide whether the
// whole 13 kB status goes on the wire, and "stale 4s" re-renders every
// second: one sulking site would have put the block on every frame. The
// moments themselves ride Extra["nodes"] (birthMs), where a reader can
// render the age against the status's own observation time.
func nodeDetail(n sphost.NodeStatus) string {
	switch {
	case !n.Online:
		return "offline"
	case n.Stale:
		return fmt.Sprintf("%d tags · stale", n.Metrics)
	default:
		return fmt.Sprintf("%d tags", n.Metrics)
	}
}

// modbusStatus adapts the Modbus driver's health: one DriverDevice row per
// source, driver-wide traffic counters as Volatile metrics, and the
// per-source free-runners (RTT, retries, exceptions) in Extra["sources"]
// named by VolatileExtra — hostStatus's lesson applied from day one, so a
// skid of fifteen sources never puts this block on every frame. Everything
// that is NOT volatile steps on an event an operator acts on: a source
// dropping, parking, a block going Bad, a command queueing for a dark
// device.
func modbusStatus(h modbus.Health) server.DriverStatus {
	s := server.DriverStatus{
		Kind: "modbus",
		Name: "modbus",
	}
	connected, parked, down, blocks, badBlocks, queued := 0, 0, 0, 0, 0, 0
	var dropped uint64
	var lastErr string
	for _, src := range h.Sources {
		blocks += src.Blocks
		badBlocks += src.BadBlocks
		queued += src.QueuedWrites
		dropped += src.DroppedEvents
		switch src.State {
		case "connected":
			connected++
		case "parked":
			parked++
		default: // connecting | error
			down++
		}
		if src.LastError != "" {
			lastErr = src.ID + ": " + src.LastError
		}
		if src.SinceMs > s.SinceMs {
			s.SinceMs = src.SinceMs
		}
	}
	total := len(h.Sources)
	s.Detail = fmt.Sprintf("%d %s · %d %s", total, plural(total, "source"), blocks, plural(blocks, "block"))
	s.LastError = lastErr

	// connected → degraded (a source dark, or a block refused) → error
	// (nothing answers) → connecting/waiting. Parked sources are deliberate
	// and count against nothing.
	switch {
	case down == 0 && badBlocks > 0:
		s.State = "degraded"
		s.Message = fmt.Sprintf("%d %s refused (exception) — check the register map", badBlocks, plural(badBlocks, "block"))
	case down == 0 && connected > 0:
		s.State = "connected"
		s.Message = fmt.Sprintf("Polling %d %s", connected, plural(connected, "source"))
	case down == 0 && parked > 0:
		s.State = "waiting"
		s.Message = "All sources parked (enable tags false)"
	case connected > 0:
		s.State = "degraded"
		s.Message = fmt.Sprintf("%d of %d sources down", down, total)
	case lastErr != "":
		s.State = "error"
		s.Message = "Connect failed — retrying"
	default:
		s.State = "connecting"
		s.Message = fmt.Sprintf("Connecting to %d %s", total, plural(total, "source"))
	}

	s.Metrics = []server.DriverMetric{
		{Label: "sources", Value: float64(total), Text: fmt.Sprintf("%d / %d", connected, total)},
		{Label: "blocks", Value: float64(blocks)},
		{Label: "reads", Value: float64(h.Reads), Volatile: true},
		{Label: "writes", Value: float64(h.Writes), Volatile: true},
		{Label: "errors", Value: float64(h.Errors), Volatile: true},
	}
	if queued > 0 {
		// Commands waiting for a dark source — a gauge that clears itself
		// the moment the source reconnects and they go out.
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "queued writes", Value: float64(queued)})
	}
	if dropped > 0 {
		// Event commands written while their device was offline and dropped
		// at the reconnect rather than sent late (modbus TagBinding.Event).
		// It moves only on a reconnect, so it is no free-runner.
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "late commands dropped", Value: float64(dropped)})
	}

	rows := make([]modbusSourceRow, 0, total)
	for _, src := range h.Sources {
		s.Devices = append(s.Devices, server.DriverDevice{
			ID:     src.ID,
			Online: src.State == "connected",
			Detail: modbusSourceDetail(src),
		})
		rows = append(rows, modbusSourceRow{
			ID: src.ID, Addr: src.Addr, State: src.State, SinceMs: src.SinceMs,
			Blocks: src.Blocks, BadBlocks: src.BadBlocks, QueuedWrites: src.QueuedWrites, DroppedEvents: src.DroppedEvents,
			RTTMs: src.RTTMs, Retries: src.Retries, Exceptions: src.Exceptions,
		})
	}
	s.Extra = map[string]any{"sources": rows}
	// The per-source free-runners: RTT moves with every read, retries and
	// exceptions with every failure burst. They ride whenever the block is
	// sent but never push it onto a delta stream by themselves.
	s.VolatileExtra = []string{"sources.rttMs", "sources.retries", "sources.exceptions"}
	return s
}

// modbusSourceRow is one source in Extra["sources"] — the structured twin of
// the flattened Devices list. Lower-camel JSON names, like every other field
// this API puts on the wire.
type modbusSourceRow struct {
	ID           string `json:"id"`
	Addr         string `json:"addr"`
	State        string `json:"state"`
	SinceMs      int64  `json:"sinceMs,omitempty"`
	Blocks       int    `json:"blocks"`
	BadBlocks    int    `json:"badBlocks,omitempty"`
	QueuedWrites int    `json:"queuedWrites,omitempty"`
	// DroppedEvents: event commands dropped at a reconnect, never sent late.
	DroppedEvents uint64  `json:"droppedEvents,omitempty"`
	RTTMs         float64 `json:"rttMs,omitempty"`
	Retries       uint64  `json:"retries,omitempty"`
	Exceptions    uint64  `json:"exceptions,omitempty"`
}

// modbusSourceDetail is one source's row text. Categorical on purpose — no
// ages, nothing that re-renders on its own (see hostStatus's block comment).
func modbusSourceDetail(src modbus.SourceHealth) string {
	switch src.State {
	case "connected":
		if src.BadBlocks > 0 {
			return fmt.Sprintf("%d %s · %d refused", src.Blocks, plural(src.Blocks, "block"), src.BadBlocks)
		}
		if src.QueuedWrites > 0 {
			return fmt.Sprintf("%d %s · %d queued", src.Blocks, plural(src.Blocks, "block"), src.QueuedWrites)
		}
		return fmt.Sprintf("%d %s", src.Blocks, plural(src.Blocks, "block"))
	case "parked":
		return "parked"
	case "error":
		return "error — retrying"
	default:
		return "connecting"
	}
}

// opcuaClientStatus adapts the OPC UA client driver's health: one row for
// the server it polls (it is one session), the negotiated security in
// Detail, the free-runners (RTT, retries, traffic) Volatile so a healthy
// session never puts the block on a delta frame by itself. Kind "opcua-client" —
// the server this project itself serves is "opcua-server" (opcuaStatus).
func opcuaClientStatus(h opcua.Health) server.DriverStatus {
	s := server.DriverStatus{
		Kind:      "opcua-client",
		Name:      h.Name,
		Detail:    h.Endpoint,
		SinceMs:   h.SinceMs,
		LastError: h.LastError,
	}
	if h.Policy != "" {
		s.Detail = fmt.Sprintf("%s · %s/%s", h.Endpoint, h.Policy, h.Mode)
	}
	switch {
	case h.State == "connected" && h.BadTags > 0:
		s.State = "degraded"
		s.Message = fmt.Sprintf("%d of %d %s refused by the server — check node ids and namespaces", h.BadTags, h.Tags, plural(h.Tags, "tag"))
	case h.State == "connected":
		s.State = "connected"
		verb := "Polling"
		if h.ReadMode == opcua.ReadModeSubscribe {
			verb = "Subscribed to"
		}
		s.Message = fmt.Sprintf("%s %d %s in %d %s", verb, h.Tags, plural(h.Tags, "tag"), h.Classes, plural(h.Classes, "scan class"))
	case h.LastError != "":
		s.State = "error"
		s.Message = "Connect failed — retrying"
	default:
		s.State = "connecting"
		s.Message = "Connecting to " + h.Endpoint
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags), Text: fmt.Sprintf("%d / %d", h.Tags-h.BadTags, h.Tags)},
		{Label: "rtt ms", Value: h.RTTMs, Volatile: true},
		{Label: "reads", Value: float64(h.Reads), Volatile: true},
		{Label: "writes", Value: float64(h.Writes), Volatile: true},
		{Label: "errors", Value: float64(h.Errors), Volatile: true},
	}
	if h.ReadMode == opcua.ReadModeSubscribe {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "notifications", Value: float64(h.Notifications), Volatile: true})
	}
	if h.QueuedWrites > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "queued writes", Value: float64(h.QueuedWrites)})
	}
	if h.DroppedEvents > 0 {
		// Event commands written while the server was unreachable and
		// dropped at the reconnect rather than sent late (opcua
		// TagBinding.Event). It moves only on a reconnect: no free-runner.
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "late commands dropped", Value: float64(h.DroppedEvents)})
	}
	s.Devices = []server.DriverDevice{{ID: h.Name, Online: h.State == "connected", Detail: opcuaClientDetail(h)}}
	s.Extra = map[string]any{"policy": h.Policy, "mode": h.Mode, "maxNodes": h.MaxNodes, "retries": h.Retries, "readMode": h.ReadMode}
	if len(h.RevisedMs) > 0 {
		s.Extra["publishingMs"] = h.RevisedMs // as the server revised each class's interval
	}
	s.VolatileExtra = []string{"retries"}
	return s
}

func opcuaClientDetail(h opcua.Health) string {
	switch h.State {
	case "connected":
		if h.BadTags > 0 {
			return fmt.Sprintf("%d %s · %d refused", h.Tags, plural(h.Tags, "tag"), h.BadTags)
		}
		if h.QueuedWrites > 0 {
			return fmt.Sprintf("%d %s · %d queued", h.Tags, plural(h.Tags, "tag"), h.QueuedWrites)
		}
		return fmt.Sprintf("%d %s", h.Tags, plural(h.Tags, "tag"))
	case "error":
		return "error — retrying"
	default:
		return "connecting"
	}
}

// plural appends an s for n ≠ 1 — status text reads as a sentence.
func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	if strings.HasSuffix(word, "s") {
		return word + "es" // scan class → scan classes
	}
	return word + "s"
}

// opcuaStatus adapts the OPC UA server's health: one row, listening or
// not, with what the clients are watching. Subscriptions and monitored
// items change only when a client (re)connects, so they are not volatile.
func opcuaStatus(st opcuaserver.Status) server.DriverStatus {
	s := server.DriverStatus{
		Kind:      "opcua-server",
		Name:      "OPC UA",
		Detail:    st.Endpoint,
		SinceMs:   st.SinceMs,
		LastError: st.LastError,
	}
	switch {
	case st.Listening:
		s.State = "connected"
		s.Message = fmt.Sprintf("Serving %d %s · %d %s, %d monitored %s",
			st.Tags, plural(st.Tags, "tag"), st.Subscriptions, plural(st.Subscriptions, "subscription"), st.MonitoredItems, plural(st.MonitoredItems, "item"))
	case st.LastError != "":
		s.State = "error"
		s.Message = "Not listening — " + st.LastError
	default:
		s.State = "offline"
		s.Message = "Not started"
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(st.Tags)},
		{Label: "subscriptions", Value: float64(st.Subscriptions)},
		{Label: "monitored items", Value: float64(st.MonitoredItems)},
		{Label: "writes", Value: float64(st.Writes)},
		{Label: "writes refused", Value: float64(st.WritesRefused)},
	}
	// Writable only when opcua.writable opens something, and then only to
	// a trusted client on a SignAndEncrypt channel, or to anyone at all on
	// the None endpoint with opcua.anonymous-writes.
	access := "read-only"
	if len(st.Writable) > 0 {
		access = "writable by trusted clients"
		if st.AnonymousWrites {
			access = "writable by anonymous clients"
		}
	}
	s.Extra = map[string]any{"endpoint": st.Endpoint, "access": access, "writes": st.Writes, "writesRefused": st.WritesRefused}
	if len(st.Writable) > 0 {
		s.Extra["writable"] = st.Writable
	}
	if st.AnonymousWrites {
		s.Extra["anonymousWrites"] = true
	}
	// The card shows Message, not Extra: a server any client may write
	// says so where the dashboard looks (only when the switch opens
	// something; with nothing writable it is read-only, as the row says).
	if st.AnonymousWrites && len(st.Writable) > 0 && s.State == "connected" {
		s.Message += " · writable by anonymous clients"
	}
	if st.Standby {
		s.Extra["standby"] = true
	}
	if st.CertThumbprint != "" {
		s.Extra["certThumbprint"] = st.CertThumbprint
		s.Extra["certExpiresMs"] = st.CertExpiresMs
	}
	if st.CertWarning != "" {
		s.Extra["certWarning"] = st.CertWarning
		if s.State == "connected" {
			s.Message += " · " + st.CertWarning
		}
	}
	return s
}

func sparkplugStatus(st sparkplug.Status) server.DriverStatus {
	s := server.DriverStatus{
		Kind:      "sparkplug",
		Name:      st.Group + "/" + st.EdgeNode,
		Detail:    st.Broker,
		SinceMs:   st.BornMs,
		LastError: "",
	}
	// State machine over the real Sparkplug flags — the human sentence
	// mirrors tentacle's store-forward banner reasoning.
	switch {
	case st.Standby && !st.Connected:
		s.State = "offline"
		s.Message = "Standby: only the redundant pair's leader holds the edge node session"
		s.SinceMs = 0
	case !st.Connected:
		s.State = "error"
		s.Message = "Broker unreachable"
		s.SinceMs = 0
	case st.PrimaryHost != "" && !st.HostOnline:
		s.State = "waiting"
		if st.PrimaryHostSeen {
			s.Message = fmt.Sprintf("Waiting for primary host %q (offline)", st.PrimaryHost)
		} else {
			s.Message = fmt.Sprintf("Waiting for primary host %q to announce", st.PrimaryHost)
		}
	case !st.Born:
		s.State = "connecting"
		s.Message = "Connected, publishing birth"
	default:
		s.State = "connected"
		s.Message = fmt.Sprintf("Publishing · bdSeq %d", st.BdSeq)
	}
	// messages and seq free-run with every publish; bdSeq does not — it
	// steps on a rebirth, which is exactly a change worth a frame.
	s.Metrics = []server.DriverMetric{
		{Label: "messages", Value: float64(st.Msgs), Volatile: true},
		{Label: "bdSeq", Value: float64(st.BdSeq)},
		{Label: "seq", Value: float64(st.Seq), Volatile: true},
	}
	if st.LastPubMs > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{
			Label: "last publish",
			AtMs:  st.LastPubMs,
			Text:  agoText(st.LastPubMs),
		})
	}
	if st.DeviceDeathDelayMs > 0 {
		d := time.Duration(st.DeviceDeathDelayMs) * time.Millisecond
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "DDEATH held", Value: d.Seconds(), Text: d.String()})
		var held []string
		for _, dev := range st.Devices {
			if dev.DeathHeld {
				held = append(held, dev.ID)
			}
		}
		if len(held) > 0 {
			s.Metrics = append(s.Metrics, server.DriverMetric{Label: "devices held", Value: float64(len(held)), Text: strings.Join(held, ", ")})
		}
	}
	if sf := st.StoreForward; sf != nil {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "buffered", Value: float64(sf.Buffered), Text: fmt.Sprintf("%d / %d", sf.Buffered, sf.Max)})
		if sf.Buffered > 0 && s.State == "connected" {
			s.State = "degraded"
			s.Message = fmt.Sprintf("Draining %d buffered messages", sf.Buffered)
		}
	}
	for _, d := range st.Devices {
		detail := "offline"
		if d.Online {
			detail = fmt.Sprintf("%d tags", d.Tags)
		}
		s.Devices = append(s.Devices, server.DriverDevice{ID: d.ID, Online: d.Online, Detail: detail})
	}
	s.Extra = map[string]any{
		"born":        st.Born,
		"primaryHost": st.PrimaryHost,
	}
	return s
}

// agoText renders an epoch-ms timestamp as a COMPACT, fixed-width-ish
// freshness for a status tile — no "ago" (the tile's LAST POLL / LAST
// PUBLISH label already means that), so it fits one line and never wraps
// (a wrapping value would reflow the card every time it ticked).
func agoText(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	d := time.Since(time.UnixMilli(ms))
	switch {
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds()) // 0.4s
	case d < time.Minute:
		return fmt.Sprintf("%.0fs", d.Seconds()) // 42s
	case d < time.Hour:
		return fmt.Sprintf("%.0fm", d.Minutes()) // 5m
	default:
		return fmt.Sprintf("%.0fh", d.Hours()) // 2h
	}
}

// plcnextStatus is the one-row status of the controller's own I/O: the
// route (the firmware's socket, or the in-process shim's page), whether
// BusConductor has the bus up, image sizes and round trip — and on
// transport shm the shim's own cycle: input age, lateness, the output
// generation it has applied.
func plcnextStatus(h plcnext.Health) server.DriverStatus {
	detail := h.Socket
	if h.Transport == plcnext.TransportShm {
		detail = "shm " + h.Shm
	}
	s := server.DriverStatus{Kind: "plcnext", Name: "plcnext", Detail: detail, LastError: h.LastError}
	switch {
	case h.Connected && h.Degraded != "":
		s.State, s.Message = "error", h.Degraded
	case h.Connected && h.Configured && h.Running:
		s.State, s.Message = "connected", fmt.Sprintf("Axioline bus running, %d module(s)", h.Modules)
	case h.Connected && h.Configured:
		s.State, s.Message = "error", fmt.Sprintf("Axioline bus configured (%d module(s)) but not running: inputs are Bad", h.Modules)
	case h.Connected:
		s.State, s.Message = "connecting", "Configuring the Axioline bus"
	case h.LastError != "":
		s.State, s.Message = "error", "Not connected to the firmware"
	default:
		s.State, s.Message = "connecting", "Connecting to the firmware"
	}
	if h.Shim != nil && h.Shim.Watchdog {
		s.State, s.Message = "error", "The shim's output watchdog lapsed: outputs are driven to zero"
	}
	// The write gate (a hung or starved scan, #858): nothing is written.
	switch {
	case h.GateHolds:
		s.State, s.Message = "error", "Write gate closed: outputs held (no safe state: no output watchdog on this route)"
	case h.GateClosed:
		s.State, s.Message = "error", "Write gate closed: nothing is written; the shim's watchdog drives the outputs to zero"
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags)},
		{Label: "reads", Value: float64(h.Reads), Volatile: true},
		{Label: "writes", Value: float64(h.Writes), Volatile: true},
		{Label: "errors", Value: float64(h.Errors)},
		{Label: "rtt", Value: float64(h.RTTus) / 1000, Text: fmt.Sprintf("%.2f ms", float64(h.RTTus)/1000), Volatile: true},
		{Label: "i/o bytes", Value: float64(h.InBytes), Text: fmt.Sprintf("%d / %d", h.InBytes, h.OutBytes)},
	}
	// The card's tiles hold about nine characters of value and ten of
	// label, so each shim fact is a short value under its own label;
	// `naut plcnext shm` has the long form.
	if sh := h.Shim; sh != nil {
		sched := "normal"
		if sh.FIFO {
			sched = "FIFO"
		}
		latePct := 0.0
		if sh.Cycles > 0 {
			latePct = 100 * float64(sh.Late) / float64(sh.Cycles)
		}
		// The shim reads the outputs a cycle after this driver writes them,
		// so one generation behind is current.
		applied := "current"
		if sh.Written > sh.Applied+1 {
			applied = fmt.Sprintf("%d behind", sh.Written-sh.Applied)
		}
		s.Metrics = append(s.Metrics,
			server.DriverMetric{Label: "input age", Value: float64(sh.InputAgeUs) / 1000, Text: fmt.Sprintf("%.2f ms", float64(sh.InputAgeUs)/1000), Volatile: true},
			server.DriverMetric{Label: "shim cycle", Value: float64(sh.PeriodUs) / 1000, Text: fmt.Sprintf("%g ms", float64(sh.PeriodUs)/1000)},
			server.DriverMetric{Label: "shim sched", Value: 0, Text: sched},
			server.DriverMetric{Label: "shim late", Value: latePct, Text: fmt.Sprintf("%.2f %%", latePct), Volatile: true},
			server.DriverMetric{Label: "shim worst", Value: float64(sh.WorstUs) / 1000, Text: fmt.Sprintf("%.1f ms", float64(sh.WorstUs)/1000), Volatile: true},
			server.DriverMetric{Label: "outputs", Value: float64(sh.Written - min(sh.Applied, sh.Written)), Text: applied, Volatile: true},
		)
		if sh.Held > 0 {
			s.Metrics = append(s.Metrics, server.DriverMetric{Label: "held reads", Value: float64(sh.Held), Volatile: true})
		}
	}
	s.Metrics = append(s.Metrics, outageMetrics(h.Outages, h.WatchdogTrips)...)
	return s
}

// outageMetrics are the counts a program reads through a driver's status
// tags (<id>__Outages, <id>__WatchdogTrips), shown once there is one.
func outageMetrics(outages, trips uint64) []server.DriverMetric {
	var out []server.DriverMetric
	if outages > 0 {
		out = append(out, server.DriverMetric{Label: "outages", Value: float64(outages)})
	}
	if trips > 0 {
		out = append(out, server.DriverMetric{Label: "wd trips", Value: float64(trips)})
	}
	return out
}

// optommpStatus is the one-row status of a groov chassis: the processor
// and firmware, whether every bound slot holds the module the manifest
// names, and what a scan costs.
// siemensStatus adapts the siemens driver's health (#1500): one row for
// the CPU. __Online is the state; RUN or STOP, and why __Run cannot be
// read, are in the message; the counters that move every round are
// Volatile, so a healthy driver never puts the block on a delta frame by
// itself.
func siemensStatus(h live.DriverHealth) server.DriverStatus {
	s := server.DriverStatus{Kind: "siemens", Name: h.Name, Detail: h.Host, SinceMs: h.SinceMs, LastError: h.LastError}
	mode := strings.ToUpper(h.Mode)
	if mode == "" {
		mode = "mode unknown"
	}
	switch {
	case h.NoPassword != "":
		s.State, s.Message = "error", h.NoPassword
	case h.LoginRefused != "":
		s.State, s.Message = "error", h.LoginRefused
	case h.Online && h.WritesHeld != "" && h.Queued > 0:
		// Commands wait for RUN (or for the mode to be read): what the
		// program asked for is not reaching the CPU.
		s.State = "degraded"
		s.Message = fmt.Sprintf("%s · writes held: %s (%d queued)", mode, h.WritesHeld, h.Queued)
	case h.Online && h.RunError != "":
		s.State, s.Message = "degraded", h.RunError
	case h.Online && h.Failing > 0:
		s.State = "degraded"
		s.Message = fmt.Sprintf("%s · %d of %d %s refused by the CPU — check the symbols", mode, h.Failing, h.Tags, plural(h.Tags, "tag"))
	case h.Online:
		s.State = "connected"
		classes := "scan class"
		if h.Classes != 1 {
			classes = "scan classes"
		}
		s.Message = fmt.Sprintf("%s · reading %d %s in %d %s", mode, h.Tags, plural(h.Tags, "tag"), h.Classes, classes)
		if h.Outputs > 0 {
			s.Message += fmt.Sprintf(", writing %d", h.Outputs)
		}
		if h.WriteErrors > 0 && h.LastWriteError != "" {
			s.State = "degraded"
			s.Message += " · " + h.LastWriteError
		}
	case h.LastError != "":
		s.State, s.Message = "error", "Not answering — retrying"
	default:
		s.State, s.Message = "connecting", "Connecting to "+h.Host
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags), Text: fmt.Sprintf("%d / %d", h.Tags-h.Failing, h.Tags)},
		{Label: "round ms", Value: h.LastRoundMs, Volatile: true},
		{Label: "longest round ms", Value: h.MaxRoundMs}, // a new connection's handshake included
		{Label: "last login ms", Value: h.LastLoginMs},
		{Label: "polls", Value: float64(h.Polls), Volatile: true},
		{Label: "poll errors", Value: float64(h.PollErrors)},
		{Label: "timeouts", Value: float64(h.Timeouts)},
		{Label: "overruns", Value: float64(h.Overruns)},
		{Label: "reconnects", Value: float64(h.Reconnects)},
	}
	if h.Outputs > 0 {
		s.Metrics = append(s.Metrics,
			server.DriverMetric{Label: "writes", Value: float64(h.Writes), Volatile: true},
			server.DriverMetric{Label: "write errors", Value: float64(h.WriteErrors)},
			server.DriverMetric{Label: "queued", Value: float64(h.Queued)},
			server.DriverMetric{Label: "reasserts", Value: float64(h.Reasserts)},
			server.DriverMetric{Label: "longest write ms", Value: h.MaxWriteMs},
		)
	}
	if h.DroppedEvents > 0 {
		// Event commands dropped rather than sent late or twice (siemens
		// Tag.Event). It moves only when a hold ends or a write request
		// fails: no free-runner.
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "late commands dropped", Value: float64(h.DroppedEvents)})
	}
	s.Devices = []server.DriverDevice{{ID: h.Name, Online: h.Online, Detail: mode}}
	return s
}

func optommpStatus(h optommp.Health) server.DriverStatus {
	s := server.DriverStatus{Kind: "optommp", Name: h.Host, LastError: h.LastError}
	s.Detail = fmt.Sprintf("%s:%d", h.Host, h.Port)
	if h.Unit != "" {
		s.Detail = fmt.Sprintf("%s · firmware %s · %s", h.Unit, h.Firmware, s.Detail)
	}
	switch {
	case h.Mode == "standby (watchdog)":
		// No session on purpose (#626): the leader alone feeds the unit's
		// watchdog, so a leader that loses the unit lets it trip.
		s.State, s.Message = "waiting", "Standby: not polling, so only the leader feeds the unit's watchdog"
	case h.Connected && h.Faults != "":
		s.State, s.Message = "error", h.Faults
	case h.Connected && h.FedWatchdogMs > 0:
		// A polling standby feeds a watchdog the manifest does not name
		// (#626): a leader that loses the unit will not let it trip.
		s.State, s.Message = "degraded", fmt.Sprintf("Standby polling feeds the unit's %d ms watchdog, which the manifest does not set: a leader that loses the unit will not let it trip. Set watchdog: in the manifest.", h.FedWatchdogMs)
	case h.Connected:
		s.State, s.Message = "connected", fmt.Sprintf("%d module(s) as imported, %d of %d tags bad", h.Modules, h.BadTags, h.Tags)
	case h.LastError != "":
		s.State, s.Message = "error", "Not connected to the processor"
	default:
		s.State, s.Message = "connecting", "Connecting to the processor"
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags)},
		{Label: "bad", Value: float64(h.BadTags)},
		{Label: "reads", Value: float64(h.Reads), Volatile: true},
		{Label: "writes", Value: float64(h.Writes), Volatile: true},
		{Label: "errors", Value: float64(h.Errors)},
	}
	switch h.Mode {
	case "stream":
		s.Metrics = append(s.Metrics,
			server.DriverMetric{Label: "stream", Value: float64(h.GapMaxUs) / 1000, Text: fmt.Sprintf("every %s, longest gap %.1f ms", h.Stream, float64(h.GapMaxUs)/1000), Volatile: true},
			server.DriverMetric{Label: "late", Value: float64(h.Late)})
	default:
		how := ""
		if h.Mode == "custom area" {
			how = " through the custom area"
		}
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "scan", Value: float64(h.ScanUs) / 1000,
			Text: fmt.Sprintf("%.2f ms, %d request(s) every %s%s", float64(h.ScanUs)/1000, h.Requests, h.ScanRate, how), Volatile: true})
		if h.WakeMaxUs > 0 {
			s.Metrics = append(s.Metrics, server.DriverMetric{Label: "wake", Value: float64(h.WakeP99Us) / 1000,
				Text: fmt.Sprintf("p99 ≤ %.2f ms, max %.2f ms late", float64(h.WakeP99Us)/1000, float64(h.WakeMaxUs)/1000), Volatile: true})
		}
	}
	if h.ScanMaxUs > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "scan p99", Value: float64(h.ScanP99Us) / 1000,
			Text: fmt.Sprintf("p99 ≤ %.2f ms, max %.2f ms", float64(h.ScanP99Us)/1000, float64(h.ScanMaxUs)/1000), Volatile: true})
	}
	if h.Priority > 0 {
		text := fmt.Sprintf("SCHED_FIFO %d", h.Priority)
		if h.SchedError != "" {
			text = "REFUSED — " + h.SchedError
		}
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "priority", Value: float64(h.Priority), Text: text})
	}
	if h.WatchdogMs > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "watchdog", Value: float64(h.WatchdogMs),
			Text: fmt.Sprintf("%d ms, %d of %d bound outputs have a watchdog value", h.WatchdogMs, h.Armed, h.Armable)})
	}
	s.Metrics = append(s.Metrics, outageMetrics(h.Outages, h.WatchdogTrips)...)
	return s
}

// replayStatus is a recording being played back. Only what changes when
// someone acts is in it (speed, pause, a loaded or failed recording); the
// clock's position moves every scan, so it rides as a Volatile metric and
// never pushes the block onto a delta stream by itself.
func replayStatus(h replay.Health) server.DriverStatus {
	s := server.DriverStatus{Kind: "replay", Name: "replay", Detail: h.History, LastError: h.LastError}
	switch {
	case h.Loaded && h.Paused:
		s.State, s.Message = "connected", "Paused"
	case h.Loaded:
		s.State, s.Message = "connected", fmt.Sprintf("Replaying at %g×", h.Speed)
	case h.LastError != "":
		s.State, s.Message = "error", "Recording not loaded"
	default:
		s.State, s.Message = "connecting", "Loading the recording"
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags), Text: fmt.Sprintf("%d / %d recorded", h.Matched, h.Tags)},
		{Label: "series", Value: float64(h.Series)},
		{Label: "speed", Value: h.Speed},
	}
	if h.Loaded {
		s.Metrics = append(s.Metrics,
			server.DriverMetric{Label: "at", Value: float64(h.AtS), Text: time.Unix(h.AtS, 0).UTC().Format("2006-01-02 15:04Z"), Volatile: true},
			server.DriverMetric{Label: "loops", Value: float64(h.Loops), Volatile: true})
	}
	return s
}

// profinetDeviceStatus is nautilus as a PROFINET IO device: whether a PLC
// holds an AR and exchanges data, whether it is in run, and whether the
// data we provide is valid (the write gate and the program's first push).
func profinetDeviceStatus(h profinet.DeviceHealth) server.DriverStatus {
	s := server.DriverStatus{Kind: "profinet-device", Name: h.Station, LastError: h.LastError, SinceMs: h.SinceMs}
	s.Detail = fmt.Sprintf("station %s on %s", h.Station, h.Interface)
	switch {
	case h.State == "error":
		s.State, s.Message = "error", "Not on the network: "+h.LastError
	case h.State == "standby":
		// A redundant standby is silent on purpose: no socket, no DCP.
		s.State, s.Message = "waiting", "Standby: silent on the network; the leader is the device"
	case h.State != "running":
		s.State, s.Message = "connecting", "Opening the interface"
	case h.AR == "data" && h.ControllerState == "run" && h.Diff == 0 && h.InputsValid:
		s.State, s.Message = "connected", fmt.Sprintf("Exchanging data with %s (run)", h.Controller)
	case h.AR == "data":
		why := []string{}
		if h.ControllerState != "run" {
			why = append(why, "the controller is in "+h.ControllerState)
		}
		if h.Diff > 0 {
			why = append(why, fmt.Sprintf("%d module(s) differ from the layout", h.Diff))
		}
		if !h.InputsValid {
			why = append(why, "our data is marked invalid (write gate closed, or no full push yet)")
		}
		s.State, s.Message = "degraded", fmt.Sprintf("AR with %s: %s", h.Controller, strings.Join(why, "; "))
	case h.AR == "startup":
		s.State, s.Message = "connecting", fmt.Sprintf("AR with %s starting up", h.Controller)
	default:
		s.State, s.Message = "waiting", "Waiting for a PLC to connect"
	}
	// Only refusals and aborts are errors; "AR from …" is news, not one.
	if ev := h.LastEvent; s.LastError == "" && (strings.Contains(ev, "refused") || strings.Contains(ev, "stopped") || strings.Contains(ev, "aborted") || strings.Contains(ev, "fragmented")) {
		s.LastError = ev
	}
	s.Metrics = []server.DriverMetric{
		{Label: "tags", Value: float64(h.Tags)},
		{Label: "bad", Value: float64(h.BadTags)},
		{Label: "ARs", Value: float64(h.ARs)},
		{Label: "aborts", Value: float64(h.Aborts)},
		{Label: "frames", Value: float64(h.OutputFrames), Volatile: true},
	}
	if h.RefusedARs > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "refused ARs", Value: float64(h.RefusedARs)})
	}
	if h.SetIPRefused > 0 {
		s.Metrics = append(s.Metrics, server.DriverMetric{Label: "refused Set IP", Value: float64(h.SetIPRefused)})
	}
	return s
}
