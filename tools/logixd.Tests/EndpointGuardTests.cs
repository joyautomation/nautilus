using System.Runtime.CompilerServices;
using System.Text.RegularExpressions;
using Xunit;

// Program.cs cannot be compiled here (it links the Logix Designer SDK), so
// these tests read the agent's sources as text. They make the allowlist
// structural (#1639):
//
//  - every `.XxxAsync(` call in tools/logixd/*.cs, whatever its receiver, is
//    classified: SDK call that reaches a controller, SDK call that does not,
//    or not the SDK; a new one fails until it is classified;
//  - controller calls appear only inside endpoint handlers (app.MapGet/
//    Post/Put/Delete; any other Map verb fails), never in a helper or in
//    another file, so every one is attributable to an endpoint;
//  - in each such endpoint, an awaited guard statement of an exact,
//    reviewed form comes BEFORE the first controller call, with Write
//    access when the endpoint changes the controller;
//  - the guard helpers themselves have their reviewed bodies.
//
// Comments are stripped and line endings normalised before matching.
public class EndpointGuardTests
{
    // SDK calls that reach a controller (SetCommunicationsPath aims the
    // session at one; plain partial import is documented offline-only but
    // is guarded when the session is online, see Program.cs).
    static readonly string[] ControllerCalls =
    {
        "GoOnlineAsync", "ReadControllerModeAsync", "ChangeControllerModeAsync", "DownloadAsync",
        "PartialImportRungsFromXmlFileAsync", "PartialImportWithTargetFromXmlFileAsync", "PartialImportFromXmlFileAsync",
        "UploadToNewProjectAsync", "SetCommunicationsPathAsync",
        "GetTagValue*", "SetTagValue*",
        // Not the SDK, but it sends a packet to a device: the ListIdentity
        // probe (Identity.cs). Its endpoint must check the target first.
        "ProbeAsync",
        // The routed identity read (Identity.cs, #1762): one fixed request
        // through the first hop to the controller at the end of the path.
        "RouteAsync",
    };

    // The socket calls the probe itself makes. They may appear in
    // Identity.cs only: anywhere else they would be a second way onto the
    // network that no guard covers.
    static readonly string[] ProbeCalls = { "ConnectAsync", "ReadExactlyAsync", "WriteAsync" };

    // The ones that change it, and so need ControllerAccess.Write.
    static readonly string[] WriteCalls =
    {
        "ChangeControllerModeAsync", "DownloadAsync",
        "PartialImportRungsFromXmlFileAsync", "PartialImportWithTargetFromXmlFileAsync", "PartialImportFromXmlFileAsync",
        "SetTagValue*",
    };

    // SDK calls that work on the project file or the SDK alone. GoOffline
    // only disconnects; ReadConnectedState and GetCommunicationsPath read the
    // session's own state.
    static readonly string[] OfflineCalls =
    {
        "BuildAsync", "CreateNewProjectAsync", "GetAllExecutablesAsync", "GetCommunicationsPathAsync",
        "GetProcessorTypesAsync", "GoOfflineAsync", "OpenLogixProjectAsync", "PartialExportToXmlFileAsync",
        "ReadConnectedStateAsync", "SaveAsAsync", "SaveAsync",
    };

    // The read of who the controller is, right before a write that carries its
    // plan (PlanCheck.cs). It asks Identity.cs's own rules which paths it may
    // take, and is called by DemandPlan alone, whose body and callers
    // ThePlanIsComparedAfterTheGuardAndBeforeTheWrite pins.
    static readonly string[] PlanReads = { "WhoAsync", "DemandAsync" };

    // Not the SDK: the session store, streams, HTTP, semaphores.
    static readonly string[] NotSdk =
    {
        "CloseAsync", "CopyToAsync", "DisposeAsync", "OpenAsync", "RunAsync", "WaitAsync", "WriteAsJsonAsync",
    };

    // The endpoints that reach a controller today. Kept explicit so a change
    // to the set shows up in review, not only as a passing scan.
    static readonly string[] GuardedRoutes =
    {
        "POST /v1/sessions/{id}/comm-path",
        "POST /v1/sessions/{id}/online",
        "GET /v1/sessions/{id}/mode",
        "POST /v1/sessions/{id}/mode",
        "POST /v1/sessions/{id}/download",
        "POST /v1/upload-to-new",
        "POST /v1/sessions/{id}/partial-import",
        "POST /v1/sessions/{id}/partial-import-with-target",
        "POST /v1/sessions/{id}/import-rungs",
        "POST /v1/sessions/{id}/tag/get",
        "POST /v1/sessions/{id}/tag/set",
        "POST /v1/list-identity",
        "POST /v1/route-identity",
    };

