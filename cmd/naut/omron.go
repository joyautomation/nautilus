package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/omron/cxp"
	"github.com/joyautomation/nautilus/omron/fins"
	"github.com/joyautomation/nautilus/omron/monitor"
)

const omronUsage = `naut omron — independent CJ1 source tools, rung compilation and read-only commissioning

  naut omron inspect [-encoding auto|utf-8|windows-1251|windows-1252] FILE
      JSON CPU/source inventory, including graphical and function-block rungs.
  naut omron graph [-resource PATH] [-encoding ENCODING] FILE|-
      Ladder model from CXP/CXT. Use - for standard input.
  naut omron edit-ladder
      Read a UTF-8 CXT rung edit as JSON from stdin and return a text edit.
  naut omron inspect-fb-call -program PATH -rung PATH [-encoding ...] FILE
      Inspect the observed single-call scalar layout, declarations and bindings.
      Retain numeric type codes; does not compile the graph or allocate memory.
  naut omron inspect-fb-definition -definition PATH [-encoding ...] FILE
      Lower observed seven-column series FB networks to typed symbolic instructions.
      No relative addresses, native body generation or memory allocation.
  naut omron compile-fb-definition-body -model MODEL -definition PATH -timer-mode bcd [-unit-version 4.0] FILE
      Allocate an offline scalar relative frame and compile observed series networks.
      Unlinked body: no instance placement, initialization, wrappers or full image.
  naut omron compile-fb-definition -model MODEL -definition PATH -number N -timer-mode bcd FILE
      Generate one definition record, including entry/return and its N1 record header.
      CPU21 also accepts the saved FBST 1.8 scalar INT/REAL layout and its TaskID.
      Numbering is explicit; instances, sections, task linking and full N1 remain absent.
  naut omron compile-fb-definition -model "CJ1M CPU21" -number N -body-number B -timer-mode bcd FILE.st
      Compile a standalone ST function block with one INT input, one REAL output
      and two REAL locals to a CPU21 definition record.
  naut omron compile-fb-definition-section -model MODEL -resource PATH -number NAME=N -timer-mode bcd FILE
      Generate all definition records and their count/reserved section header.
      Repeat -number for every definition; record IDs are independent of body TaskIDs.
  naut omron compile-fb-prefix -model MODEL -resource PATH -number NAME=N -timer-mode bcd -next-enable 0,0,0,0,0,0,0 FILE
      Assemble the observed definition and instance sections with relative offsets.
      No file header, tasks, storage initialization or complete N1 generation.
  naut omron compile-fb-instance -model MODEL -instance PATH -timer-mode bcd [-unit-version 4.0] FILE
      Generate the observed scalar runtime frame and its instance record header.
      Uses saved placement; no storage initialization, global placement audit or linking.
  naut omron compile-fb-instances -model MODEL -resource PATH -timer-mode bcd FILE
      Compile all global instance records after symbol and pairwise overlap checks.
      Reject local instances; no section header, storage initialization or linking.
  naut omron compile-fb-instance-section -model MODEL -resource PATH -timer-mode bcd -next-enable 0,0,0,0,0,0,0 FILE
      Generate the observed section with explicit zero next-enable state.
      Saved placement; no state inference, storage initialization or full N1 linking.
  naut omron compile-fb-call-body -model MODEL -program PATH -rung PATH [-unit-version 4.0 -timer-mode bcd] FILE
      Compile only the observed single-call scalar rung, with source maps.
      Unlinked body: no FB definition/instance generation or complete image.
  naut omron unpack [-encoding ...] FILE
      Write the exact uncompressed CXT bytes to stdout.
  naut omron import [-encoding ...] -o NEW-DIRECTORY FILE
      Preserve original, CXT, parsed tree and inspection report. This is a
      source bundle, not yet an executable Nautilus project.
  naut omron rewrite -rung PATH -source MNEMONICS-FILE -o NEW.cxt|NEW.cxp FILE
      Replace one existing textual rung; preserve all other project fields.
      Source/container editing only: does not compile or deploy to a CPU.
  naut omron inspect-image [-format n1] [-service-fields] FILE
      Inspect a captured native N1 compiler image: tasks and code sizes.
      Preserve unknown data; does not decompile, compile or deploy it.
      Add -function-blocks to inspect the qualified FB definition/instance layout.
      Add -decode-tasks -model MODEL -timer-mode bcd for bounded task instruction
      decoding, exact re-encoding and preserved opaque tails at unknown forms.
      Add -decode-fb-bodies -model MODEL -timer-mode bcd to decode the observed
      relative definition body forms. Does not allocate or compile FBs.
      Add -decode-fb-sections -model 'CJ1M CPU21' -timer-mode bcd to verify
      observed floating-point definitions and scalar instance code sections.
  naut omron compile-rungs -model MODEL [-timer-mode bcd|binary] -rung PATH FILE
      Compile selected textual CXP/CXT rungs into JSON instruction containers.
      Repeat -rung for a contiguous selection in one program (project order).
      Resolve exact local/global names and audit their typed address bindings.
      Partial code body only; not a complete project, N1 image or PLC payload.
  naut omron compile-program-body -model MODEL [-timer-mode bcd|binary] -program PATH FILE
      Compile every source rung in the named program, requiring terminal END.
      Validate section/rung counts and order; reject graphical or unknown code.
      Default output contains source instructions only.
      Add -section-markers for qualified separators, with generated-word spans.
      Task headers, wrappers and the complete N1 image remain pending.
      Add -fb-calls -timer-mode bcd for at most one qualified scalar FB call.
      Interlocks must close before calls and sections; FB records remain separate.
  naut omron compile-task-record -model MODEL -program PATH -timer-mode bcd FILE
      Generate one unprotected task record (IDs256..287), with entry/return.
      No task configuration, directory, global header, initialization or full N1.
  naut omron compile-task-block -model MODEL -resource PATH -timer-mode bcd FILE
      Generate the task directory and records sorted by TaskID.
      No task configuration, global header or complete N1 image.
  naut omron new-project -model MODEL -timer-mode bcd|binary [-check-unit-version 3.0|4.0] [-source FILE -settings SETTINGS.json] NEW_DIRECTORY
      Create an editable CJ1 project from a starter or an existing CXP/CXT.
  naut omron build-project DIRECTORY
      Compile the saved CJ1 project into build/<SHA256>.n1 and print its build report.
  naut omron compile-image -model MODEL -resource PATH -timer-mode bcd|binary -settings SETTINGS.json -o NEW.n1 FILE
      Link the qualified FB/task scope into a complete offline N1 file. Binary requires no FB.
      Explicit options/memory/IDs; saved placement; no storage initialization or hardware qualification.
  naut omron build-fbl [-modified "D M YYYY H M S"] [-programs-only] [-encoding auto] -o NEW.FBL FILE
      Build the offline SRCPRGRM.FBL archive for the captured allocated ladder layout.
  naut omron download -model MODEL -timer-mode bcd|binary -settings JSON -target STATUS.json
      -endpoint IP:PORT -journal NEW_DIR -execute [-node NODE] [-resident-reference UM]
      [-run [-check-task-flags COUNT]] [-expected-original UM [-return-original]] FILE
      Build and verify a controlled program transfer over direct FINS/TCP from PROGRAM.
      Use -project and DIRECTORY in place of standalone source/model/timer/settings.
  naut omron compile-resource-body -model MODEL -resource PATH -number NAME=N -timer-mode bcd -next-enable 0,0,0,0,0,0,0 FILE
      Compose both FB sections, task directory and task records; check FB call links.
      Also report the separate task configuration table; no global header or full N1.
  naut omron compile-task-configuration -model MODEL -resource PATH -timer-mode bcd FILE
      Generate header task configuration metadata (OpStart0/1, unprotected).
      Does not compile task bodies or generate the complete N1 header/image.
  naut omron status CONNECTION-FLAGS [-diagnostic]
      Read CPU identity and status; never change its mode.
      Diagnostic mode reports execution and alarm fields from a validated status reply.
  naut omron set-mode -endpoint IP:PORT -target STATUS.json -execute [-node NODE] PROGRAM|MONITOR|RUN
      Change and verify the CPU mode over direct FINS/TCP without transferring a program.
  naut omron read CONNECTION-FLAGS [-forced-status] ADDRESS [COUNT]
      Read raw memory (e.g. D10, W0.01, T0.Q, TK0); output JSON hex bytes.
  naut omron serve CONNECTION-FLAGS -tags BINDINGS.json [-addr localhost:8080]
      Live read-only dashboard/SSE; BOOL, WORD, INT, DWORD, DINT and REAL.
      Bindings: [{"name":"Start","address":"W0.00","type":"BOOL"}]
  naut omron watch CONNECTION-FLAGS -tags BINDINGS.json|-
      Stream read-only memory samples and CPU status as line-delimited JSON.
  naut omron upload CONNECTION-FLAGS -o NEW-FILE [-limit BYTES]
      Back up opaque user memory. Does not decompile it or write to the PLC.
  naut omron audit-program-backup -model MODEL -before STATUS.json -after STATUS.json UM1 UM2
      Review retained program pair and bracketing snapshots; no network or restore permission.
  naut omron compare-readback [-service-fields] EXPECTED.n1 OBSERVED.um
      Compare local files including service words. Exact equality returns success.
  naut omron compare-parameter-backups -model MODEL BASELINE_DIR OBSERVED_DIR
      Verify the retained pairs and compare PLC setup, I/O, routing and CPU bus settings.
  naut omron audit-image-settings -model MODEL -resource PATH -settings JSON [-encoding auto] FILE
      Compare saved FB-memory text and inventory declaration column5 values; offline only.
  naut omron preflight-program-write -model MODEL -snapshot STATUS.json -backup UM1 -backup-check UM2 IMAGE
      Assess retained CPU/model/status, reported size ceiling and program backup pair.
      Optional: -source FILE -settings JSON -resource PATH -timer-mode bcd [-encoding auto]
      Recompile locally and require exact bytes; no connection or write permission.
  naut omron audit-program-write [-readback FILE] IMAGE TRACE.json
      Audit retained attempts/ACKs offline; stop at the first failure.
      Exact source-byte readback is distinct from hardware qualification.
  naut omron plan-program-write [-block-bytes 996] FILE
      Offline candidate0307 block plan tied to the image hash. Preserves all bytes.
      No endpoint or execution option; unknown service fields and deployment remain unqualified.

CONNECTION-FLAGS:
  -transport udp|tcp|hostlink  (default udp)
  -endpoint HOST:9600         (Ethernet; no default host)
  -source-node N -node N      (required for UDP; TCP can negotiate nodes)
  -network N -unit N          (destination FINS network and unit, default 0)
  -serial /dev/ttyUSB0 -station 0 -baud 9600 -bits 7 -parity even -stop-bits 2
  -timeout 2s                (per exchange; no automatic retries)

N1 generation covers the qualified FB/task subset with explicit settings.
Deploy and full LD editing remain pending. No Windows/vendor DLL dependency;
physical hardware is not yet qualified.
`

