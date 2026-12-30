// Command nautilus is the developer CLI for the nautilus SCADA framework.
//
//	naut lsp        run the IEC 61131-3 language server (stdio)
//	naut check      compile .st/.fbd/.ld/.sfc files and report diagnostics (CI-friendly)
//	naut new        scaffold a new nautilus project (interactive)
//	naut fbd graph  emit a .fbd file's diagram render model as JSON
//
// Install: go install github.com/joyautomation/nautilus/cmd/naut@latest
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/project"
)

const usage = `nautilus — SCADA, built like software

Usage:
  naut lsp            Run the ST language server on stdio (used by the
                          VS Code extension; not meant to be run by hand).
  naut check [path]   Compile every program under path (default "."): .st,
                          .ld, .fbd and .sfc. Prints diagnostics and exits 1
                          on any error. --sim-only DIR checks a project of
                          somebody you do not trust: no file outside DIR is
                          read and nothing real is touched, whatever it says.
  naut new [name]     Scaffold a new nautilus project. --template picks
                          the shape: demo (default) or minimal for a manifest
                          project — nautilus.yaml + IEC files, no toolchain —
                          or sdk / sdk-demo for a Go project when you need a
                          custom field bus or richer simulation.
                          --language st|fbd|ld|sfc picks the blank program's
                          language (minimal and sdk).
  naut agents [dir]   Add or update a project's guidance for AI coding
                          assistants (AGENTS.md, and a CLAUDE.md that
                          imports it). -check says whether it is missing or
                          stale. "naut agents -h" for the rest.
  naut run [dir]      Run a manifest project (nautilus.yaml + programs):
                          scan loop, dashboard, and tag API — no Go needed.
                          -sim-only runs one somebody else wrote: simulated
                          I/O, nothing real is reached (-state-dir: where
                          its state is kept; -sim-drivers=offline: its
                          devices do not answer; -retain-from-project:
                          start from its retained values).
  naut hmi build [dir]  Build the operator screen naut run serves (the
                          server.hmi app, or a page per *.mimic.json) with
                          no npm, and list what's wrong with it (-o dir).
  naut test [dir]     Run a manifest project's acceptance tests
                          (*_test.yaml) in virtual time, so timers and loop
                          responses assert exactly (-run re, -req ids, -v,
                          -json).
  naut build [dir]    Emit a self-contained controller binary from a
                          manifest project (-o name). Ships like any compiled
                          program; no Go toolchain involved. -runtime <naut>
                          builds on another naut binary: a release's
                          linux_arm64 naut makes an ARM64 controller.
  naut deploy <cmd> <ssh-target>
                      Install, update (rolled back if it does not start),
                          roll back, back up or restore a controller on a
                          Linux box with systemd, over SSH (naut deploy help).

                          run, test, and build take -m <manifest> to load one
                          other than nautilus.yaml. That is how one project
                          serves several sites: shared programs, a manifest
                          per site choosing which tag-files it composes and
                          which controller it points at. Every one of them is
                          committed, so what deploys is always readable.
  naut eip <cmd>      EtherNet/IP tools: import (browse a Logix controller
                          and generate types + tag manifest) and browse.
  naut logix <cmd>    Allen-Bradley Logix tools: import an L5X export's
                          UDTs and tags (descriptions included, which a live
                          browse cannot recover), graph an RLL routine for
                          the ladder preview, normalize an export so drift
                          is detectable, info; with a logixd agent, build,
                          drift and online edits. Experimental: write and
                          deploy a nautilus program to a Logix controller.
  naut codesys <cmd>  CODESYS projects exported as PLCopen XML: info (what an
                          export holds). Import is tracked in #713.
  naut siemens <cmd>  Siemens S7-1500 (experimental): deploy a project to
                          the CPU, verify it, pull a change made on the CPU
                          back into it, show a block in TIA Portal; serve a
                          running CPU on the runtime API over the PLC Web
                          API; cert (certificate SHA-256 to pin), diag
                          (diagnostic buffer), import (CPU → manifest + tag
                          file) and tags (re-derive the tag file).
  naut sparkplug <cmd> Sparkplug B host tools: import (listen to a group
                          and generate types + manifest + tag file), browse,
                          and tags (re-derive the tag file, no broker).
  naut modbus <cmd>   Modbus TCP and RTU tools: import (device map → manifest +
                          tag file, offline), browse (read a live register
                          range raw + decoded), serve (bench slave for a
                          manifest), tags (re-derive the tag file).
  naut opcua <cmd>    OPC UA client tools: import (browse a server →
                          manifest + tag file for the opcua driver),
                          browse (print its variables), tags (re-derive
                          the tag file, no server).
  naut equipment add  Put a working piece of equipment (Conveyor, Loop, Motor, Pump, Tank, Valve) in a project.
  naut devices <cmd>  Virtual field devices (devices.yaml): up (serve each
                          on the real device's protocol and register map,
                          with simulators and a process model), check,
                          profiles, show.
  naut iolink <cmd>   IO-Link tools: import (check an IODD and copy it
                          into the project's iodd/ folder) and show (what
                          an IODD's process data and variables are).
  naut scene <cmd>    3D HMI scene tools: init (generate a starter
                          *.scene.json from the manifest's struct tags —
                          one node per UDT tag a kind can draw, laid out
                          on a grid; nobody types a node). naut check
                          holds every scene file to the tags and UDTs.
  naut optommp <cmd>  Opto 22 groov EPIC tools: browse (the chassis the
                          processor reports) and import (that chassis as an
                          optommp manifest + tag file for the optommp driver,
                          or --modbus for the processor's Modbus map).
  naut plcnext <cmd>  Phoenix Contact PLCnext tools: browse (BusConductor
                          state and the process image, on the controller),
                          import (a manifest from the bus's device list)
                          and tags (the tag file for a plcnext manifest).
  naut profinet <cmd> PROFINET IO device tools (offline): gsdml (the
                          GSDML file the PLC's engineering tool imports)
                          and tags (the tag file), both from the
                          profinet_device.yaml the driver serves.
  naut snmp <cmd>     SNMP tools: import | browse | serve | tags (switches, PDUs, UPSes)
  naut redfish <cmd>  Redfish tools: import | browse | serve | tags (server BMCs)
  naut prometheus <cmd>  node_exporter tools: import | browse | serve | tags (hosts)
  naut io render      What the manifest's I/O list (io-list:) derives: each
                          row's tag, its module's driver binding, and whether
                          its fail: is enforced (-modbus <module> writes a
                          modbus_manifest.yaml).
  naut docs io|spec   Render the I/O list or the functional spec from the
                          project's files (Markdown; -o dir writes files).
  naut tags <cmd>     Generate a tag file from a spreadsheet export
                          (import-csv). Commit the output and compose it
                          with tag-files:.
  naut alarms list    Expand a manifest project's alarm rules and files
                          and print every definition (-o yaml, -count,
                          -site, -priority). The auditable half of "a few
                          rules cover thousands of alarms".
  naut alarms oncall  Who each on-call roster has on call (-at).
  naut alarms escalation  What each escalation policy covers, and the
                          steps one alarm would page (-id, -at).
  naut params         Export and diff a controller's tuned setpoints
  naut pull           Pull a controller's online edits back into the
                          program file (--host <controller>). Inverse of the
                          VS Code "Download Program to Controller" command.
  naut compose <f>    Print the source the controller runs for a program:
                          the library prelude (lib/ and root, .ld/.fbd
                          transpiled) + the program (--json for the parts).
                          What "Download Program to Controller" sends.
  naut historian      Archive a controller's tags into Postgres and
                          serve downsampled history (-source, -db).
  naut witness        Run the witness of a redundant controller pair: the
                          third voter, on its peer port (--listen, --state,
                          --lease; needs NAUTILUS_PEER_TOKEN).
  naut redundancy     A redundant pair's operator commands on the box:
                          status, clear-duplicate <name> --copy-stopped.
  naut audit verify   Check the runtime audit journal's hash chain
                          (default dir: audit).
  naut auth init      Turn on users, roles and sign-in: write a starter
                          auth: block (--user <name>:<role>).
  naut users          Local users and personal access tokens of a
                          controller with an auth: block (on the box).
  naut notes export   The operator notes and shift log, as JSON or CSV
                          (on the box; naut notes help).
  naut fbd graph <f>  Emit a .fbd file's diagram render model as JSON
                          (used by the VS Code FBD preview).
  naut diagram model <f>
                          The LD/FBD/SFC model of a unit as one JSON object
                          (for other tools; "naut diagram help").
  naut diagram diff <base> <head>
                          What changed between two sources of a diagram, as
                          one JSON object.
  naut sfc check <f>  Parse a .sfc file and run its structural checks
                          (early — see "naut sfc" for details).
  naut report         A problem report to send us: naut check, refusal
                          counts and piped-in errors, every name replaced;
                          shown, written to a file, never sent by itself.
  naut version        Print version.
`

