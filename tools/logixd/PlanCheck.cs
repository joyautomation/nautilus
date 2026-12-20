// What a download was planned on, checked right before the controller is
// changed.
//
// naut plans a download from an upload, shows the plan, and a person
// confirms it. Between that and the download the file on this machine, the
// open session or the controller behind the comm path can become another
// one. A request that changes the controller (download, mode) may therefore
// carry what its plan was made on ("expect"), and logixd compares it with
// what is here now:
//
//   - the project's file, by the hash taken WHILE the SDK copied it
//     (Sessions.cs): the SDK never looks at the file again, so a hash taken
//     later would say nothing about what is downloaded;
//   - how many calls changed the open project since it was opened;
//   - the session's comm path, and who answers at its end: serial, vendor
//     and product, whether it runs, and its project's name (Identity.cs).
//
// Anything that answers and differs refuses the request, and nothing is
// changed. A value that does not answer, or that the plan does not have, is
// no refusal: it is named as not checked, and naut says so. A request
// without "expect" goes as it always did.
//
// What this cannot see: a swap after the check, since the SDK opens its own
// connection for the mode change and the download; and other logic on the
// same controller, which naut's change counters see.
//
// Links no Rockwell software, so tools/logixd.Tests compiles it.

using System.Buffers.Binary;
using System.Security.Cryptography;
using System.Text;

namespace Logixd;

/// <summary>What the plan was made on. Every field is optional.</summary>
public sealed record Expect(
    string? Sha256 = null, int? Changes = null, string? CommPath = null,
    uint? Serial = null, ushort? Vendor = null, string? Product = null,
    string? Controller = null, string? State = null);

/// <summary>Who a device's Identity object says it is.</summary>
public sealed record Who(ushort Vendor, ushort DeviceType, ushort Status, uint Serial, string Product)
{
    /// <summary>
    /// "run" or "stopped", or null for a status this table does not know.
    /// Measured on an emulated 5580 (v38): Run 0x3060, Program 0x3070, Test
    /// 0xB060. Bits 4-7 are 6 in Run and Test and 7 in Program; bits 14-15
    /// are 2 in Test. Test is "stopped": its outputs are off, and a download
    /// takes nothing out of service. The keyswitch (bits 12-13) and the
    /// fault bits are not looked at.
    /// </summary>
    public string? State => !IsController ? null : ((Status >> 4) & 0xF, Status >> 14) switch
    {
        (6, 0) => "run",
        (6, 2) => "stopped",
        (7, 0) => "stopped",
        _ => null,
    };

    public bool IsController => DeviceType == 14;
}

/// <summary>What the controller answered, and why it did not.</summary>
public sealed record Live(Who? Who, string? NoWho, string? Controller, string? NoController);

/// <summary>One thing the plan was not checked for.</summary>
public sealed record NotChecked(string What, string Why);

/// <summary>What was compared (and agreed), and what was not.</summary>
public sealed record PlanChecked(IReadOnlyList<string> Checked, IReadOnlyList<NotChecked> NotChecked);

/// <summary>The controller, the session or the file is not what the plan was
/// made on: refused before the controller was asked to change.
/// <paramref name="differs"/> names the facts, as PlanChecked does: naut
/// words its refusal by them.</summary>
public sealed class PlanMismatchException(string message, IReadOnlyList<string> differs) : Exception(message)
{
    public IReadOnlyList<string> Differs => differs;
}

public static class PlanCheck
{
    const string NotInPlan = "the plan does not have it";
    const string RunState = "run state";

    /// <summary>How long DemandAsync waits for a controller that naut has
    /// stopped to say so, and how long between two reads.</summary>
    public static readonly TimeSpan Patience = TimeSpan.FromSeconds(3), Pause = TimeSpan.FromMilliseconds(500);

    /// <summary>
    /// Demand on what <paramref name="ask"/> answers. A controller that naut
    /// stopped a moment ago may still say it runs: when that is the only
    /// difference it is asked again, for up to <paramref name="patience"/>,
    /// before it is refused. Only "stopped" ends the wait: silence after
    /// "run" is no answer to it. Any other difference refuses at once.
    /// </summary>
    public static async Task<PlanChecked> DemandAsync(Expect e, string? sha256, int changes, string? commPath,
        Func<Task<Live>> ask, TimeSpan patience, TimeSpan pause, CancellationToken ct)
    {
        PlanMismatchException? runs = null;
        for (var t = System.Diagnostics.Stopwatch.StartNew(); ;)
        {
            var live = await ask();
            try
            {
                var got = Demand(e, sha256, changes, commPath, live);
                if (runs is null || live.Who?.State is not null) return got;
            }
            catch (PlanMismatchException ex) when (e.State == "stopped" && ex.Differs is [RunState]) { runs = ex; }
            if (t.Elapsed >= patience) throw runs!;
            await Task.Delay(pause, ct);
        }
    }

