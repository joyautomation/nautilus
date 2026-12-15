using Logixd;
using Xunit;

// The audit entry a download or a mode change names in logixd's log (#1832):
// the caller's words, so capped and stripped of anything that could forge a
// log line.
public class AuditStampTests
{
    [Fact]
    public void AnIdAndAUserAreNamed() =>
        Assert.Equal(" (audit entry 01HZX3, by os:alice)", AuditStamp.Describe("01HZX3", "os:alice"));

    [Fact]
    public void AnIdAloneIsNamed() =>
        Assert.Equal(" (audit entry 01HZX3)", AuditStamp.Describe("01HZX3", null));

    [Theory]
    [InlineData(null)]
    [InlineData("")]
    [InlineData("   ")]
    public void NoIdLogsNothingNotEvenAUser(string? id) =>
        Assert.Equal("", AuditStamp.Describe(id, "os:alice"));

    [Theory]
    [InlineData("a\r\nINFO controller write forged: finished", "a??INFO controller write forged: finished")]
    [InlineData("a\nb", "a?b")]
    [InlineData("a\tb\0c\u007Fd", "a?b?c?d")]
    [InlineData("a\u0085b\u2028c\u2029d", "a?b?c?d")]
    [InlineData("a\u202Eb\u200Bc\u2066d\uFEFFe", "a?b?c?d?e")] // bidi override, zero-width, isolate, BOM
    public void ControlCharactersCannotForgeALine(string raw, string want) =>
        Assert.Equal(want, AuditStamp.Clean(raw, 100));

    [Fact]
    public void NothingSurvivesThatBreaksALine()
    {
        var s = AuditStamp.Describe("id\r\nWARN x", "u\nv");
        Assert.DoesNotContain('\r', s);
        Assert.DoesNotContain('\n', s);
    }

    [Fact]
    public void ValuesAreCapped()
    {
        var id = AuditStamp.Clean(new string('x', 5000), AuditStamp.MaxId)!;
        Assert.Equal(AuditStamp.MaxId + 3, id.Length);
        Assert.EndsWith("...", id);
        var user = AuditStamp.Describe("i", new string('u', 5000));
        Assert.True(user.Length <= " (audit entry i, by )".Length + AuditStamp.MaxUser + 3, user.Length.ToString());
    }

    [Fact]
    public void AValueAtTheCapIsNotCut() =>
        Assert.Equal(new string('x', AuditStamp.MaxId), AuditStamp.Clean(new string('x', AuditStamp.MaxId), AuditStamp.MaxId));

    [Fact]
    public void AnUlidAndAPipelineUserPassWhole() =>
        Assert.Equal(" (audit entry 01J9ZK3M8Q4V6T2R5B7N0W1XYC, by os:ci (github-actions run=42 actor=a))",
            AuditStamp.Describe("01J9ZK3M8Q4V6T2R5B7N0W1XYC", "os:ci (github-actions run=42 actor=a)"));
}
