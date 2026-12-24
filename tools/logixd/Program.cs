// logixd — the Logix Designer SDK, over HTTP, for nautilus.
//
// WHY THIS EXISTS. The SDK is a gRPC service bound to 127.0.0.1 only
// (docs/design/logix-sdk-api.md §2), reachable exclusively through a .NET or
// pythonnet client. There is no remote protocol. So anything that wants to
// drive a Logix project from elsewhere — the nautilus CLI on Linux, a CI
// job, a reviewer's laptop — needs an agent co-resident with the licensed
// Windows install. This is that agent.
//
// WHAT IT ADDS over calling the SDK directly, all of it from §6 and §7 of
// that document:
//
//   - Opens are serialized process-wide (the SDK forbids simultaneous
//     opens) while operations on different projects still run concurrently.
//   - One writer per project path, which the SDK does NOT enforce: it
//     copies the project server-side and leaves the file unlocked, so two
//     savers silently clobber.
//   - Every response carries the SDK's own event stream, because a failed
//     import says almost nothing through its exception.
//   - /v1/probe reports WHICH of the three independent licensing gates
//     failed. Each fails with a different uninformative message and
//     `flexsvr` reports absent and expired features identically; diagnosing
//     that by hand cost a full session once already.
//
// SECURITY POSTURE. Default bind is loopback. Binding anywhere else
// REQUIRES a token (LOGIXD_TOKEN) — a download stops a controller, and an
// unauthenticated endpoint that can do that on a plant network is a
// liability, not a convenience. Comm paths are additionally restricted to
// an operator-configured allowlist (LOGIXD_COMM_ALLOW), never to whatever
// the caller asks for.

using System.Diagnostics;
using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization;
using Logixd;
using RockwellAutomation.LogixDesigner;

// Warn loudly about the DOTNET_ROOT trap.
//
// To authenticate, the SDK launches FtspAdapterLDSDK.exe — a 32-bit,
// framework-dependent apphost. An x64 DOTNET_ROOT in the environment (one
// an operator may well have set so THIS process could find ASP.NET) leaves
// it unable to resolve a runtime: it dies before answering, and every SDK
// call needing a FactoryTalk token fails with a bare TimeoutException —
// no message, no code, nothing in any Windows or FactoryTalk log. It reads
// exactly like a licensing failure and is not one.
//
// MEASURED: clearing it here is NOT a cure. The adapter still fails, so
// something upstream of our process environment carries it. The only
// configuration verified green end to end is a framework-dependent build
// launched with DOTNET_ROOT_X64 and no plain DOTNET_ROOT. We clear it
// anyway as hygiene, and say so, because a warning at startup is worth far
// more than the same sentence buried in a README.
{
    var inherited = Environment.GetEnvironmentVariable("DOTNET_ROOT");
    if (!string.IsNullOrEmpty(inherited))
    {
        Environment.SetEnvironmentVariable("DOTNET_ROOT", null);
        Console.Error.WriteLine(
            $"logixd: WARNING — DOTNET_ROOT is set ({inherited}). It breaks the SDK's 32-bit " +
            "FactoryTalk adapter, and every SDK call needing a token will time out with no " +
            "diagnostic. Unset it and use DOTNET_ROOT_X64. Cleared it for child processes, but " +
            "that alone has been measured NOT to be sufficient — fix the launch environment.");
    }
}

// `logixd probe` runs the licensing check and exits, without binding a
// port. It exists to separate "the environment is wrong" from "the licence
// is missing" in ten seconds rather than an afternoon — the same probe
// code, run from a shell, against an agent that may be running as a
// service or in session 0.
//
// It has already earned that: a CreateNewProject timeout looked like a
// session-0 problem (FactoryTalk authentication plausibly wanting an
// interactive logon). Running this from an interactive session produced the
// identical timeout, which ruled the theory out and pointed at the real
// cause — no FactoryTalk activation on the machine at all.
if (args.Length > 0 && args[0] == "probe")
{
    uint? rev = args.Length > 1 && uint.TryParse(args[1], out var r) ? r : null;
    var probeWork = Environment.GetEnvironmentVariable("LOGIXD_WORKDIR") ?? @"C:\logixd-work";
    var (usable, payload) = await Probes.RunAsync(rev, probeWork, CancellationToken.None);
    Console.WriteLine(JsonSerializer.Serialize(payload, new JsonSerializerOptions
    {
        WriteIndented = true,
        PropertyNamingPolicy = JsonNamingPolicy.CamelCase,
    }));
    return usable ? 0 : 1;
}

// `logixd cnp` is a bisection harness, not a product verb: it calls
// CreateNewProjectAsync the way the SDK's own example does and lets each
// difference from logixd's own call be toggled, so "the example works and
// we do not" becomes one run instead of a morning.
if (args.Length >= 5 && args[0] == "cnp")
{
    var useCt = args.Contains("--ct");
    var mine = args.Contains("--mylogger");
    RockwellAutomation.LogixDesigner.Logging.OperationEvent lg =
        mine ? new CollectingLogger() : new RockwellAutomation.LogixDesigner.Logging.StdOutEventLogger();
    Console.WriteLine($"cnp: ct={useCt} logger={(mine ? "CollectingLogger" : "StdOutEventLogger")}");
    var sw = Stopwatch.StartNew();
    try
    {
        using var proj = useCt
            ? await LogixProject.CreateNewProjectAsync(args[1], uint.Parse(args[2]), args[3], args[4], lg, CancellationToken.None)
            : await LogixProject.CreateNewProjectAsync(args[1], uint.Parse(args[2]), args[3], args[4], lg);
        Console.WriteLine($"OK in {sw.Elapsed.TotalSeconds:F1}s");
        return 0;
    }
    catch (Exception ex)
    {
        Console.WriteLine($"FAIL in {sw.Elapsed.TotalSeconds:F1}s: {ex.GetType().Name}: {ex.Message}");
        return 1;
    }
}

// `logixd openas <in> <out>` — the same Open+SaveAs the SDK's example does,
// inside THIS binary, so "is it the logixd executable or is it the
// long-lived server process?" is one run.
if (args.Length >= 3 && args[0] == "openas")
{
    var sw2 = Stopwatch.StartNew();
    try
    {
        using var proj = await LogixProject.OpenLogixProjectAsync(
            args[1], new RockwellAutomation.LogixDesigner.Logging.StdOutEventLogger());
        await proj.SaveAsAsync(args[2], true, false);
        Console.WriteLine($"OK in {sw2.Elapsed.TotalSeconds:F1}s -> {new FileInfo(args[2]).Length} bytes");
        return 0;
    }
    catch (Exception ex)
    {
        Console.WriteLine($"FAIL in {sw2.Elapsed.TotalSeconds:F1}s: {ex.GetType().Name}: {ex.Message}");
        return 1;
    }
}

var builder = WebApplication.CreateSlimBuilder(args);
builder.Services.ConfigureHttpJsonOptions(o =>
{
    o.SerializerOptions.PropertyNamingPolicy = JsonNamingPolicy.CamelCase;
    o.SerializerOptions.DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull;
});
builder.Logging.AddSimpleConsole(o => o.SingleLine = true);

