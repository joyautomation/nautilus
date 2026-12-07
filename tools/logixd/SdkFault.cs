// SdkFault reads an SDK failure for what it says about the call (#1759).
//
// The SDK's exception classes say less than §7 hoped. OperationFailed is
// meant to be "the operation ran and failed: your parameters or the
// controller's state", a refusal that changed nothing. But on 2026-12-06 a
// crash of the Logix Designer SDK service (LdSdkServer.exe, in Rockwell's
// own keep-alive cleanup) reached logixd as
//
//     OperationFailedException: The request was aborted.
//
// and the next calls as OperationNotPerformedException "Could not reach
// LdSdkService". An aborted request mid online import is not a refusal: the
// import may have taken. So a failure is read two more ways before its
// class decides:
//
//   - the service: LdSdkServer not running now, or not the process that
//     held the session (it died and the service manager restarted it), is
//     sdk_service_stopped;
//   - the channel: an exception whose chain holds a transport error, or
//     whose message is one of the texts the SDK uses for a broken channel,
//     is sdk_aborted.
//
// Both are fatal: nautilus counts a fatal answer to a write as in doubt.
// This file links no Rockwell type (it works on type names), so
// tools/logixd.Tests compiles it.

namespace Logixd;

using System.Diagnostics;

public static class SdkFault
{
    /// <summary>The Logix Designer SDK service's process.</summary>
    public const string ServerProcess = "LdSdkServer";

    /// <summary>LdSdkServer's PIDs when this request began (set by logixd's
    /// middleware); the baseline for a call that has no session.</summary>
    public static readonly AsyncLocal<int[]?> CallPids = new();

    /// <summary>One exception of a failure's chain, outermost first.</summary>
    public sealed record Link(string Type, string Message);

    public static List<Link> Chain(Exception ex)
    {
        var chain = new List<Link>();
        var seen = new HashSet<Exception>(ReferenceEqualityComparer.Instance);
        for (var e = ex; e is not null && chain.Count < 8 && seen.Add(e); e = e.InnerException)
        {
            chain.Add(new Link(e.GetType().Name, e.Message));
            if (e is AggregateException agg && agg.InnerExceptions.Count > 1)
                foreach (var inner in agg.InnerExceptions.Skip(1))
                    chain.Add(new Link(inner.GetType().Name, inner.Message));
        }
        return chain;
    }

    // Exceptions that mean the channel to the service broke, not that the
    // service answered. RpcException is the SDK's gRPC client; the rest are
    // what .NET's HTTP/2 stack and sockets throw under it.
    static readonly string[] TransportTypes =
    {
        "RpcException", "HttpRequestException", "HttpIOException", "IOException",
        "SocketException", "TimeoutException", "TaskCanceledException",
        "OperationCanceledException", "ObjectDisposedException", "WebException",
    };

    // The SDK's own words for a broken channel (its client DLL, and the
    // 2026-12-06 crash). Matched anywhere in any message of the chain.
    static readonly string[] TransportTexts =
    {
        "The request was aborted",
        "Could not reach LdSdkService",
        "Unable to complete connection to LdSdkService",
        "Error starting gRPC call",
        "StatusCode=\"Unavailable\"",
        "StatusCode=\"Cancelled\"",
        "StatusCode=\"Internal\"",
        "StatusCode=\"Unknown\"",
        "StatusCode=\"DeadlineExceeded\"",
        "StatusCode=\"Aborted\"",
    };

    /// <summary>The failure is the channel breaking, not an answer.</summary>
    public static bool BrokeOff(IReadOnlyList<Link> chain) =>
        chain.Any(l => TransportTypes.Contains(l.Type)
            || TransportTexts.Any(t => l.Message.Contains(t, StringComparison.OrdinalIgnoreCase)));

    /// <summary>
    /// What the service's processes say: null when the service is fine for
    /// this call, else why it is not. before is the PIDs of LdSdkServer when
    /// the session opened (or the call began); now is the PIDs at the
    /// failure, null when they could not be read (then nothing is said).
    /// </summary>
    public static string? ServiceDown(IReadOnlyCollection<int>? before, IReadOnlyCollection<int>? now)
    {
        if (now is null) return null;
        if (now.Count == 0)
            return "the Logix Designer SDK service (LdSdkService) is not running: it may have crashed, " +
                   "see the Application event log; Start-Service LdSdkService brings it back";
        if (before is { Count: > 0 } && !before.Any(now.Contains))
            return "the Logix Designer SDK service (LdSdkService) has restarted since this session opened " +
                   "(or this call began): the process that held the project is gone (it may have crashed, " +
                   "see the Application event log)";
        return null;
    }

    /// <summary>LdSdkServer's PIDs now; null if they cannot be read.</summary>
    public static int[]? ServerPids()
    {
        int[] pids;
        try
        {
            var ps = Process.GetProcessesByName(ServerProcess);
            try { pids = ps.Select(p => p.Id).OrderBy(i => i).ToArray(); }
            finally { foreach (var p in ps) p.Dispose(); }
        }
        catch { return null; }
        Observe(pids);
        return pids;
    }

    static readonly object Mu = new();
    static int[] _lastRunning = Array.Empty<int>();
    static int _restarts;

    /// <summary>Counts a running LdSdkServer that shares no PID with the
    /// last one seen: the service died and came back.</summary>
    public static void Observe(int[] pids)
    {
        if (pids.Length == 0) return;
        lock (Mu)
        {
            if (_lastRunning.Length > 0 && !_lastRunning.Any(pids.Contains)) _restarts++;
            _lastRunning = pids;
        }
    }

    /// <summary>Restarts of the service seen since logixd started.</summary>
    public static int Restarts { get { lock (Mu) return _restarts; } }

    /// <summary>The service's state for /v1/health.</summary>
    public static string ServiceState(IReadOnlyCollection<int>? now) =>
        now is null ? "unknown" : now.Count == 0 ? "stopped" : "running";

    /// <summary>
    /// The answer for a failure that the service or the channel explains,
    /// or null to classify it by its class. A failure that a refusal of our
    /// own produced (forbidden, bad_request, not_found) never gets here.
    /// </summary>
    public static (int status, string kind, string message)? Classify(
        IReadOnlyList<Link> chain, IReadOnlyCollection<int>? before, IReadOnlyCollection<int>? now)
    {
        var msg = chain.Count > 0 ? chain[0].Message : "";
        if (ServiceDown(before, now) is { } why)
            return (503, "sdk_service_stopped", why + ". A call already begun may have done part of its work. SDK: " + msg);
        if (BrokeOff(chain))
            return (502, "sdk_aborted",
                "the call to the Logix Designer SDK service broke off before it answered, so whether it " +
                "did anything is unknown. SDK: " + msg);
        return null;
    }

    /// <summary>
    /// Classify, asking the service twice when the channel broke while it
    /// seemed up: a killed LdSdkServer is still listed for a moment after
    /// its client has seen the call break (measured on Echo, #1759), and
    /// the second look names the service, which says what to do about it.
    /// Either answer is fatal; only the kind and the words change.
    /// </summary>
    public static (int status, string kind, string message)? Decide(
        IReadOnlyList<Link> chain, IReadOnlyCollection<int>? before, Func<int[]?> pidsNow, Action settle)
    {
        var got = Classify(chain, before, pidsNow());
        if (got is { kind: "sdk_aborted" })
        {
            settle();
            got = Classify(chain, before, pidsNow()) ?? got;
        }
        return got;
    }
}