func main() {
	// A binary produced by `naut build` IS the controller: the project
	// rides embedded on the executable's tail, and running it hosts the
	// scan loop directly (NAUTILUS_CLI=1 recovers the CLI).
	if fsys, ok := embeddedProject(); ok {
		// Any argument is answered, or refused, without starting: run by
		// hand next to its service, a controller must never start a second
		// instance against the same I/O (#968).
		// naut users, against the embedded manifest: run on the box, it
		// never starts the controller (#708).
		if len(os.Args) > 1 && os.Args[1] == "users" {
			os.Exit(usersMain(os.Args[2:], func(string) (*project.Manifest, string, error) {
				m, err := project.ReadManifest(fsys, embeddedManifest(fsys))
				return m, "", err
			}, false, os.Getenv, os.Stdin, os.Stdout, os.Stderr))
		}
		// naut auth grant|revoke|reset|status --host (#1568): a role
		// changed on the running controller; there is no project here to
		// edit, so the controller's grants only.
		if len(os.Args) > 2 && os.Args[1] == "auth" {
			os.Exit(authBoxMain(os.Args[2:], os.Stdout, os.Stderr))
		}
		// naut alarms contacts|secrets, likewise (#715): who is paged and
		// the channels' credentials live on the box.
		if len(os.Args) > 2 && os.Args[1] == "alarms" && (os.Args[2] == "contacts" || os.Args[2] == "secrets") {
			os.Exit(contactsMain(os.Args[2], os.Args[3:], func(string) (*project.Manifest, string, error) {
				m, err := project.ReadManifest(fsys, embeddedManifest(fsys))
				return m, "", err
			}, false, os.Getenv, os.Stdin, os.Stdout, os.Stderr))
		}
		// naut notes export, likewise (#720): the notes are on the box.
		if len(os.Args) > 1 && os.Args[1] == "notes" {
			os.Exit(notesMain(os.Args[2:], func(string) (*project.Manifest, string, error) {
				m, err := project.ReadManifest(fsys, embeddedManifest(fsys))
				return m, "", err
			}, false, os.Getenv, os.Stdout, os.Stderr))
		}
		if code, done := builtArgs(os.Args[1:], filepath.Base(os.Args[0]), os.Stdout, os.Stderr); done {
			os.Exit(code)
		}
		os.Exit(runProject(fsys, embeddedManifest(fsys), "built", ""))
	}
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "lsp":
		if err := lsp.Serve(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "naut lsp:", err)
			os.Exit(1)
		}
	case "check":
		os.Exit(runCheck(os.Args[2:]))
	case "run":
		os.Exit(runRun(os.Args[2:]))
	case "build":
		os.Exit(runBuild(os.Args[2:]))
	case "deploy":
		os.Exit(runDeploy(os.Args[2:]))
	case "hmi":
		os.Exit(runHMI(os.Args[2:]))
	case "test":
		os.Exit(runTest(os.Args[2:]))
	case "new":
		os.Exit(runNew(os.Args[2:]))
	case "agents":
		os.Exit(runAgents(os.Args[2:]))
	case "eip":
		os.Exit(runEIP(os.Args[2:]))
	case "logix":
		os.Exit(runLogix(os.Args[2:]))
	case "codesys":
		os.Exit(runCodesys(os.Args[2:]))
	case "siemens":
		os.Exit(runSiemens(os.Args[2:]))
	case "sparkplug":
		os.Exit(runSparkplug(os.Args[2:]))
	case "modbus":
		os.Exit(runModbus(os.Args[2:]))
	case "opcua":
		os.Exit(runOPCUA(os.Args[2:]))
	case "devices":
		os.Exit(runDevices(os.Args[2:]))
	case "equipment":
		os.Exit(runEquipment(os.Args[2:]))
	case "iolink":
		os.Exit(runIOLink(os.Args[2:]))
	case "optommp":
		os.Exit(runOptommp(os.Args[2:]))
	case "plcnext":
		os.Exit(runPlcnext(os.Args[2:]))
	case "profinet":
		os.Exit(runProfinet(os.Args[2:]))
	case "snmp":
		os.Exit(runSnmp(os.Args[2:]))
	case "redfish":
		os.Exit(runRedfish(os.Args[2:]))
	case "prometheus":
		os.Exit(runPrometheus(os.Args[2:]))
	case "tags":
		os.Exit(runTags(os.Args[2:]))
	case "scene":
		os.Exit(runScene(os.Args[2:]))
	case "notes":
		os.Exit(runNotes(os.Args[2:]))
	case "checkout":
		os.Exit(runCheckout(os.Args[2:]))
	case "io":
		os.Exit(runIO(os.Args[2:]))
	case "docs":
		os.Exit(runDocs(os.Args[2:]))
	case "camera":
		os.Exit(runCamera(os.Args[2:]))
	case "alarms":
		os.Exit(runAlarms(os.Args[2:]))
	case "pull":
		os.Exit(runPull(os.Args[2:]))
	case "params":
		os.Exit(runParams(os.Args[2:]))
	case "compose":
		os.Exit(runCompose(os.Args[2:]))
	case "historian":
		os.Exit(runHistorian(os.Args[2:]))
	case "witness":
		os.Exit(runWitness(os.Args[2:]))
	case "redundancy":
		os.Exit(runRedundancy(os.Args[2:]))
	case "audit":
		os.Exit(runAudit(os.Args[2:]))
	case "users":
		os.Exit(runUsers(os.Args[2:]))
	case "auth":
		os.Exit(runAuth(os.Args[2:]))
	case "fbd":
		os.Exit(runFBD(os.Args[2:]))
	case "ld":
		os.Exit(runLD(os.Args[2:]))
	case "sfc":
		os.Exit(runSFC(os.Args[2:]))
	case "diagram":
		os.Exit(runDiagram(os.Args[2:]))
	case "report":
		os.Exit(runReport(os.Args[2:]))
	case "version", "--version", "-v":
		fmt.Println("nautilus", lsp.Version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "nautilus: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}
