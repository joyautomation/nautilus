// The ListIdentity probe behind POST /v1/list-identity: is the device that
// FactoryTalk Linx saved at an address still the one that answers there?
// And its routed sibling behind POST /v1/route-identity (#1762): which
// controller answers at the END of a comm path that goes through a bridge?
// WhoAsync asks both for logixd itself, right before a download.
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
    public static Task<(byte[]? Reply, string? Why)> ProbeAsync(IPAddress ip, int port, CancellationToken ct) =>
        ExchangeAsync(ip, port, async (stream, token) =>
        {
            // Encapsulation header: command 0x0063, length 0, session 0,
            // status 0, sender context 0, options 0.
            await stream.WriteAsync(Header(0x0063, 0, 0), token);
            return await ReadReplyAsync(stream, token);
        }, ct);

    // ------------------------------------------------------ route-identity
    //
    // ListIdentity answers for the first hop only. Behind a bridge
    // (`AB_ETH-1\10.0.0.5\Backplane\2`) the controller is reached by
    // routing ONE fixed request through the first hop: an Unconnected Send
    // (0x52, to the Connection Manager) carrying Get_Attributes_All (0x01)
    // on the Identity object, instance 1 (#1762). Identity is the only thing
    // a caller can have read: the service bytes are constants here,
    // and the request names only a comm path, whose hops become port
    // segments (Route). The path must be one the agent may reach (RouteRefusal).

    /// <summary>The most hops (port, link) a routed path may have after its first hop.</summary>
    public const int MaxHops = 4;

    /// <summary>
    /// The route path of <paramref name="path"/> after its first hop, as CIP
    /// port segments, or null when it has none or one the agent does not
    /// encode. Two hops are known: `Backplane\N` (port 1, slot N, 0..255)
    /// and `A\&lt;address&gt;` (port 2, an EtherNet/IP module's network,
    /// a literal IPv4 address). Anything else gives null: a path the agent
    /// cannot read correctly is never guessed at.
    /// </summary>
    public static byte[]? Route(string? path)
    {
        var parts = CommGuard.Normalize(path).Split('\\', '/');
        if (parts.Length < 4 || parts.Length % 2 != 0 || FirstHop(path) is null) return null;
        if ((parts.Length - 2) / 2 > MaxHops) return null;
        var route = new List<byte>();
        for (var i = 2; i < parts.Length; i += 2)
        {
            var (port, link) = (parts[i], parts[i + 1]);
            if (string.Equals(port, "Backplane", StringComparison.OrdinalIgnoreCase))
            {
                // Only the spelling the slot prints as: "02" or "+2" is no slot.
                if (!byte.TryParse(link, System.Globalization.NumberStyles.None, null, out var slot)
                    || slot.ToString() != link) return null;
                route.Add(0x01);
                route.Add(slot);
            }
            else if (string.Equals(port, "A", StringComparison.OrdinalIgnoreCase))
            {
                if (Address(link) is not { } ip) return null;
                var a = System.Text.Encoding.ASCII.GetBytes(ip.ToString());
                route.Add(0x12); // port 2, extended link address
                route.Add((byte)a.Length);
                route.AddRange(a);
                if (a.Length % 2 != 0) route.Add(0);
            }
            else return null;
        }
        return [.. route];
    }

    /// <summary>
    /// Why the agent must not ask the controller at the end of
    /// <paramref name="path"/> for its identity, or null when it may. With a
    /// LOGIXD_COMM_ALLOW list the whole path must be in it (the controller,
    /// not only the bridge, is one the agent may reach); with no list, its
    /// first hop AND every `A\&lt;address&gt;` hop must be an address FT Linx
    /// saved, so no hop is the caller's free choice. The path must also be
    /// one Route encodes.
    /// </summary>
    public static string? RouteRefusal(string? path, IReadOnlyList<string> allowlist, Func<IEnumerable<string>> linxXml)
    {
        if (FirstHop(path) is not { } ip)
            return $"'{path}' does not start with a driver and a literal IPv4 address";
        if (allowlist.Count > 0)
        {
            if (!new CommGuard(allowlist).InList(path))
                return $"'{CommGuard.Normalize(path)}' is not in LOGIXD_COMM_ALLOW; the agent asks only the controllers it may reach";
        }
        else
        {
            var saved = LinxAddresses(linxXml());
            var parts = CommGuard.Normalize(path).Split('\\', '/');
            // The first hop, then each address after an A port.
            var hops = new List<string> { parts[1] };
            for (var i = 2; i + 1 < parts.Length; i += 2)
                if (string.Equals(parts[i], "A", StringComparison.OrdinalIgnoreCase)) hops.Add(parts[i + 1]);
            foreach (var hop in hops)
                if (Address(hop) is not { } a || !saved.Contains(a))
                    return $"{hop} is not an address FactoryTalk Linx has saved; with no LOGIXD_COMM_ALLOW the agent " +
                           "asks only through those";
        }
        if (Route(path) is null)
            return $"'{CommGuard.Normalize(path)}' is not a routed path the agent reads: after the first hop it takes " +
                   $"1 to {MaxHops} hops, each Backplane\\<slot> or A\\<IPv4 address>";
        return null;
    }

    /// <summary>
    /// The one request route-identity sends, inside SendRRData: Unconnected
    /// Send to the Connection Manager, embedding Get_Attributes_All on
    /// Identity instance 1, routed by <paramref name="route"/> (Route's output).
    /// </summary>
    public static byte[] RouteRequest(byte[] route) =>
        RoutedRead([0x01, 0x02, 0x20, 0x01, 0x24, 0x01], route); // Get_Attributes_All, class 1, instance 1

    /// <summary>
    /// The other request logixd itself sends before a download (WhoAsync),
    /// never route-identity's: Get_Attributes_All on class 0x64 instance 1,
    /// whose answer holds the name of the controller's project.
    /// </summary>
    public static byte[] ProjectNameRequest(byte[] route) =>
        RoutedRead([0x01, 0x02, 0x20, 0x64, 0x24, 0x01], route); // Get_Attributes_All, class 0x64, instance 1

    static byte[] RoutedRead(byte[] embedded, byte[] route)
    {
        var mr = new List<byte>
        {
            0x52, 0x02, 0x20, 0x06, 0x24, 0x01, // Unconnected Send, class 6 (Connection Manager), instance 1
            // priority/tick 128 ms x 8 ticks: a hop gives up on the route in
            // ~1 s, inside the agent's Timeout, so a bridge's "route failed"
            // (0xD2 and its status) arrives before the agent stops listening.
            0x07, 0x08,
            (byte)embedded.Length, 0x00,
        };
        mr.AddRange(embedded); // even length: no pad
        mr.Add((byte)(route.Length / 2));
        mr.Add(0x00);
        mr.AddRange(route);

        var body = new List<byte>
        {
            0, 0, 0, 0, // interface handle: CIP
            0, 0,       // timeout
            2, 0,       // two items
            0, 0, 0, 0, // null address item
            0xB2, 0x00, (byte)mr.Count, (byte)(mr.Count >> 8), // unconnected data item
        };
        body.AddRange(mr);
        return [.. body];
    }

    /// <summary>
    /// Asks the controller at the end of <paramref name="route"/>, through
    /// the first hop <paramref name="ip"/>, for its identity: RegisterSession,
    /// the one RouteRequest, UnRegisterSession. Returns the whole SendRRData
    /// reply as read, or null with why there was none. Within Timeout, under
    /// the same cap on probes in flight as ListIdentity.
    /// </summary>
    public static Task<(byte[]? Reply, string? Why)> RouteAsync(IPAddress ip, int port, byte[] route, CancellationToken ct) =>
        RoutedAsync(ip, port, RouteRequest(route), ct);

    static Task<(byte[]? Reply, string? Why)> RoutedAsync(IPAddress ip, int port, byte[] req, CancellationToken ct) =>
        ExchangeAsync(ip, port, async (stream, token) =>
        {
            var reg = new byte[4];
            reg[0] = 1; // protocol version 1, options 0
            byte[] register = [.. Header(0x0065, reg.Length, 0), .. reg];
            await stream.WriteAsync(register, token);
            var regReply = await ReadReplyAsync(stream, token);
            var session = BinaryPrimitives.ReadUInt32LittleEndian(regReply.AsSpan(4));
            var status = BinaryPrimitives.ReadUInt32LittleEndian(regReply.AsSpan(8));
            if (BinaryPrimitives.ReadUInt16LittleEndian(regReply) != 0x0065 || status != 0 || session == 0)
                throw new RefusedException($"RegisterSession was refused (encapsulation status {status:x})");

            byte[] send = [.. Header(0x006F, req.Length, session), .. req];
            await stream.WriteAsync(send, token);
            var reply = await ReadReplyAsync(stream, token);
            // Polite, not needed: closing the connection ends the session too.
            // The reply is in hand, so a failure here (the budget running
            // out included) never turns it into "no answer".
            try { await stream.WriteAsync(Header(0x0066, 0, session), token); }
            catch (Exception ex) when (ex is IOException or OperationCanceledException) { }
            return reply;
        }, ct);

    /// <summary>
    /// Who answers at the end of <paramref name="path"/> now, for the check
    /// right before a download (PlanCheck.cs): the Identity and the project's
    /// name by the two fixed reads above, for a path RouteRefusal lets
    /// through. A path that ends at the first hop (`driver\&lt;address&gt;`, a
    /// CompactLogix 5380) is asked with ListIdentity, under its own rule, and
    /// its project's name is not read. A path neither rule allows, or no
    /// answer, is said and never thrown.
    /// </summary>
    public static async Task<Live> WhoAsync(string? path, IReadOnlyList<string> allowlist, Func<IEnumerable<string>> linxXml, int port, CancellationToken ct)
    {
        if (FirstHop(path) is not { } ip)
        {
            const string unread = "logixd can't read it over this comm path (no IPv4 address after the driver)";
            return new(null, unread, null, unread);
        }
        if (CommGuard.Normalize(path).Split('\\', '/').Length == 2)
        {
            const string direct = "logixd reads it over a routed comm path only";
            if (Refusal(ip.ToString(), allowlist, linxXml) is { } no) return new(null, no, null, direct);
            var (listed, none) = await ProbeAsync(ip, port, ct);
            var (lw, lwhy) = listed is null ? (null, none) : PlanCheck.ListedIdentity(listed);
            return new(lw, lwhy, null, direct);
        }
        if (RouteRefusal(path, allowlist, linxXml) is { } why) return new(null, why, null, why);
        var route = Route(path)!;
        var (id, noId) = await RouteAsync(ip, port, route, ct);
        var (who, noWho) = id is null ? (null, noId) : PlanCheck.RoutedIdentity(id);
        var (named, noName) = await RoutedAsync(ip, port, ProjectNameRequest(route), ct);
        var (name, noController) = named is null ? (null, noName) : PlanCheck.RoutedProjectName(named);
        return new(who, noWho, name, noController);
    }

    /// <summary>An encapsulation header: command, body length, session; status, context and options 0.</summary>
    static byte[] Header(ushort command, int length, uint session)
    {
        var h = new byte[24];
        BinaryPrimitives.WriteUInt16LittleEndian(h, command);
        BinaryPrimitives.WriteUInt16LittleEndian(h.AsSpan(2), (ushort)length);
        BinaryPrimitives.WriteUInt32LittleEndian(h.AsSpan(4), session);
        return h;
    }

    /// <summary>One encapsulation reply: its header and at most MaxBody bytes of its body.</summary>
    static async Task<byte[]> ReadReplyAsync(Stream stream, CancellationToken ct)
    {
        var head = new byte[24];
        await stream.ReadExactlyAsync(head, ct);
        int len = BinaryPrimitives.ReadUInt16LittleEndian(head.AsSpan(2));
        var body = new byte[Math.Min(len, MaxBody)];
        await stream.ReadExactlyAsync(body, ct);
        return [.. head, .. body];
    }

    sealed class RefusedException(string why) : Exception(why);

    /// <summary>
    /// One TCP conversation with <paramref name="ip"/>: a slot among
    /// MaxConcurrent, then connect and <paramref name="talk"/>, all within
    /// Timeout. Its reply, or null with why there was none.
    /// </summary>
    static async Task<(byte[]? Reply, string? Why)> ExchangeAsync(
        IPAddress ip, int port, Func<Stream, CancellationToken, Task<byte[]>> talk, CancellationToken ct)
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
                return (await talk(tcp.GetStream(), cts.Token), null);
            }
            catch (OperationCanceledException) when (!ct.IsCancellationRequested)
            {
                return (null, $"no answer within {Timeout.TotalSeconds:0} s");
            }
            catch (RefusedException ex)
            {
                return (null, ex.Message);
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
