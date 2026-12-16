package main

import (
	"go/ast"
	"go/parser"
	"go/token"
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
	"net/netip":         "*",
	"net/url":           "*",
	"net/mail":          "*",
	"net/textproto":     "CanonicalMIMEHeaderKey MIMEHeader TrimString",
	"crypto/tls": "Certificate CertificateRequestInfo CertificateVerificationError CipherSuiteName ClientAuthType ClientHelloInfo Config ConnectionState CurveID LoadX509KeyPair NoClientCert RecordHeaderError " +
		"RequestClientCert RequireAndVerifyClientCert RequireAnyClientCert VerifyClientCertIfGiven VersionName VersionTLS10 VersionTLS11 VersionTLS12 VersionTLS13 X509KeyPair",
}

// sockets is the other way round, for packages that are mostly about other
// things: the names that open or use a socket.
const sockets = "Accept Accept4 Bind Connect Listen Recvfrom Recvmsg SYS_CONNECT SYS_SENDMMSG SYS_SENDMSG SYS_SENDTO SYS_SOCKET SYS_SOCKETCALL SYS_SOCKETPAIR Sendmsg SendmsgN Sendto Socket Socketpair"

// offline is the packages of other modules that open no connection. One that
// is not here counts.
var offline = []string{
	"github.com/charmbracelet/huh", "github.com/dop251/goja", "github.com/go-jose/go-jose/v4", "github.com/google/uuid",
	"github.com/gopcua/opcua/debug", "github.com/gopcua/opcua/errors", "github.com/gopcua/opcua/id", "github.com/gopcua/opcua/schema", "github.com/gopcua/opcua/ua", "github.com/gopcua/opcua/uapolicy",
	"golang.org/x/crypto/", "golang.org/x/sys/windows", "golang.org/x/term", "google.golang.org/protobuf/", "gopkg.in/yaml.v3",
}

// usesNetwork names what in a Go file can open a connection or a listener,
// "" for nothing. Like startsProcess it goes by the import path, so an alias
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
		case ip == "syscall" || ip == "golang.org/x/sys/unix":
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
	found := ""
	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && found == "" && startsGit(call, names) {
			found = "git, which fetches what a partial clone lacks"
		}
		v, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := v.X.(*ast.Ident)
		if !ok || found != "" {
			return true
		}
		if ip, ok := names[x.Name]; ok && opens(ip, v.Sel.Name) {
			found = ip + "." + v.Sel.Name
		}
		return true
	})
	return found, nil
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
	if ip == "syscall" || ip == "golang.org/x/sys/unix" {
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
		if listed[p] == "" {
			t.Errorf("%s can use the network (%s) and is not in cmd/naut/testdata/check-reach.txt: read it, then add \"network %s <one word: what naut --sim-only does about it>\"; if %s opens nothing, add it to the harmless names in check_network_test.go", p, what, p, what)
		}
	}
	for p, why := range listed {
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
