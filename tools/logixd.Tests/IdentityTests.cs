using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Logixd;
using Xunit;

// The ListIdentity probe (Identity.cs): what it may target, and what it
// returns for an answer, silence, a refusal and a reply that is not one.
// Addresses are documentation ranges; no real device is reached.
[Collection(IdentityProbes.Name)]
public class IdentityTests
{
    const string Linx = """
        <?xml version="1.0" encoding="utf-16"?>
        <RSLinx>
          <Topology>
            <device name="PC">
              <port name="Ethernet 2">
                <bus name="AB_ETH-1">
                  <port address="192.0.2.10">
                    <device name="Bridge" type="cip=1:12:166:3.1" serialNumber="7">
                      <port name="Backplane" address="0">
                        <bus name="Backplane">
                          <port address="2"><device name="PlantCtl" type="cip=1:14:166:33.11"/></port>
                        </bus>
                      </port>
                    </device>
                  </port>
                </bus>
              </port>
            </device>
          </Topology>
        </RSLinx>
        """;

    static IEnumerable<string> Files() => new[] { Linx, "<not xml" };

    [Theory]
    [InlineData(@"AB_ETH-1\192.0.2.10\Backplane\0", "192.0.2.10")]
    [InlineData(@"EmulateEthernet\192.0.2.21", "192.0.2.21")]
    [InlineData(@"EmulateEthernet\192.0.2.21\", "192.0.2.21")]
    [InlineData(@"USB\16", null)]
    [InlineData(@"AB_ETH-1\plc.example", null)]
    [InlineData(@"AB_ETH-1\10", null)]
    [InlineData(@"AB_ETH-1\192.0.2.010\Backplane\0", null)] // TryParse reads octal .8; nautilus would read .10
    [InlineData("", null)]
    public void TheFirstHopIsTheAddressAfterTheDriver(string path, string? want) =>
        Assert.Equal(want, IdentityProbe.FirstHop(path)?.ToString());

    [Fact]
    public void FTLinxAddressesAreThePortsOnABus()
    {
        // The slot ("2") and the backplane port ("0") are not network
        // addresses and must not count; an unreadable file is skipped.
        var got = IdentityProbe.LinxAddresses(Files()).Select(a => a.ToString()).ToList();
        Assert.Equal(new[] { "192.0.2.10" }, got);
    }

    // The committed FT Linx fixture (UTF-16 with a BOM, as FT Linx writes
    // it), read the way the agent reads it. With no allowlist this is the
    // only thing that lets a probe through, so a real file that failed to
    // parse would refuse every probe silently.
    [Fact]
    public void ARealFTLinxFileYieldsItsAddress()
    {
        var file = Path.GetFullPath(Path.Combine(Path.GetDirectoryName(Here())!, "..", "..", "logix", "logixd", "testdata", "RSLinxNG.xml"));
        var got = IdentityProbe.LinxAddresses(new[] { File.ReadAllText(file) }).Select(a => a.ToString()).ToList();
        Assert.Equal(new[] { "10.0.0.5" }, got);
        Assert.Null(IdentityProbe.Refusal("10.0.0.5", CommGuard.Parse(""), () => new[] { File.ReadAllText(file) }));
    }

    static string Here([System.Runtime.CompilerServices.CallerFilePath] string here = "") => here;

    [Theory]
    // With an allowlist: only the first hop of an allowlisted path.
    [InlineData(@"EmulateEthernet\192.0.2.21", "192.0.2.21", true)]
    [InlineData(@"EmulateEthernet\192.0.2.21", "192.0.2.10", false)] // FT Linx has it, the list does not
    [InlineData(@"EmulateEthernet\192.0.2.21", "192.0.2.22", false)]
    [InlineData(@"AB_ETH-1\192.0.2.30\Backplane\1", "192.0.2.30", true)]
    // A hop spelled with leading zeros names no address: not .8 (octal),
    // not .10 (decimal).
    [InlineData(@"AB_ETH-1\192.0.2.010", "192.0.2.8", false)]
    [InlineData(@"AB_ETH-1\192.0.2.010", "192.0.2.10", false)]
    // With no allowlist: only what FT Linx saved.
    [InlineData("", "192.0.2.10", true)]
    [InlineData("", "192.0.2.11", false)]
    public void OnlyAKnownAddressIsProbed(string allow, string address, bool allowed)
    {
        var list = CommGuard.Parse(allow);
        var why = IdentityProbe.Refusal(address, list, Files);
        Assert.True((why is null) == allowed, why ?? "allowed");
    }

    [Theory]
    [InlineData("plc.example")]
    [InlineData("192.0.2.10:44818")]
    [InlineData("10")]
    [InlineData("::1")]
    [InlineData("")]
    [InlineData(null)]
    [InlineData("0x0A.0.0.1")]
    [InlineData("0300.0.0.1")]
    [InlineData("192.0.2.010")]
    [InlineData("::ffff:192.0.2.10")]
    [InlineData("192.0.2.10.")]
    public void ANameOrAnythingButALiteralAddressIsRefused(string? address)
    {
        // Even a name FT Linx might resolve to an allowed address: resolving
        // it would be a scan by another route.
        var why = IdentityProbe.Refusal(address, CommGuard.Parse(@"AB_ETH-1\192.0.2.10"), Files);
        Assert.NotNull(why);
    }

    // Only the canonical dotted quad is an address: the spelling both the
    // agent and nautilus read the same way.
    [Theory]
    [InlineData("192.0.2.10", true)]
    [InlineData(" 192.0.2.10 ", true)]
    [InlineData("10", false)]
    [InlineData("0x0A.0.0.1", false)]
    [InlineData("0300.0.0.1", false)]
    [InlineData("192.0.2.010", false)]
    [InlineData("192.0.2.10.", false)]
    [InlineData("::ffff:192.0.2.10", false)] // prints as itself, so only the family check refuses it
    [InlineData("::1", false)]
    public void AnAddressIsACanonicalDottedQuad(string s, bool ok) =>
        Assert.Equal(ok, IdentityProbe.Address(s) is not null);

    [Fact]
    public void WithAnAllowlistTheFTLinxFilesAreNotRead()
    {
        var read = false;
        IdentityProbe.Refusal("192.0.2.21", CommGuard.Parse(@"E\192.0.2.21"), () => { read = true; return Files(); });
        Assert.False(read);
    }

    // --- the probe, against a loopback listener ---------------------------

    // A device that answers each ListIdentity with `reply(request)`.
    static async Task<(int Port, Task Served)> Device(Func<byte[], byte[]?> reply)
    {
        var l = new TcpListener(IPAddress.Loopback, 0);
        l.Start();
        var port = ((IPEndPoint)l.LocalEndpoint).Port;
        var served = Task.Run(async () =>
        {
            using var c = await l.AcceptTcpClientAsync();
            var s = c.GetStream();
            var req = new byte[24];
            await s.ReadExactlyAsync(req);
            var r = reply(req);
            if (r is null) { await Task.Delay(TimeSpan.FromSeconds(5)); return; }
            await s.WriteAsync(r);
            c.Client.Shutdown(SocketShutdown.Send);
            await Task.Delay(200);
            l.Stop();
        });
        return (port, served);
    }

    static byte[] Reply(int bodyLen, int declared = -1)
    {
        var b = new byte[24 + bodyLen];
        BinaryPrimitives.WriteUInt16LittleEndian(b, 0x0063);
        BinaryPrimitives.WriteUInt16LittleEndian(b.AsSpan(2), (ushort)(declared < 0 ? bodyLen : declared));
        for (var i = 24; i < b.Length; i++) b[i] = (byte)i;
        return b;
    }

    [Fact]
    public async Task AnAnswerComesBackWhole()
    {
        byte[]? sent = null;
        var (port, _) = await Device(req => { sent = req; return Reply(40); });
        var (got, why) = await IdentityProbe.ProbeAsync(IPAddress.Loopback, port, CancellationToken.None);
        Assert.Null(why);
        Assert.Equal(Reply(40), got);
        // The request is a bare ListIdentity: command 0x63, no session, no body.
        var want = new byte[24];
        want[0] = 0x63;
        Assert.Equal(want, sent);
    }

    [Fact]
    public async Task AnOversizedReplyIsCutAtTheCap()
    {
        var (port, _) = await Device(_ => Reply(IdentityProbe.MaxBody + 100));
        var (got, why) = await IdentityProbe.ProbeAsync(IPAddress.Loopback, port, CancellationToken.None);
        Assert.Null(why);
        Assert.Equal(24 + IdentityProbe.MaxBody, got!.Length);
    }

    [Fact]
    public async Task AReplyShorterThanItsHeaderSaysIsNoAnswer()
    {
        var (port, _) = await Device(_ => Reply(10, declared: 40));
        var (got, why) = await IdentityProbe.ProbeAsync(IPAddress.Loopback, port, CancellationToken.None);
        Assert.Null(got);
        Assert.Contains("ended early", why);
    }

    [Fact]
    public async Task SilenceIsNoAnswerWithinTheTimeout()
    {
        var (port, _) = await Device(_ => null);
        var t = System.Diagnostics.Stopwatch.StartNew();
        var (got, why) = await IdentityProbe.ProbeAsync(IPAddress.Loopback, port, CancellationToken.None);
        Assert.Null(got);
        Assert.Contains("no answer", why);
        Assert.InRange(t.Elapsed, IdentityProbe.Timeout - TimeSpan.FromMilliseconds(200), IdentityProbe.Timeout + TimeSpan.FromSeconds(2));
    }

    [Fact]
    public async Task NothingListeningIsNoAnswer()
    {
        var l = new TcpListener(IPAddress.Loopback, 0);
        l.Start();
        var port = ((IPEndPoint)l.LocalEndpoint).Port;
        l.Stop();
        var (got, why) = await IdentityProbe.ProbeAsync(IPAddress.Loopback, port, CancellationToken.None);
        Assert.Null(got);
        Assert.Contains("refused", why);
    }

    // MaxConcurrent probes at most, and a probe waiting for a slot spends
    // its own budget doing so: the one queued behind MaxConcurrent silent
    // devices gives up at about Timeout, not at twice Timeout.
    //
    // Both checks hold on a slow, shared runner (#1569): the device counts
    // connections OPEN at once (each is let go when its probe hangs up), so
    // a queued probe that takes a freed slot just before its own budget
    // ends is not a fifth; and the budget check only needs to tell ~1x
    // Timeout from ~2x, so it allows half a Timeout of slack below 2x.
    [Fact]
    public async Task ProbesAreCappedAndAQueuedOneKeepsItsBudget()
    {
        var l = new TcpListener(IPAddress.Loopback, 0);
        l.Start();
        var port = ((IPEndPoint)l.LocalEndpoint).Port;
        int open = 0, most = 0;
        var gate = new object();
        using var stop = new CancellationTokenSource();
        var held = new List<TcpClient>();
        var accept = Task.Run(async () =>
        {
            try
            {
                while (true)
                {
                    var c = await l.AcceptTcpClientAsync(stop.Token);
                    lock (gate) { held.Add(c); most = Math.Max(most, ++open); }
                    // Silent: read what the probe sends and never answer;
                    // the connection is over when the probe hangs up.
                    _ = Task.Run(async () =>
                    {
                        var buf = new byte[64];
                        try
                        {
                            var s = c.GetStream();
                            while (await s.ReadAsync(buf, stop.Token) > 0) { }
                        }
                        catch (Exception) { }
                        lock (gate) open--;
                    });
                }
            }
            catch (OperationCanceledException) { }
        });

        var t = System.Diagnostics.Stopwatch.StartNew();
        var probes = Enumerable.Range(0, IdentityProbe.MaxConcurrent + 1)
            .Select(_ => IdentityProbe.ProbeAsync(IPAddress.Loopback, port, CancellationToken.None)).ToArray();
        var results = await Task.WhenAll(probes);
        var took = t.Elapsed;
        stop.Cancel();
        l.Stop();
        lock (gate) foreach (var c in held) c.Dispose();

        Assert.All(results, r => Assert.Null(r.Reply));
        Assert.InRange(most, 1, IdentityProbe.MaxConcurrent);
        Assert.InRange(took, TimeSpan.Zero, IdentityProbe.Timeout * 2 - IdentityProbe.Timeout / 4);
    }
}
