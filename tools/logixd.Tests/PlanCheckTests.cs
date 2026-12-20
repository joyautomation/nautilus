using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using System.Text;
using System.Text.Json;
using Logixd;
using Xunit;

// The check right before a download (PlanCheck.cs): what refuses, what is
// only named as not checked, and how a controller's two answers are read.
// The replies have the shape an emulated 5580 (v38) gave; serials and
// addresses are invented.
[Collection(IdentityProbes.Name)]
public class PlanCheckTests
{
    const string Path = @"EmulateEthernet\192.0.2.21\Backplane\0";

    static readonly Who Echo = new(1, 14, 0x3060, 0x00C0FFEE, "Emulate 5580 Controller");
    static readonly Live Here = new(Echo, null, "Line1", null);
    static readonly Expect Plan = new("ab12", 0, Path, 0x00C0FFEE, 1, "Emulate 5580 Controller", "Line1", "run");

    static readonly string[] All =
        ["file", "changes to the open project", "comm path", "serial", "product", "project name", "run state"];

    [Fact]
    public void WhatAgreesIsCheckedAndNothingIsLeftOver()
    {
        var r = PlanCheck.Demand(Plan, "AB12", 0, Path.ToLowerInvariant() + "\\", Here);
        Assert.Equal(All, r.Checked);
        Assert.Empty(r.NotChecked);
    }

    public static TheoryData<string, string> Swaps() => new()
    {
        { "file", "the project open here is another file (sha256 cd34) than the plan's (ab12)" },
        { "changes", "the open project was changed 1 time(s) since it was opened, and the plan has 0" },
        { "path", @"the open project points at EmulateEthernet\192.0.2.99\Backplane\0, and the plan is for EmulateEthernet\192.0.2.21\Backplane\0" },
        { "serial", "serial 16#0000_0007 (vendor 1), and the plan was made on serial 16#00C0_FFEE (vendor 1)" },
        { "vendor", "serial 16#00C0_FFEE (vendor 2), and the plan was made on serial 16#00C0_FFEE (vendor 1)" },
        { "product", "is a 1756-L85E/B, and the plan was made on a Emulate 5580 Controller" },
        { "name", "holds project Line2, and the plan was made on Line1" },
        { "state", "the controller is stopped, and naut expects it running" },
    };

    // Each thing alone refuses, and says what it found and what was planned.
    [Theory]
    [MemberData(nameof(Swaps))]
    public void EachDifferenceAloneRefuses(string what, string says)
    {
        var live = what switch
        {
            "serial" => Here with { Who = Echo with { Serial = 7 } },
            "vendor" => Here with { Who = Echo with { Vendor = 2 } },
            "product" => Here with { Who = Echo with { Product = "1756-L85E/B" } },
            "name" => Here with { Controller = "Line2" },
            "state" => Here with { Who = Echo with { Status = 0x3070 } },
            _ => Here,
        };
        var ex = Assert.Throws<PlanMismatchException>(() => PlanCheck.Demand(Plan, what == "file" ? "cd34" : "ab12",
            what == "changes" ? 1 : 0, what == "path" ? @"EmulateEthernet\192.0.2.99\Backplane\0" : Path, live));
        Assert.Contains(says, ex.Message);
        Assert.DoesNotContain("; ", ex.Message);
        Assert.Equal([what switch { "changes" => All[1], "path" => All[2], "vendor" => "serial", "name" => "project name", "state" => "run state", _ => what }], ex.Differs);
    }

    // The same path spelled otherwise is the same path: the SDK gives back
    // what it was set to, and takes either slash.
    [Theory]
    [InlineData("EmulateEthernet/192.0.2.21/Backplane/0")]
    [InlineData(@"emulateethernet\192.0.2.21/BACKPLANE\0/")]
    public void TheOtherSlashIsTheSamePath(string spelled)
    {
        Assert.Contains("comm path", PlanCheck.Demand(Plan with { CommPath = spelled }, "ab12", 0, Path, Here).Checked);
        Assert.Contains("comm path", PlanCheck.Demand(Plan, "ab12", 0, spelled, Here).Checked);
    }

