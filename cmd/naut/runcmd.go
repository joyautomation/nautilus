// `naut run` + `naut build`: the no-Go product surface. A manifest
// project (nautilus.yaml + IEC files) runs directly under the CLI binary,
// and `build` emits a deployable single binary by appending the project to
// a copy of this executable — no Go toolchain anywhere. Devs who outgrow
// the manifest drop to the Go library API (`naut new` without --no-go);
// that tier is unchanged.

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/tls"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/joyautomation/nautilus/internal/walkroot"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/alarm/escalate"
	"github.com/joyautomation/nautilus/alarm/oncall"
	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/checkout"
	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/floatip"
	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/vcs"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/notes"
	opcuaserver "github.com/joyautomation/nautilus/opcua/server"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/virtdev"
)

// electorFor builds the elector for a manifest with a `redundancy:` section
// and wires the project to it (wireRedundancy); nil, and nothing wired, for
// a manifest without one. A section with peers: makes this controller a
// member of a redundant pair (pairrun.go): the member comes back too, its
// peer listener already serving, for the caller to Close after the
// election's last Release. dir is the project's checkout ("" for a built
// controller).
func electorFor(proj *project.Project, addr, dir string) (leader.Election, *pairMember, error) {
	return electorWith(proj, addr, dir, osPairDeps())
}

// electorWith is electorFor with a pair member's environment and listen
// call given (tests).
func electorWith(proj *project.Project, addr, dir string, deps pairDeps) (leader.Election, *pairMember, error) {
	if node := deps.getenv("NAUTILUS_NODE"); node != "" && !proj.Redundancy.Pair() {
		// Set for a pair, but the manifest names none: each box would run
		// as its own leader, and both would drive the I/O.
		return nil, nil, fmt.Errorf("NAUTILUS_NODE=%s is set, but this manifest's redundancy: names no pair (peers: and witness:), so every box would run as its own leader against the same I/O: add the pair's section, or unset NAUTILUS_NODE", node)
	}
	if proj.Redundancy == nil {
		return nil, nil, nil
	}
	if proj.Redundancy.Pair() {
		m, err := newPairMember(proj.Redundancy, addr, dir, deps)
		if err != nil {
			return nil, nil, err
		}
		wireRedundancy(proj, m.q)
		proj.Member = string(m.o.Self)
		return m.q, m, nil
	}
	el, err := leader.New(proj.LeaseName(), os.Getenv("POD_NAME"), selfAddr(addr))
	if err != nil {
		return nil, nil, err
	}
	wireRedundancy(proj, el)
	return el, nil, nil
}

// firstDecisionTimeout bounds how long runProject waits for the elector's
// first decision (one Lease GET, and a write when it claims). An API server
// slower than that starts the drivers anyway; they then see the gate closed
// and behave as a standby's do (no start-up baseline, #606).
const firstDecisionTimeout = 5 * time.Second

// decider is the part of leader.Elector startup waits on.
type decider interface{ Decided() <-chan struct{} }

// awaitDecision waits until el has made its first decision (leader or
// standby), until timeout, or until ctx ends (a stop during startup). It
// reports whether the decision came.
func awaitDecision(ctx context.Context, el decider, timeout time.Duration) bool {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-el.Decided():
		return true
	case <-ctx.Done():
		return false
	case <-t.C:
		fprintln(os.Stderr, "naut run: redundancy: no leadership decision after", timeout, "- starting as a standby")
		return false
	}
}

// startDriverWhenDecided starts drv, when it has a loop of its own to
// start, once dec (nil without redundancy) has made its first decision or
// timeout has passed: a replica that leads from its first scan is then a
// plain start and keeps its drivers' start-up baseline, and only one that
// starts as a standby sees its write gate closed and drops it (#606). A
// stop during the wait starts nothing. It returns the teardown runProject
// defers, nil when there is none.
//
// A driver that also has Stop() owns its own teardown, so it gets a
// context Ctrl+C does NOT cancel and is stopped by the returned func
// instead. The ordering matters: the Sparkplug host must publish its
// STATE death certificate on a live connection before the DISCONNECT, and
// cancelling its context first would tear the session down out from
// under it. Stop publishes synchronously and waits, so by the time it
// returns the certificate is on the wire.
func startDriverWhenDecided(ctx context.Context, dec decider, timeout time.Duration, drv any) (stop func()) {
	if dec != nil && !awaitDecision(ctx, dec, timeout) && ctx.Err() != nil {
		return nil
	}
	s, ok := drv.(interface{ Start(context.Context) })
	if !ok {
		return nil // the loopback memory driver has nothing to start
	}
	if st, ok := drv.(interface{ Stop() }); ok {
		dctx, dcancel := context.WithCancel(context.Background())
		s.Start(dctx)
		return func() {
			st.Stop()
			dcancel() // belt and braces: Stop cancels its own child
		}
	}
	s.Start(ctx)
	return nil
}

// wireRedundancy answers a loaded project to its elector: the runtime scans
// only on the leader, and the driver (or every child of a Multi) gets the
// elector as its write gate. runProject calls it only for a manifest with a
// `redundancy:` section; without one nothing is gated and every driver is
// its own leader.
//
// The gate governs what a driver does on its OWN, outside the scan:
//   - a driver whose outputs carry device-side watchdogs (the modbus
//     Rewrite keep-alives: SC10 safety word, i550 control word) must stop
//     asserting them the moment this replica is not the leader — two
//     replicas must never both write a control word, and a stopped leader's
//     silence is what trips the device's own fail-safe instead of masking
//     the fault;
//   - a Sparkplug host must not declare itself the primary host (STATE
//     online) or send NCMD/DCMD from a standby, or two hosts fight over
//     every edge node in the group (#325).
//
// The OPC UA server gets the same gate for its Write service: a standby's
// store is stale and the scan does not run there, so a client's write is
// refused (Bad_InvalidState) rather than landing where nothing reads it.
// The server is built after the runtime, so the gate rides on the project
// and OPCUAServer installs it.
func wireRedundancy(proj *project.Project, el runtime.Coordinator) {
	proj.Runtime.Coordinator = el
	if g, ok := proj.Runtime.Driver.(interface{ SetWriteGate(func() bool) }); ok {
		g.SetWriteGate(el.IsLeader)
	}
	// A pair's elector also has the send budget (design §3.4): a driver
	// that checks before each send reads it instead, in one look.
	if sg, ok := el.(interface {
		SendGate() (bool, time.Duration, uint64)
	}); ok {
		if g, ok := proj.Runtime.Driver.(nio.SendGated); ok {
			g.SetSendGate(sg.SendGate)
		}
	}
	proj.WriteGate = el.IsLeader
}

// localGateLease is how long a project without `redundancy:` keeps its
// write gate open after the last check that found its scans live (#625):
// the lease a redundant replica holds, so a hung scan closes the gate on
// the same timing (about 5 to 8 s into the hang).
const localGateLease = 4 * time.Second

// gateOnLiveScans makes the write gate need live scans and returns the
// elector to run for it. With redundancy that is el itself: the lease
// needs live scans (#621), and el already gates the runtime and the
// drivers (wireRedundancy). Without, it is a local gate (#625) on the
// drivers only, and only those whose gate is just a gate
// (io.SetPlainGate): open while rt's scans are live, closed lease after the
// last check that found them live, so a driver's own loop (a Modbus
// rewrite: keep-alive) stops asserting outputs for a hung scan and the
// device's watchdog acts. The runtime stays uncoordinated (no takeover at
// start, forces kept) and the gate is open from the start, so a healthy
// project's drivers see what they saw without it.
func gateOnLiveScans(proj *project.Project, el leader.Election, rt *runtime.Runtime, lease time.Duration) leader.Election {
	gate := el
	if gate == nil {
		gate = leader.NewLocal(proj.Name, lease)
		if proj.Runtime.Driver != nil {
			// Only drivers whose gate is just a gate (io.PlainGated), each
			// told it is plain: optommp lets the unit's watchdog act on a
			// hung scan (#865); a Sparkplug host holds its commands and
			// stays the primary host (#943).
			nio.SetPlainGate(proj.Runtime.Driver, gate.IsLeader)
		}
	}
	gate.SetHealth(rt.Liveness)
	return gate
}

// replicaReady is runProject's READY=1 rule: scanned, or as a replica
// decided to stand by, or as a pair member up for firstDecisionTimeout.
func replicaReady(scanned bool, el leader.Election, pair bool, up time.Duration) bool {
	if scanned {
		return true
	}
	if el == nil {
		return false
	}
	select {
	case <-el.Decided():
		return !el.IsLeader()
	default:
		return pair && up >= firstDecisionTimeout
	}
}

// runTLS is naut run's server.tls: the one command that renews a
// self-signed certificate.
func runTLS(proj *project.Project, dir, addr string) tlsSpec {
	certFile, keyFile := proj.TLSFiles()
	return tlsSpec{cert: certFile, key: keyFile, selfSigned: proj.TLSSelfSigned(),
		stateDir: proj.AuthStateDir, name: proj.Name, devFallback: dir != "", listen: addr, renew: true,
		say: func(s string) { fmt.Fprint(os.Stderr, "naut run: "+s) }}
}

