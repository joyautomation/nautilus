package logixd

// Browse: every controller path an agent knows, and whether it is real.
//
// Two sources, neither enough alone:
//
//   - FT Linx's saved topology (CommPaths). It names the controller, but it
//     is SAVED: a swapped controller or emulator keeps its old row, old
//     chassis and old name, until someone browses again in the FT Linx GUI.
//     And it lists a controller only in a slot (driver\address\port\slot),
//     so a chassis-less controller reached as driver\address never shows.
//   - The agent's LOGIXD_COMM_ALLOW list (Health). These are the paths the
//     agent may reach at all, and the only ones it may change a controller
//     through; they are rows in their own right.
//
// Each row's first hop (the IP address after the driver) is asked with one
// ListIdentity through the agent (identity.go), and the answer is compared
// with what FT Linx saved there. That proves the device AT THE ADDRESS, not
// the controller in a slot behind it, and never a project name: the status
// says only that, and the controller name stays "saved by FT Linx".

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Row statuses.
const (
	// StatusLive: something answered at the first hop and, where FT Linx
	// saved a device there, it is that device (vendor, product, serial).
	StatusLive = "live"
	// StatusStale: FT Linx saved one device at the address and a different
	// one answers there now. The saved row (its chassis, slot, controller
	// name) describes hardware that is gone from that address.
	StatusStale = "stale"
	// StatusNoAnswer: the agent asked and nothing answered with an identity.
	StatusNoAnswer = "no-answer"
	// StatusNotProbed: the agent was not asked (or refused): the address is
	// not one it may probe, the path has no IP address, or the agent is too
	// old to probe.
	StatusNotProbed = "not-probed"
)

// What the agent allows through a path.
const (
	AccessReadWrite = "read-write"
	AccessReadOnly  = "read-only"
	AccessRefused   = "refused"
)

// Row sources.
const (
	SourceAllowlist = "allowlist"
	SourceFTLinx    = "ftlinx"
)

// BrowseRow is one comm path.
type BrowseRow struct {
	Path string `json:"path"`
	// Sources is where the path came from: "allowlist", "ftlinx" or both.
	Sources []string `json:"sources"`
	// Controller and Catalog are as FT Linx SAVED them; a live status does
	// not make them current.
	Controller string `json:"controller,omitempty"`
	Catalog    string `json:"catalog,omitempty"`
	// Address is the first hop, the address that was (or would be) asked.
	Address string `json:"address,omitempty"`
	// Access is what the agent lets nautilus do through this path
	// (tools/logixd/CommGuard.cs): AccessReadWrite for a path in its
	// allowlist, AccessRefused for any other path when it has one (reads
	// too), AccessReadOnly for every path when it has none.
	Access string `json:"access"`
	Status string `json:"status"`
	// Detail says why, in words.
	Detail string `json:"detail"`
	// Saved is the device FT Linx saved at Address; Answer is the one that
	// answered there.
	Saved  *Identity `json:"saved,omitempty"`
	Answer *Identity `json:"answer,omitempty"`
}

// Browsed is a whole browse.
type Browsed struct {
	Rows []BrowseRow `json:"rows"`
	// Allowlist is the agent's LOGIXD_COMM_ALLOW as it reports it.
	Allowlist []string `json:"allowlist"`
	// Warnings are sources that could not be read; the rows from the
	// others are still there.
	Warnings []string `json:"warnings,omitempty"`
}

// browseConcurrency caps ListIdentity requests in flight from one browse.
// The agent has its own cap; this one keeps a long FT Linx list from
// queueing every request on it at once.
const browseConcurrency = 4

