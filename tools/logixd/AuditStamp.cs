// The audit entry a controller write belongs to, as the log line says it
// (#1832). nautilus sends the id of the intent entry it journalled and who
// ran the command as request headers on a download and on a mode change;
// logixd copies them into its "controller write ... started/finished/failed"
// lines so a write in this log with no matching entry in the project's
// journal stands out. The values are the CALLER'S words: they are capped and
// stripped of anything that could forge a log line (controls, separators, bidi/format characters), and used for nothing
// else (never for a decision). Like CommGuard.cs this knows nothing of the
// SDK or of ASP.NET: tools/logixd.Tests compiles it alone.

namespace Logixd;

public static class AuditStamp
{
    public const string IdHeader = "X-Nautilus-Audit-Id";
    public const string UserHeader = "X-Nautilus-Audit-User";

    // An entry id is a 26-character ULID; a user is "os:<name>" or a
    // pipeline identity. Past these a value is cut.
    public const int MaxId = 40;
    public const int MaxUser = 200;

    /// <summary>
    /// A header value as one safe line fragment: control characters (CR, LF,
    /// tab, DEL, the C1 range) and Unicode line/paragraph separators become
    /// '?', then it is cut to <paramref name="max"/> characters and ends
    /// with "..." when it was. Blank or missing: null.
    /// </summary>
    public static string? Clean(string? value, int max)
    {
        if (string.IsNullOrWhiteSpace(value)) return null;
        var sb = new System.Text.StringBuilder(Math.Min(value.Length, max + 3));
        foreach (var c in value.Trim())
        {
            if (sb.Length >= max) { sb.Append("..."); break; }
            sb.Append(Unsafe(c) ? '?' : c);
        }
        return sb.ToString();
    }

    // Control characters, line and paragraph separators, and the Unicode
    // format characters (bidi overrides such as U+202E, zero-width marks),
    // which can make a log line read as another.
    static bool Unsafe(char c) =>
        char.IsControl(c) ||
        System.Globalization.CharUnicodeInfo.GetUnicodeCategory(c) is
            System.Globalization.UnicodeCategory.Format or
            System.Globalization.UnicodeCategory.LineSeparator or
            System.Globalization.UnicodeCategory.ParagraphSeparator;

    /// <summary>
    /// What the log line gets after the write's name: " (audit entry ID, by
    /// USER)", or "" when the caller sent no id (an older nautilus, or a
    /// write with no audit entry). A user with no id is not logged: it
    /// names nothing to look up.
    /// </summary>
    public static string Describe(string? id, string? user)
    {
        var i = Clean(id, MaxId);
        if (i is null) return "";
        var u = Clean(user, MaxUser);
        return u is null ? $" (audit entry {i})" : $" (audit entry {i}, by {u})";
    }
}
