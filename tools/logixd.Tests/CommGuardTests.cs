using Logixd;
using Xunit;

// The allowlist decision itself (#1639).
public class CommGuardTests
{
    const string Echo = @"EmulateEthernet\10.0.0.5";
    const string Other = @"AB_ETHIP-1\192.0.2.1";

    static CommGuard Listed(bool loopback = false) => new(new[] { Echo }, loopback);

    [Theory]
    [InlineData(ControllerAccess.Read)]
    [InlineData(ControllerAccess.Write)]
    public void AListedPathIsAllowed(ControllerAccess access) =>
        Assert.Null(Listed().Refusal(Echo, access));

    [Theory]
    [InlineData(@"emulateethernet\10.0.0.5")]   // the SDK treats comm paths case-insensitively
    [InlineData(@"  EmulateEthernet\10.0.0.5 ")] // blanks from an env file or a caller
    [InlineData(@"EmulateEthernet\10.0.0.5\")]  // a trailing separator
    public void TheComparisonIsNormalised(string path) =>
        Assert.Null(Listed().Refusal(path, ControllerAccess.Write));

    [Theory]
    [InlineData(ControllerAccess.Read)]
    [InlineData(ControllerAccess.Write)]
    public void AnUnlistedPathIsRefusedAndNamed(ControllerAccess access)
    {
        var why = Listed().Refusal(Other, access);
        Assert.NotNull(why);
        Assert.Contains(Other, why);
        Assert.Contains("LOGIXD_COMM_ALLOW", why);
    }

    [Fact]
    public void APrefixOfAListedPathIsNotListed() =>
        Assert.NotNull(Listed().Refusal(@"EmulateEthernet\10.0.0", ControllerAccess.Read));

    [Theory]
    [InlineData(null)]
    [InlineData("")]
    [InlineData("  ")]
    public void AProjectWithNoPathIsRefusedWhenAListExists(string? path) =>
        Assert.NotNull(Listed().Refusal(path, ControllerAccess.Read));

    [Theory]
    [InlineData(ControllerAccess.Read)]
    [InlineData(ControllerAccess.Write)]
    public void AnEmptyListOnLoopbackKeepsTheOldBehaviour(ControllerAccess access) =>
        Assert.Null(new CommGuard(Array.Empty<string>(), loopbackBind: true).Refusal(Other, access));

    [Fact]
    public void AnEmptyListOnARoutableBindStillAllowsReads() =>
        Assert.Null(new CommGuard(Array.Empty<string>(), loopbackBind: false).Refusal(Other, ControllerAccess.Read));

    [Fact]
    public void AnEmptyListOnARoutableBindRefusesWritesAndNamesTheFix()
    {
        var why = new CommGuard(Array.Empty<string>(), loopbackBind: false).Refusal(Other, ControllerAccess.Write);
        Assert.NotNull(why);
        Assert.Contains("LOGIXD_COMM_ALLOW", why);
        // The caller chose the path; the fix must not invite pasting it in.
        Assert.DoesNotContain(Other, why);
    }

    [Theory]
    [InlineData("http://127.0.0.1:8188", true)]
    [InlineData("http://localhost:8188", true)]
    [InlineData("http://LOCALHOST:8188", true)]
    [InlineData("http://[::1]:8188", true)]
    [InlineData("http://127.0.0.2:8188", true)]                    // all of 127/8 is loopback
    [InlineData("http://127.0.0.1:8188;http://[::1]:8188", true)]
    [InlineData("http://0.0.0.0:8188", false)]
    [InlineData("http://10.0.0.5:8188", false)]
    [InlineData("http://plc-localhost:8188", false)]               // Kestrel binds every interface for a name
    [InlineData("http://localhost.example.com:8188", false)]
    [InlineData("http://0.0.0.0:8188;http://127.0.0.1:8188", false)] // one routable URL is enough
    [InlineData("http://*:8188", false)]
    [InlineData("http://+:8188", false)]
    [InlineData("not a url", false)]
    [InlineData("", false)]
    [InlineData(null, false)]
    public void LoopbackMeansEveryUrlIsLoopback(string? urls, bool loopback) =>
        Assert.Equal(loopback, CommGuard.IsLoopbackBind(urls));

    [Theory]
    [InlineData("Offline", true)]
    [InlineData("Online", false)]
    [InlineData("Connected", false)]
    [InlineData("Unknown", false)] // fail closed
    [InlineData("offline", false)]
    [InlineData(null, false)]
    public void OnlyExactlyOfflineIsOffline(string? state, bool offline) =>
        Assert.Equal(offline, CommGuard.IsOffline(state));

    [Theory]
    [InlineData("Offline", false)]
    [InlineData("Online", true)]
    [InlineData("7", true)] // an undefined enum value parsed from a number
    [InlineData(null, true)]
    public void TagAccessReachesTheControllerUnlessOffline(string? mode, bool reaches) =>
        Assert.Equal(reaches, CommGuard.ReachesController(mode));

    [Theory]
    [InlineData(null, false)]
    [InlineData("", false)]
    [InlineData("   ", false)]
    [InlineData(@"EmulateEthernet\10.0.0.5", false)]
    [InlineData(",", true)]
    [InlineData(@" , \ ", true)]
    public void AnAllowlistThatNamesNothingIsAConfigError(string? env, bool error) =>
        Assert.Equal(error, CommGuard.ConfigError(env) is not null);

    [Fact]
    public void ParseSplitsAndTrims()
    {
        Assert.Equal(new[] { "A", "B" }, CommGuard.Parse(" A , ,B "));
        Assert.Empty(CommGuard.Parse(null));
        Assert.Empty(new CommGuard(CommGuard.Parse(" , "), false).Allowlist);
    }
}
