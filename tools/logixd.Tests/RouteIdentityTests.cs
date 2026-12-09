using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Logixd;
using Xunit;

// The routed identity read (Identity.cs, #1762): what path it may take, the
// exact bytes it sends, and what it returns. Addresses are documentation
// ranges; no real device is reached.
[Collection(IdentityProbes.Name)]
public class RouteIdentityTests
{
    const string Linx = """
        <RSLinx><Topology><device name="PC"><port name="Ethernet 2"><bus name="AB_ETH-1">
          <port address="192.0.2.10"><device name="Bridge" type="cip=1:12:166:3.1"/></port>
        </bus></port></device></Topology></RSLinx>
        """;

    static IEnumerable<string> Files() => new[] { Linx };

    static string Hex(byte[]? b) => b is null ? "null" : Convert.ToHexString(b);

    [Theory]
    // The controller in its own chassis's slot 0 (Echo's EmulateEthernet path).
    [InlineData(@"EmulateEthernet\192.0.2.21\Backplane\0", "0100")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\2", "0102")]
    [InlineData(@"AB_ETH-1\192.0.2.10\backplane\2\", "0102")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\255", "01FF")]
    // Through a bridge in slot 1, out its network port (2) to another chassis.
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.30\Backplane\0",
        "0101" + "120A" + "3139322E302E322E3330" + "0100")]
    // An odd-length address is padded to a whole word.
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.3", "0101" + "1209" + "3139322E302E322E33" + "00")]
    // No route, or one the agent does not read correctly: never guessed at.
    [InlineData(@"EmulateEthernet\192.0.2.21", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\02", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\+2", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\256", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\-1", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\B\192.0.2.30", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\2\1", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\plc.example", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.030", "null")]
    [InlineData(@"AB_ETH-1\plc.example\Backplane\0", "null")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.30\Backplane\0\A\192.0.2.40\Backplane\0", "null")] // 5 hops
    [InlineData("", "null")]
    public void TheRouteIsThePortSegmentsAfterTheFirstHop(string path, string want) =>
        Assert.Equal(want, Hex(IdentityProbe.Route(path)));

    // The whole request for Echo's routed path, byte for byte: SendRRData's
    // CPF (null address, unconnected data), then Unconnected Send to the
    // Connection Manager carrying Get_Attributes_All on Identity 1.
    [Fact]
    public void TheRequestIsPinned()
    {
        var req = IdentityProbe.RouteRequest(IdentityProbe.Route(@"EmulateEthernet\192.0.2.21\Backplane\0")!);
        Assert.Equal(
            "00000000" + "0000" + "0200" + "00000000" + "B2001400" +
            "52022006" + "2401" + "0708" + "0600" + "010220012401" + "0100" + "0100",
            Hex(req));
    }

    // Whatever the path, the only services in the request are Unconnected
    // Send and Get_Attributes_All on Identity: the caller picks the route,
    // never what is asked (naut-lead, #1762). The route is the request's
    // tail, so nothing in it lands where a service, class or instance goes.
    [Theory]
    [InlineData(@"EmulateEthernet\192.0.2.21\Backplane\0")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\82")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.3\Backplane\14")]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.30\Backplane\0\A\192.0.2.40")]
    public void NoCallerChosenServiceGoesIn(string path)
    {
        var route = IdentityProbe.Route(path)!;
        var req = IdentityProbe.RouteRequest(route);
        var mr = req.AsSpan(16).ToArray();
        Assert.Equal((ushort)mr.Length, BinaryPrimitives.ReadUInt16LittleEndian(req.AsSpan(14)));
        Assert.Equal("520220062401", Hex(mr[..6]));          // Unconnected Send -> Connection Manager 1
        Assert.Equal("0600" + "010220012401", Hex(mr[8..16])); // embedded: Get_Attributes_All, Identity 1
        Assert.Equal(route.Length / 2, mr[16]);
        Assert.Equal(0, mr[17]);
        Assert.Equal(Hex(route), Hex(mr[18..]));
    }

    [Theory]
    // With an allowlist: the whole routed path, not only its first hop.
    [InlineData(@"EmulateEthernet\192.0.2.21\Backplane\0", @"EmulateEthernet\192.0.2.21\Backplane\0", true)]
    [InlineData(@"emulateethernet\192.0.2.21\backplane\0\", @"EmulateEthernet\192.0.2.21\Backplane\0", true)]
    [InlineData(@"EmulateEthernet\192.0.2.21", @"EmulateEthernet\192.0.2.21\Backplane\0", false)]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\1", @"AB_ETH-1\192.0.2.10\Backplane\2", false)]
    // Allowlisted but not a route the agent reads: refused all the same.
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\02", @"AB_ETH-1\192.0.2.10\Backplane\02", false)]
    [InlineData(@"AB_ETH-1\192.0.2.10", @"AB_ETH-1\192.0.2.10", false)]
    // With no list: a first hop FT Linx saved.
    [InlineData("", @"AB_ETH-1\192.0.2.10\Backplane\2", true)]
    [InlineData("", @"AB_ETH-1\192.0.2.11\Backplane\2", false)]
    [InlineData("", @"AB_ETH-1\plc.example\Backplane\2", false)]
    // ... and every A\<address> hop too: none is the caller's free choice.
    [InlineData("", @"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.10\Backplane\0", true)]
    [InlineData("", @"AB_ETH-1\192.0.2.10\Backplane\1\A\192.0.2.99\Backplane\0", false)]
    [InlineData("", @"AB_ETH-1\192.0.2.10\Backplane\1\a\192.0.2.99", false)]
    public void OnlyAPathTheAgentMayReachIsAsked(string allow, string path, bool allowed)
    {
        var why = IdentityProbe.RouteRefusal(path, CommGuard.Parse(allow), Files);
        Assert.True((why is null) == allowed, why ?? "allowed");
    }

    // --- the exchange, against a loopback device ---------------------------

    // A first hop that registers a session (or refuses: regStatus) and
    // answers the one SendRRData with `reply`. It records what it was sent.
    sealed class Hop
    {
        public byte[]? Register, Send, Unregister;
    }

    static async Task<(int Port, Hop Seen)> Device(uint regStatus, byte[]? reply)
    {
        var l = new TcpListener(IPAddress.Loopback, 0);
        l.Start();
        var port = ((IPEndPoint)l.LocalEndpoint).Port;
        var seen = new Hop();
        _ = Task.Run(async () =>
        {
            using var c = await l.AcceptTcpClientAsync();
            var s = c.GetStream();
            seen.Register = await Read(s);
            var r = new byte[28];
            BinaryPrimitives.WriteUInt16LittleEndian(r, 0x65);
            BinaryPrimitives.WriteUInt16LittleEndian(r.AsSpan(2), 4);
            BinaryPrimitives.WriteUInt32LittleEndian(r.AsSpan(4), regStatus == 0 ? 0x11223344u : 0);
            BinaryPrimitives.WriteUInt32LittleEndian(r.AsSpan(8), regStatus);
            r[24] = 1;
            await s.WriteAsync(r);
            if (regStatus != 0) { await Task.Delay(500); l.Stop(); return; }
            seen.Send = await Read(s);
            if (reply is null) { await Task.Delay(TimeSpan.FromSeconds(5)); l.Stop(); return; }
            await s.WriteAsync(reply);
            seen.Unregister = await Read(s);
            await Task.Delay(200);
            l.Stop();
        });
        return (port, seen);
    }

    static async Task<byte[]> Read(NetworkStream s)
    {
        var head = new byte[24];
        await s.ReadExactlyAsync(head);
        var body = new byte[BinaryPrimitives.ReadUInt16LittleEndian(head.AsSpan(2))];
        await s.ReadExactlyAsync(body);
        return [.. head, .. body];
    }

    static byte[] RRReply(int bodyLen)
    {
        var b = new byte[24 + bodyLen];
        BinaryPrimitives.WriteUInt16LittleEndian(b, 0x6F);
        BinaryPrimitives.WriteUInt16LittleEndian(b.AsSpan(2), (ushort)bodyLen);
        for (var i = 24; i < b.Length; i++) b[i] = (byte)i;
        return b;
    }

    [Fact]
    public async Task OneRegisteredRequestAndItsReplyComeBackWhole()
    {
        var route = IdentityProbe.Route(@"EmulateEthernet\192.0.2.21\Backplane\0")!;
        var (port, seen) = await Device(0, RRReply(40));
        var (got, why) = await IdentityProbe.RouteAsync(IPAddress.Loopback, port, route, CancellationToken.None);
        Assert.Null(why);
        Assert.Equal(Hex(RRReply(40)), Hex(got));
        // RegisterSession: command 0x65, 4 bytes, protocol version 1.
        Assert.Equal("6500" + "0400" + "00000000" + "00000000" + "0000000000000000" + "00000000" + "01000000", Hex(seen.Register));
        // SendRRData on the session the hop gave, carrying exactly RouteRequest.
        var req = IdentityProbe.RouteRequest(route);
        Assert.Equal("6F00" + Hex([(byte)req.Length, 0]) + "44332211" + "00000000" + "0000000000000000" + "00000000" + Hex(req), Hex(seen.Send));
        // Then the session is let go.
        for (var i = 0; i < 50 && seen.Unregister is null; i++) await Task.Delay(20);
        Assert.Equal("6600" + "0000" + "44332211" + "00000000" + "0000000000000000" + "00000000", Hex(seen.Unregister));
    }

    // A hop that cannot route answers 0xD2 after its own timeout: that
    // timeout must end inside the agent's budget, or a failed route reads
    // as silence instead of its CIP status.
    [Fact]
    public void TheRouteGivesUpInsideTheAgentsBudget()
    {
        var mr = IdentityProbe.RouteRequest([1, 0]).AsSpan(16);
        var tick = TimeSpan.FromMilliseconds(1 << (mr[6] & 0x0F));
        Assert.True(tick * mr[7] < IdentityProbe.Timeout * 0.75, $"{tick * mr[7]} is not well inside {IdentityProbe.Timeout}");
    }

    [Fact]
    public async Task ARefusedSessionIsNoAnswerAndNothingIsSent()
    {
        var (port, seen) = await Device(0x64, RRReply(40));
        var (got, why) = await IdentityProbe.RouteAsync(IPAddress.Loopback, port, [1, 0], CancellationToken.None);
        Assert.Null(got);
        Assert.Contains("RegisterSession", why);
        Assert.Null(seen.Send);
    }

    [Fact]
    public async Task SilenceIsNoAnswerWithinTheTimeout()
    {
        var (port, _) = await Device(0, null);
        var t = System.Diagnostics.Stopwatch.StartNew();
        var (got, why) = await IdentityProbe.RouteAsync(IPAddress.Loopback, port, [1, 0], CancellationToken.None);
        Assert.Null(got);
        Assert.Contains("no answer", why);
        Assert.InRange(t.Elapsed, IdentityProbe.Timeout - TimeSpan.FromMilliseconds(200), IdentityProbe.Timeout + TimeSpan.FromSeconds(2));
    }
}