func runOmron(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(omronUsage)
		return 0
	}
	var err error
	switch args[0] {
	case "inspect", "unpack", "import", "rewrite":
		err = omronSource(args[0], args[1:])
	case "graph":
		err = omronGraph(args[1:])
	case "edit-ladder":
		err = omronEditLadder(args[1:])
	case "inspect-image":
		err = omronImage(args[1:])
	case "audit-program-backup":
		err = omronAuditProgramBackup(args[1:])
	case "compare-readback":
		err = omronCompareReadback(args[1:])
	case "compare-parameter-backups":
		err = omronCompareParameterBackups(args[1:])
	case "audit-image-settings":
		err = omronAuditImageSettings(args[1:])
	case "preflight-program-write":
		err = omronPreflightProgramWrite(args[1:])
	case "audit-program-write":
		err = omronAuditProgramWrite(args[1:])
	case "plan-program-write":
		err = omronPlanProgramWrite(args[1:])
	case "inspect-fb-call":
		err = omronFBCall(args[1:])
	case "inspect-fb-definition":
		err = omronFBDefinition(args[1:])
	case "compile-fb-definition-body":
		err = omronCompileFBDefinitionBody(args[1:])
	case "compile-fb-definition":
		err = omronCompileFBDefinitionRecord(args[1:])
	case "compile-fb-definition-section":
		err = omronCompileFBDefinitionSection(args[1:])
	case "compile-fb-prefix":
		err = omronCompileFBPrefix(args[1:])
	case "compile-fb-instance":
		err = omronCompileFBInstance(args[1:])
	case "compile-fb-instances":
		err = omronCompileFBInstances(args[1:])
	case "compile-fb-instance-section":
		err = omronCompileFBInstanceSection(args[1:])
	case "compile-fb-call-body":
		err = omronCompileFBCallBody(args[1:])
	case "compile-program-body":
		err = omronCompileProgramBody(args[1:])
	case "compile-task-record":
		err = omronCompileTaskRecord(args[1:])
	case "compile-task-block":
		err = omronCompileTaskBlock(args[1:])
	case "compile-resource-body":
		err = omronCompileResourceBody(args[1:])
	case "compile-image":
		err = omronCompileImage(args[1:])
	case "build-fbl":
		err = omronBuildFBL(args[1:])
	case "download":
		err = omronDownload(args[1:])
	case "set-mode":
		err = omronSetMode(args[1:])
	case "new-project":
		err = omronNewProject(args[1:])
	case "build-project":
		err = omronBuildProject(args[1:])
	case "compile-task-configuration":
		err = omronCompileTaskConfiguration(args[1:])
	case "compile-rungs":
		err = omronCompileRungs(args[1:])
	case "status", "read", "upload", "serve", "watch":
		err = omronRead(args[0], args[1:])
	default:
		err = fmt.Errorf("unknown command %q\n%s", args[0], omronUsage)
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut omron:", err)
		return 1
	}
	return 0
}