    // Whatever answers is compared. Only the run state needs a controller.
    [Fact]
    public void AnotherDeviceAtTheEndOfThePathRefuses()
    {
        var bridge = Here with { Who = new(1, 12, 0x3060, 7, "Bridge"), Controller = null, NoController = "CIP status 05" };
        var ex = Assert.Throws<PlanMismatchException>(() => PlanCheck.Demand(Plan, "ab12", 0, Path, bridge));
        Assert.Equal(["serial", "product"], ex.Differs);
        Assert.Contains($"the device at {Path}, a Bridge and no controller, is serial 16#0000_0007 (vendor 1), and the plan was made on serial 16#00C0_FFEE", ex.Message);
        var r = PlanCheck.Demand(new Expect(Serial: 7, State: "run"), null, 0, Path, bridge);
        Assert.Equal(["serial"], r.Checked);
        Assert.Contains("no controller, has none", r.NotChecked.Single(n => n.What == "run state").Why);
    }

    // Right after naut's stop the status word may still say Run. It is asked
    // again, and only "stopped" lets the download go.
    static readonly Expect Stopped = Plan with { State = "stopped" };
    static readonly Live Runs = Here, Stands = Here with { Who = Echo with { Status = 0x3070 } };

    static async Task<(PlanChecked? Got, PlanMismatchException? No, int Asked)> Wait(Expect e, int patience, params Live[] answers)
    {
        var asked = 0;
        Task<Live> Next() => Task.FromResult(answers[Math.Min(asked++, answers.Length - 1)]);
        try { return (await PlanCheck.DemandAsync(e, "ab12", 0, Path, Next, TimeSpan.FromMilliseconds(patience), TimeSpan.FromMilliseconds(1), default), null, asked); }
        catch (PlanMismatchException ex) { return (null, ex, asked); }
    }

    [Fact]
    public async Task AStatusThatLagsIsReadAgain()
    {
        var silent = new Live(null, "no answer", null, "no answer");
        var r = await Wait(Stopped, 10_000, Runs, Runs, silent, Here with { Who = Echo with { Status = 0x7060 } }, Stands);
        Assert.Equal((null, 5), (r.No, r.Asked));
        Assert.Equal(All, r.Got!.Checked);
        // One that is stopped, or never answered, is asked once.
        Assert.Equal(1, (await Wait(Stopped, 10_000, Stands)).Asked);
        Assert.Equal(1, (await Wait(Stopped, 10_000, silent)).Asked);
    }

    [Fact]
    public async Task OneThatGoesOnRunningIsRefused()
    {
        var silent = new Live(null, "no answer", null, "no answer");
        foreach (var then in new[] { Runs, silent, Here with { Who = Echo with { Status = 0x7060 } } })
        {
            var r = await Wait(Stopped, 30, Runs, then);
            Assert.Equal(["run state"], r.No!.Differs);
            Assert.Contains("the controller runs, and naut expects it stopped", r.No.Message);
            Assert.True(r.Asked > 1);
        }
    }

    [Fact]
    public async Task AnyOtherDifferenceIsRefusedAtOnce()
    {
        var other = Here with { Who = Echo with { Serial = 7 } };
        Assert.Equal((2, 1), ((await Wait(Stopped, 10_000, other)).No!.Differs.Count, (await Wait(Stopped, 10_000, other)).Asked));
        var r = await Wait(Stopped, 10_000, Runs, Stands with { Controller = "Line2" });
        Assert.Equal(("project name", 2), (r.No!.Differs.Single(), r.Asked));
        // Planned running and found stopped: no stop of naut's to wait for.
        r = await Wait(Plan, 10_000, Stands);
        Assert.Equal(("run state", 1), (r.No!.Differs.Single(), r.Asked));
    }

    // A deploy that stopped the controller itself says "stopped": that is no
    // difference, and a controller somebody started since is one.
    [Theory]
    [InlineData("stopped", 0x3070, true)]
    [InlineData("stopped", 0xB060, true)]
    [InlineData("stopped", 0x3060, false)]
    [InlineData("run", 0x3060, true)]
    [InlineData("run", 0xB060, false)]
    public void TheRunStateIsTheOneNautExpectsAtThatMoment(string state, int status, bool ok)
    {
        var live = Here with { Who = Echo with { Status = (ushort)status } };
        if (ok) Assert.Contains("run state", PlanCheck.Demand(Plan with { State = state }, "ab12", 0, Path, live).Checked);
        else Assert.Throws<PlanMismatchException>(() => PlanCheck.Demand(Plan with { State = state }, "ab12", 0, Path, live));
    }