// Browse lists every path the agent knows and asks each first hop who is
// there.
func (c *Client) Browse(ctx context.Context) (Browsed, error) {
	h, err := c.Health(ctx)
	if err != nil {
		return Browsed{}, err
	}
	b := Browsed{Allowlist: h.CommAllowlist, Rows: []BrowseRow{}}
	if b.Allowlist == nil {
		b.Allowlist = []string{}
	}
	linx, lerr := c.CommPaths(ctx)
	if lerr != nil {
		if len(h.CommAllowlist) == 0 {
			return Browsed{}, lerr
		}
		b.Warnings = append(b.Warnings, "FactoryTalk Linx configuration: "+lerr.Error())
	}
	if rows := browseRows(h.CommAllowlist, linx); rows != nil {
		b.Rows = rows
	}

	answers, tooOld := c.probe(ctx, b.Rows, h.CommAllowlist)
	if tooOld {
		b.Warnings = append(b.Warnings, "this agent predates POST /v1/list-identity, so no path was "+
			"checked and the FT Linx rows may be stale: update logixd")
	}
	for i := range b.Rows {
		judge(&b.Rows[i], answers, b.Rows, h.CommAllowlist, tooOld)
	}
	return b, nil
}

// normPath is the spelling two paths are compared in: the agent's
// (CommGuard.Normalize, case-insensitive).
func normPath(p string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(p), `\/`))
}

// firstHop is the IPv4 address after the driver, or "".
func firstHop(path string) string {
	parts := strings.FieldsFunc(strings.TrimSpace(path), func(r rune) bool { return r == '\\' || r == '/' })
	if len(parts) < 2 || !isIPv4(parts[1]) {
		return ""
	}
	return parts[1]
}

func isIPv4(s string) bool {
	f := strings.Split(s, ".")
	if len(f) != 4 {
		return false
	}
	for _, x := range f {
		// Canonical only: no leading zero ("010" is octal 8 to the agent's
		// parser and 10 here; both refuse it instead).
		if x == "" || len(x) > 3 || (len(x) > 1 && x[0] == '0') {
			return false
		}
		n := 0
		for _, r := range x {
			if r < '0' || r > '9' {
				return false
			}
			n = n*10 + int(r-'0')
		}
		if n > 255 {
			return false
		}
	}
	return true
}

// browseRows merges the two sources, allowlist first (in its order), then
// FT Linx paths the list does not already name.
func browseRows(allow []string, linx []CommPath) []BrowseRow {
	var rows []BrowseRow
	at := map[string]int{}
	for _, p := range allow {
		p = strings.TrimRight(strings.TrimSpace(p), `\/`)
		k := normPath(p)
		if k == "" {
			continue
		}
		if _, dup := at[k]; dup {
			continue
		}
		at[k] = len(rows)
		rows = append(rows, BrowseRow{
			Path: p, Sources: []string{SourceAllowlist}, Address: firstHop(p), Access: AccessReadWrite,
		})
	}
	// A path outside the list: refused (reads too) when the agent has a
	// list, read-only when it has none. rows holds only the list here.
	outside := AccessReadOnly
	if len(rows) > 0 {
		outside = AccessRefused
	}
	for _, l := range linx {
		k := normPath(l.Path)
		if i, ok := at[k]; ok {
			r := &rows[i]
			r.Sources = append(r.Sources, SourceFTLinx)
			r.Controller, r.Catalog, r.Saved = l.Controller, l.Catalog, l.Saved
			continue
		}
		at[k] = len(rows)
		rows = append(rows, BrowseRow{
			Path: l.Path, Sources: []string{SourceFTLinx}, Controller: l.Controller, Catalog: l.Catalog,
			Address: firstHop(l.Path), Saved: l.Saved, Access: outside,
		})
	}
	return rows
}

// mayProbe is the agent's own target rule (tools/logixd/Identity.cs),
// applied first so nautilus does not send requests it knows will be
// refused. The agent enforces it regardless.
func mayProbe(addr string, allow []string, rows []BrowseRow) (bool, string) {
	if addr == "" {
		return false, notProbedPrefix + "the path has no IP address after the driver"
	}
	if len(allow) > 0 {
		for _, p := range allow {
			if firstHop(p) == addr {
				return true, ""
			}
		}
		return false, notProbedPrefix + addr + " is not the first hop of a path in the agent's LOGIXD_COMM_ALLOW"
	}
	for _, r := range rows {
		if r.Address == addr && slices.Contains(r.Sources, SourceFTLinx) {
			return true, ""
		}
	}
	return false, notProbedPrefix + addr + " is not an address FactoryTalk Linx saved"
}

