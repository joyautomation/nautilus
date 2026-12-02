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
        Assert.Contains($"LOGIXD_COMM_ALLOW={Other}", why);
    }

    [Fact]
    public void ParseSplitsAndTrims()
    {
        Assert.Equal(new[] { "A", "B" }, CommGuard.Parse(" A , ,B "));
        Assert.Empty(CommGuard.Parse(null));
        Assert.Empty(new CommGuard(CommGuard.Parse(" , "), false).Allowlist);
    }
}
