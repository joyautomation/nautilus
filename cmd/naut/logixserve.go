package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

const logixServeUsage = `naut logix serve — a Logix controller, served as a nautilus runtime

Usage:
  naut logix serve --host <controller> [flags]

Browses the controller over EtherNet/IP and serves its tags on the nautilus
runtime API, so VS Code's live values, hover, Live Values panel and
set-value — and the ladder preview's overlay on an .L5X — work against a
running Logix PLC. No Rockwell software is involved; this is the same
EtherNet/IP driver ` + "`naut run`" + ` uses.

Point the extension at it with the nautilus.runtimeUrl setting.
Its address in a browser shows the gateway's status: the controller, the
poll rate, the last poll's age and read latency (not the controller's scan).

A write from the editor goes to the controller, and the value you then see
is what the next poll read back. It goes only with --project, whose
nautilus.yaml says target.logix.writes: allowed, and only to the controller
at its target.logix.host (slot, port): otherwise it is refused (409),
nothing sent. Without --project the serve is read-only. When the manifest
sets audit.path, every write, allowed or refused, is journalled there. Program endpoints answer honestly: there is
no nautilus source to show and nothing to warm-swap, so they name the
` + "`naut logix`" + ` verb that does the Logix version of the job.

Flags:
  --host      Controller IP or hostname (required)
  --slot      Processor backplane slot (default 0)
  --port      EtherNet/IP TCP port (default 44818)
  --tags      Comma-separated globs of controller tags to serve ("Motor*",
              "Program:MainProgram.*"). Default: every user tag except
              module I/O.
  --poll      Poll rate (default 250ms)
  --listen    API address (default localhost:8080); anything but
              loopback needs NAUTILUS_TOKEN
  --l5x       An L5X export of the running project: its tag descriptions
              are served on /api/meta, which a live browse cannot recover.
  --project   A nautilus project directory with a target: logix section.
              Turns on the program plane: GET /api/program serves the
              task's ladder source, and the editor's Download button
              (PUT /api/program) deploys it as an ONLINE EDIT through
              logixd ($NAUTILUS_LOGIXD_URL / _TOKEN, or target.logix.agent).
              A change that needs a download is refused with the command
              that does it. An online edit is warm (seconds) when
              target.logix.host is set: each edit reads the
              controller's change counters first, and if an edit or a
              download from elsewhere moved them, it reads the
              controller again (about a minute) and refuses an edit
              that now plans differently. Without target.logix.host,
              every edit reads the controller first.
              POST /api/logix/deploy is the editor's
              "Push Online Edit" and "Download Project" commands: the same
              online edit, or a DOWNLOAD (stops the controller; needs
              target.logix.downloads: allowed, and the body must carry
              "confirm", the controller's name as typed, and "plan",
              the token of the plan reviewed; tag values are kept as by
              naut logix deploy --download unless the body says
              "resetValues": true), with progress streamed as NDJSON.
              A project that records several Logix routines
              (target.logix.programs) is pushed one routine at a
              time and in two steps, as by naut logix deploy
              --online: the editor shows the plan, and what is sent
              is that plan. Each takes a minute or more, and
              target.logix.host is needed. It has no download.
              --host defaults to target.logix.host. The project's auth:
              block decides every write and deploy, as under naut run;
              each service token's secret is NAUTILUS_TOKEN_<NAME>.
  --comm-path The FactoryTalk Linx path to the controller (with --project,
              target.logix.comm-path). Turns on GET /api/logix/l5x: the
              project the controller holds, uploaded through logixd and
              kept (about 40 s an upload; the first GET answers 503 with
              Retry-After while it runs). POST /api/logix/l5x/refresh
              uploads again, as does every online edit or download from
              the editor. With an auth: block, starting an upload needs
              the edit permission; a GET by a caller who may only read
              gets the copy kept, or 409 while no upload has been
              started. Reads only; needs no --project.
  --agent     logixd base URL (default $NAUTILUS_LOGIXD_URL, then
              target.logix.agent, then http://127.0.0.1:8188)
  --token-file A file holding the logixd bearer token (default
              $NAUTILUS_LOGIXD_TOKEN)

Writes are open to non-browser clients and same-origin pages on
localhost, an IP address or a name in NAUTILUS_ALLOWED_HOSTS, like
` + "`naut run`" + `. A write here changes a running PLC, so --listen on
anything but loopback is refused without NAUTILUS_TOKEN.
`

