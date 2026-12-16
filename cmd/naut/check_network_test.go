package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// harmless is, for each standard package that can open a connection, the
// names that cannot: types, parsers, constants, handlers. Any other name
// counts, so one nobody has looked at does too.
var harmless = map[string]string{
	"net": "Addr AddrError CIDRMask Conn DNSError ErrClosed Error FlagBroadcast FlagLoopback FlagMulticast FlagUp Flags HardwareAddr IP IPMask IPNet " +
		"IPv4 IPv4bcast IPv4len IPv4zero IPv6len Interface InterfaceAddrs InterfaceByName Interfaces JoinHostPort Listener OpError PacketConn ParseCIDR ParseError ParseIP ParseMAC " +
		"SplitHostPort TCPAddr TCPConn UDPAddr UDPConn UnixAddr UnixConn UnknownNetworkError",
	"log/syslog": "",
	"net/http": "CanonicalHeaderKey Cookie DetectContentType DirFS ErrAbortHandler ErrBodyNotAllowed ErrMissingFile ErrNoCookie ErrNotSupported ErrServerClosed Error FS FileServer FileServerFS FileSystem " +
		"Flusher Handle Handler HandlerFunc Header Hijacker MaxBytesError MaxBytesHandler MaxBytesReader NewRequest NewRequestWithContext NewResponseController NewServeMux NoBody NotFound NotFoundHandler " +
		"Dir ParseHTTPVersion ParseTime ProxyFromEnvironment Redirect Request Response ResponseController ResponseWriter RoundTripper SameSite SameSiteLaxMode SameSiteNoneMode SameSiteStrictMode " +
		"ServeContent ServeFile ServeFileFS ServeMux SetCookie StatusText StripPrefix TimeFormat TimeoutHandler",
	"net/http/httptest": "NewRecorder NewRequest ResponseRecorder",
	"net/http/httputil": "DumpRequest DumpResponse",
	"database/sql":      "ErrConnDone ErrNoRows ErrTxDone Named NamedArg NullBool NullFloat64 NullInt64 NullString NullTime Out RawBytes Scanner",
	"plugin":            "",
	"net/netip":         "*",
	"net/url":           "*",
	"net/mail":          "*",
	"net/textproto":     "CanonicalMIMEHeaderKey MIMEHeader TrimString",
	"crypto/tls": "Certificate CertificateRequestInfo CertificateVerificationError CipherSuiteName ClientAuthType ClientHelloInfo Config ConnectionState CurveID LoadX509KeyPair NoClientCert RecordHeaderError " +
		"RequestClientCert RequireAndVerifyClientCert RequireAnyClientCert VerifyClientCertIfGiven VersionName VersionTLS10 VersionTLS11 VersionTLS12 VersionTLS13 X509KeyPair",
}

// sockets is the other way round, for packages that are mostly about other
// things: the names that open or use a socket.
const sockets = "Accept Accept4 AcceptEx Bind Connect ConnectEx Listen NetlinkRIB Recvfrom Recvmsg SYS_CONNECT SYS_SENDMMSG SYS_SENDMSG SYS_SENDTO SYS_SOCKET SYS_SOCKETCALL SYS_SOCKETPAIR Sendmsg SendmsgN Sendto Socket Socketpair " +
	"WSAConnect WSAIoctl WSARecv WSARecvFrom WSARecvMsg WSASend WSASendMsg WSASendTo WSASendto WSASocket WSAStartup " +
	// A DLL found by name may be Winsock.
	"GetProcAddress LazyDLL LoadDLL LoadLibrary LoadLibraryEx MustLoadDLL NewLazyDLL NewLazySystemDLL"

// offline is the packages of other modules that open no connection. One that
// is not here counts.
var offline = []string{
	"github.com/charmbracelet/huh", "github.com/dop251/goja", "github.com/go-jose/go-jose/v4", "github.com/google/uuid",
	"github.com/gopcua/opcua/debug", "github.com/gopcua/opcua/errors", "github.com/gopcua/opcua/id", "github.com/gopcua/opcua/schema", "github.com/gopcua/opcua/ua", "github.com/gopcua/opcua/uapolicy",
	"golang.org/x/crypto/argon2", "golang.org/x/crypto/blake2b", "golang.org/x/term", "google.golang.org/protobuf/", "gopkg.in/yaml.v3",
}