    /// <summary>
    /// Compares <paramref name="e"/> with what is here now and throws
    /// PlanMismatchException naming everything that differs, or returns what
    /// was checked. <paramref name="sha256"/> and <paramref name="changes"/>
    /// are the open session's, <paramref name="commPath"/> the path stored in
    /// its project.
    /// </summary>
    public static PlanChecked Demand(Expect e, string? sha256, int changes, string? commPath, Live live)
    {
        var differs = new List<string>();
        var says = new List<string>();
        var done = new List<string>();
        var not = new List<NotChecked>();
        void Fact(string what, bool planned, bool known, string? why, Func<bool> same, Func<string> differ)
        {
            if (!planned) not.Add(new(what, NotInPlan));
            else if (!known) not.Add(new(what, why ?? "no answer"));
            else if (same()) done.Add(what);
            else { differs.Add(what); says.Add(differ()); }
        }
        var path = CommGuard.Normalize(commPath);
        // The SDK gives a path back as it was set (measured, v38), and takes
        // either slash.
        static string Slashes(string? p) => CommGuard.Normalize(p).Replace('/', '\\');
        var who = live.Who;
        Fact("file", !string.IsNullOrEmpty(e.Sha256), sha256 is not null, null,
            () => string.Equals(e.Sha256, sha256, StringComparison.OrdinalIgnoreCase),
            () => $"the project open here is another file (sha256 {Short(sha256)}) than the plan's ({Short(e.Sha256)})");
        Fact("changes to the open project", e.Changes is not null, true, null,
            () => e.Changes == changes,
            () => $"the open project was changed {changes} time(s) since it was opened, and the plan has {e.Changes}");
        Fact("comm path", !string.IsNullOrWhiteSpace(e.CommPath), true, null,
            () => string.Equals(Slashes(e.CommPath), Slashes(path), StringComparison.OrdinalIgnoreCase),
            () => $"the open project points at {path}, and the plan is for {CommGuard.Normalize(e.CommPath)}");
        // Whatever answers is compared: a bridge there now is not the plan's
        // controller. A serial is unique within one vendor only (#1762).
        var what = who is { IsController: false } ? $"device at {path}, a {who.Product} and no controller," : $"controller at {path}";
        Fact("serial", e.Serial is not null, who is not null, live.NoWho,
            () => e.Serial == who!.Serial && (e.Vendor is null || e.Vendor == who.Vendor),
            () => $"the {what} is {Serial(who!.Serial)} (vendor {who.Vendor}), and the plan was made on {Serial(e.Serial!.Value)}"
                  + (e.Vendor is null ? "" : $" (vendor {e.Vendor})"));
        Fact("product", !string.IsNullOrEmpty(e.Product), who is not null, live.NoWho,
            () => e.Product == who!.Product,
            () => $"the {what} is a {who!.Product}, and the plan was made on a {e.Product}");
        Fact("project name", !string.IsNullOrEmpty(e.Controller), live.Controller is not null, live.NoController,
            () => string.Equals(e.Controller, live.Controller, StringComparison.OrdinalIgnoreCase),
            () => $"the controller at {path} holds project {live.Controller}, and the plan was made on {e.Controller}");
        Fact(RunState, !string.IsNullOrEmpty(e.State), who?.State is not null,
            who is null ? live.NoWho : !who.IsController ? $"the {what} has none" : $"its status {who.Status:x4} is not one logixd knows",
            () => e.State == who!.State,
            () => who!.State == "run"
                ? "the controller runs, and naut expects it stopped"
                : "the controller is stopped, and naut expects it running");
        if (differs.Count > 0) throw new PlanMismatchException(string.Join("; ", says), differs);
        return new(done, not);
    }

    static string Short(string? sha) => sha is { Length: > 16 } ? sha[..16] : sha ?? "";

    static string Serial(uint n) => $"serial 16#{n >> 16:X4}_{n & 0xFFFF:X4}";

    // ------------------------------------------------------------- the file

