using System.Runtime.CompilerServices;
using System.Text.RegularExpressions;
using Xunit;

// Program.cs cannot be compiled here (it links the Logix Designer SDK), so
// these tests read it as text. They make the allowlist structural (#1639):
//
//  - every SDK call logixd makes is classified as reaching a controller or
//    not, so a new call cannot slip in unclassified;
//  - every endpoint that makes a controller call asks the allowlist first;
//  - every endpoint that CHANGES a controller asks for write access.
//
// A new endpoint, or a new SDK call in an old one, fails here until it is
// guarded or classified.
public class EndpointGuardTests
{
    // SDK calls that reach a controller (or, for SetCommunicationsPath, aim
    // the session at one).
    static readonly string[] ControllerCalls =
    {
        "GoOnlineAsync", "ReadControllerModeAsync", "ChangeControllerModeAsync", "DownloadAsync",
        "PartialImportRungsFromXmlFileAsync", "PartialImportWithTargetFromXmlFileAsync",
        "UploadToNewProjectAsync", "SetCommunicationsPathAsync",
        "GetTagValue*", "SetTagValue*",
    };

    // The ones that change it, and so need ControllerAccess.Write.
    static readonly string[] WriteCalls =
    {
        "ChangeControllerModeAsync", "DownloadAsync",
        "PartialImportRungsFromXmlFileAsync", "PartialImportWithTargetFromXmlFileAsync",
        "SetTagValue*",
    };

    // SDK calls that work on the project file or the SDK alone. Partial
    // import (the plain one) is offline-only per the SDK documentation;
    // GoOffline only disconnects.
    static readonly string[] OfflineCalls =
    {
        "BuildAsync", "CreateNewProjectAsync", "GetAllExecutablesAsync", "GetCommunicationsPathAsync",
        "GetProcessorTypesAsync", "GoOfflineAsync", "OpenLogixProjectAsync", "PartialExportToXmlFileAsync",
        "PartialImportFromXmlFileAsync", "ReadConnectedStateAsync", "SaveAsAsync", "SaveAsync",
    };

    // The endpoints that must be guarded today. Kept explicit so a change to
    // the set shows up in review, not only as a passing scan.
    static readonly string[] GuardedRoutes =
    {
        "POST /v1/sessions/{id}/comm-path",
        "POST /v1/sessions/{id}/online",
        "GET /v1/sessions/{id}/mode",
        "POST /v1/sessions/{id}/mode",
        "POST /v1/sessions/{id}/download",
        "POST /v1/upload-to-new",
        "POST /v1/sessions/{id}/partial-import-with-target",
        "POST /v1/sessions/{id}/import-rungs",
        "POST /v1/sessions/{id}/tag/get",
        "POST /v1/sessions/{id}/tag/set",
    };

    static string Src(string file, [CallerFilePath] string here = "") =>
        File.ReadAllText(Path.Combine(Path.GetDirectoryName(here)!, "..", "logixd", file));

    static readonly Regex SdkCall = new(@"\b(?:s\.Project|LogixProject|project|p)\.([A-Z]\w*Async)\b");

    static bool Matches(string method, string pattern) =>
        pattern.EndsWith('*') ? method.StartsWith(pattern[..^1], StringComparison.Ordinal) : method == pattern;

    static bool In(string method, string[] table) => table.Any(p => Matches(method, p));

    // Each app.MapX("route", ...) handler, up to the next one.
    static IEnumerable<(string Route, string Body)> Endpoints()
    {
        var src = Src("Program.cs");
        var maps = Regex.Matches(src, @"app\.Map(Get|Post|Put|Delete)\(""([^""]+)""");
        for (var i = 0; i < maps.Count; i++)
        {
            var start = maps[i].Index;
            var end = i + 1 < maps.Count ? maps[i + 1].Index : src.IndexOf("app.Run();", start, StringComparison.Ordinal);
            yield return ($"{maps[i].Groups[1].Value.ToUpperInvariant()} {maps[i].Groups[2].Value}", src[start..end]);
        }
    }

    static IEnumerable<string> Calls(string body) =>
        SdkCall.Matches(body).Select(m => m.Groups[1].Value).Distinct();

    [Fact]
    public void EverySdkCallIsClassified()
    {
        var unclassified = new[] { "Program.cs", "Sessions.cs" }
            .SelectMany(f => Calls(Src(f)))
            .Where(m => !In(m, ControllerCalls) && !In(m, OfflineCalls))
            .Distinct().ToList();
        Assert.True(unclassified.Count == 0,
            "logixd calls SDK methods this test does not know: " + string.Join(", ", unclassified) +
            ". Add each to ControllerCalls (it reaches a controller: guard its endpoint) or OfflineCalls.");
    }

    [Fact]
    public void TheEndpointsThatReachAControllerAreTheExpectedOnes()
    {
        var reaching = Endpoints().Where(e => Calls(e.Body).Any(c => In(c, ControllerCalls)))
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
    public void EachControllerEndpointAsksTheAllowlist(string route)
    {
        var (_, body) = Endpoints().Single(e => e.Route == route);
        Assert.True(body.Contains("GuardController(s, ") || body.Contains("commGuard.Refusal("),
            $"{route} reaches a controller without asking the allowlist (GuardController / commGuard.Refusal)");
    }

    [Theory]
    [MemberData(nameof(Routes))]
    public void EachEndpointThatChangesAControllerAsksForWriteAccess(string route)
    {
        var (_, body) = Endpoints().Single(e => e.Route == route);
        if (Calls(body).Any(c => In(c, WriteCalls)))
            Assert.Contains("ControllerAccess.Write", body);
    }

    [Fact]
    public void TheGuardChecksTheProjectsStoredPath()
    {
        var src = Src("Program.cs");
        var at = src.IndexOf("async Task GuardController(", StringComparison.Ordinal);
        Assert.True(at >= 0, "GuardController is gone");
        var body = src[at..src.IndexOf("\n}\n", at, StringComparison.Ordinal)];
        Assert.Contains("s.Project.GetCommunicationsPathAsync(", body);
        Assert.Contains("commGuard.Refusal(stored, access)", body);
        Assert.Contains("throw new CommPathRefusedException", body);
    }

    [Fact]
    public void ARefusalIsAForbiddenAnswer() =>
        Assert.Contains("CommPathRefusedException => (StatusCodes.Status403Forbidden", Src("Program.cs"));
}