    // The reviewed guard statements, each a whole line. Group "access" is
    // the access the guard asks for.
    static readonly Regex[] GuardForms =
    {
        new(@"^\s*await GuardController\(s, ControllerAccess\.(?<access>Read|Write), ct\);\s*$", RegexOptions.Multiline),
        new(@"^\s*if \(await NotOffline\(s, ct\)\) await GuardController\(s, ControllerAccess\.(?<access>Write), ct\);\s*$", RegexOptions.Multiline),
        // The same, when the endpoint also needs to know it is online (an
        // online partial import runs as a ControllerWrite): the flag is read
        // from NotOffline on the line before, nothing between.
        new(@"^\s*var online = await NotOffline\(s, ct\);\n\s*if \(online\) await GuardController\(s, ControllerAccess\.(?<access>Write), ct\);\s*$", RegexOptions.Multiline),
        new(@"^\s*if \(CommGuard\.ReachesController\(mode\.ToString\(\)\)\) await GuardController\(s, ControllerAccess\.(?<access>Read|Write), ct\);\s*$", RegexOptions.Multiline),
        new(@"^\s*if \(commGuard\.Refusal\(req\.(?:Path|CommPath), ControllerAccess\.(?<access>Read)\) is \{ \} why\) return Forbidden\(why\);\s*$", RegexOptions.Multiline),
        // The ListIdentity target rule (Identity.cs): a read of the device's
        // identity, never of a controller's project.
        new(@"^\s*if \(IdentityProbe\.Refusal\(req\.Address, commGuard\.Allowlist, LinxXml\) is \{ \} why\) return Forbidden\(why\);\s*$", RegexOptions.Multiline),
        // The route-identity rule (Identity.cs): the whole path allowlisted
        // (or its first hop saved by FT Linx), and encodable.
        new(@"^\s*if \(IdentityProbe\.RouteRefusal\(req\.CommPath, commGuard\.Allowlist, LinxXml\) is \{ \} why\) return Forbidden\(why\);\s*$", RegexOptions.Multiline),
    };

    static string Dir([CallerFilePath] string here = "") =>
        Path.GetFullPath(Path.Combine(Path.GetDirectoryName(here)!, "..", "logixd"));

    // Source with comments removed (whole-line // comments, and trailing
    // ones introduced by " // "), CRLF normalised.
    static string Clean(string src)
    {
        src = src.Replace("\r\n", "\n");
        src = Regex.Replace(src, @"/\*.*?\*/", "", RegexOptions.Singleline);
        src = Regex.Replace(src, @"^\s*//.*$", "", RegexOptions.Multiline);
        return Regex.Replace(src, @"\s+//\s.*$", "", RegexOptions.Multiline);
    }

    static string Src(string file) => Clean(File.ReadAllText(Path.Combine(Dir(), file)));

    static IEnumerable<string> SourceFiles() =>
        Directory.GetFiles(Dir(), "*.cs").Select(Path.GetFileName).OfType<string>().OrderBy(f => f);

    static readonly Regex AsyncCall = new(@"\.\s*([A-Z]\w*Async)\s*\(");

    static bool Matches(string method, string pattern) =>
        pattern.EndsWith('*') ? method.StartsWith(pattern[..^1], StringComparison.Ordinal) : method == pattern;

    static bool In(string method, string[] table) => table.Any(p => Matches(method, p));

    static IEnumerable<(int At, string Method)> Calls(string text) =>
        AsyncCall.Matches(text).Select(m => (m.Index, m.Groups[1].Value));

    static readonly Regex MapCall = new(@"\bapp\.(Map\w*)\(");
    static readonly Regex Route = new(@"\Gapp\.Map(Get|Post|Put|Delete)\(""([^""]+)""");

    // Program.cs split into: what precedes the first endpoint, each endpoint
    // handler, and what follows app.Run().
    static (string Before, List<(string Route, string Body)> Endpoints, string After) Split()
    {
        var src = Src("Program.cs");
        var maps = MapCall.Matches(src);
        var run = src.IndexOf("app.Run();", StringComparison.Ordinal);
        Assert.True(maps.Count > 0 && run > 0, "Program.cs has no endpoints or no app.Run()");
        var eps = new List<(string, string)>();
        for (var i = 0; i < maps.Count; i++)
        {
            var start = maps[i].Index;
            var r = Route.Match(src, start);
            Assert.True(r.Success,
                $"app.{maps[i].Groups[1].Value} at offset {start}: only app.MapGet/MapPost/MapPut/MapDelete with a " +
                "literal route are allowed, so every handler is attributable and scanned");
            var end = i + 1 < maps.Count ? maps[i + 1].Index : run;
            eps.Add(($"{r.Groups[1].Value.ToUpperInvariant()} {r.Groups[2].Value}", src[start..end]));
        }
        return (src[..maps[0].Index], eps, src[run..]);
    }