func runLogixServe(args []string) int {
	fs := flag.NewFlagSet("logix serve", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, logixServeUsage) }
	host := fs.String("host", "", "controller IP or hostname")
	slot := fs.Int("slot", 0, "processor backplane slot")
	port := fs.Int("port", 0, "EtherNet/IP TCP port")
	tags := fs.String("tags", "", "comma-separated tag globs")
	poll := fs.Duration("poll", 0, "poll rate")
	listen := fs.String("listen", "localhost:8080", "API address")
	l5xPath := fs.String("l5x", "", "L5X export for tag descriptions")
	projectDir := fs.String("project", "", "nautilus project with a target: logix section")
	commPath := fs.String("comm-path", "", "FactoryTalk Linx path to the controller: serves its project on GET /api/logix/l5x")
	agent, token := agentFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	// A write here changes a running PLC: beyond this machine it needs a
	// token (#811).
	if !loopbackListen(*listen) && os.Getenv("NAUTILUS_TOKEN") == "" {
		fmt.Fprintf(os.Stderr, "naut logix serve: --listen %s reaches beyond this machine, and a write here changes a running PLC; set NAUTILUS_TOKEN to listen there (or listen on localhost)\n", *listen)
		return 2
	}
	var plane *facade.ProgramPlane
	release := func() {}
	sopts := server.Options{AuthToken: os.Getenv("NAUTILUS_TOKEN")}
	var tlsCfg *project.TLSConfig // the project's server.tls
	var tlsState, tlsName string
	if *projectDir != "" {
		// A project that records its Logix programs has a plane of its own:
		// several routines, each pushed by a plan (logixserverecord.go).
		load, planeOf := loadLogixProject, logixProgramPlane
		if recordsPrograms(*projectDir) {
			load, planeOf = loadLogixRecord, recordedProgramPlane
		}
		p, err := load(*projectDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix serve:", err)
			return 2
		}
		if *host == "" {
			*host = p.host
		}
		if *slot == 0 {
			*slot = p.slot
		}
		if *port == 0 {
			*port = p.port
		}
		// --agent, then $NAUTILUS_LOGIXD_URL, then the project's.
		if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			*agent = p.agent
		}
		if p.target.CommPath == "" {
			fmt.Fprintln(os.Stderr, "naut logix serve: --project needs target.logix.comm-path, the FactoryTalk Linx path logixd deploys to")
			return 2
		}
		// One controller: the one deploys go to is the one uploaded from.
		if *commPath != "" && *commPath != p.target.CommPath {
			fmt.Fprintf(os.Stderr, "naut logix serve: --comm-path %s is not the project's target.logix.comm-path %s; pass one or the other\n", *commPath, p.target.CommPath)
			return 2
		}
		*commPath = p.target.CommPath
		// The project's auth: block decides its writes, deploys included,
		// as under naut run (#708): a viewer token may not download.
		tlsCfg = p.tls
		tlsState, tlsName = p.stateDir, p.name
		if err := withAuth(&sopts, p.auth, os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix serve: auth:", err)
			return 2
		}
		if p.auth != nil {
			fmt.Fprint(os.Stderr, authFacadeNotice)
		}
		plane, release = planeOf(*projectDir, p, logixd.New(*agent, *token))
	}
	var l5xSrc *facade.L5XSource
	if *commPath != "" {
		l5xSrc = logixL5XSource(logixd.New(*agent, *token), *commPath)
	}
	// Stopping the serve lets go of the online session the editor's edits
	// keep warm; left open, logixd holds the project online until its idle
	// reaper (30 minutes by default) gets to it.
	defer release()
	// HTTPS when the project has server.tls (or NAUTILUS_TLS_CERT/_KEY).
	tlsSrc, terr := tlsSource(tlsSpecOf(tlsCfg, tlsState, tlsName, *listen, true,
		func(s string) { fmt.Fprint(os.Stderr, "naut logix serve: "+s) }), *projectDir, os.Getenv)
	if terr != nil {
		fmt.Fprintln(os.Stderr, "naut logix serve:", terr)
		return 2
	}
	sopts.TLS = tlsSrc
	if *host == "" {
		fmt.Fprint(os.Stderr, "naut logix serve: --host is required\n\n", logixServeUsage)
		return 2
	}

	var meta map[string]runtime.TagMeta
	if *l5xPath != "" {
		var err error
		if meta, err = l5xMeta(*l5xPath); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix serve:", err)
			return 1
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Code changed from elsewhere, a terminal's deploy of the project apart.
	watch := &facade.CodeWatch{}
	if *projectDir != "" {
		watch.Sent = func() []facade.SentDeploy { return sentDeploys(*projectDir, *commPath) }
		watch.Presets = servePresets(*projectDir)
	}
	tagGate, tagWritten := serveTagHooks(*projectDir, *host, *slot, *port, os.Stderr)
	fmt.Fprintf(os.Stderr, "browsing %s (slot %d)...\n", *host, *slot)
	bctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	f, err := facade.New(bctx, facade.Options{
		Host:    *host,
		Slot:    *slot,
		Port:    *port,
		Tags:    splitPatterns(*tags),
		Poll:    *poll,
		Meta:    meta,
		Server:  sopts,
		Program: plane,
		L5X:     l5xSrc,
		// A tag-value write goes only where the project's
		// target.logix.writes allows it, to its target.logix.host, and
		// is journalled at its audit.path (#1894).
		TagWrites:  tagGate,
		TagWritten: tagWritten,
		CodeWatch:  watch,
	})
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix serve:", err)
		return 1
	}
	for _, s := range f.Skipped() {
		fmt.Fprintln(os.Stderr, "  skipped", s)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix serve:", err)
		return 1
	}
	ln, scheme := facadeListener(ln, tlsSrc, *listen, "naut logix serve", os.Stderr)
	go f.Run(ctx)
	srv := apiHTTPServer(f.Handler())
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	fmt.Printf("nautilus · Logix %s — %d tags on %s://%s — Ctrl+C to stop\n",
		*host, f.Tags(), scheme, displayAddr(ln.Addr()))
	if err := srv.Serve(ln); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "naut logix serve:", err)
		return 1
	}
	return 0
}