    // Silence never refuses. It is named, with why.
    [Fact]
    public void WhatDoesNotAnswerIsNamedAndRefusesNothing()
    {
        var r = PlanCheck.Demand(Plan, "ab12", 0, Path, new(null, "no answer within 2 s", null, "CIP status 05"));
        Assert.Equal(All[..3], r.Checked);
        Assert.Equal(new NotChecked[]
        {
            new("serial", "no answer within 2 s"), new("product", "no answer within 2 s"),
            new("project name", "CIP status 05"), new("run state", "no answer within 2 s"),
        }, r.NotChecked);
        r = PlanCheck.Demand(Plan, "ab12", 0, Path, Here with { Who = Echo with { Status = 0x3050 } });
        Assert.Equal([new NotChecked("run state", "its status 3050 is not one logixd knows")], r.NotChecked);
    }

    // Nor does what the plan never had (an empty controller has no name).
    [Fact]
    public void WhatThePlanDoesNotHaveIsNamedAndRefusesNothing()
    {
        var r = PlanCheck.Demand(new Expect(), "ab12", 3, Path, Here);
        Assert.Empty(r.Checked);
        Assert.Equal(All, r.NotChecked.Select(n => n.What));
        Assert.All(r.NotChecked, n => Assert.Equal("the plan does not have it", n.Why));
    }

    // But a serial that answers and differs refuses whatever else is silent.
    [Fact]
    public void AnotherSerialRefusesEvenAlone() =>
        Assert.Throws<PlanMismatchException>(() => PlanCheck.Demand(new Expect(Serial: 7), null, 0, null, new(Echo, null, null, "silent")));

    [Theory]
    [InlineData(0x3060, "run")]
    [InlineData(0x3070, "stopped")]
    [InlineData(0xB060, "stopped")]
    [InlineData(0x7060, null)] // changing modes
    [InlineData(0xF060, null)]
    [InlineData(0x3050, null)] // faulted, by the manual: not measured
    [InlineData(0xB070, null)]
    [InlineData(0x0000, null)]
    public void TheStatusWordIsReadAsMeasured(int status, string? state) =>
        Assert.Equal(state, (Echo with { Status = (ushort)status }).State);

    // What naut sends, byte for byte: logix/logixd/expect_test.go holds the
    // same text. A field renamed on one side would silently be "not checked".
    const string Sent = """{"sha256":"ab12","changes":0,"commPath":"EmulateEthernet\\192.0.2.21\\Backplane\\0","serial":12648430,"vendor":1,"product":"Emulate 5580 Controller","controller":"Line1","state":"run"}""";

    [Fact]
    public void WhatNautSendsIsRead()
    {
        Assert.Equal(Plan, JsonSerializer.Deserialize<Expect>(Sent, JsonSerializerOptions.Web));
        Assert.Equal("""{"checked":["file"],"notChecked":[{"what":"serial","why":"no answer"}]}""",
            JsonSerializer.Serialize(new PlanChecked(["file"], [new("serial", "no answer")]), JsonSerializerOptions.Web));
    }

    // ------------------------------------------------------------ the file

    [Fact]
    public void AHeldFileCannotBeSwappedAndCanBeRead()
    {
        var f = System.IO.Path.GetTempFileName();
        File.WriteAllText(f, "abc");
        using (var held = PlanCheck.Hold(f))
        {
            Assert.Equal("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", PlanCheck.Hash(held));
            // FileShare.None: off Windows .NET refuses only an exclusive
            // open. That Windows refuses any writer, and a delete, was
            // measured on the lab machine.
            Assert.Throws<IOException>(() => File.Open(f, FileMode.Open, FileAccess.Write, FileShare.None).Dispose());
            using var other = File.Open(f, FileMode.Open, FileAccess.Read, FileShare.ReadWrite);
        }
        using (File.Open(f, FileMode.Open, FileAccess.Write, FileShare.None))
        {
            Assert.Contains("in use", Assert.Throws<InvalidOperationException>(() => PlanCheck.Hold(f)).Message);
            Assert.Null(PlanCheck.HashOf(f));
        }
        File.Delete(f);
        // Exactly FileNotFoundException: Fail answers that one not_found.
        Assert.Throws<FileNotFoundException>(() => PlanCheck.Hold(f));
        Assert.Throws<FileNotFoundException>(() => PlanCheck.Hold(System.IO.Path.Combine(f, "none", "x")));
        Assert.Null(PlanCheck.HashOf(f));
    }