    // The SDK calls that change a controller's program or mode (WriteCalls
    // without the tag writes, which are values, not a write that can be
    // left half done). An endpoint
    // making one runs it through ControllerWrite: it is not cancelled by a
    // caller that goes away, and its failure is judged as a write
    // (ControllerWriteFault, #1759). An offline partial import, the same
    // endpoint, may run outside it.
    static readonly string[] ProgramWriteCalls = WriteCalls.Where(c => !c.StartsWith("SetTagValue")).ToArray();

    [Fact]
    public void EveryControllerWriteRunsThroughControllerWrite()
    {
        var bare = Split().Endpoints
            .Where(e => Calls(e.Body).Any(c => ProgramWriteCalls.Contains(c.Method)) && !e.Body.Contains("ControllerWrite(\""))
            .Select(e => e.Route).ToList();
        Assert.True(bare.Count == 0, "endpoints that change a controller outside ControllerWrite: " + string.Join(", ", bare));
    }

    // The download and the mode change name the caller's audit entry in
    // their log lines (#1832); nothing else does, and nothing decides by it.
    [Fact]
    public void TheDownloadAndTheModeChangeLogTheAuditEntry()
    {
        var eps = Split().Endpoints;
        foreach (var route in new[] { "POST /v1/sessions/{id}/download", "POST /v1/sessions/{id}/mode" })
        {
            var e = eps.Single(x => x.Route == route);
            Assert.Contains("HttpRequest http", e.Body);
            Assert.Contains("AuditOf(http)", e.Body);
        }
        var others = eps.Where(x => x.Body.Contains("AuditOf(") && !x.Route.EndsWith("/download") && !x.Route.EndsWith("/mode"));
        Assert.Empty(others.Select(x => x.Route));
    }

    // A download and a mode change compare their plan right before the write:
    // after the allowlist was asked, before ControllerWrite begins (a refusal
    // inside it would read as a write in doubt), and nowhere else.
    [Fact]
    public void ThePlanIsComparedAfterTheGuardAndBeforeTheWrite()
    {
        var src = Src("Program.cs");
        Assert.Matches(new Regex(
            @"async Task<PlanChecked\?> DemandPlan\(Session s, Expect\? e, CancellationToken ct\)\n\{\n" +
            @"\s*if \(e is null\) return null;\n" +
            @"\s*var path = await s\.Project\.GetCommunicationsPathAsync\(ct\);\n" +
            @"\s*return await PlanCheck\.DemandAsync\(e, s\.Sha256, s\.Changes, path,\n" +
            @"\s*\(\) => IdentityProbe\.WhoAsync\(path, commGuard\.Allowlist, LinxXml, IdentityProbe\.Port, ct\), PlanCheck\.Patience, PlanCheck\.Pause, ct\);\n\}"), src);
        Assert.Single(SourceFiles().SelectMany(f => Calls(Src(f))), c => c.Method == "WhoAsync");
        var eps = Split().Endpoints;
        foreach (var route in new[] { "POST /v1/sessions/{id}/download", "POST /v1/sessions/{id}/mode" })
            Assert.Matches(new Regex(
                @"await GuardController\(s, ControllerAccess\.Write, ct\);\n" +
                @"\s*var check = await DemandPlan\(s, req\??\.Expect, ct\);\n" +
                @"\s*(?:return )?await ControllerWrite\("), eps.Single(x => x.Route == route).Body);
        Assert.Equal(2, eps.Count(x => x.Body.Contains("DemandPlan(")));
    }

    // Every call that changes the open project is counted before it is made,
    // so a plan made on another state of it is refused.
    [Fact]
    public void EveryChangeToTheOpenProjectIsCounted()
    {
        string[] changes = { "PartialImportFromXmlFileAsync", "PartialImportWithTargetFromXmlFileAsync", "PartialImportRungsFromXmlFileAsync", "SetTagValue*" };
        var changing = Split().Endpoints.Where(e => Calls(e.Body).Any(c => In(c.Method, changes))).ToList();
        Assert.Equal(4, changing.Count);
        foreach (var (route, body) in changing)
        {
            var counted = body.IndexOf("s.Changing();", StringComparison.Ordinal);
            Assert.True(counted >= 0 && counted < Calls(body).Where(c => In(c.Method, changes)).Min(c => c.At),
                $"{route} changes the open project without s.Changing() before it");
        }
        Assert.Equal(4, Regex.Matches(Src("Program.cs"), @"s\.Changing\(\);").Count);
    }