// FactoryTalk Linx's saved topology (GET /v1/linx-config, POST /v1/list-identity,
// POST /v1/route-identity).
const string LinxDir = @"C:\ProgramData\Rockwell\RSLinx Enterprise";

var addr = Environment.GetEnvironmentVariable("LOGIXD_ADDR") ?? "http://127.0.0.1:8188";
var token = Environment.GetEnvironmentVariable("LOGIXD_TOKEN");
// The controllers this agent may reach (CommGuard.cs, #1639).
var commAllowEnv = Environment.GetEnvironmentVariable("LOGIXD_COMM_ALLOW");
if (CommGuard.ConfigError(commAllowEnv) is { } badAllow)
{
    Console.Error.WriteLine("logixd: " + badAllow);
    return 2;
}
var commGuard = new CommGuard(CommGuard.Parse(commAllowEnv));
var idleMinutes = int.TryParse(Environment.GetEnvironmentVariable("LOGIXD_IDLE_MINUTES"), out var im) ? im : 30;
// Every path this agent reads or writes on behalf of a caller lives under
// one root. A remote caller has to get an L5X TO the machine before it can
// be imported, and has to get an upload back, so file transfer is not
// optional — but an agent that will read or write any path it is told to is
// a file server with a controller attached.
var workDir = Path.GetFullPath(Environment.GetEnvironmentVariable("LOGIXD_WORKDIR") ?? @"C:\logixd-work");
Directory.CreateDirectory(workDir);

// Kestrel endpoint configuration (Kestrel__Endpoints__* in the environment,
// or appsettings) would override UseUrls, and the loopback decisions below
// would be made about an address the agent is not listening on.
if (builder.Configuration.GetSection("Kestrel:Endpoints").Exists())
{
    Console.Error.WriteLine("logixd: Kestrel endpoint configuration is set; logixd listens only on LOGIXD_ADDR. Remove it.");
    return 2;
}
builder.WebHost.UseUrls(addr);
var app = builder.Build();

// A non-loopback bind without a token is refused at startup rather than
// served insecurely. Failing closed is the only safe default for a process
// that can stop a controller.
if (!Loopback(addr) && string.IsNullOrEmpty(token))
{
    Console.Error.WriteLine(
        $"logixd: refusing to bind {addr} without LOGIXD_TOKEN. This agent can download to a " +
        "controller; an unauthenticated one on a routable address is a hazard. Set LOGIXD_TOKEN, " +
        "or bind loopback and tunnel.");
    return 2;
}

await using var sessions = new SessionStore(TimeSpan.FromMinutes(idleMinutes));

// ---------------------------------------------------------------- plumbing

app.Use(async (ctx, next) =>
{
    // The service's PIDs as this request begins: a call with no session
    // that fails after LdSdkServer restarted is sdk_service_stopped (#1759).
    SdkFault.CallPids.Value = SdkFault.ServerPids();
    if (!string.IsNullOrEmpty(token))
    {
        var got = ctx.Request.Headers.Authorization.ToString();
        if (got != "Bearer " + token)
        {
            ctx.Response.StatusCode = StatusCodes.Status401Unauthorized;
            await ctx.Response.WriteAsJsonAsync(new { error = "unauthorized" });
            return;
        }
    }
    await next();
});

// Every URL in LOGIXD_ADDR is loopback (CommGuard.IsLoopbackBind: a name
// containing "localhost", or a list with one loopback URL, is not). It
// decides whether a token is required, nothing else.
static bool Loopback(string url) => CommGuard.IsLoopbackBind(url);

// Ok wraps a result with the SDK events that produced it.
static IResult Ok(object? data, CollectingLogger? log) =>
    Results.Json(new { ok = true, data, events = log?.Drain() });

// Fail classifies the SDK's exception hierarchy for the caller.
// §7: OperationFailed means the parameters or the controller's state were
// wrong and the caller can fix it; OperationNotPerformed means the SDK or
// the channel broke and the session should be torn down. Collapsing the two
// would hide exactly the distinction a caller needs.
//
// Before the class decides, the service and the channel are asked
// (SdkFault.cs, #1759): a service that is down or restarted, or a call
// whose channel broke, did not answer, and what it did is unknown. Those
// are fatal whatever the class. Refusals of logixd's own (the allowlist, a
// bad path, a missing file, a closed session) are not asked: nothing
// reached the SDK. before is LdSdkServer's PIDs when the session opened;
// null for a call with no session, which uses the PIDs when it began.
static IResult Fail(Exception ex, CollectingLogger? log, int[]? before = null)
{
    // A controller write is judged by where it failed, not by the class
    // (SdkFault.WriteFault): the service asked twice, and only the SDK's
    // refusal classes keep their kind.
    if (ex is ControllerWriteFault { InnerException: { } inner })
    {
        var wchain = SdkFault.Chain(inner);
        var w = SdkFault.WriteFault(wchain, before ?? SdkFault.CallPids.Value, SdkFault.ServerPids, () => Thread.Sleep(1500));
        return Results.Json(new
        {
            ok = false,
            error = new { kind = w.kind, message = w.message, type = inner.GetType().Name, fatal = w.fatal, chain = wchain },
            events = log?.Drain(),
        }, statusCode: w.status);
    }
    var chain = SdkFault.Chain(ex);
    // logixd's own refusals, by exact class: a subclass (ObjectDisposed is
    // an InvalidOperation) is not one of ours.
    var ours = ex is CommPathRefusedException or PlanMismatchException or ArgumentException
        || ex.GetType() == typeof(FileNotFoundException) || ex.GetType() == typeof(InvalidOperationException);
    if (!ours && SdkFault.Decide(chain, before ?? SdkFault.CallPids.Value, SdkFault.ServerPids,
            () => Thread.Sleep(1500)) is { } down)
        return Results.Json(new
        {
            ok = false,
            error = new { kind = down.kind, message = down.message, type = ex.GetType().Name, fatal = true, chain },
            events = log?.Drain(),
        }, statusCode: down.status);
    var (status, kind, fatal) = ex switch
    {
        CommPathRefusedException => (StatusCodes.Status403Forbidden, "forbidden", false),
        PlanMismatchException => (StatusCodes.Status409Conflict, "plan_mismatch", false),
        OperationFailedException => (StatusCodes.Status409Conflict, "operation_failed", false),
        OperationNotPerformedException => (StatusCodes.Status502BadGateway, "operation_not_performed", true),
        LogixSdkException => (StatusCodes.Status500InternalServerError, "sdk", true),
        InvalidOperationException => (StatusCodes.Status409Conflict, "conflict", false),
        FileNotFoundException => (StatusCodes.Status404NotFound, "not_found", false),
        ArgumentException => (StatusCodes.Status400BadRequest, "bad_request", false),
        _ => (StatusCodes.Status500InternalServerError, "internal", true),
    };
    return Results.Json(new
    {
        ok = false,
        error = new { kind, message = ex.Message, type = ex.GetType().Name, fatal, chain, differs = (ex as PlanMismatchException)?.Differs },
        events = log?.Drain(),
    }, statusCode: status);
}

