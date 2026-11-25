package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/omron/commission"
	"github.com/joyautomation/nautilus/omron/fins"
)

func omronSetMode(args []string) error {
	flags := flag.NewFlagSet("omron set-mode", flag.ContinueOnError)
	endpoint := flags.String("endpoint", "", "direct FINS/TCP IP:PORT")
	target := flags.String("target", "", "retained identity/status JSON from omron status")
	node := flags.Int("node", 0, "destination FINS node (0 uses the handshake)")
	execute := flags.Bool("execute", false, "authorize the CPU mode change")
	if err := flags.Parse(args); err != nil {
		return err
	}
	addr, err := netip.ParseAddrPort(*endpoint)
	if flags.NArg() != 1 || *target == "" || err != nil || addr.Port() == 0 || *node < 0 || *node > 254 {
		return errors.New("set-mode requires -endpoint IP:PORT, -target STATUS.json, optional -node 0..254 and PROGRAM, MONITOR or RUN")
	}
	if !*execute {
		return errors.New("set-mode requires explicit -execute")
	}
	var mode fins.CPUMode
	switch strings.ToUpper(flags.Arg(0)) {
	case "PROGRAM":
		mode = fins.CPUModeProgram
	case "MONITOR":
		mode = fins.CPUModeMonitor
	case "RUN":
		mode = fins.CPUModeRun
	default:
		return errors.New("mode must be PROGRAM, MONITOR or RUN")
	}

	snapshot, err := readOmronCommissionSnapshot(*target)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	route := fins.Route{Destination: fins.Address{Node: byte(*node)}}
	client, err := fins.DialTCP(ctx, addr.String(), route, 2*time.Second)
	if err != nil {
		return err
	}
	defer client.Close()

	report, err := commission.ChangeCPUMode(ctx, client, snapshot, mode)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
