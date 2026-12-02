// The ListIdentity probe behind POST /v1/list-identity: is the device that
// FactoryTalk Linx saved at an address still the one that answers there?
//
// FT Linx's configuration is a SAVED topology, not a live one. A controller
// that was swapped, re-imaged or re-flashed keeps its old row (an old
// chassis and its controller name) until someone browses again, and
// `naut logix browse` used to list that row as if it were real. ListIdentity
// is how FT Linx itself finds devices: an EtherNet/IP encapsulation command
// that needs no session and changes nothing. The device answers with its
// vendor, product code, serial and product name.
//
// The agent sends and returns the raw reply. Parsing and the comparison
// with what FT Linx saved happen in Go (logix/logixd/identity.go), where they
// can be tested without a Windows machine. This file links no Rockwell
// software, so tools/logixd.Tests compiles it.
//
// The agent must not become a port scanner, so the target is never free:
//
//   - with a LOGIXD_COMM_ALLOW list, only the first hop (the address after
//     the driver) of an allowlisted path;
//   - with no list, only an address that literally appears in the FT Linx
//     files (a port on a bus), which FT Linx itself polls anyway.
//
// It is unicast TCP to port 44818 only, never a broadcast, with a fixed
// timeout, a cap on the bytes read and a cap on probes in flight.

using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using System.Xml.Linq;

namespace Logixd;

public static class IdentityProbe
{
    /// <summary>The EtherNet/IP port. Not a request parameter.</summary>
    public const int Port = 44818;

    /// <summary>One probe's whole budget: connect, send, read.</summary>
    public static readonly TimeSpan Timeout = TimeSpan.FromSeconds(2);

    /// <summary>
    /// The most reply bytes read: the 24-byte header plus a body. A real
    /// ListIdentity reply is well under 100 bytes (the product name is at
    /// most 32 characters); anything longer is not one and is cut off.
    /// </summary>
    public const int MaxBody = 512;

    /// <summary>Probes in flight at once, across all requests.</summary>
    public const int MaxConcurrent = 4;

    static readonly SemaphoreSlim InFlight = new(MaxConcurrent, MaxConcurrent);

    /// <summary>
    /// The first hop of a comm path: the IPv4 address after the driver
    /// (`AB_ETH-1\10.0.0.5\Backplane\0` → 10.0.0.5), or null when the second
    /// segment is not one (a USB path, a host name).
    /// </summary>
    public static IPAddress? FirstHop(string? path)
    {
        var parts = CommGuard.Normalize(path).Split('\\', '/');
        return parts.Length >= 2 && Address(parts[1]) is { } ip ? ip : null;
    }

    /// <summary>
    /// Every address a port on a bus carries in the FT Linx files: the
    /// devices FT Linx itself saved. Unreadable files contribute nothing.
    /// </summary>
    public static HashSet<IPAddress> LinxAddresses(IEnumerable<string> linxXml)
    {
        var set = new HashSet<IPAddress>();
        foreach (var xml in linxXml)
        {
            XDocument doc;
            try { doc = XDocument.Parse(xml); }
            catch (System.Xml.XmlException) { continue; }
            foreach (var port in doc.Descendants("port"))
            {
                if (port.Parent?.Name.LocalName != "bus") continue;
                if (Address((string?)port.Attribute("address")) is { } ip) set.Add(ip);
            }
        }
        return set;
    }

    /// <summary>
    /// Why the agent must not probe <paramref name="address"/>, or null when
    /// it may. The address must be a literal IPv4 address (no names: a name
    /// would be resolved, which is a scan by another route).
    /// </summary>
    public static string? Refusal(string? address, IReadOnlyList<string> allowlist, Func<IEnumerable<string>> linxXml)
    {
        if (Address(address) is not { } ip)
            return $"'{address}' is not an IPv4 address; the agent probes only literal addresses";
        if (allowlist.Count > 0)
        {
            if (allowlist.Any(p => FirstHop(p) is { } hop && hop.Equals(ip))) return null;
            return $"{ip} is not the first hop of a path in LOGIXD_COMM_ALLOW; the agent probes only the " +
                   "controllers it may reach";
        }
        if (LinxAddresses(linxXml()).Contains(ip)) return null;
        return $"{ip} is not an address FactoryTalk Linx has saved; with no LOGIXD_COMM_ALLOW the agent " +
               "probes only those";
    }

    /// <summary>
    /// Sends one ListIdentity to <paramref name="ip"/> and returns the whole
    /// reply (header and body) as read, or null with why there was none.
    /// The port is a parameter for the tests only; the endpoint passes Port.
    /// </summary>
    public static async Task<(byte[]? Reply, string? Why)> ProbeAsync(IPAddress ip, int port, CancellationToken ct)
    {
        // One budget for the whole probe, waiting for a slot included: a
        // queue of requests behind MaxConcurrent slow devices cannot grow
        // without bound, each gives up after Timeout however it was spent.
        using var cts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        cts.CancelAfter(Timeout);
        try
        {
            await InFlight.WaitAsync(cts.Token);
        }
        catch (OperationCanceledException) when (!ct.IsCancellationRequested)
        {
            return (null, $"not asked: the agent had {MaxConcurrent} probes in flight for {Timeout.TotalSeconds:0} s");
        }
        try
        {
            using var tcp = new TcpClient(AddressFamily.InterNetwork);
            try
            {
                await tcp.ConnectAsync(ip, port, cts.Token);
                var stream = tcp.GetStream();
                // Encapsulation header: command 0x0063, length 0, session 0,
                // status 0, sender context 0, options 0.
                var req = new byte[24];
                BinaryPrimitives.WriteUInt16LittleEndian(req, 0x0063);
                await stream.WriteAsync(req, cts.Token);

                var head = new byte[24];
                await stream.ReadExactlyAsync(head, cts.Token);
                int len = BinaryPrimitives.ReadUInt16LittleEndian(head.AsSpan(2));
                var body = new byte[Math.Min(len, MaxBody)];
                await stream.ReadExactlyAsync(body, cts.Token);
                return ([.. head, .. body], null);
            }
            catch (OperationCanceledException) when (!ct.IsCancellationRequested)
            {
                return (null, $"no answer within {Timeout.TotalSeconds:0} s");
            }
            catch (SocketException ex)
            {
                return (null, ex.SocketErrorCode == SocketError.ConnectionRefused
                    ? "connection refused: nothing listens on EtherNet/IP there"
                    : ex.Message);
            }
            catch (IOException ex)
            {
                // EndOfStreamException included: the device hung up mid-reply.
                return (null, "the reply ended early: " + ex.Message);
            }
        }
        finally { InFlight.Release(); }
    }

    /// <summary>
    /// A literal IPv4 address in canonical dotted-quad form, or null.
    /// IPAddress.TryParse also takes "10" (0.0.0.10), hex and octal octets
    /// ("0x0A.0.0.1", "0300.0.0.1": 192.0.0.1) and an IPv4-mapped IPv6
    /// address; nautilus reads "192.168.001.010" as .1.10 where TryParse
    /// reads octal .1.8. Only the spelling both sides read the same is
    /// accepted: the one the address prints as.
    /// </summary>
    public static IPAddress? Address(string? s)
    {
        var t = (s ?? "").Trim();
        return IPAddress.TryParse(t, out var ip) && ip.AddressFamily == AddressFamily.InterNetwork
            && ip.ToString() == t
            ? ip
            : null;
    }
}