// l5xMeta reads tag descriptions from an export, named as an import names
// tags ("<Program>_<Tag>"); the facade finds the tag each one means.
func l5xMeta(path string) (map[string]runtime.TagMeta, error) {
	f, err := l5x.ParseFile(path)
	if err != nil {
		return nil, err
	}
	tags, err := l5x.Tags(f, l5x.TagsOptions{Scope: "*", Constants: true})
	if err != nil {
		return nil, err
	}
	meta := map[string]runtime.TagMeta{}
	for _, t := range tags {
		if t.Desc != "" || t.Unit != "" {
			meta[t.Name] = runtime.TagMeta{Desc: t.Desc, Unit: t.Unit}
		}
	}
	return meta, nil
}

// displayAddr turns ":8080"'s wildcard listener into a URL a person can
// click.
func displayAddr(a net.Addr) string {
	tcp, ok := a.(*net.TCPAddr)
	if !ok || tcp.IP.IsUnspecified() {
		if ok {
			return fmt.Sprintf("localhost:%d", tcp.Port)
		}
		return a.String()
	}
	return tcp.String()
}

// logixL5XSource uploads the controller's project for GET /api/logix/l5x,
// saying so on stderr: an upload is about 40 s of the agent's time.
func logixL5XSource(client *logixd.Client, commPath string) *facade.L5XSource {
	return &facade.L5XSource{
		CommPath: commPath,
		Upload: func(ctx context.Context) ([]byte, error) {
			t0 := time.Now()
			fmt.Fprintf(os.Stderr, "l5x: uploading the project from %s\n", commPath)
			raw, _, err := client.UploadL5X(ctx, commPath, newRunID(), false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "l5x: upload from %s failed: %v\n", commPath, err)
				return nil, err
			}
			fmt.Fprintf(os.Stderr, "l5x: uploaded %d bytes from %s in %s\n", len(raw), commPath, time.Since(t0).Round(100*time.Millisecond))
			return raw, nil
		},
	}
}