// Guard runs an operation against a named session.
async Task<IResult> WithSession(string? id, Func<Session, Task<object?>> op, CancellationToken ct)
{
    if (string.IsNullOrWhiteSpace(id)) return Results.BadRequest(new { ok = false, error = new { kind = "bad_request", message = "session is required" } });
    var s = sessions.Get(id!);
    if (s is null) return Results.NotFound(new { ok = false, error = new { kind = "not_found", message = $"no session {id}" } });
    try { return Ok(await s.RunAsync(_ => op(s), ct), s.Log); }
    catch (Exception ex) { return Fail(ex, s.Log, s.SdkPids); }
}

// GuardController asks the allowlist about the comm path STORED IN THE
// SESSION'S PROJECT, which is the path every controller call below uses
// (#1639). Each endpoint that reaches a controller calls it before the SDK
// does; tools/logixd.Tests fails if one does not.
async Task GuardController(Session s, ControllerAccess access, CancellationToken ct)
{
    var stored = await s.Project.GetCommunicationsPathAsync(ct);
    if (commGuard.Refusal(stored, access) is { } why) throw new CommPathRefusedException(why);
}

// An online-capable call touches the controller only on a session that is
// not plainly offline (Unknown counts as online: fail closed).
async Task<bool> NotOffline(Session s, CancellationToken ct) =>
    !CommGuard.IsOffline((await s.Project.ReadConnectedStateAsync(ct)).ToString());

// DemandPlan compares what a request's plan was made on with the open
// project and the controller its comm path reaches (PlanCheck.cs), and
// refuses a difference with PlanMismatchException. It runs under the
// session's gate, after GuardController and right before ControllerWrite:
// nothing is changed yet. A request with no plan is not checked.
async Task<PlanChecked?> DemandPlan(Session s, Expect? e, CancellationToken ct)
{
    if (e is null) return null;
    var path = await s.Project.GetCommunicationsPathAsync(ct);
    return await PlanCheck.DemandAsync(e, s.Sha256, s.Changes, path,
        () => IdentityProbe.WhoAsync(path, commGuard.Allowlist, LinxXml, IdentityProbe.Port, ct), PlanCheck.Patience, PlanCheck.Pause, ct);
}

static IResult Forbidden(string why) =>
    Results.Json(new { ok = false, error = new { kind = "forbidden", message = why, fatal = false } },
        statusCode: StatusCodes.Status403Forbidden);

// ControllerWrite runs the SDK calls that change a controller: the mode
// change, the download and the two online imports (#1409). Once one has
// started it runs to its end: the calls get CancellationToken.None, never
// the request's token, so a nautilus that goes away mid-write (Ctrl-C, a
// killed `naut logix serve`) no longer has the agent cancel it. Cancelling
// is not a safe stop: with ensureProgramMode the old agent stopped the
// controller and then never downloaded, and an interrupted write leaves the
// controller in a state nobody chose. A caller that went away learns the
// outcome by verifying (upload / partial export), as nautilus's "outcome
// unknown" answer tells it to. Waiting for the session's gate stays
// cancellable (WithSession): nothing is written yet. The agent logs the
// start and the end of each write, so its log says how a write whose
// caller had gone really ended.
// audit is AuditStamp.Describe's text for the write (#1832): the audit entry
// nautilus journalled for it and who ran it, "" when it sent none.
async Task<object?> ControllerWrite(string what, Session s, CancellationToken caller, Func<CancellationToken, Task<object?>> write, string audit = "")
{
    var sw = Stopwatch.StartNew();
    app.Logger.LogInformation("controller write {What} on session {Session}{Audit}: started", what, s.Id, audit);
    try
    {
        var result = await write(CancellationToken.None);
        app.Logger.LogInformation("controller write {What} on session {Session}{Audit}: finished in {Ms} ms{Gone}",
            what, s.Id, audit, sw.ElapsedMilliseconds, caller.IsCancellationRequested ? " (the caller had gone)" : "");
        return result;
    }
    catch (Exception ex)
    {
        app.Logger.LogWarning("controller write {What} on session {Session}{Audit}: failed after {Ms} ms{Gone}: {Error}",
            what, s.Id, audit, sw.ElapsedMilliseconds, caller.IsCancellationRequested ? " (the caller had gone)" : "", ex.Message);
        // The SDK's exception says little and its events say a lot; with the
        // caller gone nobody reads the response, so the events go to the log.
        if (caller.IsCancellationRequested)
            foreach (var e in s.Log.Peek().Where(e => e.Kind != "progress"))
                app.Logger.LogWarning("controller write {What} on session {Session}: {Kind} [{Source}] {Message}",
                    what, s.Id, e.Kind, e.Source, e.Message);
        // Wrapped, so Fail judges it as a write whatever its class.
        throw new ControllerWriteFault(what, ex);
    }
}

// The audit entry the caller names for a download or a mode change (#1832),
// as the log line says it. Read for the log and nothing else.
static string AuditOf(HttpRequest http) =>
    AuditStamp.Describe(http.Headers[AuditStamp.IdHeader].ToString(), http.Headers[AuditStamp.UserHeader].ToString());

// ------------------------------------------------------------- file access
//
// Scoped to workDir, always. Resolve() is the whole security boundary: it
// rejects absolute paths, traversal, and symlink escapes by comparing the
// FULLY RESOLVED path against the root, not the string the caller sent.

string Resolve(string rel)
{
    if (string.IsNullOrWhiteSpace(rel)) throw new ArgumentException("path is required");
    if (Path.IsPathRooted(rel)) throw new ArgumentException("path must be relative to the agent's work directory");
    var full = Path.GetFullPath(Path.Combine(workDir, rel));
    var root = workDir.TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar;
    if (!full.StartsWith(root, StringComparison.OrdinalIgnoreCase))
        throw new ArgumentException("path escapes the agent's work directory");
    return full;
}

app.MapGet("/v1/workdir", () => Ok(new { workDir }, null));

app.MapPut("/v1/files/{**path}", async (string path, HttpRequest req) =>
{
    try
    {
        var full = Resolve(path);
        Directory.CreateDirectory(Path.GetDirectoryName(full)!);
        await using (var fs = File.Create(full)) await req.Body.CopyToAsync(fs);
        return Ok(new { path, bytes = new FileInfo(full).Length }, null);
    }
    catch (Exception ex) { return Fail(ex, null); }
});

app.MapGet("/v1/files/{**path}", (string path) =>
{
    try
    {
        var full = Resolve(path);
        if (!File.Exists(full)) return Fail(new FileNotFoundException($"no such file: {path}"), null);
        return Results.File(full, "application/octet-stream");
    }
    catch (Exception ex) { return Fail(ex, null); }
});

app.MapDelete("/v1/files/{**path}", (string path) =>
{
    try
    {
        var full = Resolve(path);
        if (File.Exists(full)) File.Delete(full);
        return Ok(new { deleted = path }, null);
    }
    catch (Exception ex) { return Fail(ex, null); }
});