// runProject hosts a loaded project: scan loop + tag API, Ctrl+C to stop.
// dir is the project's on-disk path when running from a checkout ("" for a
// built binary's embedded project) — it's where live git history capture
// looks; a built binary carries its history in the archive instead.
func runProject(fsys fs.FS, manifest, label, dir string) int {
	useConsoleLog()
	apiLn, simAddr, err := simListen(dir) // sim-only's: the others bind below
	if err != nil {
		fprintln(os.Stderr, "naut run:", err)
		return 1
	}
	defer func() {
		if apiLn != nil {
			apiLn.Close() // an early return; an orderly stop closes it first (below)
		}
	}()
	proj, err := project.Load(fsys, manifest)
	if err != nil {
		fprintln(os.Stderr, "naut run:", err)
		return 1
	}
	if err := simProject(proj, os.Stderr); err != nil {
		fprintln(os.Stderr, "naut run:", err)
		return 1
	}
	// What it booted from, for program activation: an archive never
	// changes, a checkout is read now, before anyone edits it.
	var boot *bootTree
	var bootHead string
	switch {
	case project.SimOnly():
	case dir == "":
		boot = &bootTree{manifest: manifest, archive: fsys}
	default:
		boot, bootHead, _ = checkoutBootTree(fsys, dir, manifest)
	}
	// HTTPS (#708, server.tls): the certificate, re-read on renewal. Loaded
	// first, so a bad one refuses the start before the pair or the I/O.
	addr := proj.Addr
	if env := runEnv("NAUTILUS_ADDR"); env != "" {
		addr = env
	}
	if project.SimOnly() {
		addr = simAddr
	}
	tlsRun := runTLS(proj, dir, addr)
	tlsSrc, err := tlsSource(tlsRun, dir, runEnv)
	if err != nil {
		fprintln(os.Stderr, "naut run:", err)
		return 1
	}

	// The tag API's port is bound first, before the elector, the retained
	// state, a driver or a protocol server touches anything: it is what
	// keeps a second instance of this controller (one started by hand next
	// to the service, #968) from connecting to the same I/O. One that finds
	// it held refuses to start, rather than running its I/O without an API.
	if !project.SimOnly() {
		if apiLn, addr, err = bindAPI(addr, dir, proj.Redundancy != nil); err != nil {
			fprintln(os.Stderr, "naut run:", err)
			return 1
		}
	}
	apiUp := apiLn != nil

	// Redundancy and retained state wire in before the runtime compiles,
	// so the first scan already answers to the elector and sees what the
	// last leader saved. Outside a cluster the elector is standalone
	// (always leader) and the retain store is the JSON file — the same
	// manifest runs on a bench and as a replica set.
	deps := osPairDeps()
	deps.getenv = runEnv
	deps.creds = pairCredentials(proj, dir, tlsSrc, runEnv)
	el, pair, err := electorWith(proj, addr, dir, deps)
	if err != nil {
		fprintln(os.Stderr, "naut run: redundancy:", err)
		return 1
	}
	// lastAudit is the audit journal's last flush, copy and close (set
	// below, once there is a server; without a journal the flush alone,
	// which waits for the live grants file too). It runs after everything
	// that still writes entries on the way out. On a pair that is
	// pair.Close, since until then its log applies live role changes; alone
	// it is deferred below.
	var lastAudit func()
	closeAudit := func() {
		if lastAudit != nil {
			lastAudit()
		}
	}
	if pair != nil {
		if !mutNaut("pair_journal_closed_first") {
			defer closeAudit()
		}
		// Registered before what follows, so it runs after it: the peer
		// listener answers votes until the election below has stopped and
		// released.
		defer pair.Close()
		for _, h := range pair.untrustedAPIs(append(server.EnvAllowedHosts(), proj.Server.AllowedHosts...)) {
			fprintf(os.Stderr, "naut run: redundancy: the pair advertises a tag API at %s, which NAUTILUS_ALLOWED_HOSTS does not list: a browser HMI that follows the leader there is refused (403). Add it to NAUTILUS_ALLOWED_HOSTS on both controllers, or name the controllers by IP in redundancy.peers\n", h)
		}
	}
	simRetain(proj, dir, os.Stderr)
	if proj.Retain != nil {
		if project.SimOnly() {
			proj.Runtime.Retain = retain.NewFile(filepath.Join(simStateDir, "retain.json"))
		} else {
			cm, file := proj.RetainNames()
			proj.Runtime.Retain = retain.New(cm, file)
		}
	}

	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		fprintln(os.Stderr, "naut run: compile:", err)
		return 1
	}
	if err := globalInstanceGaps(proj, rt); err != nil {
		fprintln(os.Stderr, "naut run:", err)
		return 1
	}
	if pair != nil {
		// The takeover hold (#710 (b2)): set before the first scan.
		if err := pair.setupHold(rt, proj.Redundancy); err != nil {
			fprintln(os.Stderr, "naut run: redundancy:", err)
			return 1
		}
		// Failback (#710 d2): its state keeper, before the first load.
		pair.setupFailback(rt, proj.Redundancy)
	}
	// The write gate needs live scans, with redundancy or without (#621,
	// #625). Set before gate.Run below.
	gate := gateOnLiveScans(proj, el, rt, localGateLease)
	// Under systemd (Type=notify), the watchdog heartbeat follows the same
	// liveness verdicts the gate takes: recorded as the elector checks, not
	// asked a second time. A verdict older than two leases (eight of the
	// elector's ticks) counts as not live.
	sd := newNotifier()
	watch := &liveWatch{stale: 2 * localGateLease}
	if sd != nil {
		gate.SetHealth(watch.wrap(rt.Liveness))
	}

	// The audit journal's system alarm reads the server, which is built
	// after the alarms (it serves them): srvRef is set once it exists.
	var srvRef atomic.Pointer[server.Server]
	stalls := newScanStall(proj, rt) // nil without redundancy (#2096)
	var watchdog time.Duration
	if sd != nil {
		watchdog = watchdogInterval()
	}
	hung := newScanHung(proj, rt, scanHungAfter(watchdog)) // nil with redundancy (#2098)
	sysAlarms := append(systemAlarms(proj, pair, &srvRef), stalls.alarms()...)
	sysAlarms = append(sysAlarms, hung.alarms()...)
	proj.PushSend = pushChannel(&srvRef)
	alarmStateDir, err := openAlarmContacts(proj, dir, runEnv, os.Stderr, proj.Runtime.Coordinator != nil)
	if err != nil {
		fprintln(os.Stderr, "naut run: alarms:", err)
		return 1
	}
	// Ack links (#715): the server mints them and answers them; a key
	// that cannot be had leaves pages without one, said here, rather than
	// stopping a controller that pages people.
	ackLinks, err := ackLinkKeyring(proj, alarmStateDir, runEnv("NAUTILUS_PEER_TOKEN"), os.Stderr)
	if err != nil {
		what := "pages carry no ack link"
		if proj.Alarms != nil && proj.Alarms.Oncall.Inbound != nil {
			what += ", and SMS replies and keypresses are refused (alarms.oncall.inbound)"
		}
		fprintf(os.Stderr, "naut run: warning: %s: %v\n", what, err)
	}
	if ackLinks != nil {
		proj.AckLink, proj.AckCode = ackLinkHook(&srvRef), ackCodeHook(&srvRef)
	}
	// The plant's cameras (#724): built before the alarm engine, which hears the
	// pictures they keep when an alarm activates.
	camOpts, camClose := cameraOptions(proj, dir, rt, gate.IsLeader, runEnv, os.Stderr)
	defer camClose()
	if camOpts != nil && camOpts.Snaps != nil {
		proj.AlarmNotifiers = append(proj.AlarmNotifiers, camOpts.AlarmNotifier())
	}
	alarms, err := startPairAlarms(proj, rt, pair, stalls, sysAlarms...)
	if err != nil {
		fprintln(os.Stderr, "naut run: alarms:", err)
		return 1
	}
	if alarms != nil {
		defer func() {
			if err := alarms.Close(); err != nil {
				fprintln(os.Stderr, "naut run: alarms:", err)
			}
		}()
	}

	// A pair's operator intent (substitutes, alarm acknowledgements and
	// shelves) goes through its replicated log, mounted on the peer
	// listener; a takeover catches it up before its first scan. After the
	// alarms exist (the log replays its file into them), before the
	// election and the scans run.
	var subLog *server.SubstituteLog
	var alarmLog *server.AlarmLog
	var notesLog *server.NotesLog
	if pair != nil {
		var eng *alarm.Engine
		if alarms != nil {
			eng = alarms.Engine
		}
		// the I/O checkout (#719) keeps its runs in the log on a pair, for a
		// project that turned it on and has users to sign for them
		pair.wantCheckout = proj.CheckoutSheet() != nil && proj.Auth != nil && (proj.Auth.HasUsers() || proj.Auth.OIDC())
		if subLog, alarmLog, notesLog, err = pair.startLog(rt, 0, eng); err != nil {
			fprintln(os.Stderr, "naut run: redundancy:", err)
			return 1
		}
		// The state stream (#710 S1b): the leader's images to the standby,
		// and the takeover's flush of the newest one before the store loads.
		pair.setIOStatus(proj.DriverStatus(nil, nil)) // the field drivers: a switchover's standby I/O check
		pair.startStream(rt, proj.Redundancy.StreamBudgetBytes(), proj.Redundancy.HotMaxAgeOr(-1))
		if alarmLog != nil && alarms.Escalation != nil {
			// The occurrences a takeover continues (#715): those an
			// escalation policy covers, so a page goes on at its level.
			alarmLog.SetOccurrenceMatch(alarms.Escalation.Covers)
		}
	}

	// Live I/O configuration (#706): registered before the first scan, so
	// a leadership edge (the process's first scan, or a takeover) re-applies
	// what the retain store keeps before any logic runs or any output goes
	// out. The /api/io routes are wired below.
	ioc, err := project.NewIOConfig(proj, rt, fsys, manifest)
	if err != nil {
		fprintln(os.Stderr, "naut run: live I/O configuration is off:", err)
		ioc = nil
	} else {
		ioc.Gate = gate.IsLeader
		if pair != nil {
			ioc.PeersKeepIO = pair.peersKeepIO
		}
		if proj.Runtime.Retain != nil {
			ioc.Keep = rt.SaveRetained
			ioc.KeepStore = proj.Runtime.Retain.Kind()
		}
		rt.SetIO(ioc)
	}

	// Retained values go in before anything can read or write a tag: the
	// tag API, OPC UA and the HMI all start below (nautilus#531's startup
	// half). Standalone only; a replica loads the store on takeover.
	rt.LoadRetained()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A standby follows what the leader applied while it stands by, so its
	// takeover re-applies nothing (#706).
	if ioc != nil && el != nil && proj.Runtime.Retain != nil {
		go ioc.Follow(ctx, proj.Runtime.Retain.Load, el.IsLeader)
	}
	go stalls.run(ctx, proj.Runtime.Coordinator)
	go hung.run(ctx, alarms)
	var dec decider
	if el != nil {
		dec = el
	}
	// The elector (or, without redundancy, the local gate) runs on its own
	// context, not the signal's: it keeps renewing the lease through the
	// last scan and the last retain save that follow a stop, so no standby
	// takes over and loads the store before this replica's final save
	// lands (nautilus#531). On the way out it stops renewing, then hands
	// the lease over instead of letting it expire: a standby takes over on
	// its next tick rather than 4s later. Release waits for the loop, so a
	// renew in flight cannot re-claim the lease after it was given up (a
	// local gate has no lease: Release does nothing).
	elCtx, elCancel := context.WithCancel(context.Background())
	elDone := make(chan struct{})
	started := time.Now() // the election starts: READY's clock for a pair member
	go func() { gate.Run(elCtx); close(elDone) }()
	defer func() {
		elCancel()
		<-elDone
		gate.Release()
	}()
	// The pair's floating address (#716): held while the gate is open. It is
	// registered after the election's own stop, so on the way out it runs
	// first: the watcher stops, the address is dropped, and only then does
	// gate.Release hand the lease to the other controller.
	if stop := startFloatingIP(proj, gate, floatip.System{}); stop != nil {
		defer stop()
	}
	// Drivers with their own polling loop (eip, sparkplug-host, modbus)
	// start here, after the elector's first decision.
	if stop := startDriverWhenDecided(ctx, dec, firstDecisionTimeout, proj.Runtime.Driver); stop != nil {
		defer stop()
	}
	// Run returns after the last scan and, with a retain store, its last
	// save; the stop below waits for it, so an orderly stop keeps a
	// setpoint written just before it (nautilus#531).
	runDone := make(chan struct{})
	go func() { rt.Run(ctx); close(runDone) }()

	// The OPC UA server, when the manifest asks for it: the tag store as
	// an address space, fed by the store's change generations; writable
	// only where opcua.writable opens it, to a trusted client.
	opc, err := proj.OPCUAServer(rt)
	if err != nil {
		fprintln(os.Stderr, "naut run: opcua:", err)
		return 1
	}
	if opc != nil {
		// BuildInfo.SoftwareVersion is the version `naut version` prints.
		opc.SetSoftwareVersion(lsp.Version)
		if r := opcuaRedundancy(proj, el); r != nil {
			opc.SetRedundancy(r)
		}
		// Started once the tag API's server exists (below): it signs OPC UA
		// users in and journals their writes.
	}

	// Sparkplug B retransmission, when the manifest asks for it. Under
	// redundancy only the leader holds the edge node's session (#798,
	// sparkplugpair.go).
	spOpts := sparkplugPairOptions(el, pair, rt)
	if el == nil {
		// The tag API does not wait for the broker, and one that is away
		// at start is tried until it is there.
		spOpts = append(spOpts, sparkplug.WithBackgroundConnect())
	}
	spNode, err := proj.Sparkplug(rt, spOpts...)
	if err != nil {
		// Its errors name sparkplug already ("sparkplug: …"); add it only
		// to one that does not.
		msg := err.Error()
		if !strings.HasPrefix(msg, "sparkplug") {
			msg = "sparkplug: " + msg
		}
		fprintln(os.Stderr, "naut run:", msg)
		return 1
	}
	// Started once the tag API's server exists (below): under an auth:
	// block it decides and journals the node's command writes.

	sopts := proj.Server
	if tok := runEnv("NAUTILUS_TOKEN"); tok != "" {
		sopts.AuthToken = tok
	}
	// The auth: block (#708) and its service tokens' secrets, each from
	// NAUTILUS_TOKEN_<NAME>: one that is unset, or shared, refuses to start
	// rather than run with a token nobody can present or two that look
	// alike.
	authErr := error(nil)
	if project.SimOnly() {
		authErr = simAuth(&sopts, proj, runEnv, os.Stderr)
	} else {
		authErr = withAuth(&sopts, proj.Auth, runEnv)
	}
	if err := authErr; err != nil {
		fprintln(os.Stderr, "naut run: auth:", err)
		return 1
	}
	// The local users' passwords and tokens (#708): the users file in the
	// state directory, never the project, opened when the block grants a
	// user a role. One that cannot be read, or that others may read,
	// refuses to start.
	if store, err := openUsers(proj, dir, runEnv); err != nil {
		fprintln(os.Stderr, "naut run: auth:", err)
		return 1
	} else if store != nil {
		sopts.Users = store
	}
	// Sign-in at the OIDC provider (#708 PR 6), its secret from
	// NAUTILUS_OIDC_SECRET.
	oidcClient, err := withOIDC(&sopts, proj, runEnv)
	if err != nil {
		fprintln(os.Stderr, "naut run: auth:", err)
		return 1
	}
	if proj.Auth != nil {
		for _, w := range proj.Auth.Warnings() {
			fprintln(os.Stderr, "auth: WARNING:", w)
		}
	}
	for _, w := range proj.Devices().TagsModeWarnings() { // #1538, once per start
		fprintln(os.Stderr, "devices: WARNING:", w)
	}
	if h := runEnv("NAUTILUS_HISTORIAN_URL"); h != "" {
		sopts.HistorianURL = h
	}
	// Field-driver + Sparkplug status feed GET /api/drivers and the stream.
	sopts.Drivers = proj.DriverStatus(spNode, opc)
	serveAlarms(&sopts, alarms)
	if el != nil {
		sopts.Cluster = el
		sopts.LeaderURLs = proj.Redundancy.LeaderURLs()
	}
	if subLog != nil {
		sopts.SubstituteLog = subLog
	}
	if alarmLog != nil {
		sopts.AlarmLog = alarmLog
	}
	if ackLinks != nil {
		sopts.AckLinks, sopts.AckURL = ackLinks, proj.Alarms.Oncall.AckURL
		sopts.AckLinkSignIn = proj.Alarms.Oncall.AckFrom() == escalate.AckBySignIn
		sopts.Inbound = inboundOptions(proj)
	}
	if proj.Alarms != nil && proj.Alarms.Oncall.Inbound != nil && sopts.Inbound == nil && ackLinks != nil {
		fprintln(os.Stderr, "naut run: warning: alarms.oncall.inbound: this controller has no contacts store (no state directory), so SMS replies and keypresses are refused")
	}
	// Operator notes (#720): a pair's are an index of its log; alone, a file
	// in the state directory, when anyone can sign in to write one.
	switch {
	case notesLog != nil:
		sopts.NotesLog = notesLog
		if pair != nil {
			sopts.SessionLog = pair.sess
			sopts.GrantsLog = pair.grants
		}
	case proj.Auth != nil && (proj.Auth.HasUsers() || proj.Auth.OIDC()):
		if ns, err := openNotes(proj, dir, runEnv); err != nil {
			fprintf(os.Stderr, "naut run: notes are off: %v\n", err)
		} else {
			sopts.Notes = ns
			defer ns.Close()
		}
	}
	if pair == nil || mutNaut("pair_journal_closed_first") {
		// Registered before the checkout and the live I/O configuration, so
		// it runs after both: letting a checkout force go and reverting an
		// apply are journalled as they stop.
		defer closeAudit()
	}
	// The I/O checkout (#719), only for a project that turned it on: a
	// controller on its own keeps its runs in a file in the state directory.
	// A pair refuses it (the server says so) until the results go through
	// the log.
	if sh := proj.CheckoutSheet(); sh != nil {
		co := &server.CheckoutOptions{Sheet: sh, Signoff: proj.Checkout.SignoffRule(), Evidence: checkoutEvidence(fsys, manifest, dir, proj.Checkout.Attested())}
		if pair != nil && pair.cl != nil {
			// a pair: the runs are the log's, on both controllers
			st := pair.cl.Store()
			st.SetSheet(sh)
			co.Store = st
			if why := st.KeyError(); why != "" {
				fprintf(os.Stderr, "naut run: checkout: sealing is off here (results are still recorded): the signing key cannot be used: %s\n", why)
			}
			go pair.checkoutDuties(ctx, st, co.ReconcileForces, co.Demoted)
		} else if pair == nil && proj.Auth != nil && (proj.Auth.HasUsers() || proj.Auth.OIDC()) {
			if st, err := openCheckout(proj, dir, runEnv); err != nil {
				fprintf(os.Stderr, "naut run: the I/O checkout is off: %v\n", err)
				co.OpenErr = err.Error()
			} else {
				co.Store = st
				defer st.Close()
				if why := st.KeyError(); why != "" {
					fprintf(os.Stderr, "naut run: checkout: sealing is off (results are still recorded): the signing key cannot be used: %s\n", why)
				}
				if st.KeyReplaced() {
					fprintln(os.Stderr, "naut run: checkout: the signing key was made new although sealed runs exist (checkout.key was deleted or lost): records sealed before still verify against their own key, but a key fingerprint written down earlier is no longer the controller's")
				}
				// a force does not survive the controller: one the file still
				// says stands belonged to the process before
				if n, err := st.InterruptStanding(); err != nil {
					fprintf(os.Stderr, "naut run: checkout: %v\n", err)
				} else if n > 0 {
					fprintf(os.Stderr, "naut run: checkout: %d force(s) the last run left standing were recorded as interrupted\n", n)
				}
			}
		}
		// a standing force is let go in the table, and recorded as interrupted, when
		// the controller shuts down: no timer or watch outlives it. This runs after
		// the last scan, so the field is not written from here: a pair's new leader
		// takes the outputs over, and a single controller's device holds what it was
		// last given until the program runs again (the same as any stop)
		defer co.Stop()
		co.Install(&sopts)
	}
	// The plant's cameras (#724), when the manifest lists any.
	if camOpts != nil {
		camOpts.Install(&sopts)
	}
	simCameras(&sopts, proj)
	// Program provenance: a built binary decodes the history its archive
	// carries; a checkout captures live from git. Lazy (first request pays,
	// not startup) and nil-safe — no repo just means an empty history.
	ph := historySource(fsys, dir, bootHead)
	hist := ph.get
	sopts.History = hist
	if ph.refresh != nil {
		sopts.RefreshHistory = ph.refresh
	}
	var ioDiffers func() int
	if ioc != nil {
		ioDiffers = func() int { return len(ioc.Differs()) }
	}
	sopts.SourcesAt = activateSources(hist, boot, manifest, ioDiffers)
	// Live I/O configuration (#706): a changed device or driver staged,
	// validated and applied over /api/io while the scan runs, and what runs
	// against the manifest on every frame.
	if ioc != nil {
		// Closed before the drivers stop and the lease is given up (defers
		// run last first): a revert under way still reaches its devices.
		defer ioc.Close()
		sopts.IO = ioc.Hook(func(sha string) (fs.FS, bool) {
			snap, ok := vcs.SnapshotFS(hist(), sha)
			return snap, ok
		}, fsys)
		// Saving an applied change as a commit where there is a worktree,
		// or as a patch where there is not (#711).
		wireConfigCommit(sopts.IO, fsys, dir)
	}
	// IO-Link device parameters (#705): the port devices' ISDU behind
	// /api/iolink, when the project has any.
	sopts.Params = proj.ParamHook()
	// naut's own build of the HMI (an app with src/routes, or the default
	// app from the mimics): served at "/", the dashboard moves to /_nautilus/
	builtHMI := buildHMIForRun(proj, dir, os.Stderr)
	sopts.HMI = proj.Server.HMI // nil too, when naut refused to serve it
	sopts.HMINotice = simRetainNotice(proj.Server.HMINotice)
	if msg := authNotice(proj); msg != "" {
		fmt.Fprint(os.Stderr, msg)
	}
	sopts.TLS = tlsSrc
	// The audit journal (#709): every write through the tag API, accepted
	// or refused, fsynced before it is answered. If it cannot be opened the
	// controller still runs: setting forces and program edits are refused,
	// operator actions are journalled in memory only, and the drivers block
	// and the system alarm say so (#709, design §6 question 5).
	j, err := openAudit(proj, os.Stderr)
	sopts.AuditUnavailable = err
	if pair != nil && j != nil {
		pair.SetJournal(j)
	}
	stopCopy := func() {}
	if j != nil {
		sopts.Audit = j
		// The journal's copy in Postgres (audit.sink: postgres, #709 PR 9).
		copier, stop, gate, err := startAuditCopy(ctx, proj, j, runEnv, os.Stderr)
		if err != nil {
			fprintln(os.Stderr, "audit:", err)
			j.Close()
			return 1
		}
		if copier != nil {
			sopts.AuditCopy = copier.Status
			stopCopy = stop
		}
		go pruneAudit(ctx, j, gate, os.Stderr)
	}
	// Tuned setpoints back to the repo (#718): a patch, or a commit where
	// the controller runs from a git checkout.
	if proj.WriteBack == project.WriteBackPatch || proj.WriteBack == project.WriteBackCommit {
		var rec audit.Recorder
		if j != nil {
			rec = j
		}
		wb := newParamWriteBack(rt, proj.WriteBack, dir, manifest, fsys, rec)
		sopts.ParamWriteBack = wb.hook()
		if wb.g != nil {
			go wb.Run(ctx)
		} else if proj.WriteBack == project.WriteBackCommit {
			fprintln(os.Stderr, "naut run: parameters.writeBack is commit, but this controller does not run from a git checkout: tuned values are offered as a patch at GET /api/parameters/patch")
		}
	}
	sopts.Push = pushOptions(proj, alarmStateDir, proj.Runtime.Coordinator != nil, os.Stderr)
	srv := server.New(rt, sopts)
	srvRef.Store(srv)
	// What the seam still owes (open refusal windows, entries kept through
	// a failure) is written before the journal closes, and then copied.
	lastAudit = func() {
		if j == nil && mutNaut("pair_stop_flush_needs_journal") {
			return
		}
		srv.FlushAudit()
		stopCopy()
		if j != nil {
			j.Close()
		}
	}
	journalInsecureChannels(proj, srv)
	go srv.Run(ctx)
	// Without a tag API there is nothing to sign in to (and no listener).
	if apiUp {
		sayOIDC(ctx, oidcClient, srv, tlsSrc != nil, apiLn.Addr().String(), os.Stderr)
	}
	// naut run alone renews a self-signed certificate, daily while it runs.
	go keepSelfSignedFresh(ctx, tlsRun, dir, runEnv, time.Now, tlsRun.say)

	sparkplugLed := false
	if spNode != nil {
		// With an auth: block, a command writes only what auth.sparkplug
		// allows, and every command write is journalled, source sparkplug
		// (#708 PR 8b). Without one, nothing changes. Set before Start: the
		// node refuses every write under auth: until it has it.
		if id := sparkplugIdentity(proj, srv); id != nil {
			spNode.SetIdentity(id)
		}
		switch {
		case el != nil:
			// Started and stopped with the leadership; stopped (its NDEATH
			// out) before the gate is released, as the defer above runs
			// after this one.
			defer startSparkplugLeader(spNode, el, pair, rt)()
			sparkplugLed = true
		default:
			if err := spNode.Start(ctx); err != nil {
				fprintln(os.Stderr, "sparkplug:", err, "(continuing without it)")
			} else {
				defer spNode.Stop()
			}
		}
	}

	if opc != nil {
		// With an auth: block, the same users file, sign-in throttle, auth:
		// block and journal as the tag API's (#708 PR 8a): a UserName token
		// is checked like a browser's sign-in, and every write is
		// journalled, source opcua. Without one, nothing changes.
		if id := opcuaIdentity(proj, srv); id != nil {
			opc.SetIdentity(id)
		}
		if err := opc.Start(ctx); err != nil {
			fprintln(os.Stderr, "opcua:", err, "(continuing without it)")
		} else {
			defer opc.Stop()
		}
	}

	if apiUp {
		ln := apiLn
		if tlsSrc != nil {
			ln = tls.NewListener(apiLn, tlsSrc.Config())
		}
		fmt.Fprint(os.Stderr, listenNotice(addr, sopts.AuthToken != "", sopts.Auth != nil, tlsSrc != nil, len(sopts.TrustedProxies) > 0))
		// The HTTP port is the first thing shutdown gives back: it is
		// closed as soon as the stop arrives (below), before the wait for
		// the last scan and the deferred stops above (OPC UA sessions, the
		// Sparkplug death certificate, a driver's teardown), so a `naut
		// run` started again meanwhile still gets its port (nautilus#423,
		// #599). The deferred close above is only for an early return.
		go func() {
			if err := apiHTTPServer(simHandler(srv.Handler())).Serve(ln); err != nil && ctx.Err() == nil {
				fprintln(os.Stderr, "tag api:", err)
			}
		}()
	}

	// One string for each part that may start a line (wrapBanner).
	banner := []string{"nautilus · " + quotedInSim(proj.Name)}
	if label != "" {
		banner[0] += " (" + label + ")"
	}
	if apiUp {
		tagAPI := hmiBanner(proj, addr, builtHMI, os.Stderr)
		if tlsSrc != nil {
			tagAPI = strings.Replace(tagAPI, "tag API on http://", "tag API on https://", 1)
		}
		banner = append(banner, tagAPI)
		warnStaleHMI("naut run", fsys, proj, os.Stderr)
	}
	// Without a pair the node says "sparkplug up" itself, once born.
	if sparkplugLed {
		banner = append(banner, "sparkplug on the leader")
	}
	if opc != nil && opc.Status().Listening {
		on := "opc ua on " + opc.URL()
		if st := opc.Status(); st.AnonymousWrites && len(st.Writable) > 0 {
			on += " (anonymous writes on)"
		}
		banner = append(banner, on)
	}
	if alarms != nil {
		// The project's alarms: naut's own (nautilus.*) are not ones its
		// author declared (#1568: one declared alarm read "3 alarms").
		n := 0
		for _, d := range alarms.Defs {
			if !d.System() {
				n++
			}
		}
		banner = append(banner, plural(n, "alarm"))
	}
	if proj.Runtime.Retain != nil {
		banner = append(banner, "retain: "+proj.Runtime.Retain.Kind())
	}
	if el != nil {
		banner = append(banner, "redundancy: "+el.Status().Mode)
	}
	banner = append(banner, simBanner(addr, apiUp)...)
	banner = append(banner, schedBanner(settledSched(rt, 500*time.Millisecond))...)
	banner = append(banner, "Ctrl+C to stop")
	flushPlain()
	fmt.Println(wrapBanner(banner, consoleWidth(os.Stdout)))
	// READY=1 once a scan has completed or, as a replica, once the elector
	// has decided this one is a standby, which does not scan. A pair
	// member is a voter too, and must stay up with no leader to vote for
	// (a new pair waiting to be commissioned, a peer and witness both
	// away): it is ready after firstDecisionTimeout either way, or systemd
	// would restart it in a loop, each restart a new restart wait.
	// One statement starts it and waits for it on the way out, so the wait
	// cannot be dropped while READY=1 still goes out.
	defer startSystemdNotify(ctx, sd, watch, func() bool {
		return replicaReady(rt.Stats().Count > 0, el, pair != nil, time.Since(started))
	})()
	var restart <-chan struct{}
	if pair != nil {
		restart = pair.RestartRequested()
	}
	exit := awaitStop(ctx, restart, stop, os.Stderr)
	// Give the HTTP port back first. Held through the wait below, a `naut
	// run` started right after the stop lost the bind and ran without its
	// tag API while this process finished its last scan (nautilus#599).
	if apiLn != nil {
		apiLn.Close()
		apiLn = nil
	}
	// Wait for the last scan and the last retain save before the deferred
	// teardown (the lease release, driver stops) runs, but not forever: a
	// store that hangs (an unreachable Kubernetes API) must not hold the
	// process past a supervisor's stop timeout.
	select {
	case <-runDone:
	case <-time.After(runStopTimeout):
		fprintf(os.Stderr, "naut run: the scan loop did not stop within %s; exiting without its last retain save\n", runStopTimeout)
	}
	return exit
}