// logixProgramPlane is the program plane `--project` turns on: online
// edits on the warm path, downloads on the cold one, and every progress
// line both on stderr and to the editor that asked. release closes the
// online session the plane holds, if any: call it when the serve stops.
func logixProgramPlane(dir string, p *logixProject, client *logixd.Client) (plane *facade.ProgramPlane, release func()) {
	// One deploy or warm-up runs at a time — whichever holds mu — so one
	// sink is enough: that request's progress callback while it runs. It
	// is attached only under mu, so an edit waiting for a download's
	// warm-up does not take that stream's lines.
	var sink atomic.Pointer[func(string)]
	logf := func(format string, a ...any) {
		line := fmt.Sprintf(format, a...)
		fmt.Fprintln(os.Stderr, "deploy: "+line)
		if s := sink.Load(); s != nil {
			(*s)(line)
		}
	}
	attach := func(progress func(string)) func() {
		sink.Store(&progress)
		return func() { sink.Store(nil) }
	}
	dopts, signalAt := sessionOptions(client, p, logf), signalHost(p)
	dopts.PresetBase = presetBaseOf(dir)
	// hold records what a verified transfer left on the controller.
	hold := func(g *presetGuard, rep *deploy.Report, err error) {
		line, warning := g.settle(rep, err)
		if warning != "" {
			logf("warning: %s", warning)
		}
		if line != "" {
			logf("%s", line)
		}
	}
	// pulled notes it in logix-pulled.json, for the next pull.
	pulled := func(d *deployRecord, rep *deploy.Report, err error) {
		line, warning := d.settle(rep, err)
		if warning != "" {
			logf("warning: %s", warning)
		}
		if line != "" {
			logf("%s", line)
		}
	}
	// The Download button is the warm path: one project held open and
	// online, an edit is one rung import. The session opens on the first
	// edit and reopens itself if the agent drops it.
	// mu guards sess and dopts: the plane runs one deploy at a time,
	// a download's warm-up runs after it (the plane is free by then, so an
	// edit may queue behind it here), and release waits for whichever is
	// in flight.
	var mu sync.Mutex
	var sess *deploy.Session
	var warming atomic.Bool
	// lock takes mu, saying so on progress when it has to wait.
	lock := func(progress func(string)) {
		if mu.TryLock() {
			return
		}
		if warming.Load() {
			progress("waiting for the online session the download is opening")
		}
		mu.Lock()
	}
	release = func() {
		if !mu.TryLock() {
			// A write to the controller, once begun, runs to its end
			// (#1404): say why the stop waits, and how not to.
			logf("waiting for the deploy under way to end; Ctrl-C again to leave now (a write to the controller already begun is then in doubt)")
			mu.Lock()
		}
		defer mu.Unlock()
		if sess != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			logf("closing the online session")
			_ = sess.Close(ctx)
			sess = nil
		}
	}
	return &facade.ProgramPlane{
		Source:     p.source,
		Agreed:     serveAgreed(dir, p.program, p.target.Controller),
		Controller: p.target.Controller,
		CommPath:   p.target.CommPath,
		Language:   p.target.Language,
		Deploy: func(ctx context.Context, src string, progress func(string)) (*deploy.Report, error) {
			lock(progress)
			defer mu.Unlock()
			defer attach(progress)()
			// The manifest as it is now, as Download reads it: an alias
			// moved, a tag retyped or a channel changed in nautilus.yaml
			// while the server runs is what this edit is compared with
			// (#1700). A held session was opened with the old target:
			// open it again with the new one.
			fresh, err := loadLogixProject(dir)
			if err != nil {
				return &deploy.Report{}, err
			}
			if fresh.target.CommPath == "" {
				fresh.target.CommPath = p.target.CommPath
			}
			// An online edit changes the program the controller runs: only
			// where target.logix.writes, read again here, allows it, through
			// the logixd the manifest names. Refused before the controller is
			// read, and journalled when the manifest sets audit.path. A
			// session held from before the setting changed is let go: its
			// close goes offline and releases the project, and sends no edit
			// (every edit was finalized when it was made).
			who := facade.RequesterOf(ctx)
			if gate := fresh.writeTarget().gate("", client.BaseURL, true, ""); gate != nil {
				journalWriteRefusal(fresh.writeTarget(), "naut logix serve (editor online edit)", actionLogixEdit, audit.SourceIDE,
					map[string]any{"commPath": fresh.target.CommPath, "agent": agentURL(client.BaseURL), "caller": who.Caller, "from": who.From},
					gate.Error(), client.Token, os.Getenv("NAUTILUS_TOKEN"))
				dopts.Writes = deploy.WritesRefused
				if sess != nil {
					logf("closing the online session: target.logix.writes does not allow an online edit now")
					cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
					_ = sess.Close(cctx)
					ccancel()
					sess = nil
				}
				return &deploy.Report{}, gate
			}
			// With audit.path in the manifest, the edit leaves an intent in
			// the project's journal at its point of no return, then how it
			// ended; an edit that changes nothing leaves none. Opened
			// first, so a journal that refuses it costs nothing.
			rec, err := serveEditAudit(dir, fresh, client, who)
			if err != nil {
				return &deploy.Report{}, err
			}
			guard := &presetGuard{dir: dir}
			record := newDeployRecord(dir).source(fresh.program, src)
			rep, err := func() (*deploy.Report, error) {
				if followManifest(&dopts, &signalAt, fresh) && sess != nil {
					logf("nautilus.yaml changed: opening the online session again with it")
					cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
					_ = sess.Close(cctx)
					ccancel()
					sess = nil
				}
				if sess == nil {
					logf("opening the online session (upload, open, go online): the first edit takes about a minute")
					s, err := deploy.Connect(ctx, dopts)
					if err != nil {
						return &deploy.Report{}, err
					}
					sess = s
				}
				return sess.EditBefore(ctx, src, guard.before(editHook(rec)))
			}()
			rec.editOutcome(rep, err)
			hold(guard, rep, err)
			pulled(record, rep, err)
			return rep, err
		},
		Download: func(ctx context.Context, src string, do facade.DownloadOptions, progress func(string)) (*deploy.Report, error) {
			lock(progress)
			defer mu.Unlock()
			defer attach(progress)()
			// The manifest as it is now: a download is how new tags reach
			// the controller, so the target is read again, not remembered.
			fresh, err := loadLogixProject(dir)
			if err != nil {
				return &deploy.Report{}, err
			}
			if fresh.target.CommPath == "" {
				fresh.target.CommPath = p.target.CommPath
			}
			// With audit.path in the manifest, the download leaves an
			// intent in the project's journal right before anything
			// changes the controller, then how it ended (#1795). Opened
			// first, so a journal that refuses it costs nothing.
			rec, err := serveDownloadAudit(dir, fresh, client, do)
			if err != nil {
				return &deploy.Report{}, err
			}
			// Whatever happens below, the intent is resolved (unknown
			// when nothing else said how it ended).
			code := 1
			defer func() { rec.Close(code) }()
			// A download from the editor needs target.logix.downloads:
			// allowed, as one confirmed by flags does (#1795): refused here,
			// before the held session is let go or the controller is read.
			if err := editorGate(fresh, client, fresh.target, false); err != nil {
				rec.Refused(err.Error())
				return &deploy.Report{}, err
			}
			// The held session is online with the project the download
			// replaces: let go of it first.
			if sess != nil {
				logf("closing the online session: the download replaces its project")
				// Its own bounded time, as release does (#1410): a request
				// that is already gone must not leave the agent holding the
				// project online.
				cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				_ = sess.Close(cctx)
				ccancel()
				sess = nil
			}
			if w := writer.LocalModuleWarning(fresh.target.Processor, fresh.target.Revision); w != "" && fresh.target.Hardware == nil && !fresh.target.Quiet[writer.LocalModuleRule] {
				logf("warning: %s [%s]", w, writer.LocalModuleRule)
			}
			o := downloadOptions(dopts, fresh, deploy.Download, do)
			if rec != nil {
				o.BeforeDownload = func(rep *deploy.Report) (string, error) {
					rec.fromReport(rep)
					return rec.Intent()
				}
			}
			guard := &presetGuard{dir: dir}
			o.BeforeDownload = guard.before(o.BeforeDownload)
			record := newDeployRecord(dir).source(fresh.program, src)
			rep, err := deploy.Run(rec.withRef(ctx), src, o)
			rec.deployOutcome(rep, err)
			hold(guard, rep, err)
			pulled(record, rep, err)
			code = exitOf(err)
			if err != nil {
				return rep, err
			}
			// The next online edit edits what was downloaded. Warm opens
			// its session once this report is out.
			followManifest(&dopts, &signalAt, fresh)
			return rep, nil
		},
		// What a download would do: the build and the comparison, the
		// controller untouched (the online session, if open, stays).
		Plan: func(ctx context.Context, src string, do facade.DownloadOptions, progress func(string)) (*deploy.Report, error) {
			lock(progress)
			defer mu.Unlock()
			defer attach(progress)()
			fresh, err := loadLogixProject(dir)
			if err != nil {
				return &deploy.Report{}, err
			}
			if fresh.target.CommPath == "" {
				fresh.target.CommPath = p.target.CommPath
			}
			o := downloadOptions(dopts, fresh, deploy.BuildOnly, do)
			// A download's plan: it sends the project's presets, so no
			// preset is judged as an online edit would (a kept tune).
			o.PresetBase = nil
			rep, err := deploy.Run(ctx, src, o)
			// A plan for a target that does not allow downloads from the
			// editor says so first (#1795), before anyone types the name.
			if gate := editorGate(fresh, client, fresh.target, false); gate != nil && err == nil && rep != nil && rep.Plan != nil {
				if rep.Plan.Refused != "" {
					rep.Plan.Refused = gate.Error() + "; also: " + rep.Plan.Refused
				} else {
					rep.Plan.Refused = gate.Error()
				}
			}
			return rep, err
		},
		// Back in Run after a verified download that found it running
		// (the plane checks that): the editor's second confirmation.
		// With audit.path in the manifest, it leaves the mode change's
		// intent and outcome in the project's journal, as naut logix
		// mode does (#1837).
		RunAfter: func(ctx context.Context, who facade.Requester) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			fresh, err := loadLogixProject(dir)
			if err != nil {
				return "", err
			}
			rec, err := serveModeAudit(dir, fresh, client, dopts.Target, who)
			if err != nil {
				return "", err
			}
			code := 1
			defer func() { rec.Close(code) }()
			// The Run button changes the controller's mode: it needs
			// target.logix.downloads: allowed as the editor's download
			// does (#1795), read again here.
			if err := editorGate(fresh, client, dopts.Target, true); err != nil {
				rec.Refused(err.Error())
				return "", err
			}
			// Run goes to the controller of the download it follows
			// (dopts.Target): refused when the manifest names another
			// now, which the setting just read is about.
			now := fresh.target.CommPath
			if now == "" {
				now = p.target.CommPath
			}
			if !sameCommPath(now, dopts.Target.CommPath) {
				err := &deploy.FlagDownloadsRefusedError{Controller: dopts.Target.Controller, CommPath: dopts.Target.CommPath, Run: true, NowCommPath: now}
				rec.Refused(err.Error())
				return "", err
			}
			var before func(string) error
			if rec != nil {
				before = func(modeBefore string) error {
					rec.set(map[string]any{"modeBefore": modeBefore})
					note, err := rec.Intent()
					if err == nil {
						logf("%s", strings.TrimPrefix(note, "; "))
					}
					return err
				}
			}
			logf("putting the controller at %s back in Run", dopts.Target.CommPath)
			modeBefore, mode, err := deploy.PutInRun(rec.withRef(ctx), client, dopts.Target.CommPath, before)
			if err != nil && ctx.Err() != nil {
				rec.modeCancelled(modeBefore, mode, err)
			} else {
				rec.modeOutcome(modeBefore, mode, err)
			}
			if err == nil {
				code = 0
				logf("the controller at %s is in %s", dopts.Target.CommPath, mode)
			}
			return mode, err
		},
		// Warm the next online edit after a download, so it is a rung
		// import and not another minute. Best effort: the edit opens the
		// session itself otherwise.
		Warm: func(ctx context.Context, progress func(string)) {
			warming.Store(true)
			defer warming.Store(false)
			mu.Lock()
			defer mu.Unlock()
			defer attach(progress)()
			// Nobody asked for an edit: where target.logix.writes does not
			// allow one, no session is opened, and nothing is said.
			if sess != nil || dopts.Writes != deploy.WritesAllowed {
				return
			}
			logf("opening the online session for the next edit")
			if s, err := deploy.Connect(ctx, dopts); err != nil {
				logf("online session not opened (%v); the next online edit opens it", err)
			} else {
				sess = s
			}
		},
	}, release
}