app.MapGet("/v1/files", () =>
{
    var root = new DirectoryInfo(workDir);
    var files = root.EnumerateFiles("*", SearchOption.AllDirectories)
        .Select(f => new { path = Path.GetRelativePath(workDir, f.FullName).Replace('\\', '/'), bytes = f.Length, modified = f.LastWriteTimeUtc })
        .OrderBy(f => f.path).ToList();
    return Ok(new { workDir, files }, null);
});

// ------------------------------------------------------- FactoryTalk Linx
//
// The agent hands back the raw FT Linx configuration and nothing more; the
// topology is parsed in Go, where it can be unit-tested against a
// committed fixture. An agent that parsed it would put the interesting
// logic on the machine that is hardest to test on.
//
// This is local configuration, not a secret: it holds driver names, device
// addresses and controller names — the same things the FT Linx Network
// Browser shows anyone sitting at the console.

app.MapGet("/v1/linx-config", () =>
{
    try
    {
        if (!Directory.Exists(LinxDir))
            return Fail(new FileNotFoundException($"FactoryTalk Linx configuration not found at {LinxDir}"), null);
        var files = LinxFiles()
            .Select(f => new { name = Path.GetFileName(f), xml = File.ReadAllText(f) })
            .ToList();
        return Ok(new { dir = LinxDir, files }, null);
    }
    catch (Exception ex) { return Fail(ex, null); }
});

static IEnumerable<string> LinxFiles() =>
    Directory.Exists(LinxDir) ? Directory.GetFiles(LinxDir, "RSLinxNG*.xml").OrderBy(f => f) : [];

static IEnumerable<string> LinxXml() => LinxFiles().Select(File.ReadAllText);

// ----------------------------------------------------------- list-identity
//
// One ListIdentity to one address: is the device FT Linx saved there still
// the one that answers? (tools/logixd/Identity.cs says why and what may be
// probed.) The reply goes back raw; logix/logixd/identity.go parses it. No
// answer is an answer too: 200 with answered=false and why.

app.MapPost("/v1/list-identity", async (ListIdentityReq req, CancellationToken ct) =>
{
    if (IdentityProbe.Refusal(req.Address, commGuard.Allowlist, LinxXml) is { } why) return Forbidden(why);
    var ip = IdentityProbe.Address(req.Address)!;
    var (reply, none) = await IdentityProbe.ProbeAsync(ip, IdentityProbe.Port, ct);
    return Ok(new
    {
        address = ip.ToString(),
        answered = reply is not null,
        reply = reply is null ? null : Convert.ToBase64String(reply),
        why = none,
    }, null);
});

// ---------------------------------------------------------- route-identity
//
// The identity of the controller at the END of a routed comm path (#1762):
// one Unconnected Send through the first hop, carrying Get_Attributes_All on
// Identity and nothing else (tools/logixd/Identity.cs says why and what may
// be asked). The reply goes back raw; logix/logixd/identity.go parses it.
// No answer is an answer too: 200 with answered=false and why.

app.MapPost("/v1/route-identity", async (RouteIdentityReq req, CancellationToken ct) =>
{
    if (IdentityProbe.RouteRefusal(req.CommPath, commGuard.Allowlist, LinxXml) is { } why) return Forbidden(why);
    var ip = IdentityProbe.FirstHop(req.CommPath)!;
    var (reply, none) = await IdentityProbe.RouteAsync(ip, IdentityProbe.Port, IdentityProbe.Route(req.CommPath)!, ct);
    return Ok(new
    {
        commPath = CommGuard.Normalize(req.CommPath),
        answered = reply is not null,
        reply = reply is null ? null : Convert.ToBase64String(reply),
        why = none,
    }, null);
});

// ------------------------------------------------------------------ health

app.MapGet("/v1/health", () => Results.Json(new
{
    ok = true,
    data = new
    {
        service = "logixd",
        version = typeof(Program).Assembly.GetName().Version?.ToString(),
        sdkClient = typeof(LogixProject).Assembly.GetName().Version?.ToString(),
        sessions = sessions.All.Count,
        commAllowlist = commGuard.Allowlist,
        // running | stopped | unknown (#1759). logixd stays up when the SDK
        // service dies, and never restarts it: the service manager's
        // recovery (install.ps1) does. sdkServiceRestarts counts the times
        // this agent saw a new LdSdkServer since it started: each one dropped
        // the projects the sessions held.
        sdkService = SdkFault.ServiceState(SdkFault.ServerPids()),
        sdkServiceRestarts = SdkFault.Restarts,
        // A download and a mode change compare "expect" with what is here
        // now (PlanCheck.cs). An older logixd reads past it.
        checksPlan = true,
    },
}));

// ------------------------------------------------------------------- probe
//
// The three gates, named individually. This is the product requirement from
// logix-target.md §14: FTSP auth, the FlexNet LDSDK.EXE feature and a
// CodeMeter entitlement each fail differently and uninformatively, and on
// one machine licensing fails first while on another FTSP does — so you
// never see the second problem until you fix the first.
//
// The definitive gate is the live one: create a throwaway project. If that
// succeeds, all three passed, whatever the individual probes say.

// Always 200. A probe that reports "the SDK is unusable" has SUCCEEDED —
// that is the answer the caller asked for, and burying it in a 5xx makes
// every client treat a correct diagnosis as a transport failure. The
// verdict is data.usable; monitoring reads the field.
app.MapGet("/v1/probe", async (uint? revision, CancellationToken ct) =>
{
    var (_, payload) = await Probes.RunAsync(revision, workDir, ct);
    return Results.Json(new { ok = true, data = payload });
});

// ---------------------------------------------------------------- sessions

app.MapPost("/v1/sessions", async (OpenReq req, CancellationToken ct) =>
{
    try
    {
        var projectPath = Resolve(req.Project);
        var s = await sessions.OpenAsync(projectPath,
            log => LogixProject.OpenLogixProjectAsync(projectPath, log, ct), ct);
        return Ok(new { session = s.Id, project = s.ProjectPath, openedAt = s.OpenedAt, sha256 = s.Sha256 }, s.Log);
    }
    catch (Exception ex) { return Fail(ex, null); }
});

app.MapGet("/v1/sessions", () => Ok(sessions.All
    .Select(s => new { session = s.Id, project = s.ProjectPath, openedAt = s.OpenedAt, lastUsed = s.LastUsed })
    .ToList(), null));

app.MapDelete("/v1/sessions/{id}", async (string id) =>
    await sessions.CloseAsync(id)
        ? Ok(new { closed = id }, null)
        : Results.NotFound(new { ok = false, error = new { kind = "not_found", message = $"no session {id}" } }));

// ------------------------------------------------- whole-project lifecycle

// convert is the ACD <-> L5X round trip, and it is two SDK calls: Open
// accepts ACD/L5K/L5X and SaveAs writes whichever the extension names
// (§3.1). detailedL5x controls the L5X ExportOptions — References, Context,
// ProductDefinedTypes and IOTags — so `false` is the lean export that
// diffs best.
app.MapPost("/v1/convert", async (ConvertReq req, CancellationToken ct) =>
{
    var log = new CollectingLogger();
    try
    {
        var input = Resolve(req.Input);
        var output = Resolve(req.Output);
        Directory.CreateDirectory(Path.GetDirectoryName(output)!);
        var s = await sessions.OpenAsync(input,
            l => LogixProject.OpenLogixProjectAsync(input, l, ct), ct);
        try
        {
            await s.RunAsync(async p =>
            {
                await p.SaveAsAsync(output, req.Force, req.DetailedL5x, ct);
                return 0;
            }, ct);
            var len = new FileInfo(output).Length;
            return Ok(new { input = req.Input, output = req.Output, bytes = len, detailedL5x = req.DetailedL5x, sha256 = PlanCheck.HashOf(output) }, s.Log);
        }
        finally { await sessions.CloseAsync(s.Id); }
    }
    catch (Exception ex) { return Fail(ex, log); }
});