// exitRestart is naut run's exit status when it asks its supervisor to
// start it again (EX_TEMPFAIL): non-zero, so Restart=on-failure does.
const exitRestart = 75

// awaitStop waits for naut run's stop (the signal's ctx) or the pair's
// restart request, and returns the exit status: 0, or exitRestart after
// stopping the run the way a signal would. A superseded operator-intent
// log moves aside only at a start (#1029 3c-3c-2a), so the supervisor
// (Restart=on-failure) starts this controller again.
func awaitStop(ctx context.Context, restart <-chan struct{}, stop func(), stderr io.Writer) int {
	select {
	case <-ctx.Done():
		return 0
	case <-restart:
		fprintln(stderr, "naut run: restarting to take the operator-intent log's newer history (the supervisor starts naut again)")
		stop()
		return exitRestart
	}
}

// bindAPI binds the tag API's address before anything else starts (#968).
// An address another process holds refuses the start: that is another
// controller, maybe this one's own service, and two must never drive the
// same I/O. On a bench (naut run from a project: dir set), with no
// NAUTILUS_ADDR and no redundancy, it moves to the next free port instead,
// said out loud. It returns the address actually bound.
//
// A built controller (dir "") must hold a fixed address, since that is its
// only exclusion: port 0 (a new port each start) and any bind failure
// refuse the start too. So does a redundant pair's member on any bind
// failure: it must not lead with no tag API to see it or forward writes to,
// and a refused start is one its supervisor retries. Only a single
// controller run by naut run keeps running without its tag API.
func bindAPI(addr, dir string, redundant bool) (net.Listener, string, error) {
	const why = "a built controller needs its tag API on a fixed address: holding it is what keeps a second instance off the same I/O"
	if _, port, err := net.SplitHostPort(addr); dir == "" && err == nil && port == "0" {
		return nil, addr, fmt.Errorf("tag api address %s has port 0: %s; set server.addr or NAUTILUS_ADDR to a port", addr, why)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil && addrInUse(err) {
		if dir != "" && runEnv("NAUTILUS_ADDR") == "" && !redundant {
			if alt, altLn := nextFreePort(addr); altLn != nil {
				fprintf(os.Stderr, "tag api: %s is in use (another naut run?), so this one is on %s\n", addr, alt)
				return altLn, boundAddr(alt, altLn), nil
			}
		}
		return nil, addr, fmt.Errorf("%s is in use: another controller (this one's service?) is running; refusing to start a second one against the same I/O", addr)
	}
	if err != nil && dir == "" {
		return nil, addr, fmt.Errorf("tag api: %v: %s", err, why)
	}
	if err != nil && redundant {
		return nil, addr, fmt.Errorf("tag api: %v: a redundant controller does not start without its tag API, so that none can lead unseen", err)
	}
	if err != nil {
		fprintf(os.Stderr, "tag api: %v (continuing without it)\n", err)
		return nil, addr, nil
	}
	// Name the port actually bound: with server.addr ":0" (or
	// "127.0.0.1:0") the banner and the warnings would otherwise say port
	// 0, and nothing could find the tag API.
	return ln, boundAddr(addr, ln), nil
}

// runStopTimeout bounds how long an orderly stop waits for the scan loop's
// last scan and retain save (a ConfigMap save already under way can take
// longer, up to its PUT and POST timeouts; the exit then cuts it short), leaving the driver teardown after it room
// inside a supervisor's stop timeout: the groov EPIC unit's
// TimeoutStopSec=15, Kubernetes' 30 s grace period, systemd's default 90 s.
const runStopTimeout = 5 * time.Second

// systemAlarms are the alarms nautilus raises itself for proj, beside the
// manifest's: read from the server srv will hold, and from the pair member
// (nil outside a pair).
func systemAlarms(proj *project.Project, pair *pairMember, srv *atomic.Pointer[server.Server]) []project.SystemAlarm {
	sys := []project.SystemAlarm{auditAlarm(srv)}
	if proj.Auth != nil && (proj.Auth.HasUsers() || proj.Auth.OIDC()) {
		sys = append(sys, usersAlarm(srv), liveGrantsAlarm(srv))
	}
	if proj.Alarms != nil && proj.Alarms.Channels != nil && proj.Alarms.Channels.Push != nil {
		sys = append(sys, pushHeldAlarm(srv))
	}
	if proj.Alarms != nil && proj.Alarms.Oncall.Inbound.Takes("sms") {
		sys = append(sys, smsAckSuspendedAlarm(srv))
	}
	if pair != nil && !mutNaut("witness_lease_no_alarm") {
		sys = append(sys, witnessLeaseAlarm(pair))
	}
	sys = append(sys, holdAlarms(pair)...)
	sys = append(sys, failbackAlarms(pair)...)
	return sys
}

// AuditAlarmID is the system alarm raised while the audit journal could
// not be opened or cannot be written (#709, design §6 question 5).
const AuditAlarmID = "nautilus.audit-journal"

// auditAlarm is the audit journal's system alarm, read from the server
// srv will hold. Unshelvable and acknowledged: while it is up, forces and
// program changes are refused and actions are journalled in memory only.
func auditAlarm(srv *atomic.Pointer[server.Server]) project.SystemAlarm {
	return project.SystemAlarm{
		Def: alarm.Def{
			ID: AuditAlarmID, Tag: "__nautilus.audit-journal-down",
			Name:     "Audit journal cannot be written: setting forces and program edits are refused",
			Priority: alarm.High, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: func() bool {
			s := srv.Load()
			return s != nil && s.AuditJournalDown()
		},
	}
}

// UsersAlarmID is the system alarm raised while the controller's users
// file cannot be read (#708): no local user can authenticate.
const UsersAlarmID = "nautilus.users-file"

// openNotes opens the notes file of a controller on its own, in its state
// directory (#720).
func openNotes(proj *project.Project, dir string, getenv func(string) string) (*notes.Store, error) {
	sd, err := controllerStateDir("the operator notes", proj.AuthStateDir, proj.Name, dir, dir != "", getenv)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(sd, 0o700); err != nil {
		return nil, err
	}
	return notes.Open(filepath.Join(sd, NotesFile))
}

// openCheckout opens the checkout runs file of a controller on its own, in
// its state directory (#719).
func openCheckout(proj *project.Project, dir string, getenv func(string) string) (*checkout.Store, error) {
	sd, err := controllerStateDir("the I/O checkout", proj.AuthStateDir, proj.Name, dir, dir != "", getenv)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(sd, 0o700); err != nil {
		return nil, err
	}
	return checkout.Open(filepath.Join(sd, CheckoutFile), nil)
}

// CheckoutFile is the name of the checkout runs file in the state directory.
const CheckoutFile = "checkout.jsonl"

// NotesFile is the name of the notes file in the state directory.
const NotesFile = "notes.jsonl"

// usersAlarm is the users file's system alarm, read from the server srv
// will hold.
func usersAlarm(srv *atomic.Pointer[server.Server]) project.SystemAlarm {
	return project.SystemAlarm{
		Def: alarm.Def{
			ID: UsersAlarmID, Tag: "__nautilus.users-file-down",
			Name:     "Users file cannot be read: no local user can sign in or use a token",
			Priority: alarm.High, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: func() bool {
			s := srv.Load()
			return s != nil && s.UsersFileDown()
		},
	}
}

// LiveGrantsAlarmID is the system alarm raised while the role grants
// changed on the running controller need a person (#1568): their file
// cannot be read, or a name's live grants and the manifest differ.
const LiveGrantsAlarmID = "nautilus.live-grants"

// liveGrantsAlarm is the live grants' system alarm.
func liveGrantsAlarm(srv *atomic.Pointer[server.Server]) project.SystemAlarm {
	return project.SystemAlarm{
		Def: alarm.Def{
			ID: LiveGrantsAlarmID, Tag: "__nautilus.live-grants",
			Name:     "Role grants changed on this controller need attention: the manifest differs (the lesser applies) or their file cannot be read (naut auth status)",
			Priority: alarm.Medium, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: func() bool {
			s := srv.Load()
			return s != nil && s.LiveGrantsTrouble()
		},
	}
}

// PushHeldAlarmID is the system alarm raised while the push subscriptions'
// standing sweep is holding a mass revocation instead of deleting it.
const PushHeldAlarmID = "nautilus.push-held"

// pushHeldAlarm is raised while subscriptions are held: many people failed
// standing at once, which a wrong users.json does.
func pushHeldAlarm(srv *atomic.Pointer[server.Server]) project.SystemAlarm {
	return project.SystemAlarm{
		Def: alarm.Def{
			ID: PushHeldAlarmID, Tag: "__nautilus.push-held",
			Name:     "Push subscriptions held, not sent: many people stopped standing at once (check users.json, and the pair's users check)",
			Priority: alarm.High, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: func() bool {
			s := srv.Load()
			return s != nil && s.PushHeld() > 0
		},
	}
}

// WitnessLeaseAlarmID is the system alarm raised while the witness
// refuses a pair member's votes for their lease (#710): the pair has no
// fault tolerance left.
const WitnessLeaseAlarmID = "nautilus.witness-lease"

// witnessLeaseAlarm is raised while the witness refuses this controller's
// lease (WitnessLeaseCondition), cleared once it takes it again.
func witnessLeaseAlarm(m *pairMember) project.SystemAlarm {
	return project.SystemAlarm{
		Def: alarm.Def{
			ID: WitnessLeaseAlarmID, Tag: "__nautilus.witness-lease",
			Name:     "Redundancy: the witness refuses this pair's lease, so the pair has no fault tolerance (start the witness with this pair's --lease)",
			Priority: alarm.High, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: m.WitnessLeaseRefused,
	}
}

// SMSAckSuspendedAlarmID is the system alarm raised while this controller
// takes no SMS reply: too many wrong reply codes in a day (#715 inbound).
const SMSAckSuspendedAlarmID = "nautilus.sms-ack-suspended"

// smsAckSuspendedAlarm is raised while SMS acknowledgements are suspended:
// someone may be guessing codes, and pages offer no reply until it ends.
func smsAckSuspendedAlarm(srv *atomic.Pointer[server.Server]) project.SystemAlarm {
	return project.SystemAlarm{
		Def: alarm.Def{
			ID: SMSAckSuspendedAlarmID, Tag: "__nautilus.sms-ack-suspended",
			Name:     "SMS acknowledgements suspended for up to a day: too many wrong reply codes (someone may be forging replies); links and the HMI still acknowledge",
			Priority: alarm.High, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: func() bool {
			s := srv.Load()
			return s != nil && s.SMSAckSuspended()
		},
	}
}

// openAlarmContacts gives the project the contacts and secrets files in
// the controller's state directory (#715) when alarms.channels configures
// a channel that pages people. A file that cannot be read is not a reason
// to stop a controller: it is said here, and each send that needs it
// fails (journalled, class config) until it is fixed. No state directory
// at all leaves the project without one, and NewAlarms refuses.
func openAlarmContacts(proj *project.Project, dir string, getenv func(string) string, stderr io.Writer, paired bool) (string, error) {
	if proj.Alarms == nil || len(proj.Alarms.Channels.Kinds()) == 0 {
		return "", nil
	}
	sd, err := controllerStateDir("the alarm contacts", proj.AuthStateDir, proj.Name, dir, dir != "", getenv)
	if err != nil {
		return "", err
	}
	// The push key before the contacts are checked: a controller that is
	// not half of a pair makes it here, and a pair is told to copy one.
	if c := proj.Alarms.Channels; c != nil && c.Push != nil {
		_, _ = loadPushKey(sd, "naut run", !paired, stderr) // a failure is said by pushOptions
	}
	st, err := oncall.Open(sd)
	if err != nil {
		fprintf(stderr, "naut run: alarms: %v: pages that need it fail until it is fixed\n", err)
	}
	proj.AlarmDirectory = st
	// What naut alarms contacts check finds, said at every start: each
	// controller of a pair keeps its own files, and a standby's gaps show
	// only when it leads. Warnings: a missing number fails that one page
	// (no-contact), it does not stop a controller.
	errs, _ := checkContacts(proj.Alarms, sd, true)
	for _, e := range errs {
		fprintf(stderr, "naut run: warning: %s\n", e)
	}
	return sd, nil
}

// journalInsecureChannels journals, once at start, each alarm channel
// configured with insecure: true (#715): it does not verify its server,
// and an auditor must be able to find that it ran so.
func journalInsecureChannels(proj *project.Project, srv interface {
	RecordSystem(action, target string, detail map[string]any)
}) {
	if proj.Alarms == nil {
		return
	}
	// A channel whose requests go through a proxy (HTTPS_PROXY, honouring
	// NO_PROXY): TLS stays end to end through CONNECT, but an auditor
	// should know the path. Its presence and host only, never credentials.
	for _, p := range proj.Alarms.Channels.Proxied() {
		fprintf(os.Stderr, "naut run: alarms.channels.%s goes through the proxy %s\n", p.Kind, p.Host)
		srv.RecordSystem("alarm.channel-proxy", p.Kind, map[string]any{"proxy": p.Host})
	}
	if o := proj.Alarms.Oncall; o.AckURL != "" && o.AckURLInsecure {
		fprintf(os.Stderr, "naut run: warning: alarms.oncall.ack-url-insecure: true: ack links cross the network in plaintext (%s)\n", o.AckURL)
		srv.RecordSystem("alarm.ack-url-insecure", o.AckURL, map[string]any{
			"reason": "alarms.oncall.ack-url-insecure: true: an ack link acknowledges as the person paged, and it is sent over http",
		})
	}
	for _, k := range proj.Alarms.Channels.Insecure() {
		fprintf(os.Stderr, "naut run: warning: alarms.channels.%s has insecure: true: its server's certificate is not verified\n", k)
		srv.RecordSystem("alarm.channel-insecure", k, map[string]any{
			"reason": "alarms.channels." + k + ".insecure: true: the server's certificate is not verified, and with no credential to send it may run in plaintext",
		})
	}
}

// startAlarms builds the project's alarm engine over rt, before the scan
// loop starts: the engine registers itself on the runtime's post-scan
// hook, and SetAlarms hands it to the retain saver, so the first takeover
// restores the acknowledgements the last leader saved rather than
// re-annunciating them. Nil when the project has no alarms. Split out of
// runProject, which blocks on Ctrl+C, so the wiring has a test.
func startAlarms(proj *project.Project, rt *runtime.Runtime, sys ...project.SystemAlarm) (*project.Alarms, error) {
	alarms, err := proj.NewAlarms(rt, sys...)
	if err != nil || alarms == nil {
		return nil, err
	}
	rt.SetAlarms(alarms.Engine)
	return alarms, nil
}

// hmiBanner decides what runProject's banner says about the
// HMI/dashboard, printing a one-line warning to stderr when server.hmi is
// configured but not built yet. Split out of runProject (which blocks on
// Ctrl+C, so it isn't a convenient thing to unit test directly) so this
// decision — the same one `naut build` makes about its own warning — has
// a testable entry point of its own.
// boundAddr is the configured address with the port the listener actually
// got: the host stays as written ("", "0.0.0.0", "localhost"), so the banner
// reads like the manifest, and only a port 0 changes.
func boundAddr(configured string, ln net.Listener) string {
	host, _, err := net.SplitHostPort(configured)
	if err != nil {
		return ln.Addr().String()
	}
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return configured
	}
	return net.JoinHostPort(host, port)
}

func hmiBanner(proj *project.Project, addr, built string, stderr io.Writer) string {
	switch {
	case built != "":
		return built + " + tag API on http://" + addr
	case proj.HMIDir != "" && proj.HMIMissing:
		// project.Load already left Server.HMI nil for this — the
		// built-in dashboard has "/", exactly as if server.hmi were
		// unset — but a dev who set server.hmi and expects to see their
		// own HMI deserves to know why they're not.
		fprintf(stderr,
			"naut run: server.hmi: %s is not built yet — serving the "+
				"built-in dashboard instead; run the HMI's own build "+
				"(npm run build in %s) and restart to serve it\n",
			proj.HMIDir, project.HMIBuildHint(proj.HMIDir))
		return "dashboard + tag API on http://" + addr
	case proj.HMIDir != "" && proj.HMIApp == "" && proj.Server.HMINotice == "": // an app naut builds and could not is not there
		return "hmi (" + quotedInSim(proj.HMIDir) + ") + tag API on http://" + addr
	default:
		return "dashboard + tag API on http://" + addr
	}
}

// warnStaleHMI prints a one-line warning when a source the HMI compiles
// in (its own code, the project's mimic and scene documents) changed after
// server.hmi was last built — the served or embedded HMI is then the old
// one. naut never runs the HMI's build itself: a controller has no Node.
func warnStaleHMI(cmd string, fsys fs.FS, proj *project.Project, w io.Writer) {
	if proj.HMIDir == "" || proj.HMIMissing || proj.HMIApp != "" {
		return
	}
	src := project.StaleHMISource(fsys, proj.HMIDir)
	if src == "" {
		return
	}
	hint := project.HMIBuildHint(proj.HMIDir)
	fprintf(w, "%s: server.hmi: %s is older than %s — the HMI shows the last build; "+
		"run npm run build in %s (or npm run dev there while editing)\n", cmd, proj.HMIDir, src, hint)
}

// addrInUse reports a listen that failed because the port is taken (on
// Windows the error is WSAEADDRINUSE, which syscall.EADDRINUSE isn't).
func addrInUse(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "address already in use") || strings.Contains(msg, "Only one usage of each socket address")
}

// nextFreePort listens on the first free port of the next twenty after
// addr's, on the same host.
func nextFreePort(addr string) (string, net.Listener) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n == 0 {
		return "", nil
	}
	for p := n + 1; p <= n+20 && p < 65536; p++ {
		alt := net.JoinHostPort(host, strconv.Itoa(p))
		if ln, err := net.Listen("tcp", alt); err == nil {
			return alt, ln
		}
	}
	return "", nil
}

// selfAddr is what a standby needs to reach this replica: the pod IP from
// the downward API joined with the API's listen port. Empty outside a
// cluster — standalone mode has nobody to proxy to.
func selfAddr(addr string) string {
	ip := os.Getenv("POD_IP")
	if ip == "" {
		return ""
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	return net.JoinHostPort(ip, port)
}

func runRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	manifest := fs.String("m", "", manifestFlagUsage)
	simOnly := fs.Bool("sim-only", false, "touch nothing real, whatever the project says: its drivers are simulated, its peers, servers and senders are off, nothing outside its directory is read and nothing in it is written. Takes one directory, the one with the manifest. What the project asks for and does not get is listed")
	stateDir := fs.String("state-dir", "", "with --sim-only: where to keep the retained values, the audit journal, the users and the notes (default: a temporary directory, removed at the end)")
	drivers := fs.String("sim-drivers", simDriversOnline, "with --sim-only: online has the simulated drivers answer, with inputs at their init; offline leaves them not connected, as devices that were never reached: __Online is FALSE and the inputs are not good")
	fromProject := fs.Bool("retain-from-project", false, "with --sim-only: start from the values in the project's own retain file (retain.file, relative to the project), when the state directory has none yet. Tags, instance members and program locals are copied; online edits and the rest are not. The file is never written")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if late := lateSimOnly(fs.Args()); late != "" {
		fprintf(os.Stderr, "naut run: %s after the path has no effect; nothing was started\n", late)
		return 2
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	driversSet := false // also to nothing, as a script's empty variable does
	fs.Visit(func(f *flag.Flag) { driversSet = driversSet || f.Name == "sim-drivers" })
	switch {
	case driversSet && !*simOnly:
		fprintln(os.Stderr, "naut run: --sim-drivers goes with --sim-only; without it the project's drivers are real")
		return 2
	case *drivers != simDriversOnline && *drivers != simDriversOffline:
		fprintf(os.Stderr, "naut run: --sim-drivers %q: online or offline\n", *drivers)
		return 2
	}
	if *fromProject && !*simOnly {
		fprintln(os.Stderr, "naut run: --retain-from-project goes with --sim-only; without it the project's retained values are read from where its manifest says")
		return 2
	}
	simDrivers, simRetainWanted = *drivers, *fromProject
	switch {
	case *simOnly:
		end, err := plainOutput()
		if err != nil {
			fprintln(os.Stderr, "naut run: --sim-only cannot start:", err)
			return 2
		}
		defer end()
		code, done, ok := enterSimRun(fs, *manifest, *stateDir)
		if !ok {
			return code
		}
		defer done()
	case *stateDir != "":
		fprintln(os.Stderr, "naut run: --state-dir goes with --sim-only; a project's own state is where its manifest says (retain.file, audit.path, auth.state-dir)")
		return 2
	}
	return runProject(project.DirFS(dir), *manifest, "", dir)
}

// historyMarker is the archive entry holding a built binary's captured git
// history (a server.ProgramHistory as JSON). Dot-named like .manifest: the
// archive walk skips dotfiles, so nothing in a project can collide with it,
// and `unzip -p <binary> .history` answers "what commits shipped in this?".
const historyMarker = ".history"

// loadHistory resolves where this controller's program history comes from:
// the archive entry a `naut build` embedded, or a live git capture of
// the checkout `naut run` was pointed at. The work happens on first use —
// GET /api/program/history triggers it, startup never waits.
func loadHistory(fsys fs.FS, dir string) func() *server.ProgramHistory {
	return historySource(fsys, dir, "").get
}

// historySource is loadHistory's history with its refresh (nil when there
// is nothing to read again). In sim-only there is none: git is not run,
// and a file with the archive's name in the project is the project's word
// about itself.
func historySource(fsys fs.FS, dir, bootHead string) (s struct {
	get     func() *server.ProgramHistory
	refresh func()
}) {
	if project.SimOnly() {
		s.get = func() *server.ProgramHistory { return nil }
		return s
	}
	p := newProgHistory(fsys, dir, bootHead)
	s.get = p.get
	if dir != "" {
		s.refresh = p.refresh
	}
	return s
}

// manifestFlagUsage documents -m on every command that loads a project.
// One project, one set of programs, several manifests: a site differs by
// which tag files it composes and which controller it points at, and each
// manifest is committed, so what deploys is always something you can read.
const manifestFlagUsage = "manifest to load, relative to the project " +
	"(default nautilus.yaml); e.g. sites/hayward.yaml"

// ── build: emit a deployable binary ─────────────────────────────────────────
// The output is THIS executable with the project zipped onto its tail and a
// 16-byte footer (offset + magic). On start, main() checks the footer and
// becomes the controller instead of the CLI — one file to ship, like any
// compiled program. NAUTILUS_CLI=1 forces CLI behavior on a built binary.

var embedMagic = [8]byte{'N', 'A', 'U', 'T', 'P', 'R', 'O', 'J'}

func runBuild(args []string) int {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	out := fs.String("o", "", "output binary name (default: the manifest's name)")
	manifest := fs.String("m", "", manifestFlagUsage)
	runner := fs.String("runtime", "", "the naut binary the controller is built on (default: this one); a release's linux_arm64 naut builds an ARM64 controller from any machine")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	// Check the runtime before the project, so a wrong path fails fast and
	// before any HMI build spends its seconds.
	var target string
	if *runner != "" {
		t, err := checkRuntime(*runner)
		if err != nil {
			fprintln(os.Stderr, "naut build: -runtime:", err)
			return 1
		}
		target = t
	}

	// The project must load AND compile before it ships.
	proj, err := project.Load(os.DirFS(dir), *manifest)
	if err != nil {
		fprintln(os.Stderr, "naut build:", err)
		return 1
	}
	if _, err := runtime.New(proj.Runtime); err != nil {
		fprintln(os.Stderr, "naut build: compile:", err)
		return 1
	}
	// server.hmi naming a directory that hasn't been built yet is not a
	// build error: `naut run` already falls back to the built-in
	// dashboard for the exact same reason (project.Load leaves Server.HMI
	// nil — see Project.HMIMissing), and the HMI's own build lives in a
	// separate project (npm run build) most devs haven't run before their
	// first `naut build`. Warn and ship the binary without an embedded
	// HMI — emitBinary's walk of dir simply won't find a directory that
	// isn't there, so nothing further needs to change to make that true.
	// A path that exists but isn't a directory, or one that escapes the
	// project, is already a hard error out of project.Load, above.
	if proj.HMIMissing {
		fprintf(os.Stderr,
			"naut build: server.hmi: %s is not built yet — the binary will serve "+
				"the built-in dashboard; run the HMI's own build (npm run build in "+
				"%s) and rebuild to embed it\n",
			proj.HMIDir, project.HMIBuildHint(proj.HMIDir))
	}
	warnStaleHMI("naut build", os.DirFS(dir), proj, os.Stderr)
	if refused, err := finishedLinksOut(proj, dir); err != nil || len(refused) > 0 {
		if err != nil {
			fprintln(os.Stderr, "naut build:", err)
		}
		for _, msg := range refused {
			fprintln(os.Stderr, "naut build:", msg)
		}
		return 1
	}
	// naut builds the HMI itself and ships it built, so the controller
	// serves it at boot (project.BuiltHMIDir) and never compiles: a screen
	// that doesn't build fails the build, as a program that doesn't would.
	var hmiFiles map[string][]byte
	if src := hmiSource(proj); src != "" {
		res, err := buildHMI(proj, dir)
		if err != nil {
			fprintf(os.Stderr, "naut build: hmi: %s didn't build:\n", src)
			printBuildError(os.Stderr, "  ", err)
			return 1
		}
		printBuildWarnings(os.Stderr, "naut build: hmi: ", res.Warnings)
		hmiFiles = res.Files
		fmt.Printf("hmi: %s, %s, built in %s\n", src, plural(len(res.Pages), "page"), res.Took.Round(100*time.Millisecond))
	}

	name := *out
	if name == "" {
		name = proj.Name
	}
	self := *runner
	if self == "" {
		var err error
		if self, err = os.Executable(); err != nil {
			fprintln(os.Stderr, "naut build:", err)
			return 1
		}
	}
	// Provenance rides the artifact: capture the project's git history here,
	// where .git exists, so the deployed controller can answer for its own
	// commits from an air-gapped network. No repo is fine — the endpoint
	// just serves an empty history.
	history, note := captureHistory(dir)
	archiveBytes, err := emitBinary(self, dir, name, *manifest, history, hmiFiles)
	if err != nil {
		fprintln(os.Stderr, "naut build:", err)
		return 1
	}
	if target != "" {
		note += " — for " + target
	}
	fmt.Printf("built %s — a self-contained controller (run it like any binary; NAUTILUS_ADDR/NAUTILUS_TOKEN apply)%s\n", name, note)
	if archiveBytes > embedSizeWarning {
		fprintf(os.Stderr,
			"naut build: warning: the embedded project is %.1f MB (over the %d MB comfort threshold) — "+
				"if server.hmi is set, check its build didn't drag in a dependency tree (node_modules etc. "+
				"should already be excluded; a stray copy elsewhere in the project would not be)\n",
			float64(archiveBytes)/(1024*1024), embedSizeWarning/(1024*1024))
	}
	return 0
}

// checkRuntime vets a -runtime path: it must be an executable, not the
// release archive it came in (the likeliest mistake is passing
// nautilus_<v>_linux_arm64.tar.gz). It returns the platform it targets
// ("linux/arm64") for the build line when the file is ELF, which every
// controller nautilus runs on is, and "" for another executable format.
func checkRuntime(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return "", err
	} else if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", path)
	}
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return "", fmt.Errorf("%s is not an executable", path)
	}
	switch {
	case magic == [4]byte{0x7f, 'E', 'L', 'F'}:
		ef, err := elf.NewFile(f)
		if err != nil {
			return "", fmt.Errorf("%s: %v", path, err)
		}
		arch := map[elf.Machine]string{
			elf.EM_AARCH64: "arm64", elf.EM_ARM: "arm", elf.EM_X86_64: "amd64",
			elf.EM_386: "386", elf.EM_RISCV: "riscv64",
		}[ef.Machine]
		if arch == "" {
			arch = ef.Machine.String()
		}
		return "linux/" + arch, nil
	case magic[0] == 'M' && magic[1] == 'Z', // Windows
		magic == [4]byte{0xcf, 0xfa, 0xed, 0xfe}: // Mach-O 64-bit
		return "", nil
	case magic[0] == 0x1f && magic[1] == 0x8b:
		return "", fmt.Errorf("%s is a gzip archive: extract naut from it first (tar xzf %s naut)", path, filepath.Base(path))
	}
	return "", fmt.Errorf("%s is not an executable", path)
}

// embedSizeWarning is where `naut build` starts saying something: a
// controller binary is meant to be "one file to ship," and an HMI's own
// build output is normally a few MB of hashed JS/CSS — comfortably under
// this. Not a hard limit (the archive still embeds and the binary still
// runs), just a nudge to look at what's riding along.
const embedSizeWarning = 50 * 1024 * 1024

// captureHistory snapshots dir's git history as the JSON `.history` embeds,
// plus a note for the build line. Failures degrade to no history — a build
// must not fail because provenance couldn't be read.
func captureHistory(dir string) ([]byte, string) {
	h, err := vcs.Capture(dir, vcs.DefaultDepth)
	if err != nil {
		fprintln(os.Stderr, "naut build: program history:", err, "(continuing without it)")
		return nil, ""
	}
	if h == nil {
		return nil, noHistoryNote(dir)
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return nil, ""
	}
	note := fmt.Sprintf(" — %d commits of program history embedded", len(h.Commits))
	if h.BuiltDirty {
		note += " (working tree dirty)"
	}
	return raw, note
}

// noHistoryNote says why a build embeds no history. A directory `naut new`
// just made is a repository with no commits yet, and calling that "not a
// repo" sent people to run init in a directory that already has one.
func noHistoryNote(dir string) string {
	if g, err := vcs.Open(dir, nil); err == nil {
		if _, err := g.Output("rev-parse", "--git-dir"); err == nil {
			return " — no git history embedded (no commits yet)"
		}
	}
	return " — no git history embedded (not a repo)"
}

// manifestMarker records which manifest a built binary loads, for projects
// holding more than one (`naut build -m sites/hayward.yaml`). Every
// manifest ships in the archive — the marker only says which one boots, so
// the binary still carries the whole reviewable project. A dot-name because
// the archive walk skips dotfiles: nothing in the project can collide with
// it, and `unzip -p <binary> .manifest` answers "what is this built from?".
const manifestMarker = ".manifest"

// embeddedManifest reads the marker, or "" for a project built without -m
// (which means nautilus.yaml, the default everywhere else).
func embeddedManifest(fsys fs.FS) string {
	raw, err := fs.ReadFile(fsys, manifestMarker)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// authNotice is what naut run says about the manifest's auth: block, so
// nobody runs a controller believing a block protects it before it does.
// It decides every read and write through the HTTP API, every OPC UA
// write (a user's, or a certificate's it maps, #708 PR 8a) and every
// Sparkplug command write (#708 PR 8b), and every OPC UA read (#1131).
// A project whose sparkplug.writable opens tags while the block grants
// Sparkplug nothing is told that every command write is now refused, and
// how to allow them.
func authNotice(proj *project.Project) string {
	if proj.Auth == nil {
		return ""
	}
	msg := opcuaAnonymousReadsNotice(proj)
	if sparkplugGrantMissing(proj) {
		msg += authSparkplugNotice
	}
	return msg
}

// sparkplugGrantMissing reports a project whose sparkplug.writable opens
// tags while its auth: block grants Sparkplug commands no write anywhere
// (no auth.sparkplug, or only roles without write, such as viewer): every
// command write is refused (#708 PR 8b), which a project that had writes
// before its auth: block (or before 8b) should be told.
func sparkplugGrantMissing(proj *project.Project) bool {
	return proj.Auth != nil && len(proj.SparkplugWritable()) > 0 && !proj.Auth.Holds(auth.Sparkplug(""), auth.Write)
}

// sparkplugIdentity is what naut run hands its Sparkplug node (#708 PR
// 8b): the tag API's auth: block and journal, when the manifest has an
// auth: block; nil without one, so a project without auth: runs its node
// exactly as before (the write gate alone, no journal entries).
func sparkplugIdentity(proj *project.Project, srv *server.Server) sparkplug.Identity {
	if proj.Auth == nil {
		return nil
	}
	return srv.Surface(audit.SourceSparkplug)
}

// opcuaIdentity is what naut run hands its OPC UA server (#708 PR 8a):
// the tag API's sign-in, auth: block and journal, when the manifest has an
// auth: block; nil without one, so a project without auth: runs its OPC UA
// server exactly as before (no UserName tokens, no journal entries).
func opcuaIdentity(proj *project.Project, srv *server.Server) opcuaserver.Identity {
	if proj.Auth == nil {
		return nil
	}
	return srv.Surface(audit.SourceOPCUA)
}

// authFacadeNotice is what naut logix serve --project and naut siemens
// serve say about an auth: block: they have no users file, so no browser
// sign-in, and a request without a token is anonymous.
const authFacadeNotice = "auth: this serve has no browser sign-in: every request needs a token (Authorization: Bearer …),\n" +
	"      reads included, unless the auth: block sets anonymous: viewer.\n"

// opcuaAnonymousReadsNotice is the line for a project with an auth: block
// and an OPC UA server whose auth.anonymous grants no read (the default,
// none): an OPC UA client with no user and no mapped certificate, the None
// endpoint's included, reads and browses nothing (#1131). A SCADA client
// that read anonymously before the block was added stops reading, so the
// line names the three ways to bring it back. "" when the project is not
// that, or anonymous may read.
func opcuaAnonymousReadsNotice(proj *project.Project) string {
	if proj.Auth == nil || proj.OPCUA == nil || proj.Auth.Holds(auth.Anonymous, auth.Read) {
		return ""
	}
	return "auth: the OPC UA server needs `read` like the HTTP API: with auth.anonymous: none, a client with no user and no mapped certificate (the None endpoint's too) reads and browses nothing.\n" +
		"      To let it, set `anonymous: viewer` under auth:, or have it sign in with a UserName token, or map its certificate under auth.opcua-certificates; then restart naut run.\n"
}

// authSparkplugNotice is the line for a project whose sparkplug.writable
// opens tags while its auth: block grants Sparkplug commands nothing.
const authSparkplugNotice = "auth: sparkplug.writable opens tags, but the auth: block's sparkplug: grants no write (no grant, or a role without write such as viewer),\n" +
	"      so every Sparkplug command write is refused. To allow them, set `sparkplug: operator` (or a role with write, with areas) under auth:, then restart naut run.\n"

// openUsers opens the controller's users file when its auth: block grants
// a user a role or signs browsers in at an OIDC provider (whose pins and
// sign-outs live beside it) (nil, nil otherwise: no state directory is needed, so a
// box not under systemd starts as before): auth.state-dir, else
// $STATE_DIRECTORY, else (naut run in a checkout, outside systemd) the
// developer's $XDG_STATE_HOME/nautilus/<name>. A built controller has no
// checkout (dir is ""), so it never falls back to a home directory.
func openUsers(proj *project.Project, dir string, getenv func(string) string) (*users.Store, error) {
	if proj.Auth == nil || !proj.Auth.HasUsers() && !proj.Auth.OIDC() {
		return nil, nil
	}
	path, err := usersFile(proj.AuthStateDir, proj.Name, dir, dir != "", getenv)
	if err != nil {
		return nil, err
	}
	return users.Open(path)
}

// withAuth puts the manifest's auth: block (#708) on sopts, with each
// service token's secret from NAUTILUS_TOKEN_<NAME> (serviceTokenSecrets).
// Nil (no block) leaves sopts as it is. naut run and naut logix serve
// --project both serve a manifest that can hold the block, so both
// enforce it through here.
func withAuth(sopts *server.Options, pol *auth.Policy, getenv func(string) string) error {
	if pol == nil {
		return nil
	}
	secrets, err := serviceTokenSecrets(pol.ServiceTokens(), sopts.AuthToken, getenv)
	if err != nil {
		return err
	}
	sopts.Auth, sopts.ServiceTokens = pol, secrets
	return nil
}

// serviceTokenSecrets reads each service token's secret from
// NAUTILUS_TOKEN_<NAME>. A missing one is an error naming the variable
// (never a value).
func serviceTokenSecrets(names []string, authToken string, getenv func(string) string) (map[string]string, error) {
	out, missing, err := readServiceTokens(names, authToken, getenv)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		for i, name := range missing {
			missing[i] = serviceTokenEnv(name)
		}
		return nil, fmt.Errorf("service tokens without a secret: set %s", strings.Join(missing, ", "))
	}
	return out, nil
}

func serviceTokenEnv(name string) string { return "NAUTILUS_TOKEN_" + strings.ToUpper(name) }

// readServiceTokens is the secrets that are set, and the names of the tokens
// that have none. A secret that is NAUTILUS_TOKEN's or another token's is an
// error: a request presenting it would be two principals.
func readServiceTokens(names []string, authToken string, getenv func(string) string) (out map[string]string, missing []string, err error) {
	out = map[string]string{}
	seen := map[string]string{}
	if authToken != "" {
		seen[authToken] = "NAUTILUS_TOKEN"
	}
	for _, name := range names {
		env := serviceTokenEnv(name)
		secret := getenv(env)
		if secret == "" {
			missing = append(missing, name)
			continue
		}
		if other, dup := seen[secret]; dup {
			return nil, nil, fmt.Errorf("%s is the same secret as %s: give each token its own", env, other)
		}
		seen[secret] = env
		out[name] = secret
	}
	return out, missing, nil
}

// openAudit opens the audit journal the manifest's audit: section places
// (default ./audit). A failure is reported, not fatal: a read-only working
// directory must not stop a controller, and the server keeps the entries
// in memory instead.
func openAudit(proj *project.Project, stderr io.Writer) (*audit.FileJournal, error) {
	dir, keep := proj.AuditJournal()
	j, err := audit.OpenFile(dir, audit.FileOptions{Keep: keep})
	if err != nil {
		fprintf(stderr, "audit: ERROR: %v: actions are allowed but journalled in memory only, lost on restart (set audit.path in nautilus.yaml to a writable directory)\n", err)
		return nil, err
	}
	// The retention in force, journalled at every open: every prune names
	// it, and verify --anchor checks each prune against it (#709 PR 9b).
	if _, err := j.RecordRetention(processUser()); err != nil {
		fprintf(stderr, "audit: recording the retention: %v\n", err)
	}
	return j, nil
}

// processUser names who started naut run, for the retention entry.
func processUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// pruneAudit removes journal files older than audit.keep-days, at start
// and then daily. With a copy in Postgres (gate set), a prune waits while
// a lowered retention is not yet anchored (waitToPrune).
func pruneAudit(ctx context.Context, j *audit.FileJournal, gate func(context.Context) gateAnswer, stderr io.Writer) {
	dir := j.Dir()
	pruneAuditWith(ctx, j, gate, func() (float64, error) { return diskUsed(dir) }, stderr)
}

func pruneAuditWith(ctx context.Context, j *audit.FileJournal, gate func(context.Context) gateAnswer, used func() (float64, error), stderr io.Writer) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		// Every prune names the retention journalled before it: one that
		// failed at open is tried again, and nothing is pruned without it.
		if j.RetentionSeq() == 0 {
			if _, err := j.RecordRetention(processUser()); err != nil {
				fprintf(stderr, "audit: prune skipped: the retention could not be journalled: %v\n", err)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
				continue
			}
		}
		prune := j.Prune
		if gate != nil {
			ok, unanchored := waitToPrune(ctx, gate, used, 2*time.Second, stderr)
			if !ok {
				return
			}
			if unanchored {
				prune = j.PruneUnanchored
			}
		}
		if _, err := prune(); err != nil {
			fprintf(stderr, "audit: prune: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// embedSkipDirs names project subdirectories that never ship, however large
// they are on disk: dependency trees a package manager can regenerate, not
// project sources. This matters more once an hmi/ directory can sit inside
// the project (server.hmi points at its *build* output, e.g. hmi/build) —
// without this, a `naut build` run from beside an un-.gitignore'd
// node_modules would embed the whole SvelteKit toolchain into the CLI
// binary instead of the few static files server.hmi actually needs. Named
// the same as runCheck's own source walk (cmd/naut/check.go), for the
// same reason: neither is a project source.
var embedSkipDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true}

// buildLeavesOut reports whether `naut build` leaves the project file at
// rel (slash-separated, relative to the project) out of a controller, by
// its path alone: a dot path, a file under a directory it skips, an
// acceptance suite (tests gate the deploy, they do not ride along), a
// vendored profile's simulator (the profile itself ships), the audit
// journal (this machine's record), or one of fixtures (the virtual devices
// and the requirements, as project paths; the build itself goes by their
// absolute paths). The build also leaves out by content: a certificate
// store, a private key, a link to one.
func buildLeavesOut(rel string, fixtures map[string]bool) bool {
	if strings.HasPrefix(rel, ".") || strings.HasSuffix(rel, acceptance.SuffixTest) || fixtures[rel] {
		return true
	}
	segs := strings.Split(rel, "/")
	for _, seg := range segs[:len(segs)-1] {
		if embedSkipDirs[seg] {
			return true
		}
	}
	if strings.HasPrefix(rel, devprofile.ProjectDir+"/") && path.Ext(rel) != ".yaml" {
		return true
	}
	base := segs[len(segs)-1]
	return audit.IsJournalFile(base) || base == audit.LockName
}

// isPKIStore reports whether dir is an OPC UA certificate store (it holds
// own/private, where the server's private key lives): `naut run` from the
// project directory makes ./pki there by default, and a key must never ride
// along inside a built binary.
func isPKIStore(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, "own", "private"))
	return err == nil && fi.IsDir()
}

// pemPrivateKey reports a PEM file holding a private key, wherever it sits
// in the project.
func pemPrivateKey(raw []byte) bool {
	head := raw[:min(len(raw), 4096)]
	return bytes.HasPrefix(bytes.TrimSpace(head), []byte("-----BEGIN")) && bytes.Contains(head, []byte("PRIVATE KEY-----"))
}

// privateIn reports what naut keeps for itself in the project root, by its real
// path: a certificate store, a private key, the audit journal. It is never
// packed into a controller nor served, a link to it neither.
func privateIn(root string) func(real string) bool {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return func(real string) bool {
		if name := filepath.Base(real); audit.IsJournalFile(name) || name == audit.LockName {
			return true
		}
		for d := real; ; d = filepath.Dir(d) {
			if isPKIStore(d) {
				return true
			}
			if d == root || d == filepath.Dir(d) {
				break
			}
		}
		if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() {
			return false
		}
		f, err := os.Open(real)
		if err != nil {
			return false
		}
		defer f.Close()
		head, _ := io.ReadAll(io.LimitReader(f, 4096))
		return pemPrivateKey(head)
	}
}

// absResolved is p's absolute path with every link followed, those of the
// working directory a relative p starts from included.
func absResolved(p string) (string, error) {
	if !filepath.IsAbs(p) {
		wd, err := os.Getwd() // may name the directory by way of a link
		if err != nil {
			return "", err
		}
		// Not filepath.Join: a ".." is followed from where the links lead.
		p = wd + string(filepath.Separator) + p
	}
	return filepath.EvalSymlinks(p)
}

// emitBinary appends dir's project (plus manifest/history markers) onto a
// copy of the runner at self, writing the result to out. It returns the
// archive's uncompressed byte total — runBuild's size warning threshold —
// alongside the usual error.
func emitBinary(self, dir, out, manifest string, history []byte, hmi map[string][]byte) (int64, error) {
	src, err := os.Open(self)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	// 1. the runner: this executable, byte for byte (minus any project a
	//    previous build appended to it).
	base, err := runnerSize(src)
	if err != nil {
		return 0, err
	}
	if _, err := io.CopyN(f, src, base); err != nil {
		return 0, err
	}
	// 2. the project archive.
	zipStart := base
	var archiveBytes int64
	// The virtual devices are test fixtures, like the suites: they gate
	// the deploy and do not ride along on the controller.
	fixtures := map[string]bool{}
	if set, err := loadVirtualDevices(dir, manifest); err == nil {
		for _, f := range set.Files() {
			if abs, err := filepath.Abs(f); err == nil {
				fixtures[abs] = true
			}
		}
	} else if _, serr := os.Stat(filepath.Join(dir, virtdev.FileName)); serr == nil {
		if abs, err := filepath.Abs(filepath.Join(dir, virtdev.FileName)); err == nil {
			fixtures[abs] = true
		}
	}
	// The requirements file is dev-time too: the runtime never reads it,
	// and without the suites its trace means nothing (requirements.md §6).
	mname := manifest
	if mname == "" {
		mname = project.ManifestName
	}
	if m, err := project.ReadManifest(os.DirFS(dir), mname); err == nil && m.Requirements != "" {
		if abs, err := filepath.Abs(filepath.Join(dir, filepath.FromSlash(path.Clean(m.Requirements)))); err == nil {
			fixtures[abs] = true
		}
	}
	private := privateIn(dir)
	root, err := absResolved(dir)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(f)
	err = walkroot.Dir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if (p != dir && embedSkipDirs[d.Name()]) || isPKIStore(p) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		// Ship the sources, not the artifacts: prior builds are no source.
		if rel == out || rel == filepath.Base(out) {
			return nil
		}
		if abs, err := filepath.Abs(p); err == nil && fixtures[abs] {
			return nil
		}
		if buildLeavesOut(rel, nil) {
			return nil
		}
		// outside is where a link that leads out of the project goes.
		var outside string
		if d.Type()&os.ModeSymlink != 0 {
			if real, err := filepath.EvalSymlinks(p); err == nil && private(real) {
				return nil // as the file itself does not
			}
			if real, err := filepath.EvalSymlinks(filepath.Join(root, rel)); err == nil {
				if in, err := filepath.Rel(root, real); err != nil || !filepath.IsLocal(in) {
					outside = real
				}
			}
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if pemPrivateKey(raw) {
			return nil // a key (an OPC UA client's pki-dir in the project, say) never ships
		}
		// Shared code linked in ships, and whoever builds is told.
		if outside != "" {
			fprintf(os.Stderr, "naut build: packing %q, a link to %q outside the project\n", rel, outside)
		}
		w, err := zw.Create(rel)
		if err != nil {
			return err
		}
		archiveBytes += int64(len(raw))
		_, err = w.Write(raw)
		return err
	})
	if err != nil {
		return 0, err
	}
	if manifest != "" {
		w, err := zw.Create(manifestMarker)
		if err != nil {
			return 0, err
		}
		if _, err := w.Write([]byte(manifest)); err != nil {
			return 0, err
		}
	}
	// the HMI naut built, served from there as it is (project.Load)
	hmiNames := make([]string, 0, len(hmi))
	for n := range hmi {
		hmiNames = append(hmiNames, n)
	}
	sort.Strings(hmiNames)
	for _, n := range hmiNames {
		w, err := zw.Create(project.BuiltHMIDir + "/" + n)
		if err != nil {
			return 0, err
		}
		if _, err := w.Write(hmi[n]); err != nil {
			return 0, err
		}
		archiveBytes += int64(len(hmi[n]))
	}
	if len(history) > 0 {
		w, err := zw.Create(historyMarker)
		if err != nil {
			return 0, err
		}
		if _, err := w.Write(history); err != nil {
			return 0, err
		}
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	// 3. the footer: where the zip starts, and the magic that marks a
	//    built controller.
	var footer [16]byte
	binary.LittleEndian.PutUint64(footer[:8], uint64(zipStart))
	copy(footer[8:], embedMagic[:])
	_, err = f.Write(footer[:])
	return archiveBytes, err
}

// runnerSize is where the executable's own bytes end: the whole file for a
// plain CLI, or the embedded zip's start when building FROM a built binary.
func runnerSize(f *os.File) (int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if off, ok := embeddedOffset(f, st.Size()); ok {
		return off, nil
	}
	return st.Size(), nil
}

func embeddedOffset(r io.ReaderAt, size int64) (int64, bool) {
	if size < 16 {
		return 0, false
	}
	var footer [16]byte
	if _, err := r.ReadAt(footer[:], size-16); err != nil {
		return 0, false
	}
	if [8]byte(footer[8:16]) != embedMagic {
		return 0, false
	}
	off := int64(binary.LittleEndian.Uint64(footer[:8]))
	if off < 0 || off >= size-16 {
		return 0, false
	}
	return off, true
}

// wantsHelp reports whether a built controller was asked for its usage. The
// binary takes no arguments, so a person who types --help is asking what it
// is, not asking it to start — and starting a controller (which also writes
// retain.json into the working directory) is a poor answer.
func wantsHelp(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		return true
	}
	return false
}