    // --------------------------------------------------------- the answers

    static byte[] Le(params object[] parts)
    {
        var b = new List<byte>();
        foreach (var p in parts)
            b.AddRange(p switch
            {
                ushort u => BitConverter.GetBytes(u),
                uint u => BitConverter.GetBytes(u),
                string s => Convert.FromHexString(s),
                byte[] raw => raw,
                _ => throw new ArgumentException(p.ToString()),
            });
        return [.. b];
    }

    static byte[] Identity(ushort type = 14, string name = "Emulate 5580 Controller") =>
        Le((ushort)1, type, (ushort)288, "260B", (ushort)0x3060, 0x00C0FFEEu, new[] { (byte)name.Length }, Encoding.ASCII.GetBytes(name));

    static byte[] Encap(ushort command, byte[] body) => Le(command, (ushort)body.Length, new byte[20], body);

    static byte[] Routed(string cip, byte[] data)
    {
        var mr = Le(cip, data);
        return Encap(0x006F, Le(new byte[6], (ushort)2, "00000000", "B200", (ushort)mr.Length, mr));
    }

    static readonly byte[] Name = Le("0500", Encoding.ASCII.GetBytes("Line1"), new byte[11], "86160080");

    [Fact]
    public void TheRoutedRepliesAreRead()
    {
        Assert.Equal((Echo, null), PlanCheck.RoutedIdentity(Routed("81000000", Identity())));
        Assert.Equal(("Line1", null), PlanCheck.RoutedProjectName(Routed("81000000", Name)));
        // With extended status words before the data.
        Assert.Equal("Line1", PlanCheck.RoutedProjectName(Routed("8100000100AA", Name)).Name);
    }

    [Theory]
    [InlineData("D2000401", "1103", "CIP status 04")]
    [InlineData("81000500", "", "CIP status 05")]
    [InlineData("8E000000", "", "service 0e")]
    [InlineData("810000", "", "cut off")]
    [InlineData("81000009", "", "cut off")]
    [InlineData("81000000", "", null)]
    [InlineData("81000000", "0000", null)]                   // length 0
    [InlineData("81000000", "09004C696E6531", null)]         // longer than the reply
    [InlineData("81000000", "02000102", null)]               // no name's characters
    [InlineData("81000000", "0200314C", null)]               // a digit first
    [InlineData("81000000", "04004D6F74F6", null)]           // not ASCII
    [InlineData("81000000", "0300612062", null)]             // a space
    [InlineData("81000000", "08", null)]                     // one byte
    [InlineData("81000000", "0844656D6F4C696E650000", null)] // a length of one byte
    [InlineData("81000000", "29006161616161616161616161616161616161616161616161616161616161616161616161616161616161", null)] // 41 characters
    public void AnOddReplyIsNoAnswerAndNeverAName(string cip, string data, string? says)
    {
        var (name, why) = PlanCheck.RoutedProjectName(Routed(cip, Convert.FromHexString(data)));
        Assert.Null(name);
        Assert.Contains(says ?? "project name", why);
    }

    // Whatever arrives is an answer or a reason, never an exception.
    [Fact]
    public void NoReplyThrows()
    {
        foreach (var whole in new[] { Routed("81000000", Identity()), Routed("81000000", Name), Listed(Identity()) })
            for (var n = 0; n <= whole.Length; n++)
                foreach (var fixLength in new[] { false, true })
                {
                    var b = whole[..n];
                    if (fixLength && n >= 24) BinaryPrimitives.WriteUInt16LittleEndian(b.AsSpan(2), (ushort)(n - 24));
                    Assert.True(PlanCheck.RoutedIdentity(b) is ({ }, null) or (null, { }));
                    Assert.True(PlanCheck.RoutedProjectName(b) is ({ }, null) or (null, { }));
                    Assert.True(PlanCheck.ListedIdentity(b) is ({ }, null) or (null, { }));
                }
    }

    [Fact]
    public void ADeviceThatIsNoControllerSaysWhoItIs()
    {
        var who = PlanCheck.RoutedIdentity(Routed("81000000", Identity(12, "Bridge"))).Who!;
        Assert.Equal(("Bridge", 0x00C0FFEEu, false, null), (who.Product, who.Serial, who.IsController, who.State));
    }

