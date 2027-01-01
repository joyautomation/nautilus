// status.go is the driver's health snapshot: what internal/project's
// DriverStatus adapter renders on /api/drivers. Discovered() — the other half
// of the reporting surface — lives in state.go beside the discovery bookkeeping
// it reads.
//
// OWNED BY B3.

package host

import "github.com/joyautomation/nautilus/sparkplug"

// Status returns the driver's health: broker identity, connection state, the
// monotonic counters, and one row per edge node. The per-node rows are what
// give the HMI its comms-status page with zero HMI changes — they adapt
// straight onto server.DriverDevice.
func (d *Driver) Status() Status {
	// Both take a lock of their own, so gather them before taking d.mu —
	// queuedDepths and expiredCounts take wmu, and wmu and d.mu are never nested.
	depths := d.queuedDepths()
	expired := d.expiredCounts()
	nodes := d.nodeStatuses()
	queued := 0
	for _, n := range depths {
		queued += n
	}
	gone := uint64(0)
	for _, n := range expired {
		gone += n
	}
	for i := range nodes {
		nodes[i].QueuedWrites = depths[nodes[i].EdgeNode]
		nodes[i].WriteExpired = expired[nodes[i].EdgeNode]
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	st := Status{
		Broker:        sparkplug.ShownBrokerURL(d.cfg.BrokerURL),
		HostID:        d.cfg.HostID,
		Groups:        append([]string(nil), d.groups...),
		Connected:     d.connected,
		Msgs:          d.stats.Msgs,
		Rebirths:      d.stats.Rebirths,
		SeqGaps:       d.stats.SeqGaps,
		WriteDrops:    d.stats.WriteDrops + d.cmdDrops.Load(),
		WriteQueued:   d.stats.WriteQueued,
		WritesRefused: d.stats.WritesRefused,
		LinkLosses:    d.stats.LinkLosses,
		LastLinkLoss:  d.lastLoss,
		QueuedWrites:  queued,
		WriteExpired:  gone,
		Unknown:       len(d.unknown),
		Degraded:      d.degraded,
		Nodes:         nodes,
	}
	if d.connected {
		// The STATE birth timestamp — the same value the will carries, so a
		// consumer can correlate the certificate it sees with this session.
		st.StateOnlineMs = d.sessionTS
	}
	if d.lastErr != nil {
		st.LastError = d.lastErr.Error()
	}
	return st
}