// usesNetwork names everything in a Go file that can open a connection or a
// listener, "" for nothing. Like startsProcess it goes by the import path, so an alias
// or a dot import does not hide anything.
func usesNetwork(path string, src any) (string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		return "", err
	}
	names := map[string]string{} // local name → import path
	for _, im := range f.Imports {
		ip, _ := strconv.Unquote(im.Path.Value)
		first, _, _ := strings.Cut(ip, "/")
		_, std := harmless[ip]
		switch {
		case ip == "C":
			return "C code", nil
		case ip == "os/exec":
		case isSyscall(ip):
		case std || ip == "net" || strings.HasPrefix(ip, "net/"):
		case !strings.Contains(first, "."), strings.HasPrefix(ip, "github.com/joyautomation/nautilus/"), isOffline(ip):
			continue
		default:
			return ip, nil
		}
		switch {
		case im.Name == nil:
			names[path2base(ip)] = ip
		case im.Name.Name == ".":
			return "a dot import of " + ip, nil
		case im.Name.Name != "_":
			names[im.Name.Name] = ip
		}
	}
	found := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && startsGit(call, names) {
			found["git, which fetches what a partial clone lacks"] = true
		}
		if call, ok := n.(*ast.CallExpr); ok && blindSyscall(call, names) {
			found["a system call by number"] = true
		}
		v, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := v.X.(*ast.Ident)
		if !ok {
			return true
		}
		if ip, ok := names[x.Name]; ok && opens(ip, v.Sel.Name) {
			found[ip+"."+v.Sel.Name] = true
		}
		return true
	})
	return strings.Join(slices.Sorted(maps.Keys(found)), " "), nil
}

// startsGit: a process is the process lines' matter, but for git, which goes
// to the address a repository names without being asked to.
func startsGit(call *ast.CallExpr, names map[string]string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if x, ok := sel.X.(*ast.Ident); !ok || names[x.Name] != "os/exec" || !strings.HasPrefix(sel.Sel.Name, "Command") {
		return false
	}
	for _, a := range call.Args {
		if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, _ := strconv.Unquote(lit.Value); s == "git" || strings.HasSuffix(s, "/git") {
				return true
			}
		}
	}
	return false
}

func isSyscall(ip string) bool {
	return ip == "syscall" || ip == "golang.org/x/sys/unix" || ip == "golang.org/x/sys/windows"
}

// blindSyscall: a raw system call whose first argument is not one of the
// package's SYS_ names could be any of them.
func blindSyscall(call *ast.CallExpr, names map[string]string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok || !isSyscall(names[x.Name]) || !strings.HasPrefix(strings.TrimPrefix(strings.TrimPrefix(sel.Sel.Name, "AllThreads"), "Raw"), "Syscall") {
		return false
	}
	nr, ok := call.Args[0].(*ast.SelectorExpr)
	return !ok || !strings.HasPrefix(nr.Sel.Name, "SYS_")
}

func isOffline(ip string) bool {
	for _, o := range offline {
		if ip == strings.TrimSuffix(o, "/") || strings.HasPrefix(ip, strings.TrimSuffix(o, "/")+"/") {
			return true
		}
	}
	return false
}

func opens(ip, name string) bool {
	in := func(list string) bool { return strings.Contains(" "+list+" ", " "+name+" ") }
	if ip == "os/exec" {
		return false
	}
	if isSyscall(ip) {
		return in(sockets)
	}
	if ip == "net/http" && (strings.HasPrefix(name, "Status") || strings.HasPrefix(name, "Method") || strings.HasPrefix(name, "State")) {
		return false
	}
	return harmless[ip] != "*" && !in(harmless[ip])
}

// networkReasons is the words a network line may give, as check-reach.txt
// explains them.
var networkReasons = []string{"kept", "driver", "off", "render", "close", "nofetch", "bundler", "command", "tool", "test"}

// TestEveryFileThatUsesTheNetworkIsListed holds the network lines of
// testdata/check-reach.txt, as TestEveryFileThatStartsAProcessIsListed does
// the process lines: they are the decisions of sim-only, made by reading, and
// a new file that can open a connection fails here until it has one.
func TestEveryFileThatUsesTheNetworkIsListed(t *testing.T) {
	listed := reachList(t, "network")
	found := map[string]bool{}
	for _, p := range goFiles(t) {
		what, err := usesNetwork("../../"+p, nil)
		if err != nil {
			t.Fatal(err)
		}
		if what == "" {
			continue
		}
		found[p] = true
		why, names, _ := strings.Cut(listed[p], " ")
		if why == "kept" && names != what {
			t.Errorf("%s runs in sim-only and uses\n\t%s\nand its line in check-reach.txt lists\n\t%s\nread what is new: may it run when nothing real may be touched?", p, what, names)
		}
		if listed[p] == "" {
			t.Errorf("%s can use the network (%s) and is not in cmd/naut/testdata/check-reach.txt: read it, then add \"network %s <one word: what naut --sim-only does about it>\"; if %s opens nothing, add it to the harmless names in check_network_test.go", p, what, p, what)
		}
	}
	for p, line := range listed {
		why, names, _ := strings.Cut(line, " ")
		if why != "kept" && names != "" {
			t.Errorf("check-reach.txt: %s: only a kept file lists names", p)
		}
		if !found[p] {
			t.Errorf("check-reach.txt lists %s, which no longer uses the network (or is gone): delete the line", p)
		}
		if !slices.Contains(networkReasons, why) {
			t.Errorf("check-reach.txt: %s has the reason %q, want one of %v", p, why, networkReasons)
		}
	}
}