app.MapPost("/v1/create", async (CreateReq req, CancellationToken ct) =>
{
    var log = new CollectingLogger();
    try
    {
        var target = Resolve(req.Project);
        Directory.CreateDirectory(Path.GetDirectoryName(target)!);
        using var p = await LogixProject.CreateNewProjectAsync(
            target, req.MajorRevision, req.ProcessorType, req.ControllerName, log, ct);
        return Ok(new { project = req.Project, bytes = new FileInfo(target).Length }, log);
    }
    catch (Exception ex) { return Fail(ex, log); }
});

app.MapPost("/v1/sessions/{id}/save", async (string id, SaveReq? req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        if (string.IsNullOrEmpty(req?.Path)) { await s.Project.SaveAsync(ct); return new { saved = s.ProjectPath, sha256 = PlanCheck.HashOf(s.ProjectPath) }; }
        var dest = Resolve(req!.Path!);
        Directory.CreateDirectory(Path.GetDirectoryName(dest)!);
        await s.Project.SaveAsAsync(dest, req.Force, req.DetailedL5x, ct);
        return new { saved = req.Path!, sha256 = PlanCheck.HashOf(dest) };
    }, ct));

// build compiles the user subroutines and caches the binaries in the .ACD,
// so a later download does not recompile. v37+. The target must match the
// controller the project will be downloaded to (emulated vs physical) or
// the compile happens twice.
app.MapPost("/v1/sessions/{id}/build", async (string id, BuildReq? req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var target = ParseEnum(req?.Target, LogixProject.RequestedBuildTarget.DefaultTarget);
        var sw = Stopwatch.StartNew();
        await s.Project.BuildAsync(target, ct);
        return new { target = target.ToString(), elapsedMs = sw.ElapsedMilliseconds };
    }, ct));

app.MapGet("/v1/sessions/{id}/executables", async (string id, CancellationToken ct) =>
    await WithSession(id, async s => new { executables = await s.Project.GetAllExecutablesAsync(ct) }, ct));

// --------------------------------------------------- partial import/export

app.MapPost("/v1/sessions/{id}/partial-export", async (string id, PartialExportReq req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        // The SDK refuses to overwrite; deleting first makes the endpoint
        // idempotent, which is what a re-run of a CI job needs.
        var dest = Resolve(req.Output);
        Directory.CreateDirectory(Path.GetDirectoryName(dest)!);
        if (req.Force && File.Exists(dest)) File.Delete(dest);
        await s.Project.PartialExportToXmlFileAsync(req.XPath, dest, ct);
        return new { xpath = req.XPath, output = req.Output, bytes = new FileInfo(dest).Length };
    }, ct));

// Offline-only. Honours per-node Use="Delete|Create|Update|Overwrite|Ignore",
// so a hand-built L5X is a scripted edit.
app.MapPost("/v1/sessions/{id}/partial-import", async (string id, PartialImportReq req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var collision = ParseEnum(req.Collision, LogixProject.ImportCollisionOptions.OverwriteOnColl);
        // Documented offline-only, but that documentation was wrong once
        // about online imports (logix-sdk-api.md §9): on a session that is
        // online, treat it as a controller write like the other two.
        var file = Resolve(req.File);
        var online = await NotOffline(s, ct);
        if (online) await GuardController(s, ControllerAccess.Write, ct);
        var result = new { xpath = req.XPath, file = req.File, collision = collision.ToString() };
        s.Changing();
        // Online it is a write: it runs to its end and a failure is judged
        // as one (ControllerWriteFault, #1759).
        if (online)
            return await ControllerWrite("partial-import", s, ct, async w =>
            {
                await s.Project.PartialImportFromXmlFileAsync(req.XPath, file, collision, req.ContinueOnErrors, w);
                return result;
            });
        await s.Project.PartialImportFromXmlFileAsync(req.XPath, file, collision, req.ContinueOnErrors, ct);
        return result;
    }, ct));

// ONLINE-CAPABLE. This and import-rungs are the two calls that can change a
// running controller — the finding that corrected logix-sdk-api.md §9.
// onlineOption is ignored offline.
app.MapPost("/v1/sessions/{id}/partial-import-with-target", async (string id, PartialImportTargetReq req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var opt = ParseEnum(req.OnlineOption, LogixProject.PartialImportOption.LeaveEdits);
        var file = Resolve(req.File);
        if (await NotOffline(s, ct)) await GuardController(s, ControllerAccess.Write, ct);
        s.Changing();
        return await ControllerWrite("partial-import-with-target", s, ct, async w =>
        {
            await s.Project.PartialImportWithTargetFromXmlFileAsync(req.XPath, req.TargetName, file, opt, w);
            return new { xpath = req.XPath, targetName = req.TargetName, file = req.File, onlineOption = opt.ToString() };
        });
    }, ct));

// ONLINE-CAPABLE, and the interesting one: a rung range, at a position,
// replacing n existing rungs. onlineOption is the test / accept / assemble
// workflow — LeaveEdits leaves pending edits, AcceptEdits sends them down,
// FinalizeEdits additionally assembles if the controller is in Run.
app.MapPost("/v1/sessions/{id}/import-rungs", async (string id, ImportRungsReq req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var opt = ParseEnum(req.OnlineOption, LogixProject.PartialImportOption.LeaveEdits);
        var file = Resolve(req.File);
        if (await NotOffline(s, ct)) await GuardController(s, ControllerAccess.Write, ct);
        s.Changing();
        return await ControllerWrite("import-rungs", s, ct, async w =>
        {
            var sw = Stopwatch.StartNew();
            await s.Project.PartialImportRungsFromXmlFileAsync(
                req.XPath, req.InsertPosition, req.ReplaceCount, file, opt, w);
            return new
            {
                xpath = req.XPath,
                insertPosition = req.InsertPosition,
                replaceCount = req.ReplaceCount,
                onlineOption = opt.ToString(),
                elapsedMs = sw.ElapsedMilliseconds,
            };
        });
    }, ct));

// ------------------------------------------------------ controller control

// The comm path is checked against an operator-configured allowlist held
// HERE, never supplied by the caller: a pipeline must not be able to name a
// controller nobody blessed. logix-target.md §15.2, gate 2. Setting a path
// reaches no controller, so it is checked as a read; the calls that use it
// check again (GuardController).
app.MapPost("/v1/sessions/{id}/comm-path", async (string id, CommPathReq req, CancellationToken ct) =>
{
    if (commGuard.Refusal(req.Path, ControllerAccess.Read) is { } why) return Forbidden(why);
    return await WithSession(id, async s =>
    {
        await s.Project.SetCommunicationsPathAsync(req.Path, ct);
        return new { commPath = await s.Project.GetCommunicationsPathAsync(ct) };
    }, ct);
});