    // An item too short for its own address: a reason, not an exception.
    [Theory]
    [InlineData(0)]
    [InlineData(10)]
    [InlineData(17)]
    [InlineData(18)]
    [InlineData(32)]
    public void AShortListedItemIsNoAnswer(int item)
    {
        var b = Listed(Identity());
        BinaryPrimitives.WriteUInt16LittleEndian(b.AsSpan(28), (ushort)item);
        var (who, why) = PlanCheck.ListedIdentity(b);
        Assert.Null(who);
        Assert.Contains(item < 18 ? "not an identity" : "cut off", why);
    }

    static byte[] Listed(byte[] identity)
    {
        var item = Le("0100", new byte[16], identity, "03");
        return Encap(0x0063, Le((ushort)1, "0C00", (ushort)item.Length, item));
    }

    [Fact]
    public void TheListedReplyIsRead() =>
        Assert.Equal((Echo, null), PlanCheck.ListedIdentity(Listed(Identity())));

    // ------------------------------------------------- asking a controller

    [Fact]
    public void TheProjectNameRequestIsPinned() =>
        Assert.Equal(
            "00000000" + "0000" + "0200" + "00000000" + "B2001400" +
            "52022006" + "2401" + "0708" + "0600" + "010220642401" + "0100" + "0100",
            Convert.ToHexString(IdentityProbe.ProjectNameRequest([1, 0])));

    // A device on loopback: answers each connection's one request by what it
    // asks. silent drops the project name's.
    static int Device(bool silent = false)
    {
        var l = new TcpListener(IPAddress.Loopback, 0);
        l.Start();
        _ = Task.Run(async () =>
        {
            while (true)
            {
                using var c = await l.AcceptTcpClientAsync();
                var s = c.GetStream();
                try
                {
                    while (true)
                    {
                        var head = new byte[24];
                        await s.ReadExactlyAsync(head);
                        var body = new byte[BitConverter.ToUInt16(head, 2)];
                        await s.ReadExactlyAsync(body);
                        var command = BitConverter.ToUInt16(head, 0);
                        if (command == 0x0063) await s.WriteAsync(Listed(Identity()));
                        if (command == 0x0065) { var r = Encap(0x0065, [1, 0, 0, 0]); r[4] = 9; await s.WriteAsync(r); }
                        if (command != 0x006F) continue;
                        var name = body[16 + 10 + 3] == 0x64;
                        if (name && silent) break;
                        await s.WriteAsync(name ? Routed("81000000", Name) : Routed("81000000", Identity()));
                    }
                }
                catch (IOException) { }
            }
        });
        return ((IPEndPoint)l.LocalEndpoint).Port;
    }

    static Task<Live> Ask(string path, int port, params string[] allow) =>
        IdentityProbe.WhoAsync(path, allow, () => [], port, CancellationToken.None);

    [Fact]
    public async Task ARoutedPathGivesWhoAndTheProject()
    {
        const string p = @"AB_ETH-1\127.0.0.1\Backplane\0";
        Assert.Equal(new Live(Echo, null, "Line1", null), await Ask(p, Device(), p));
        // One that does not give its project's name still says who it is.
        var r = await Ask(p, Device(silent: true), p);
        Assert.Equal((Echo, null), (r.Who, r.Controller));
        Assert.NotNull(r.NoController);
    }

    [Fact]
    public async Task ADirectPathGivesWhoOnly()
    {
        const string p = @"AB_ETH-1\127.0.0.1";
        var r = await Ask(p, Device(), p);
        Assert.Equal((Echo, null), (r.Who, r.Controller));
        Assert.Contains("routed comm path only", r.NoController);
    }

    // A path the rules do not allow is not asked, and is a reason, not a throw.
    [Theory]
    [InlineData(@"AB_ETH-1\127.0.0.1\Backplane\0")]
    [InlineData(@"AB_ETH-1\127.0.0.1")]
    [InlineData(@"AB_VBP-1\USB\16")]
    [InlineData("")]
    [InlineData(null)]
    public async Task APathLogixdMayNotReadIsSaid(string? path)
    {
        var r = await Ask(path!, Device(), @"AB_ETH-1\192.0.2.10\Backplane\0");
        Assert.Null(r.Who);
        Assert.Null(r.Controller);
        Assert.False(string.IsNullOrEmpty(r.NoWho));
        Assert.False(string.IsNullOrEmpty(r.NoController));
    }
}
