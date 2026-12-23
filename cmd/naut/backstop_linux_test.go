//go:build linux && (amd64 || arm64)

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The filter does not stop a run that it cannot be put on, so a test that only
// sees nothing reached proves nothing: these ask from inside the process.

const (
	backstopProbeEnv = "NAUT_TEST_BACKSTOP_PROBE" // the file the child's probe writes
	backstopDialEnv  = "NAUT_TEST_BACKSTOP_DIAL"  // an address that answers
	backstopChildEnv = "NAUT_TEST_BACKSTOP_CHILD" // a process that the probe starts
)

func init() {
	simChildStart = func() {
		if os.Getenv(backstopRefuseEnv) != "" {
			// Every seccomp() from here on is refused, as a container can have it.
			if err := installFilter([]unix.SockFilter{
				{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0},
				{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_SECCOMP, Jf: 1},
				{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
				{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
			}); err != nil {
				panic(err)
			}
		}
		file := os.Getenv(backstopProbeEnv)
		if file == "" {
			return
		}
		started := make(chan struct{})
		go func() { // on a thread that is there before the filter is
			goruntime.LockOSThread()
			before := backstopProbe()
			close(started)
			for simState.Load() == nil {
				time.Sleep(time.Millisecond)
			}
			after := backstopProbe()
			after["child"] = backstopChild()
			raw, _ := json.Marshal([]map[string]string{before, after})
			if os.WriteFile(file+".tmp", raw, 0o600) == nil {
				_ = os.Rename(file+".tmp", file)
			}
		}()
		<-started
	}
}

// backstopProbe is what this thread gets for each way to a network.
func backstopProbe() map[string]string {
	got := map[string]string{}
	say := func(what string, err error) {
		var no unix.Errno
		switch {
		case err == nil:
			got[what] = "ok"
		case errors.As(err, &no):
			got[what] = unix.ErrnoName(no)
		default:
			got[what] = err.Error()
		}
	}
	closed := func(c interface{ Close() error }, err error) error {
		if err == nil {
			c.Close()
		}
		return err
	}
	at := os.Getenv(backstopDialEnv)
	c, err := net.Dial("tcp", at)
	say("tcp", closed(c, err))
	u, err := net.Dial("udp", at)
	say("udp", closed(u, err))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	say("listen", closed(l, err))
	socket := func(family, kind, protocol int) error {
		fd, err := unix.Socket(family, kind, protocol)
		if err == nil {
			unix.Close(fd)
		}
		return err
	}
	say("tcp6", socket(unix.AF_INET6, unix.SOCK_STREAM, 0))
	say("vsock", socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0))
	say("unix", socket(unix.AF_UNIX, unix.SOCK_DGRAM, 0))
	say("netlink generic", socket(unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_GENERIC))
	_, err = net.InterfaceAddrs()
	say("own addresses", err)
	raw := func(nr, a, b, c uintptr) error {
		fd, _, no := unix.RawSyscall(nr, a, b, c)
		if no != 0 {
			return no
		}
		unix.Close(int(fd))
		return nil
	}
	say("io_uring", raw(unix.SYS_IO_URING_SETUP, 1, 0, 0))
	if goruntime.GOARCH == "amd64" {
		say("x32", raw(unix.SYS_SOCKET|x32Bit, unix.AF_INET, unix.SOCK_STREAM, 0))
	}
	status, err := os.ReadFile("/proc/thread-self/status")
	say("status", err)
	for _, k := range []string{"Seccomp", "NoNewPrivs"} {
		if m := regexp.MustCompile(`(?m)^` + k + `:\s*(\d)`).FindSubmatch(status); m != nil {
			got[k] = string(m[1])
		}
	}
	return got
}

// backstopChild is what a process that this one starts gets.
func backstopChild() string {
	cmd := exec.Command(os.Args[0], "-test.run=^TestBackstopChild$")
	cmd.Env = append(os.Environ(), backstopChildEnv+"=1")
	out, err := cmd.Output()
	if m := regexp.MustCompile(`tcp=(\S+)`).FindSubmatch(out); m != nil {
		return string(m[1])
	}
	return fmt.Sprintf("%v: %s", err, out)
}

func TestBackstopChild(t *testing.T) {
	if os.Getenv(backstopChildEnv) == "" {
		t.Skip("run by TestKernelBackstop")
	}
	fmt.Printf("tcp=%s\n", backstopProbe()["tcp"])
}

// simOnlyBlock is GET /api/state's.
func simOnlyBlock(p *simProc) (got simOnlyState) {
	p.t.Helper()
	code, _, body := p.do("GET", "/api/state", "", "")
	var doc struct {
		SimOnly *simOnlyState  `json:"simOnly"`
		TS      int64          `json:"ts"`
		Tags    map[string]any `json:"tags"`
	}
	if err := json.Unmarshal([]byte(body), &doc); code != 200 || err != nil || doc.SimOnly == nil || doc.TS == 0 || doc.Tags["Set"] != 1.0 {
		p.t.Fatalf("/api/state: %d, %v\n%s", code, err, body)
	}
	return *doc.SimOnly
}

func backstopRun(t *testing.T, env ...string) (p *simProc, before, after map[string]string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	proj, file := t.TempDir(), filepath.Join(t.TempDir(), "probe")
	simTree(t, proj, map[string]string{"nautilus.yaml": simSetYAML, "p.st": simST})
	p = nautRun(t, proj, append(env, backstopProbeEnv+"="+file, backstopDialEnv+"="+ln.Addr().String()), "--sim-only", ".")
	var raw []byte
	for range 600 {
		if raw, err = os.ReadFile(file); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var both []map[string]string
	if err := json.Unmarshal(raw, &both); err != nil || len(both) != 2 {
		t.Fatalf("no probe: %v %s\n%s", err, raw, p.stderr())
	}
	return p, both[0], both[1]
}

func TestKernelBackstop(t *testing.T) {
	notify := newNotifySocket(t)
	p, before, after := backstopRun(t, "NOTIFY_SOCKET="+notify.path)
	for _, what := range []string{"tcp", "udp", "listen", "netlink generic"} {
		if before[what] != "ok" {
			t.Errorf("%s was %q before the filter, so the probe shows nothing", what, before[what])
		}
	}
	want := map[string]string{"tcp": "EACCES", "udp": "EACCES", "listen": "EACCES", "tcp6": "EACCES", "vsock": "EACCES", "netlink generic": "EACCES", "io_uring": "EACCES",
		"unix": "ok", "own addresses": "ok", "child": "EACCES", "status": "ok", "Seccomp": "2", "NoNewPrivs": "1"}
	if goruntime.GOARCH == "amd64" {
		want["x32"] = "EACCES"
	}
	for what, w := range want {
		if after[what] != w {
			t.Errorf("%s: %q, want %q", what, after[what], w)
		}
	}
	if got := simOnlyBlock(p); got != (simOnlyState{KernelBackstop: backstopOn}) {
		t.Errorf("the API says %+v", got)
	}
	if strings.Contains(p.banner, "backstop") {
		t.Errorf("the banner has news of a filter that is on: %s", p.banner)
	}
	ready := false
	for range 200 { // the supervisor's socket is not a network's
		notify.mu.Lock()
		for _, m := range notify.msgs {
			ready = ready || strings.Contains(m.text, "READY=1")
		}
		notify.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Error("READY=1 did not arrive")
	}
	if code := p.stop(); code != 0 {
		t.Errorf("exit %d\n%s", code, p.stderr())
	}
}

// A kernel that does not take the filter: the run goes on and says so.
func TestKernelBackstopRefused(t *testing.T) {
	p, _, after := backstopRun(t, backstopRefuseEnv+"=1")
	if after["tcp"] != "ok" {
		t.Errorf("tcp: %q: the kernel was to refuse the filter", after["tcp"])
	}
	const why = "seccomp: operation not permitted"
	if got := simOnlyBlock(p); got != (simOnlyState{KernelBackstop: backstopOff, Reason: why}) {
		t.Errorf("the API says %+v", got)
	}
	if !strings.Contains(p.banner, "kernel backstop: off, "+why) {
		t.Errorf("banner: %s", p.banner)
	}
}

// The numbers of both architectures are the ones x/sys/unix has.
func TestBackstopNumbers(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}", "golang.org/x/sys/unix").Output()
	if err != nil {
		t.Fatal(err)
	}
	for arch, n := range backstopNumbers {
		raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "zsysnum_linux_"+arch+".go"))
		if err != nil {
			t.Fatal(err)
		}
		for name, got := range map[string]uint32{"SYS_SOCKET": n.socket, "SYS_IO_URING_SETUP": n.ioUringSetup} {
			if m := regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*(\d+)$`).FindSubmatch(raw); m == nil || string(m[1]) != fmt.Sprint(got) {
				t.Errorf("%s: %s is %d, x/sys/unix has %s", arch, name, got, m)
			}
		}
	}
	if len(backstopNumbers) != 2 {
		t.Errorf("%d architectures", len(backstopNumbers))
	}
}

// What the filter answers to each call, on both architectures, worked out here.
func TestBackstopFilter(t *testing.T) {
	const refused = unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)
	for arch, n := range backstopNumbers {
		other := backstopNumbers["amd64"].arch
		if arch == "amd64" {
			other = unix.AUDIT_ARCH_I386
		}
		for _, c := range []struct {
			what             string
			arch, nr, a0, a2 uint32
			want             uint32
		}{
			{"inet", n.arch, n.socket, unix.AF_INET, 0, refused},
			{"inet6", n.arch, n.socket, unix.AF_INET6, 0, refused},
			{"packet", n.arch, n.socket, unix.AF_PACKET, 0, refused},
			{"unspec", n.arch, n.socket, 0, 0, refused},
			{"unix", n.arch, n.socket, unix.AF_UNIX, 0, unix.SECCOMP_RET_ALLOW},
			{"netlink route", n.arch, n.socket, unix.AF_NETLINK, unix.NETLINK_ROUTE, unix.SECCOMP_RET_ALLOW},
			{"netlink sock_diag", n.arch, n.socket, unix.AF_NETLINK, unix.NETLINK_SOCK_DIAG, refused},
			{"netlink generic", n.arch, n.socket, unix.AF_NETLINK, unix.NETLINK_GENERIC, refused},
			{"io_uring_setup", n.arch, n.ioUringSetup, 1, 0, refused},
			{"x32 socket", n.arch, n.socket | x32Bit, unix.AF_UNIX, 0, refused},
			{"the call after socket", n.arch, n.socket + 1, unix.AF_INET, 0, unix.SECCOMP_RET_ALLOW},
			{"read", n.arch, 0, 0, 0, unix.SECCOMP_RET_ALLOW},
			{"another architecture", other, n.socket + 1, 0, 0, refused},
		} {
			data := make([]byte, 64) // struct seccomp_data
			binary.LittleEndian.PutUint32(data[0:], c.nr)
			binary.LittleEndian.PutUint32(data[4:], c.arch)
			binary.LittleEndian.PutUint32(data[16:], c.a0)
			binary.LittleEndian.PutUint32(data[32:], c.a2)
			if got := runBPF(t, backstopFilter(n), data); got != c.want {
				t.Errorf("%s: %s: %#x, want %#x", arch, c.what, got, c.want)
			}
		}
	}
}

// runBPF does the four instructions that the filter has.
func runBPF(t *testing.T, f []unix.SockFilter, data []byte) uint32 {
	t.Helper()
	var acc uint32
	for pc := 0; pc < len(f); pc++ {
		in := f[pc]
		jump := func(yes bool) {
			if yes {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
		}
		switch in.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			acc = binary.LittleEndian.Uint32(data[in.K:])
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			jump(acc == in.K)
		case unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K:
			jump(acc >= in.K)
		case unix.BPF_RET | unix.BPF_K:
			return in.K
		default:
			t.Fatalf("instruction %#x", in.Code)
		}
	}
	t.Fatal("the filter does not end in an answer")
	return 0
}