// builtArgs answers a built controller's arguments: help and its version,
// each printed without starting it, and anything else refused, also
// without starting (#968). done is false only with no arguments: then it
// runs.
func builtArgs(args []string, name string, stdout, stderr io.Writer) (code int, done bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch {
	case wantsHelp(args):
		fmt.Fprint(stdout, builtUsage(name))
		return 0, true
	case args[0] == "version" || args[0] == "-v" || args[0] == "--version" || args[0] == "-version":
		fprintln(stdout, "nautilus", lsp.Version)
		return 0, true
	}
	fprintf(stderr, "%s: unknown argument %q: a built controller takes none (it starts with none; %s version prints its version, %s --help how it is configured)\n", name, args[0], name, name)
	return 2, true
}

// builtUsage is what a built controller prints for --help: how it is
// configured, since it has no flags to list.
func builtUsage(name string) string {
	return "usage: " + name + `

A controller built by naut build. Run with no arguments, it starts the scan
loop, the dashboard, and the tag API, using the project embedded in this
file. It refuses to start while another process holds its tag API address
(another instance, or its own service): two must never drive the same I/O.

  ` + name + ` version    print the naut version it was built with
  ` + name + ` users …    the local users of its auth: block (naut users --help);
                     it does not start the controller
  ` + name + ` alarms contacts|secrets …
                     who escalation pages and the channels' credentials, on
                     this box (naut alarms contacts help); it does not
                     start the controller
  ` + name + ` --help     this

Environment:
  NAUTILUS_ADDR            listen address, overriding server.addr in the manifest
  NAUTILUS_TOKEN           bearer token every write requires, and every
                           request by a name not listed below
  NAUTILUS_ALLOWED_HOSTS   host names (comma-separated) the controller
                           answers by without the token, besides localhost
                           and an IP address
  NAUTILUS_HISTORIAN_URL   historian the dashboard queries for trends
  NAUTILUS_NODE            a or b: which controller of a redundant pair
                           (redundancy: peers:) this one is
  NAUTILUS_PEER_TOKEN      the secret every peer and witness request carries
  NAUTILUS_CLUSTER         the pair's cluster ID, drawn when it is commissioned
  NAUTILUS_CLI=1           run the naut command line instead of the controller

Retained state (the manifest's retain: block) is written to retain.json in the
working directory unless it targets a Kubernetes ConfigMap.
`
}

