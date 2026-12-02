// The comm-path allowlist, as one decision every controller-touching
// endpoint asks. It knows nothing of the SDK on purpose: the test project
// (tools/logixd.Tests) compiles this file alone, on a machine with no
// Rockwell software, and CI runs it.
//
// Two rules (#1639):
//
//  1. A controller is reached only through a comm path in LOGIXD_COMM_ALLOW.
//     That holds for the path a caller sets (POST /comm-path, upload-to-new)
//     AND for the path stored in the project the session opened, which is
//     what /online, /mode, /download, the online imports and online tag
//     access actually use. Before #1639 only the first was checked, so an
//     ACD uploaded from controller A and opened on an agent allowed only B
//     went online to A.
//  2. An agent with no allowlist that listens on a routable address refuses
//     controller WRITES: nobody named the controllers it may change, and
//     anyone holding the token could name any. Reads, and an agent bound to
//     loopback, keep the old behaviour (an empty list allows everything).

namespace Logixd;

public enum ControllerAccess
{
    /// <summary>Reads the controller: going online, reading the mode or a tag, an upload.</summary>
    Read,
    /// <summary>Changes the controller: a mode change, a download, an online import, a tag write.</summary>
    Write,
}

public sealed class CommGuard
{
    private readonly string[] _allow;
    private readonly bool _loopbackBind;

    public CommGuard(IEnumerable<string> allow, bool loopbackBind)
    {
        _allow = allow.Select(Normalize).Where(p => p.Length > 0).ToArray();
        _loopbackBind = loopbackBind;
    }

    /// <summary>LOGIXD_COMM_ALLOW's comma-separated list.</summary>
    public static string[] Parse(string? env) =>
        (env ?? "").Split(',', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);

    public IReadOnlyList<string> Allowlist => _allow;

    /// <summary>
    /// The one spelling both checks compare. Comm paths are case-insensitive
    /// to the SDK; surrounding blanks and a trailing separator are noise.
    /// </summary>
    public static string Normalize(string? path) => (path ?? "").Trim().TrimEnd('\\', '/');

    public bool InList(string? path)
    {
        var p = Normalize(path);
        return p.Length > 0 && _allow.Contains(p, StringComparer.OrdinalIgnoreCase);
    }

    /// <summary>
    /// Why the agent must not reach the controller at <paramref name="path"/>
    /// for <paramref name="access"/>, or null when it may.
    /// </summary>
    public string? Refusal(string? path, ControllerAccess access)
    {
        if (_allow.Length == 0)
        {
            if (_loopbackBind || access == ControllerAccess.Read) return null;
            var example = Normalize(path) is { Length: > 0 } p ? p : "<comm path>";
            return "this agent has no LOGIXD_COMM_ALLOW and listens on a routable address, so it refuses " +
                   "to change a controller: nobody has named the controllers it may write to. Set " +
                   $"LOGIXD_COMM_ALLOW={example} (comma-separated for more than one) and restart logixd.";
        }
        if (Normalize(path).Length == 0)
            return "the project names no controller (its comm path is empty). Set one that is in this " +
                   "agent's allowlist with POST /v1/sessions/{id}/comm-path.";
        if (!InList(path))
            return $"comm path '{Normalize(path)}' is not in this agent's allowlist ({string.Join(", ", _allow)}). " +
                   "The allowlist is agent-side config (LOGIXD_COMM_ALLOW), not a request parameter; a project " +
                   "uploaded from another controller keeps that controller's path.";
        return null;
    }
}

/// <summary>A controller call the allowlist refused; logixd answers 403.</summary>
public sealed class CommPathRefusedException(string message) : Exception(message);