// probe asks each distinct probe-able address once. A refusal or another
// failure to ask comes back as an Answer whose Why starts "not probed: ";
// an agent without the route leaves the answers empty and says tooOld.
func (c *Client) probe(ctx context.Context, rows []BrowseRow, allow []string) (answers map[string]Answer, tooOld bool) {
	var addrs []string
	seen := map[string]bool{}
	for _, r := range rows {
		if ok, _ := mayProbe(r.Address, allow, rows); ok && !seen[r.Address] {
			seen[r.Address] = true
			addrs = append(addrs, r.Address)
		}
	}
	sort.Strings(addrs)

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = map[string]Answer{}
		sem = make(chan struct{}, browseConcurrency)
	)
	for _, a := range addrs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ans, err := c.ListIdentity(ctx, a)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				out[a] = ans
			case NoIdentityRoute(err):
				tooOld = true
			default:
				out[a] = Answer{Address: a, Why: notProbedPrefix + err.Error()}
			}
		}()
	}
	wg.Wait()
	return out, tooOld
}

// notProbedPrefix marks an Answer that is a refusal or failure to ask, not
// silence from the device.
const notProbedPrefix = "not probed: "

// judge sets a row's status from the answer at its first hop.
func judge(r *BrowseRow, answers map[string]Answer, rows []BrowseRow, allow []string, tooOld bool) {
	ans, asked := answers[r.Address]
	if !asked {
		r.Status = StatusNotProbed
		if ok, why := mayProbe(r.Address, allow, rows); !ok {
			r.Detail = why
		} else if tooOld {
			r.Detail = notProbedPrefix + "this agent cannot send ListIdentity (update logixd)"
		} else {
			r.Detail = "not probed"
		}
		return
	}
	if ans.Identity == nil {
		if strings.HasPrefix(ans.Why, notProbedPrefix) {
			r.Status, r.Detail = StatusNotProbed, ans.Why
			return
		}
		r.Status = StatusNoAnswer
		r.Detail = fmt.Sprintf("no identity from %s: %s", r.Address, ans.Why)
		return
	}
	r.Answer = ans.Identity
	switch {
	case r.Saved == nil:
		r.Status = StatusLive
		r.Detail = fmt.Sprintf("%s answers at %s", ans.Identity, r.Address)
	case r.Saved.Serial == 0 && r.Saved.SameModel(*ans.Identity):
		// FT Linx saved no serial: the model matches, the unit can't be told.
		r.Status = StatusLive
		r.Detail = fmt.Sprintf("%s answers at %s, the vendor and product FT Linx saved (it saved no serial, so not "+
			"necessarily the same unit)", ans.Identity, r.Address)
	case r.Saved.Serial != 0 && r.Saved.Same(*ans.Identity):
		r.Status = StatusLive
		r.Detail = fmt.Sprintf("the device FT Linx saved at %s answers (%s)", r.Address, ans.Identity)
	default:
		r.Status = StatusStale
		r.Detail = fmt.Sprintf("FT Linx saved %s at %s; %s answers there now", r.Saved, r.Address, ans.Identity)
		if ans.Identity.DeviceType == DeviceTypeController && strings.Count(r.Path, `\`) > 1 {
			direct := r.Path[:strings.Index(r.Path, `\`)] + `\` + r.Address
			listed := false
			for _, o := range rows {
				if normPath(o.Path) == normPath(direct) {
					listed = true
				}
			}
			if !listed {
				r.Detail += fmt.Sprintf("; a controller answers at the address itself (try %s)", direct)
			}
		}
	}
}