// embeddedProject opens the project a `naut build` appended to this
// executable, if any.
func embeddedProject() (fs.FS, bool) {
	if os.Getenv("NAUTILUS_CLI") == "1" {
		return nil, false
	}
	self, err := os.Executable()
	if err != nil {
		return nil, false
	}
	f, err := os.Open(self)
	if err != nil {
		return nil, false
	}
	st, err := f.Stat()
	if err != nil {
		return nil, false
	}
	off, ok := embeddedOffset(f, st.Size())
	if !ok {
		return nil, false
	}
	zr, err := zip.NewReader(io.NewSectionReader(f, off, st.Size()-16-off), st.Size()-16-off)
	if err != nil {
		return nil, false
	}
	// f stays open for the process lifetime — the zip reads from it lazily.
	return zr, true
}

// settledSched is the runtime's stats once every task that asked for a CPU
// or a priority has been placed or refused (the loops do it as they start),
// or after wait, whichever is first.
func settledSched(rt *runtime.Runtime, wait time.Duration) runtime.ScanStats {
	deadline := time.Now().Add(wait)
	for {
		s := rt.Stats()
		pending := schedPending(s.Sched)
		for _, t := range s.Tasks {
			pending = pending || schedPending(t.Sched)
		}
		if !pending || time.Now().After(deadline) {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func schedPending(s runtime.SchedStats) bool {
	return (len(s.CPUs) > 0 || s.Priority > 0) && !s.Applied && s.Error == ""
}

// schedBanner says, on the banner, which tasks did not get the CPU or
// real-time priority they asked for: a refusal is in the log and the task's
// scan.sched too, but a controller meant to run real-time that silently
// does not is the kind of wrong to say at start (#836).
func schedBanner(s runtime.ScanStats) (parts []string) {
	var realtime, pin []string
	note := func(name string, sc runtime.SchedStats) {
		switch {
		case sc.Error == "":
		case sc.Priority > 0:
			realtime = append(realtime, name)
		default: // cpu: alone, no priority asked
			pin = append(pin, name)
		}
	}
	note(runtime.MainTaskName, s.Sched)
	for _, t := range s.Tasks {
		note(quotedInSim(t.Name), t.Sched)
	}
	if len(realtime) > 0 {
		parts = append(parts, "REAL-TIME REFUSED for "+strings.Join(realtime, ", "))
	}
	if len(pin) > 0 {
		parts = append(parts, "CPU PIN FAILED for "+strings.Join(pin, ", "))
	}
	if n := len(parts); n > 0 {
		parts[n-1] += " (see the log)"
	}
	// The runtime raised GOMAXPROCS for a task at a priority on a box with
	// few cores (#830); an operator who set it, or a box with cores to
	// spare, sees nothing here.
	if s.Procs.RaisedFrom > 0 {
		parts = append(parts, fmt.Sprintf("GOMAXPROCS %d (raised from %d: a task requests a real-time priority)", s.Procs.Value, s.Procs.RaisedFrom))
	}
	return parts
}

// pairServiceLevel is the OPC UA ServiceLevel (Part 4 §6.6.2.4.5.2) a pair
// member reports, read by a client that holds a session to each and keeps
// the higher: 250 a leader with nothing standing against it, 200 a leader
// with a warning (the pair is degraded, but it is the one driving), 100 a
// standby that knows the leader and holds a synced operator log, 1 any
// other standby (no leader known, or its log not synced: it could not take
// over cleanly), 0 a controller that is a spare or held by a duplicate mark
// (it does not take part). A leader is always at 200 or more, a standby
// always less (#716).
func pairServiceLevel(st leader.Status) byte {
	switch {
	case st.Spare || st.Held:
		return 0
	case st.IsLeader && len(st.Warnings) == 0:
		return 250
	case st.IsLeader:
		return 200
	case st.Leader != "" && (st.Log == nil || st.Log.Synced):
		return 100
	}
	return 1
}

// opcuaRedundancy is a pair member's OPC UA redundancy (nil outside a pair):
// RedundancySupport Cold (a takeover keeps the retained values the state
// stream brought, not a running image), both
// members' ApplicationUris, and the ServiceLevel from the elector. A client
// may sample the level every 100 ms; the elector's status copies several
// slices under its tick lock, so the level is held for 250 ms.
func opcuaRedundancy(proj *project.Project, el leader.Election) *opcuaserver.Redundancy {
	uris := proj.OPCUAMemberURIs()
	if uris == nil || el == nil {
		return nil
	}
	return &opcuaserver.Redundancy{
		Support:      1,
		ServerURIs:   uris,
		ServiceLevel: cachedServiceLevel(func() byte { return pairServiceLevel(el.Status()) }, 250*time.Millisecond, time.Now),
	}
}

// cachedServiceLevel holds f's answer for ttl.
func cachedServiceLevel(f func() byte, ttl time.Duration, now func() time.Time) func() byte {
	var (
		mu   sync.Mutex
		at   time.Time
		last byte
		have bool
	)
	return func() byte {
		mu.Lock()
		defer mu.Unlock()
		if t := now(); !have || t.Sub(at) >= ttl {
			last, at, have = f(), t, true
		}
		return last
	}
}

// floatingIPTick is how often the holder looks at the gate. The gate closes
// the fence margin (d_net + m_send, 70 ms at the default lease; checkFence
// allows as little as a couple of ms) before the lease ends and the other
// controller cannot lead before that; the address goes within a tick of the
// gate (plus a drop in flight), and anything the kernel keeps after a kill
// is client routing only, because field writes are fenced by the gate.
const floatingIPTick = 5 * time.Millisecond

// startFloatingIP holds redundancy.floating-ip on this controller while the
// write gate (g, the elector) is open: added after it opens, dropped when it
// closes. The returned stop ends the watcher and then drops the address, for
// an orderly stop to call before it releases the lease. Nil without the key.
func startFloatingIP(proj *project.Project, g interface{ IsLeader() bool }, ops floatip.Ops) (stop func()) {
	if proj.Redundancy == nil || proj.Redundancy.FloatingIP == nil || !proj.Redundancy.Pair() {
		return nil
	}
	if _, off := ops.(floatip.System); off && goruntime.GOOS != "linux" {
		fprintln(os.Stderr, "naut run: redundancy.floating-ip needs Linux; the address is not held on this system")
		return nil
	}
	fc, err := floatip.Parse(proj.Redundancy.FloatingIP.Address, proj.Redundancy.FloatingIP.Interface)
	if err != nil {
		fprintln(os.Stderr, "naut run: redundancy.floating-ip:", err)
		return nil
	}
	h := floatip.New(fc, ops)
	h.Log = func(msg string, args ...any) { slog.Warn("redundancy: "+msg, args...) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Watch(ctx, g.IsLeader, floatingIPTick); close(done) }()
	return func() {
		cancel()
		<-done
		var err error
		for i := 0; i < 3; i++ {
			if err = h.Drop(); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			slog.Error("redundancy: the floating IP could not be dropped before the lease was released; remove it by hand (ip addr del) or let the unit's ExecStopPost do it", "err", err)
		} else {
			slog.Info("redundancy: floating IP dropped", "address", fc.Address)
		}
	}
}