// serveDownloadAudit opens the journal a download from the editor
// records in (#1795): the manifest's audit.path (nil, and the download
// goes as before, without one). Its entries name the request's caller
// and address beside the OS user serve runs as, and say the name was
// typed in the editor: nothing on the wire proves a person typed it.
func serveDownloadAudit(dir string, fresh *logixProject, client *logixd.Client, do facade.DownloadOptions) (*downloadAudit, error) {
	rec, err := openOptionalAudit(fresh.audit, "naut logix serve (editor download)", actionLogixDownload, "a download", os.Getenv, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	if rec == nil {
		return nil, nil
	}
	rec.keepSecret(client.Token)
	rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
	rec.keepSecret(os.Getenv("NAUTILUS_TOKEN"))
	rec.source = audit.SourceIDE
	rec.setTarget(fresh.target.Controller)
	// confirm and plan are the request's own words: capped.
	rec.set(map[string]any{"commPath": fresh.target.CommPath, "confirm": capText(do.Confirm, 200), "plan": capText(do.Plan, 200),
		"confirmedIn": "editor (a name typed, as the request says)", "caller": do.Caller, "from": do.From,
		"programMode": do.ProgramMode, "resetValues": do.ResetValues, "removeModules": do.RemoveModules, "changeModules": do.ChangeModules,
		"agent": agentURL(client.BaseURL)})
	return rec, nil
}

// serveEditAudit opens the journal an online edit from the editor
// records in: the manifest's audit.path (nil, and the edit goes as
// before, without one). Its entries name the request's caller and
// address beside the OS user serve runs as.
func serveEditAudit(dir string, fresh *logixProject, client *logixd.Client, who facade.Requester) (*downloadAudit, error) {
	rec, err := openOptionalAudit(fresh.audit, "naut logix serve (editor online edit)", actionLogixEdit, "an online edit", os.Getenv, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	if rec == nil {
		return nil, nil
	}
	rec.source = audit.SourceIDE
	rec.keepSecret(client.Token)
	rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
	rec.keepSecret(os.Getenv("NAUTILUS_TOKEN"))
	rec.setTarget(fresh.target.Controller)
	rec.set(map[string]any{"commPath": fresh.target.CommPath, "caller": who.Caller, "from": who.From, "agent": agentURL(client.BaseURL)})
	return rec, nil
}

// serveModeAudit opens the journal the editor's Run button records in
// (#1837): the manifest's audit.path, as serveDownloadAudit. Nil without
// one.
func serveModeAudit(dir string, fresh *logixProject, client *logixd.Client, target deploy.Target, who facade.Requester) (*downloadAudit, error) {
	rec, err := openOptionalAudit(fresh.audit, "naut logix serve (editor run)", actionLogixMode, "a mode change", os.Getenv, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	if rec == nil {
		return nil, nil
	}
	rec.source = audit.SourceIDE
	rec.keepSecret(client.Token)
	rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
	rec.keepSecret(os.Getenv("NAUTILUS_TOKEN"))
	rec.setTarget(target.Controller)
	rec.set(map[string]any{"commPath": target.CommPath, "modeWanted": string(logixd.ModeRun),
		"confirmedIn": "editor (Run after a verified download, as the request says)", "caller": who.Caller, "from": who.From,
		"agent": agentURL(client.BaseURL)})
	return rec, nil
}

// exitOf is a command's exit status for err: 0 without one.
func exitOf(err error) int {
	if err != nil {
		return 1
	}
	return 0
}

// sessionOptions are the online session's options for project p. The
// session reads the controller's change counters at target.logix.host
// before each edit's import, and reads the controller again when they
// moved (#1757); without a host, every edit reads it again first.
func sessionOptions(client *logixd.Client, p *logixProject, logf func(string, ...any)) deploy.Options {
	typed := typedArgs{agent: client.BaseURL, token: client.Token != ""}
	return deploy.Options{Client: client, Target: p.target, Mode: deploy.Online, Writes: writesOf(p.writes), Log: logf, ChangeSignal: sessionSignal(p),
		RunCommand: modeCommand(p.dir, typed, true), ModeCommand: modeCommand(p.dir, typed, false)}
}

// sessionSignal is the online session's change signal for a project:
// logixChangeSignal. A test stands a fake controller's counters in.
var sessionSignal = logixChangeSignal

// followManifest brings the session's options up to the manifest as it
// is now (fresh): its target (#1700), the change signal at its
// target.logix.host, read at *at (#1757), and what target.logix.writes
// allows. True when any changed: a held session was opened with the old
// ones and must be opened again.
func followManifest(o *deploy.Options, at *string, fresh *logixProject) bool {
	if reflect.DeepEqual(fresh.target, o.Target) && signalHost(fresh) == *at && o.Writes == writesOf(fresh.writes) {
		return false
	}
	o.Target, o.Writes = fresh.target, writesOf(fresh.writes)
	o.ChangeSignal, *at = sessionSignal(fresh), signalHost(fresh)
	return true
}

// signalHost is where a project's change counters are read: its
// target.logix host, slot and port.
func signalHost(p *logixProject) string {
	return fmt.Sprintf("%s/%d/%d", p.host, p.slot, p.port)
}

// downloadOptions are a plan's or a download's options for one request,
// from the manifest as it is now (fresh): its target, and the change
// signal at its target.logix.host, never the one the server started
// with. A plan (BuildOnly) and the download that confirms it read the
// same host, so a checked plan's token matches a checked download's.
func downloadOptions(base deploy.Options, fresh *logixProject, mode deploy.Mode, do facade.DownloadOptions) deploy.Options {
	o := base
	o.Target, o.Mode, o.ProgramMode, o.ResetValues, o.RemoveModules, o.ChangeModules = fresh.target, mode, do.ProgramMode, do.ResetValues, do.RemoveModules, do.ChangeModules
	o.ChangeSignal = logixChangeSignal(fresh)
	if mode == deploy.Download {
		// A person typed the name in the editor: Typed, said explicitly,
		// because a download whose confirmation is unset is refused; and
		// TypedRefused for a target whose target.logix.downloads does not
		// allow it (#1795), deploy.Run's backstop to editorGate.
		o.Confirm, o.Plan, o.ByFlags = do.Confirm, do.Plan, deploy.Typed
		if !fresh.downloads {
			o.ByFlags = deploy.TypedRefused
		}
	}
	return o
}

// editorGate refuses a write to the controller from the editor (a
// download, or with run the Run button) unless the project's manifest,
// as it is now (fresh), sets target.logix.downloads: allowed (#1795):
// the opt-in a download confirmed by flags needs, since the editor's
// HTTP API can be scripted as flags can. As for one confirmed by flags,
// the opt-in covers the controller behind the manifest's logixd only:
// when target.logix.agent is set, a serve whose --agent or
// $NAUTILUS_LOGIXD_URL names another is refused too. target names the
// controller in the refusal. Nil lets it go.
func editorGate(fresh *logixProject, client *logixd.Client, target deploy.Target, run bool) *deploy.FlagDownloadsRefusedError {
	refused := &deploy.FlagDownloadsRefusedError{Controller: target.Controller, CommPath: target.CommPath, Editor: !run, Run: run}
	if !fresh.downloads {
		return refused
	}
	if strings.TrimSpace(fresh.agent) != "" && !sameAgentURL(client.BaseURL, fresh.agent) {
		refused.Agent, refused.WantAgent = agentURL(client.BaseURL), agentURL(fresh.agent)
		return refused
	}
	return nil
}