    // What naut reads (logix/logixd, pinned in expect_test.go): it words a
    // refusal by "differs", and names what "check" could not compare.
    [Fact]
    public void ARefusalNamesWhatDiffersAndBothCallsSayWhatWasChecked()
    {
        var src = Src("Program.cs");
        Assert.Contains("differs = (ex as PlanMismatchException)?.Differs }", src);
        Assert.Contains("(await s.Project.ReadControllerModeAsync(ct)).ToString(), check };", src);
        Assert.Contains("elapsedMs = sw.ElapsedMilliseconds, check };", src);
    }

    // What is hashed is what the SDK copied: the file is held from before the
    // hash until the open has returned.
    [Fact]
    public void TheFileIsHeldWhileItIsHashedAndOpened()
    {
        // Share-read keeps writers and deletes out on Windows; off it, .NET
        // holds nothing, so only the source can be looked at here.
        Assert.Contains("return new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read);", Src("PlanCheck.cs"));
        Assert.Matches(new Regex(
            @"using var file = PlanCheck\.Hold\(full\);\n\s*var sha256 = PlanCheck\.Hash\(file\);\n\s*var project = await open\(log\);"), Src("Sessions.cs"));
    }

    [Fact]
    public void EveryAsyncCallIsClassified()
    {
        var unclassified = SourceFiles()
            .SelectMany(f => Calls(Src(f)).Select(c => $"{c.Method} ({f})"))
            .Where(c => { var m = c[..c.IndexOf(' ')]; return !In(m, ControllerCalls) && !In(m, OfflineCalls) && !In(m, NotSdk) && !In(m, ProbeCalls) && !In(m, PlanReads); })
            .Distinct().ToList();
        Assert.True(unclassified.Count == 0,
            "logixd calls methods this test does not know: " + string.Join(", ", unclassified) +
            ". Classify each: ControllerCalls (it reaches a controller: guard its endpoint), OfflineCalls, or NotSdk.");
    }

    [Fact]
    public void ControllerCallsAppearOnlyInEndpointHandlers()
    {
        var (before, _, after) = Split();
        var stray = Calls(before + after).Select(c => $"{c.Method} (Program.cs, outside an endpoint)")
            .Concat(SourceFiles().Where(f => f != "Program.cs")
                .SelectMany(f => Calls(Src(f)).Select(c => $"{c.Method} ({f})")))
            .Where(c => In(c[..c.IndexOf(' ')], ControllerCalls))
            .ToList();
        Assert.True(stray.Count == 0,
            "controller calls outside an endpoint handler cannot be checked for a guard: " + string.Join(", ", stray));
    }

    [Fact]
    public void TheEndpointsThatReachAControllerAreTheExpectedOnes()
    {
        var reaching = Split().Endpoints.Where(e => Calls(e.Body).Any(c => In(c.Method, ControllerCalls)))
            .Select(e => e.Route).OrderBy(r => r).ToList();
        Assert.Equal(GuardedRoutes.OrderBy(r => r).ToList(), reaching);
    }

    public static TheoryData<string> Routes()
    {
        var d = new TheoryData<string>();
        foreach (var r in GuardedRoutes) d.Add(r);
        return d;
    }

    [Theory]
    [MemberData(nameof(Routes))]
    public void EachControllerEndpointIsGuardedBeforeItsFirstControllerCall(string route)
    {
        var (_, body) = Split().Endpoints.Single(e => e.Route == route);
        var first = Calls(body).Where(c => In(c.Method, ControllerCalls)).Min(c => c.At);
        var guards = GuardForms.SelectMany(f => f.Matches(body)).Where(m => m.Index < first).ToList();
        Assert.True(guards.Count > 0,
            $"{route}: no reviewed guard statement before its first controller call " +
            "(await GuardController(s, ControllerAccess.X, ct); or one of the reviewed conditional forms)");

        if (Calls(body).Any(c => In(c.Method, WriteCalls)))
            Assert.True(guards.All(g => g.Groups["access"].Value == "Write"),
                $"{route} changes a controller, so its guard must ask for ControllerAccess.Write");
    }