    /// <summary>
    /// Opens a file so that nobody can write, replace or delete it until the
    /// stream is closed; others may read it. The SDK opens a project held so
    /// (measured, ACD and L5X, v38).
    /// </summary>
    public static FileStream Hold(string path)
    {
        try
        {
            return new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read);
        }
        catch (DirectoryNotFoundException) { throw new FileNotFoundException($"no such file: {path}", path); }
        catch (FileNotFoundException) { throw new FileNotFoundException($"no such file: {path}", path); }
        catch (IOException ex) { throw new InvalidOperationException($"{path} is in use by a program that may write it: {ex.Message}"); }
    }

    /// <summary>The sha256 of a held file, as lower-case hex.</summary>
    public static string Hash(Stream held) => Convert.ToHexStringLower(SHA256.HashData(held));

    /// <summary>
    /// The hash of a file the SDK has just written, or null when it cannot be
    /// read: the conversion is done all the same, and naut then says that the
    /// file is not checked.
    /// </summary>
    public static string? HashOf(string path)
    {
        try
        {
            using var f = Hold(path);
            return Hash(f);
        }
        catch (Exception ex) when (ex is IOException or InvalidOperationException or UnauthorizedAccessException) { return null; }
    }

    // ---------------------------------------------------------- the replies

    /// <summary>
    /// The CIP reply inside a SendRRData reply to one of Identity.cs's two
    /// routed reads: its data, or null with why. Strict, as the parser in Go
    /// is (logix/logixd/identity.go): an odd reply is no answer.
    /// </summary>
    static (byte[]? Data, string? Why) RoutedData(byte[] reply)
    {
        if (reply.Length < 32 || U16(reply, 0) != 0x006F) return (null, "the reply is not a SendRRData reply");
        if (BinaryPrimitives.ReadUInt32LittleEndian(reply.AsSpan(8)) != 0) return (null, "SendRRData was refused");
        if (U16(reply, 2) != reply.Length - 24) return (null, "the reply is cut off");
        var at = 32;
        for (var i = 0; i < U16(reply, 30); i++)
        {
            if (at + 4 > reply.Length) return (null, "the reply is cut off");
            int type = U16(reply, at), n = U16(reply, at + 2);
            at += 4;
            if (at + n > reply.Length) return (null, "the reply is cut off");
            if (type != 0x00B2) { at += n; continue; }
            var mr = reply.AsSpan(at, n);
            if (n < 4 || 4 + mr[3] * 2 > n) return (null, "the reply is cut off");
            if (mr[0] == 0xD2) return (null, $"the route through the first hop failed (CIP status {mr[2]:x2})");
            if (mr[0] != 0x81) return (null, $"the reply is to service {mr[0] & 0x7F:x2}");
            if (mr[2] != 0) return (null, $"the controller refused the read (CIP status {mr[2]:x2})");
            return (mr[(4 + mr[3] * 2)..].ToArray(), null);
        }
        return (null, "the reply holds no data");
    }

    /// <summary>The identity in a routed reply.</summary>
    public static (Who? Who, string? Why) RoutedIdentity(byte[] reply) =>
        RoutedData(reply) switch { (null, var why) => (null, why), var (d, _) => Identity(d) };

    /// <summary>The identity in a ListIdentity reply (the first hop's own).</summary>
    public static (Who? Who, string? Why) ListedIdentity(byte[] reply)
    {
        // Header, item count, one item (type 0x0C, length), then the protocol
        // version and the socket address before the identity itself.
        if (reply.Length < 30 + 18 || U16(reply, 0) != 0x0063 || U16(reply, 2) != reply.Length - 24
            || U16(reply, 24) < 1 || U16(reply, 26) != 0x000C || U16(reply, 28) < 18 || 30 + U16(reply, 28) > reply.Length)
            return (null, "the reply is not an identity");
        return Identity(reply[48..(30 + U16(reply, 28))]);
    }

    static (Who?, string?) Identity(byte[] d)
    {
        if (d.Length < 15 || 15 + d[14] > d.Length) return (null, "the identity is cut off");
        return (new Who(U16(d, 0), U16(d, 2), U16(d, 8), BinaryPrimitives.ReadUInt32LittleEndian(d.AsSpan(10)),
            Encoding.Latin1.GetString(d, 15, d[14])), null);
    }

    /// <summary>
    /// The name of the project a controller holds, from a routed reply of
    /// class 0x64: a 16-bit length, then the name (measured on an emulated
    /// 5580, v38). Anything that is not a Logix name is no answer: what an
    /// empty or another controller says there is not known.
    /// </summary>
    public static (string? Name, string? Why) RoutedProjectName(byte[] reply)
    {
        var (d, why) = RoutedData(reply);
        if (d is null) return (null, why);
        if (d.Length < 2 || U16(d, 0) is 0 or > 40 || 2 + U16(d, 0) > d.Length) return (null, "the controller's answer holds no project name");
        var name = Encoding.Latin1.GetString(d, 2, U16(d, 0));
        return name.All(c => char.IsAsciiLetterOrDigit(c) || c == '_') && !char.IsAsciiDigit(name[0])
            ? (name, null)
            : (null, "the controller's answer is not a project name");
    }

    static ushort U16(byte[] b, int at) => BinaryPrimitives.ReadUInt16LittleEndian(b.AsSpan(at));
}