func TestUsesNetwork(t *testing.T) {
	for _, c := range []struct{ imports, body, want string }{
		{`"net"`, `net.ParseIP("")`, ""},
		{`"net"`, `net.Dial("", "")`, "net.Dial"},
		{`"net"`, `net.ParseIP(""); net.Listen("", "")`, "net.Listen"},
		{`"net"`, `net.Dial("", ""); net.Listen("", ""); net.Dial("", "")`, "net.Dial net.Listen"},
		{`n "net"`, `n.Dial("", "")`, "net.Dial"},
		{`. "net"`, `Dial("", "")`, "a dot import of net"},
		{`"net"`, `net.SomethingNew()`, "net.SomethingNew"},
		{`"net/http"`, `_ = http.StatusOK; _ = http.MethodGet`, ""},
		{`"net/http"`, `http.Get("")`, "net/http.Get"},
		{`"net/rpc"`, `rpc.Dial("", "")`, "net/rpc.Dial"},
		{`"net/url"`, `url.Parse("")`, ""},
		{`"crypto/tls"`, `tls.Dial("", "", nil)`, "crypto/tls.Dial"},
		{`"log/syslog"`, `syslog.Dial("", "", 0, "")`, "log/syslog.Dial"},
		{`"syscall"`, `syscall.Getpid()`, ""},
		{`"syscall"`, `syscall.Socket(0, 0, 0)`, "syscall.Socket"},
		{`"golang.org/x/sys/unix"`, `unix.Connect(0, nil)`, "golang.org/x/sys/unix.Connect"},
		{`"golang.org/x/sys/windows"`, `windows.GetLastError()`, ""},
		{`"golang.org/x/sys/windows"`, `windows.Connect(0, nil)`, "golang.org/x/sys/windows.Connect"},
		{`"syscall"`, `syscall.ConnectEx(0, nil)`, "syscall.ConnectEx"},
		{`"syscall"`, `syscall.NetlinkRIB(0, 0)`, "syscall.NetlinkRIB"},
		{`"syscall"`, `syscall.RawSyscall(syscall.SYS_GETPID, 0, 0, 0)`, ""},
		{`"syscall"`, `syscall.RawSyscall(41, 2, 1, 0)`, "a system call by number"},
		{`"syscall"`, `syscall.Syscall6(nr, 2, 1, 0, 0, 0, 0)`, "a system call by number"},
		{`"syscall"`, `syscall.AllThreadsSyscall(41, 2, 1, 0)`, "a system call by number"},
		{`"syscall"`, `syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, 0, 0, 0, 0, 0, 0)`, ""},
		{`"golang.org/x/sys/windows"`, `windows.WSAIoctl()`, "golang.org/x/sys/windows.WSAIoctl"},
		{`"golang.org/x/sys/windows"`, `windows.NewLazySystemDLL("ws2_32.dll")`, "golang.org/x/sys/windows.NewLazySystemDLL"},
		{`"syscall"`, `syscall.NewLazyDLL("ws2_32.dll")`, "syscall.NewLazyDLL"},
		{`"golang.org/x/crypto/argon2"`, `argon2.IDKey()`, ""},
		{`"golang.org/x/crypto/ssh"`, `ssh.Dial()`, "golang.org/x/crypto/ssh"},
		{`"database/sql"`, `sql.Open("", "")`, "database/sql.Open"},
		{`"database/sql"`, `_ = sql.ErrNoRows`, ""},
		{`"plugin"`, `plugin.Open("")`, "plugin.Open"},
		{`"gopkg.in/yaml.v3"`, `yaml.Unmarshal(nil, nil)`, ""},
		{`"github.com/gopcua/opcua/ua"`, `ua.New()`, ""},
		{`"github.com/gopcua/opcua"`, `opcua.NewClient()`, "github.com/gopcua/opcua"},
		{`"example.com/new"`, `new.Thing()`, "example.com/new"},
		{`"github.com/joyautomation/nautilus/retain"`, `retain.New()`, ""},
		{`"os/exec"`, `exec.Command("git", "log")`, "git, which fetches what a partial clone lacks"},
		{`x "os/exec"`, `x.CommandContext(nil, "/usr/bin/git")`, "git, which fetches what a partial clone lacks"},
		{`"os/exec"`, `exec.Command("ls", "x.git")`, ""},
		{`"os/exec"`, `exec.LookPath("git")`, ""},
		{`"C"`, `C.connect()`, "C code"},
		{`"strings"`, `strings.Cut("", "")`, ""},
	} {
		got, err := usesNetwork("x.go", "package x\nimport "+c.imports+"\nfunc f() { "+c.body+" }\n")
		if err != nil || got != c.want {
			t.Errorf("%s, %s: %q, %v; want %q", c.imports, c.body, got, err, c.want)
		}
	}
}
