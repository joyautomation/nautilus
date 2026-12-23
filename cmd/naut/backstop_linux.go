//go:build linux && (amd64 || arm64)

package main

import (
	"fmt"
	goruntime "runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// x32Bit is in the number of every x32 call, amd64's second way to make one.
// No call of arm64 has it.
const x32Bit = 0x40000000

// kernelBackstop has Linux refuse (EACCES), from now on, every new socket of
// this process and of every process it starts, but for Unix sockets (the
// supervisor's) and netlink's route ones (naut asks for the machine's own
// addresses). Sockets that are open stay: the tag API's goes on taking requests.
// Nothing turns it back. io_uring goes too, since it makes sockets without the
// call, and so does every call in another architecture's numbers, which this
// does not know.
func kernelBackstop() error {
	return installFilter(backstopFilter(backstopNumbers[goruntime.GOARCH]))
}

// callNumbers is what differs between architectures.
type callNumbers struct{ arch, socket, ioUringSetup uint32 }

// backstopNumbers has the architectures this file is built for, written out so
// that a test on one looks at the other's too.
var backstopNumbers = map[string]callNumbers{
	"amd64": {arch: unix.AUDIT_ARCH_X86_64, socket: 41, ioUringSetup: 425},
	"arm64": {arch: unix.AUDIT_ARCH_AARCH64, socket: 198, ioUringSetup: 425},
}

func backstopFilter(n callNumbers) []unix.SockFilter {
	const load, jeq, jge, ret = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K, unix.BPF_RET | unix.BPF_K
	// The offsets are struct seccomp_data's: the call's number at 0, the
	// architecture at 4, the low halves of the first argument (the family) at 16
	// and of the third (the protocol) at 32. A jump counts the instructions it
	// passes over.
	return []unix.SockFilter{
		{Code: load, K: 4},
		{Code: jeq, K: n.arch, Jf: 10}, // refused
		{Code: load, K: 0},
		{Code: jge, K: x32Bit, Jt: 8},         // refused
		{Code: jeq, K: n.ioUringSetup, Jt: 7}, // refused
		{Code: jeq, K: n.socket, Jf: 5},       // allowed
		{Code: load, K: 16},
		{Code: jeq, K: unix.AF_UNIX, Jt: 3},    // allowed
		{Code: jeq, K: unix.AF_NETLINK, Jf: 3}, // refused
		{Code: load, K: 32},
		{Code: jeq, K: unix.NETLINK_ROUTE, Jf: 1}, // allowed, or refused
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)},
	}
}

// installFilter puts a seccomp filter on every thread of this process.
func installFilter(f []unix.SockFilter) error {
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	goruntime.LockOSThread() // the two calls are about the thread that makes them
	defer goruntime.UnlockOSThread()
	// Without privileges, the kernel takes a filter only from a thread that can
	// get none any more. TSYNC sets that on the others too.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	thread, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog)))
	if errno != 0 {
		return fmt.Errorf("seccomp: %w", errno)
	}
	if thread != 0 {
		return fmt.Errorf("seccomp: thread %d has a filter of its own", thread)
	}
	return nil
}