    [Fact]
    public void TheGuardHelpersHaveTheirReviewedBodies()
    {
        var src = Src("Program.cs");
        Assert.Matches(new Regex(
            @"async Task GuardController\(Session s, ControllerAccess access, CancellationToken ct\)\n\{\n" +
            @"\s*var stored = await s\.Project\.GetCommunicationsPathAsync\(ct\);\n" +
            @"\s*if \(commGuard\.Refusal\(stored, access\) is \{ \} why\) throw new CommPathRefusedException\(why\);\n\}"), src);
        Assert.Matches(new Regex(
            @"async Task<bool> NotOffline\(Session s, CancellationToken ct\) =>\n" +
            @"\s*!CommGuard\.IsOffline\(\(await s\.Project\.ReadConnectedStateAsync\(ct\)\)\.ToString\(\)\);"), src);
        Assert.Matches(new Regex(@"static bool Loopback\(string url\) => CommGuard\.IsLoopbackBind\(url\);"), src);
        Assert.Matches(new Regex(
            @"var commGuard = new CommGuard\(CommGuard\.Parse\(commAllowEnv\)\);"), src);
        Assert.Contains("if (CommGuard.ConfigError(commAllowEnv) is { } badAllow)", src);
    }

    // Anything that opens a socket or resolves a name, sync or async, TCP or
    // UDP. Outside Identity.cs it would be a second way onto the network.
    static readonly Regex NetworkUse = new(
        @"\bnew\s+(?:TcpClient|UdpClient|Socket|TcpListener|UdpListener)\s*\(|\bDns\.|" +
        @"\.\s*(?:Connect|ConnectAsync|Send|SendAsync|SendTo|SendToAsync|Receive|ReceiveAsync|ReceiveFrom|BeginConnect|EnableBroadcast)\b");

    [Fact]
    public void SocketCallsAppearOnlyInTheProbe()
    {
        var stray = SourceFiles().Where(f => f != "Identity.cs")
            .SelectMany(f => Calls(Src(f)).Where(c => In(c.Method, ProbeCalls)).Select(c => $"{c.Method} ({f})")
                .Concat(NetworkUse.Matches(Src(f)).Select(m => $"{m.Value.Trim()} ({f})")))
            .ToList();
        Assert.True(stray.Count == 0, "socket use outside Identity.cs reaches the network unguarded: " + string.Join(", ", stray));
    }

    // The probe itself: unicast TCP only, never UDP or a broadcast.
    [Fact]
    public void TheProbeIsUnicastTcpOnly()
    {
        var src = Src("Identity.cs");
        Assert.DoesNotMatch(new Regex(@"UdpClient|EnableBroadcast|Broadcast|SocketType\.Dgram|ProtocolType\.Udp"), src);
        Assert.Single(new Regex(@"new TcpClient\(").Matches(src));
    }

    // The probe's port, timeout, reply cap and concurrency are constants:
    // a request names an address and nothing else.
    [Fact]
    public void TheProbeTakesOnlyAnAddressFromTheRequest()
    {
        var (_, body) = Split().Endpoints.Single(e => e.Route == "POST /v1/list-identity");
        Assert.Contains("IdentityProbe.ProbeAsync(ip, IdentityProbe.Port, ct)", body);
        Assert.Contains("var ip = IdentityProbe.Address(req.Address)!;", body);
        Assert.Matches(new Regex(@"record ListIdentityReq\(string\? Address\);"), Src("Program.cs"));
    }

    // route-identity: the request names a comm path and nothing else. The
    // first hop, the route and the port come from that path and constants,
    // never a service byte or a class from the caller (the request bytes
    // themselves are pinned in IdentityTests).
    [Fact]
    public void TheRouteProbeTakesOnlyACommPathFromTheRequest()
    {
        var (_, body) = Split().Endpoints.Single(e => e.Route == "POST /v1/route-identity");
        Assert.Contains("var ip = IdentityProbe.FirstHop(req.CommPath)!;", body);
        Assert.Contains("IdentityProbe.RouteAsync(ip, IdentityProbe.Port, IdentityProbe.Route(req.CommPath)!, ct)", body);
        Assert.Matches(new Regex(@"record RouteIdentityReq\(string\? CommPath\);"), Src("Program.cs"));
    }

    [Fact]
    public void ARefusalIsAForbiddenAnswer() =>
        Assert.Contains("CommPathRefusedException => (StatusCodes.Status403Forbidden", Src("Program.cs"));
}