app.MapGet("/v1/sessions/{id}/state", async (string id, CancellationToken ct) =>
    await WithSession(id, async s => new
    {
        connected = (await s.Project.ReadConnectedStateAsync(ct)).ToString(),
        commPath = await s.Project.GetCommunicationsPathAsync(ct),
    }, ct));

app.MapPost("/v1/sessions/{id}/online", async (string id, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        await GuardController(s, ControllerAccess.Read, ct);
        await s.Project.GoOnlineAsync(ct);
        return new { connected = (await s.Project.ReadConnectedStateAsync(ct)).ToString() };
    }, ct));

app.MapPost("/v1/sessions/{id}/offline", async (string id, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        await s.Project.GoOfflineAsync(ct);
        return new { connected = (await s.Project.ReadConnectedStateAsync(ct)).ToString() };
    }, ct));

app.MapGet("/v1/sessions/{id}/mode", async (string id, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        await GuardController(s, ControllerAccess.Read, ct);
        return new { mode = (await s.Project.ReadControllerModeAsync(ct)).ToString() };
    }, ct));

app.MapPost("/v1/sessions/{id}/mode", async (string id, ModeReq req, HttpRequest http, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var mode = ParseEnum(req.Mode, LogixProject.RequestedControllerMode.Program);
        await GuardController(s, ControllerAccess.Write, ct);
        var check = await DemandPlan(s, req.Expect, ct);
        await ControllerWrite("mode " + mode, s, ct, async w =>
        {
            await s.Project.ChangeControllerModeAsync(mode, w);
            return null;
        }, AuditOf(http));
        // The read-back is a read: a caller that has gone needs no answer.
        return new { mode = (await s.Project.ReadControllerModeAsync(ct)).ToString(), check };
    }, ct));

// A download STOPS the controller and resets tags to project values, and —
// unlike the GUI — the SDK neither changes the mode for you nor checks that
// it is right (§3.4). The mode transition is therefore explicit here, and
// only when the caller asks for it, so nobody stops a line by omission.
app.MapPost("/v1/sessions/{id}/download", async (string id, DownloadReq? req, HttpRequest http, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        await GuardController(s, ControllerAccess.Write, ct);
        var check = await DemandPlan(s, req?.Expect, ct);
        // The whole sequence is one write: a cancel between the mode change
        // and the download would leave the controller stopped with the old
        // program, which is what Echo showed the old agent doing.
        return await ControllerWrite("download", s, ct, async w =>
        {
            var sw = Stopwatch.StartNew();
            if (req?.EnsureProgramMode == true)
            {
                await s.Project.ChangeControllerModeAsync(LogixProject.RequestedControllerMode.Program, w);
                await s.Project.GoOfflineAsync(w);
            }
            await s.Project.DownloadAsync(w);
            return new { downloaded = s.ProjectPath, elapsedMs = sw.ElapsedMilliseconds, check };
        }, AuditOf(http));
    }, ct));

app.MapPost("/v1/upload-to-new", async (UploadToNewReq req, CancellationToken ct) =>
{
    var log = new CollectingLogger();
    try
    {
        if (commGuard.Refusal(req.CommPath, ControllerAccess.Read) is { } why) return Forbidden(why);
        var dest = Resolve(req.Output);
        Directory.CreateDirectory(Path.GetDirectoryName(dest)!);
        // projectFilePath FIRST, then commPath. Reversed, the SDK reports
        // "Invalid file extension" naming the comm path — which is a good
        // error, and still took a live run to notice.
        using var p = await LogixProject.UploadToNewProjectAsync(dest, req.CommPath, log, ct);
        return Ok(new { output = req.Output, bytes = new FileInfo(dest).Length }, log);
    }
    catch (Exception ex) { return Fail(ex, log); }
});

// -------------------------------------------------------------- tag values
//
// Offline reads/writes the value in the project file; online goes to the
// controller and costs ~0.5 s per tag (the SDK's own documentation). Never
// route anything at scan rate through here — that is what eip/ is for.

app.MapPost("/v1/sessions/{id}/tag/get", async (string id, TagGetReq req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var mode = ParseEnum(req.Mode, LogixProject.OperationMode.Offline);
        // Online, the SDK goes to the controller (and goes online for you).
        if (CommGuard.ReachesController(mode.ToString())) await GuardController(s, ControllerAccess.Read, ct);
        object? value = req.Type?.ToUpperInvariant() switch
        {
            "BOOL" => await s.Project.GetTagValueBOOLAsync(req.TagPath, mode),
            "SINT" => await s.Project.GetTagValueSINTAsync(req.TagPath, mode),
            "INT" => await s.Project.GetTagValueINTAsync(req.TagPath, mode),
            "DINT" => await s.Project.GetTagValueDINTAsync(req.TagPath, mode),
            "LINT" => await s.Project.GetTagValueLINTAsync(req.TagPath, mode),
            "USINT" => await s.Project.GetTagValueUSINTAsync(req.TagPath, mode),
            "UINT" => await s.Project.GetTagValueUINTAsync(req.TagPath, mode),
            "UDINT" => await s.Project.GetTagValueUDINTAsync(req.TagPath, mode),
            "ULINT" => await s.Project.GetTagValueULINTAsync(req.TagPath, mode),
            "REAL" => await s.Project.GetTagValueREALAsync(req.TagPath, mode),
            "LREAL" => await s.Project.GetTagValueLREALAsync(req.TagPath, mode),
            "STRING" => await s.Project.GetTagValueSTRINGAsync(req.TagPath, mode),
            _ => throw new ArgumentException($"unsupported tag type '{req.Type}'"),
        };
        return new { tagPath = req.TagPath, type = req.Type, mode = mode.ToString(), value };
    }, ct));

app.MapPost("/v1/sessions/{id}/tag/set", async (string id, TagSetReq req, CancellationToken ct) =>
    await WithSession(id, async s =>
    {
        var mode = ParseEnum(req.Mode, LogixProject.OperationMode.Offline);
        if (CommGuard.ReachesController(mode.ToString())) await GuardController(s, ControllerAccess.Write, ct);
        var v = req.Value;
        s.Changing();
        switch (req.Type?.ToUpperInvariant())
        {
            case "BOOL": await s.Project.SetTagValueBOOLAsync(req.TagPath, mode, v.GetBoolean()); break;
            case "SINT": await s.Project.SetTagValueSINTAsync(req.TagPath, mode, v.GetSByte()); break;
            case "INT": await s.Project.SetTagValueINTAsync(req.TagPath, mode, v.GetInt16()); break;
            case "DINT": await s.Project.SetTagValueDINTAsync(req.TagPath, mode, v.GetInt32()); break;
            case "LINT": await s.Project.SetTagValueLINTAsync(req.TagPath, mode, v.GetInt64()); break;
            case "USINT": await s.Project.SetTagValueUSINTAsync(req.TagPath, mode, v.GetByte()); break;
            case "UINT": await s.Project.SetTagValueUINTAsync(req.TagPath, mode, v.GetUInt16()); break;
            case "UDINT": await s.Project.SetTagValueUDINTAsync(req.TagPath, mode, v.GetUInt32()); break;
            case "ULINT": await s.Project.SetTagValueULINTAsync(req.TagPath, mode, v.GetUInt64()); break;
            case "REAL": await s.Project.SetTagValueREALAsync(req.TagPath, mode, v.GetSingle()); break;
            case "LREAL": await s.Project.SetTagValueLREALAsync(req.TagPath, mode, v.GetDouble()); break;
            case "STRING": await s.Project.SetTagValueSTRINGAsync(req.TagPath, mode, v.GetString() ?? ""); break;
            default: throw new ArgumentException($"unsupported tag type '{req.Type}'");
        }
        return new { tagPath = req.TagPath, type = req.Type, mode = mode.ToString() };
    }, ct));