func readOmronFile(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, cxp.MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > cxp.MaxSize {
		return nil, errors.New("project exceeds size limit")
	}
	return b, nil
}

func omronSource(command string, args []string) error {
	f := flag.NewFlagSet("omron "+command, flag.ContinueOnError)
	encoding := f.String("encoding", "auto", "CXT text encoding; auto falls back to Windows-1251")
	output := f.String("o", "", "new directory for import")
	rung := f.String("rung", "", "fully qualified textual rung path")
	source := f.String("source", "", "UTF-8 mnemonic source file for rewrite")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return errors.New("expected one CXP/CXT filename (flags precede the filename)")
	}
	data, err := readOmronFile(f.Arg(0))
	if err != nil {
		return err
	}
	d, err := cxp.ReadEncoding(data, *encoding)
	if err != nil {
		return err
	}
	switch command {
	case "rewrite":
		if *output == "" || *rung == "" || *source == "" {
			return errors.New("rewrite needs -o NEW.cxt|NEW.cxp, -rung PATH and -source FILE")
		}
		text, err := readOmronFile(*source)
		if err != nil {
			return err
		}
		if err := d.SetRung(*rung, string(text)); err != nil {
			return err
		}
		out, err := d.MarshalCXT()
		if err != nil {
			return err
		}
		switch strings.ToLower(filepath.Ext(*output)) {
		case ".cxp":
			out, err = cxp.Pack(out)
		case ".cxt":
		default:
			return errors.New("rewrite output extension must be .cxp or .cxt")
		}
		if err != nil {
			return err
		}
		return writeNewOmronFile(*output, out)
	case "unpack":
		_, err = os.Stdout.Write(d.Source)
		return err
	case "import":
		if *output == "" {
			return errors.New("import needs -o NEW-DIRECTORY")
		}
		if err := cxp.Export(d, data, *output); err != nil {
			return err
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(d.Summary())
}

func omronRead(command string, args []string) error {
	f := flag.NewFlagSet("omron "+command, flag.ContinueOnError)
	var forced bool
	var diagnostic bool
	if command == "status" {
		f.BoolVar(&diagnostic, "diagnostic", false, "report the observed execution state, including CPU alarms")
	}
	if command == "read" {
		f.BoolVar(&forced, "forced-status", false, "read force masks and values for CIO/W/H words or T/C completion flags")
	}
	tags := f.String("tags", "", "JSON monitor bindings")
	addr := f.String("addr", "localhost:8080", "local read-only HTTP server address")
	poll := f.Duration("poll", 250*time.Millisecond, "monitor polling period")
	stale := f.Duration("stale-after", 2*time.Second, "maximum age of a good tag value")
	transport := f.String("transport", "udp", "udp, tcp or hostlink")
	endpoint := f.String("endpoint", "", "Ethernet HOST:PORT")
	src := f.Int("source-node", 0, "source FINS node")
	node := f.Int("node", 0, "destination FINS node")
	network := f.Int("network", 0, "destination FINS network")
	unit := f.Int("unit", 0, "destination FINS unit")
	serial := f.String("serial", "", "Linux serial device")
	station := f.Int("station", 0, "Host Link station 0..31")
	baud := f.Int("baud", 9600, "serial baud")
	bits := f.Int("bits", 7, "serial data bits")
	parity := f.String("parity", "even", "serial parity")
	stop := f.Int("stop-bits", 2, "serial stop bits")
	timeout := f.Duration("timeout", 2*time.Second, "per-exchange timeout")
	output := f.String("o", "", "new backup file")
	limit := f.Int("limit", 4<<20, "maximum program backup bytes")
	if err := f.Parse(args); err != nil {
		return err
	}
	for _, v := range []int{*src, *node, *unit} {
		if v < 0 || v > 254 {
			return errors.New("FINS node/unit must be 0..254")
		}
	}
	if *network < 0 || *network > 127 || *timeout <= 0 {
		return errors.New("invalid network/timeout")
	}
	var memory fins.Memory
	count := 1
	if command == "read" {
		if f.NArg() < 1 || f.NArg() > 2 {
			return errors.New("read requires ADDRESS [COUNT]")
		}
		var err error
		memory, err = fins.ParseMemory(f.Arg(0))
		if err != nil {
			return err
		}
		if f.NArg() == 2 {
			var err error
			count, err = strconv.Atoi(f.Arg(1))
			if err != nil {
				return err
			}
		}
		if count < 1 || count > 996 {
			return errors.New("count must be 1..996")
		}
	} else if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if command == "upload" && (*output == "" || *limit < 4 || *limit > 32<<20) {
		return errors.New("upload requires -o NEW-FILE and a byte limit 4..33554432")
	}
	route := fins.Route{Source: fins.Address{Node: byte(*src)}, Destination: fins.Address{Network: byte(*network), Node: byte(*node), Unit: byte(*unit)}}
	ctx, stopSignal := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignal()
	var dial monitor.Dial
	switch *transport {
	case "udp", "tcp":
		if *endpoint == "" {
			return errors.New("Ethernet needs -endpoint HOST:PORT")
		}
		if *transport == "udp" && (*src == 0 || *node == 0) {
			return errors.New("UDP needs explicit -source-node and -node")
		}
		dial = func(ctx context.Context) (*fins.Client, error) {
			if *transport == "udp" {
				return fins.DialUDP(ctx, *endpoint, route, *timeout)
			}
			return fins.DialTCP(ctx, *endpoint, route, *timeout)
		}
	case "hostlink":
		if *serial == "" || *src != 0 || *node != 0 || *network != 0 || *unit != 0 || *station < 0 || *station > 31 {
			return errors.New("direct Host Link requires -serial, station 0..31 and a local FINS route")
		}
		dial = func(ctx context.Context) (*fins.Client, error) {
			file, err := fins.OpenSerial(*serial, fins.SerialConfig{Baud: *baud, DataBits: *bits, Parity: *parity, StopBits: *stop})
			if err != nil {
				return nil, err
			}
			client, err := fins.NewHostLink(file, *station, 0, *timeout)
			if err != nil {
				_ = file.Close()
			}
			return client, err
		}
	default:
		return fmt.Errorf("unknown transport %q", *transport)
	}
	if command == "serve" {
		return serveOmron(ctx, dial, *tags, *addr, *poll, *stale)
	}
	if command == "watch" {
		return watchOmron(ctx, dial, *tags, *poll, *stale)
	}
	client, err := dial(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	switch command {
	case "status":
		// A CPU alarm can also fail identity reads. Read the diagnostic first.
		status, err := client.Status(ctx)
		if diagnostic {
			var alarm *fins.StatusAlarm
			var endCode uint16
			if err != nil {
				if !errors.As(err, &alarm) {
					return err
				}
				status, endCode = alarm.Status, alarm.End.Code
			}
			return json.NewEncoder(os.Stdout).Encode(struct {
				Status    fins.Status `json:"status"`
				Executing bool        `json:"executing"`
				ErrorCode uint16      `json:"errorCode"`
				EndCode   uint16      `json:"endCode"`
			}{status, status.Executing(), binary.BigEndian.Uint16(status.Raw[8:10]), endCode})
		}
		if err != nil {
			return err
		}
		id, err := client.Identity(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(struct {
			CPU    fins.Identity `json:"cpu"`
			Status fins.Status   `json:"status"`
		}{id, status})
	case "read":
		if forced {
			values, err := client.ReadForcedStatus(ctx, memory, uint16(count))
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(struct {
				Address string             `json:"address"`
				Values  []fins.ForcedValue `json:"values"`
			}{f.Arg(0), values})
		}
		data, err := client.ReadMemory(ctx, memory, uint16(count))
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(struct {
			Address string `json:"address"`
			Count   int    `json:"count"`
			Hex     string `json:"hex"`
		}{f.Arg(0), count, hex.EncodeToString(data)})
	case "upload":
		data, err := client.ReadProgram(ctx, *limit)
		if err != nil {
			return err
		}
		return writeNewOmronFile(*output, data)
	}
	return nil
}

// Link the completed temporary file into place without replacing an existing
// artifact. A failed write never leaves a partial file at the requested path.
func writeNewOmronFile(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".omron-artifact-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Link(f.Name(), name)
}
