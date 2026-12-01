package modbus

import (
	"fmt"
	"sort"
	"time"
)

// linkGroups are the sources of the driver by the host:port they share one
// connection on (linkKey), in source order, for the keys that carry more
// than one source.
func (d *Driver) linkGroups() map[string][]*source {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	all := map[string][]*source{}
	for _, s := range d.sources {
		k := linkKey(s.cfg)
		all[k] = append(all[k], s)
	}
	for k, g := range all {
		if len(g) < 2 {
			delete(all, k)
		}
	}
	return all
}

// LinkHosts is the sources of the driver by the host:port they use, every
// host, so naut check can see a host two drivers use (their connections are
// not shared: a device that allows one connection is refused the second).
func (d *Driver) LinkHosts() map[string][]string {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	out := map[string][]string{}
	for _, s := range d.sources {
		k := linkKey(s.cfg)
		out[k] = append(out[k], s.cfg.ID)
	}
	return out
}

// NeighbourTimeouts is, for each source on a connection shared with
// another source, the largest request timeout of the others on it: a
// write of that source may wait that long for the line (naut check
// compares it with a redundant pair's send budget).
func (d *Driver) NeighbourTimeouts() map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, g := range d.linkGroups() {
		for _, s := range g {
			var worst time.Duration
			for _, o := range g {
				if o != s && o.cfg.Timeout > worst {
					worst = o.cfg.Timeout
				}
			}
			out[s.cfg.ID] = worst
		}
	}
	return out
}

// Warnings are what naut check says about sources that share a connection:
// retry bounds that differ (the link uses the smallest of each), and a
// keep-alive rewrite that comes round faster than another source's request
// timeout (the rewrite may wait that long behind the neighbour's request).
func (d *Driver) Warnings() []string {
	groups := d.linkGroups()
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		g := groups[k]
		out = append(out, retryDisagreement(k, g)...)
		for _, s := range g {
			for _, rw := range s.rewrites {
				for _, o := range g {
					if o != s && rw.period < o.cfg.Timeout {
						out = append(out, fmt.Sprintf("source %s: tag %s rewrites every %s, less than source %s's request timeout of %s on the one connection to %s they share: a rewrite can wait that long behind a request that gets no answer; lengthen the rewrite or shorten that timeout", s.cfg.ID, rw.name, rw.period, o.cfg.ID, o.cfg.Timeout, k))
						break
					}
				}
			}
		}
	}
	return out
}

// retryDisagreement names, for the sources of one connection, the pair
// that set the smallest and the largest value of RetryMin and of RetryMax
// when those differ.
func retryDisagreement(key string, g []*source) []string {
	var out []string
	for _, f := range []struct {
		name string
		of   func(*source) time.Duration
	}{
		{"retrymin", func(s *source) time.Duration { return s.cfg.RetryMin }},
		{"retrymax", func(s *source) time.Duration { return s.cfg.RetryMax }},
	} {
		lo, hi := g[0], g[0]
		for _, s := range g[1:] {
			if f.of(s) < f.of(lo) {
				lo = s
			}
			if f.of(s) > f.of(hi) {
				hi = s
			}
		}
		if f.of(lo) != f.of(hi) {
			out = append(out, fmt.Sprintf("sources %s (%s %s) and %s (%s %s) share one connection to %s and set it differently: the connection retries on the smaller (%s); set the same value on every source of one host", lo.cfg.ID, f.name, f.of(lo), hi.cfg.ID, f.name, f.of(hi), key, f.of(lo)))
		}
	}
	return out
}