app.Run();
return 0;

// ParseEnum maps a request string onto an SDK enum, case-insensitively,
// naming the legal values when it cannot — an unrecognised mode should say
// what the modes are, not just "invalid".
static TEnum ParseEnum<TEnum>(string? s, TEnum fallback) where TEnum : struct, Enum
{
    if (string.IsNullOrWhiteSpace(s)) return fallback;
    if (Enum.TryParse<TEnum>(s, ignoreCase: true, out var v)) return v;
    throw new ArgumentException(
        $"unknown {typeof(TEnum).Name} '{s}'; expected one of: {string.Join(", ", Enum.GetNames<TEnum>())}");
}

// ------------------------------------------------------------- request DTOs

record ListIdentityReq(string? Address);
record RouteIdentityReq(string? CommPath);
record OpenReq(string Project);
record CreateReq(string Project, uint MajorRevision, string ProcessorType, string ControllerName);
record ConvertReq(string Input, string Output, bool Force = true, bool DetailedL5x = false);
record SaveReq(string? Path, bool Force = true, bool DetailedL5x = false);
record BuildReq(string? Target);
record PartialExportReq(string XPath, string Output, bool Force = true);
record PartialImportReq(string XPath, string File, string? Collision, bool ContinueOnErrors = false);
record PartialImportTargetReq(string XPath, string TargetName, string File, string? OnlineOption);
record ImportRungsReq(string XPath, uint InsertPosition, uint ReplaceCount, string File, string? OnlineOption);
record CommPathReq(string Path);
record ModeReq(string Mode, Expect? Expect = null);
record DownloadReq(bool EnsureProgramMode = false, Expect? Expect = null);
record UploadToNewReq(string CommPath, string Output);
record TagGetReq(string TagPath, string Type, string? Mode);
record TagSetReq(string TagPath, string Type, string? Mode, JsonElement Value);


// Probes is the licensing check, shared by `logixd probe` and GET /v1/probe.
static class Probes
{
    // What to DO about a failing gate. The detail says what is wrong; this
    // says what to try, in the order worth trying it. Kept beside the gates
    // so the two cannot drift apart.
    static readonly Dictionary<string, string> Remedies = new()
    {
        ["sdk-service"] =
            "Start it: Start-Service LdSdkService. If the service does not exist, the Logix " +
            "Designer SDK is not installed on this machine -- install it, then re-run the probe.",
        ["logix-designer"] =
            "The SDK drives a real Logix Designer installation and cannot work without one. " +
            "Install Studio 5000 Logix Designer v31 or later (v37+ for `build`), then re-run.",
        ["interactive-session"] =
            "Log in at the console of this machine (or over RDP) and restart logixd. " +
            "FactoryTalk authentication does not work from session 0, so the agent runs as an " +
            "interactive scheduled task, not a service -- it will not start until somebody is " +
            "logged in. After a reboot this is the usual reason nothing answers.",
        ["live-sdk-call"] =
            "Work through these in order, because the obvious answer is usually wrong. " +
            "(1) FactoryTalk CONFIGURATION, not licensing, is the common cause: check that " +
            "HKLM\\SOFTWARE\\WOW6432Node\\Rockwell Software\\FactoryTalk has a Directories key, " +
            "and if not, configure the FactoryTalk Local Directory with FTDConfigurationUtility.exe " +
            "(GUI only -- it needs a console or RDP session). " +
            "(2) Check DOTNET_ROOT is NOT set: with it pointing at an x64 .NET, every call that " +
            "needs a FactoryTalk token fails with a bare TimeoutException and nothing in any log, " +
            "because the adapter that authenticates is a 32-bit process. Use DOTNET_ROOT_X64. " +
            "(3) Only then suspect licensing: FTACmdUtility listAvailable, RSsvr.log for the " +
            "feature name, cmu --list-content for CodeMeter. Note that on at least one host the " +
            "SDK is REFUSED the FlexNet feature LDSDK.EXE and opens and saves projects anyway, so " +
            "a denial in RSsvr.log does not by itself explain a failure.",
        ["create-project"] =
            "Informational only -- it does not decide whether the SDK is usable. This call is " +
            "intermittent on some hosts, including in Rockwell's own shipped example, while " +
            "open and save succeed either side of it. If everything above passed, carry on.",
    };
    public static async Task<(bool usable, object payload)> RunAsync(uint? revision, string workDir, CancellationToken ct)
    {
    var gates = new List<object>();

    gates.Add(await Probe("sdk-service", () =>
    {
        var svc = Process.GetProcessesByName("LdSdkServer");
        return Task.FromResult<(bool, string)>((svc.Length > 0,
            svc.Length > 0 ? "LdSdkServer running" : "LdSdkServer is not running"));
    }));

    // WHICH versions are installed decides what a project may be created
    // as, and asking for one that is not installed does not fail cleanly —
    // it times out. So the version is discovered, never assumed.
    var installed = InstalledLogixVersions();
    gates.Add(new
    {
        name = "logix-designer",
        ok = installed.Length > 0,
        detail = installed.Length > 0
            ? "installed: " + string.Join(", ", installed.Select(v => "v" + v))
            : "no Logix Designer found under Studio 5000\\Logix Designer\\ENU",
    });

    // Context for a FactoryTalk token failure, NOT a cause.
    //
    // The theory this gate was added for — "FactoryTalk authentication needs
    // an interactive desktop" — was tested and is FALSE: with a user logged
    // on at the console (explorer.exe in session 1), GetTokenForUserAsync
    // still times out. It is reported anyway because it is the first thing
    // anyone asks about a headless agent, and answering it up front stops
    // the next person spending an hour on it as this one did.
    //
    // What still correlates on the reference host, untested as a cause:
    // token calls succeeded while Logix Designer was open and running, and
    // have failed ever since it was closed.
    var interactive = Process.GetProcessesByName("explorer").Length > 0;
    gates.Add(new
    {
        name = "interactive-session",
        ok = interactive,
        detail = interactive
            ? "a user is logged on at the console"
            : "nobody is logged on at the console (context only — a console session has been " +
              "measured NOT to be sufficient for FactoryTalk token calls, and is not known to be " +
              "necessary either)",
    });

    // The live gate. It must exercise the whole stack — FTSP auth, the gRPC
    // channel, the Logix services for that revision — WITHOUT depending on
    // any string the prober guessed.
    //
    // GetProcessorTypes is that call. The first version of this probe used
    // CreateNewProject with a hard-coded "1756-L85E", and when a parameter
    // is wrong the SDK does not say so: it HANGS until its own timeout, and
    // a TimeoutException reads exactly like a licensing failure. That cost
    // an afternoon and produced a wrong conclusion ("this machine has no
    // activation") while Open and SaveAs were working the whole time.
    //
    // So: ask the SDK what it supports, then — only if it answered — create
    // a project using a name it gave us.
    var rev = revision ?? (installed.Length > 0 ? installed[^1] : 0u);
    string? typesDetail;
    var typesOk = false;
    string? firstType = null;
    var typeCount = 0;
    string? licence = null; // the SDK's words when it refused for want of a licence
    try
    {
        if (rev == 0) throw new InvalidOperationException("no installed Logix Designer version to test with");
        var types = await LogixProject.GetProcessorTypesAsync(rev, ct);
        foreach (var kv in types)
        {
            typeCount++;
            firstType ??= kv.Key;
        }
        typesOk = typeCount > 0;
        typesDetail = typesOk
            ? $"v{rev} offers {typeCount} processor types, e.g. {firstType}"
            : $"v{rev} returned no processor types";
    }
    catch (Exception ex)
    {
        typesDetail = Describe(ex);
        licence ??= Licence.Refusal(ex);
    }
    gates.Add(new { name = "live-sdk-call", ok = typesOk, detail = typesDetail });

    string? liveDetail = null;
    var liveOk = false;
    if (typesOk)
    {
        // NOT Path.GetTempPath(). LdSdkServer runs as a Windows service and
        // creates the project file ITSELF, server-side — so a path under the
        // calling user's profile is one the service cannot write. It does not
        // say so: the call hangs until its own timeout and surfaces as a
        // TimeoutException inside the FactoryTalk login, which reads exactly
        // like an authentication failure. Cost: most of a morning, and a
        // wrong conclusion about the machine's licensing.
        Directory.CreateDirectory(workDir);
        var tmp = Path.Combine(workDir, $"logixd-probe-{Guid.NewGuid():N}.ACD");
        try
        {
            var log = new CollectingLogger();
            using (var p = await LogixProject.CreateNewProjectAsync(tmp, rev, firstType!, "LogixdProbe", log, ct)) { }
            liveOk = true;
            liveDetail = $"created and closed a v{rev} {firstType} project";
        }
        catch (Exception ex)
        {
            liveDetail = Describe(ex);
            licence ??= Licence.Refusal(ex);
        }
        finally
        {
            try { if (File.Exists(tmp)) File.Delete(tmp); } catch { /* best effort */ }
        }
    }
    else
    {
        liveDetail = "skipped — the SDK did not answer the query above";
    }
    // Part of the verdict only when the SDK refused it for want of a licence
    // (#2154): then every open, create and upload a deploy needs fails too.
    // Any other failure here is informational, deliberately. On the
    // reference host CreateNewProject fails intermittently — including in
    // the SDK's own shipped example, on a freshly restarted service, while
    // OpenLogixProject + SaveAs succeed either side of it. Gating "is the
    // SDK usable" on the flakiest call in the API would make the probe lie
    // about a machine that can do real work.
    gates.Add(new { name = "create-project", ok = liveOk, informational = licence is null, detail = liveDetail });

    var usable = typesOk && licence is null;

    // Attach the remedy for anything that failed, so the answer to "now
    // what?" travels with the result instead of living in a guide.
    var annotated = gates.Select(g =>
    {
        var j = JsonSerializer.SerializeToNode(g)!.AsObject();
        var name = j["name"]?.GetValue<string>();
        var ok = j["ok"]?.GetValue<bool>() ?? false;
        if (!ok && licence is not null && name is ("live-sdk-call" or "create-project")) j["remedy"] = Licence.Remedy;
        else if (!ok && name is not null && Remedies.TryGetValue(name, out var r)) j["remedy"] = r;
        return (object)j;
    }).ToList();

    return (usable, (object)new
    {
            usable,
            licence,
            revisionTested = rev,
            installedRevisions = installed,
            gates = annotated,
            hint = usable ? null : licence is not null ? Licence.Remedy :
                "Read the live-* details above before assuming a licence problem. MEASURED on this " +
                "codebase's reference host: the SDK requests the FlexNet feature LDSDK.EXE, is refused " +
                "(\"No such feature exists\"), and opens and saves projects anyway — so a denial in " +
                "RSsvr.log does NOT by itself explain a failure. " +
                "A GetTokenForUserAsync timeout means FactoryTalk authentication, which is " +
                "CONFIGURATION, not licensing: check that HKLM\\SOFTWARE\\WOW6432Node\\Rockwell " +
                "Software\\FactoryTalk has a Directories key, and if it does not, configure the " +
                "FactoryTalk Local Directory with FTDConfigurationUtility.exe (GUI only — it needs a " +
                "console or RDP session). " +
                "Only if live-sdk-call ALSO fails is licensing the likely cause: FTACmdUtility " +
                "listAvailable, RSsvr.log for the feature name, cmu --list-content for CodeMeter. " +
                "flexsvr reports absent and expired features identically.",
    });


    }

    // Describe unwraps the exception chain. A bare "The operation has timed
    // out." is the least useful thing the SDK can say, and the inner frames
    // are where the cause lives — an FTSP token timeout names
    // GetTokenForUserAsync, which is a configuration problem, not a licence.
    static string Describe(Exception ex)
    {
        var parts = new List<string>();
        for (var e = ex; e is not null; e = e.InnerException)
            parts.Add($"{e.GetType().Name}: {e.Message}");
        var where = ex.StackTrace?
            .Split('\n')
            .Select(l => l.Trim())
            .FirstOrDefault(l => l.Contains("RockwellAutomation", StringComparison.Ordinal));
        if (!string.IsNullOrEmpty(where)) parts.Add(where);
        return string.Join(" <- ", parts);
    }

    static async Task<object> Probe(string name, Func<Task<(bool, string)>> f)
    {
        try { var (ok, detail) = await f(); return new { name, ok, detail }; }
        catch (Exception ex) { return new { name, ok = false, detail = ex.Message }; }
    }

    // InstalledLogixVersions reads the Logix Designer major revisions present
    // on this machine, ascending. Creating a project for a revision that is not
    // installed does NOT fail with "version not installed" — it hangs until the
    // SDK's own timeout, which reads like a licensing failure and is not one.
    static uint[] InstalledLogixVersions()
    {
        var root = @"C:\Program Files (x86)\Rockwell Software\Studio 5000\Logix Designer\ENU";
        if (!Directory.Exists(root)) return [];
        return Directory.GetDirectories(root)
            .Select(Path.GetFileName)
            .Where(n => n is not null && n.StartsWith('v'))
            .Select(n => uint.TryParse(n![1..].Split('.')[0], out var v) ? v : 0u)
            .Where(v => v > 0)
            .Distinct()
            .Order()
            .ToArray();
    }
}
