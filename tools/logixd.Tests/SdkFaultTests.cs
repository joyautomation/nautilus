using Logixd;
using Xunit;

// #1759: an SDK failure that the service or the channel explains is an
// unknown outcome, never the SDK's refusal. The exception classes below
// stand in for Rockwell's (the classifier reads type names only).

public class OperationFailedException : Exception
{
    public OperationFailedException(string m, Exception? inner = null) : base(m, inner) { }
}

public class OperationNotPerformedException : Exception
{
    public OperationNotPerformedException(string m, Exception? inner = null) : base(m, inner) { }
}

public class RpcException : Exception
{
    public RpcException(string m) : base(m) { }
}

public class SdkFaultTests
{
    static readonly int[] Up = { 4242 };

    static (int status, string kind, string message)? Classify(Exception ex, int[]? before, int[]? now) =>
        SdkFault.Classify(SdkFault.Chain(ex), before, now);

    // The 2026-12-06 crash, as logixd got it: an aborted request with
    // nothing under it. While the service is up it is the channel.
    [Fact]
    public void AnAbortedRequestIsInDoubtWhileTheServiceRuns()
    {
        var got = Classify(new OperationFailedException(@"The request was aborted. (C:\logixd-work\x\Skid.ACD)"), Up, Up);
        Assert.NotNull(got);
        Assert.Equal("sdk_aborted", got!.Value.kind);
        Assert.Equal(502, got.Value.status);
        Assert.Contains("The request was aborted", got.Value.message);
    }

    // The same answer once the service has died is the service.
    [Fact]
    public void AFailureWithTheServiceGoneIsServiceStopped()
    {
        var got = Classify(new OperationFailedException("The request was aborted."), Up, Array.Empty<int>());
        Assert.Equal("sdk_service_stopped", got!.Value.kind);
        Assert.Equal(503, got.Value.status);
        Assert.Contains("not running", got.Value.message);
    }

    // Recovery may have restarted the service before logixd looks: a new
    // process is not the one that held the project.
    [Fact]
    public void ARestartedServiceIsServiceStopped()
    {
        var got = Classify(new OperationFailedException("Rung 3 did not verify."), Up, new[] { 5151 });
        Assert.Equal("sdk_service_stopped", got!.Value.kind);
        Assert.Contains("restarted", got.Value.message);
    }

    // A transport exception anywhere in the chain is the channel.
    [Fact]
    public void ATransportExceptionUnderTheSdksIsInDoubt()
    {
        // By its type alone: the message says nothing the texts know.
        var ex = new OperationFailedException("Import failed", new RpcException("stream reset"));
        Assert.Equal("sdk_aborted", Classify(ex, Up, Up)!.Value.kind);
        var grpc = new OperationFailedException("Import failed",
            new Exception("Status(StatusCode=\"Unavailable\", Detail=\"Error starting gRPC call.\")"));
        Assert.Equal("sdk_aborted", Classify(grpc, Up, Up)!.Value.kind);
        Assert.Equal("sdk_aborted", Classify(new OperationNotPerformedException("Could not reach LdSdkService"), Up, Up)!.Value.kind);
        Assert.Equal("sdk_aborted",
            Classify(new OperationNotPerformedException("Unable to complete connection to LdSdkService"), Up, Up)!.Value.kind);
        Assert.Equal("sdk_aborted", Classify(new OperationFailedException("x", new IOException("pipe")), Up, Up)!.Value.kind);
    }

    // The SDK's own refusal, with the same service up, keeps its class:
    // the caller reads it as "did not take".
    [Fact]
    public void ARefusalWithTheServiceUpIsLeftToItsClass()
    {
        Assert.Null(Classify(new OperationFailedException("RxE_INVALID_START_STATE: controller in Run"), Up, Up));
        Assert.Null(Classify(new OperationFailedException("Rung 3 did not verify."), Up, Up));
        // A FileNotFoundException is not the channel (exact names only).
        Assert.Null(Classify(new OperationFailedException("x", new FileNotFoundException("gone")), Up, Up));
    }

    // PIDs that could not be read say nothing; no baseline still catches
    // a service that is not running.
    [Fact]
    public void UnreadablePidsSayNothing()
    {
        Assert.Null(SdkFault.ServiceDown(Up, null));
        Assert.NotNull(SdkFault.ServiceDown(null, Array.Empty<int>()));
        Assert.Null(SdkFault.ServiceDown(null, Up));
        Assert.Null(SdkFault.ServiceDown(new[] { 1, 2 }, new[] { 1, 2, 3 })); // all still there
        Assert.Equal("stopped", SdkFault.ServiceState(Array.Empty<int>()));
        Assert.Equal("running", SdkFault.ServiceState(Up));
        Assert.Equal("unknown", SdkFault.ServiceState(null));
    }

    // A killed LdSdkServer is still listed for a moment after its client
    // saw the call break (Echo, #1759): the second look names the service.
    [Fact]
    public void ABrokenCallLooksAtTheServiceTwice()
    {
        var looks = new Queue<int[]?>(new[] { Up, Array.Empty<int>() });
        var settled = 0;
        var got = SdkFault.Decide(SdkFault.Chain(new OperationNotPerformedException("Unable to complete connection to LdSdkService")),
            Up, () => looks.Dequeue(), () => settled++);
        Assert.Equal("sdk_service_stopped", got!.Value.kind);
        Assert.Equal(1, settled);

        // Still up at the second look: the channel, still fatal.
        looks = new Queue<int[]?>(new[] { Up, Up });
        got = SdkFault.Decide(SdkFault.Chain(new OperationFailedException("The request was aborted.")), Up, () => looks.Dequeue(), () => { });
        Assert.Equal("sdk_aborted", got!.Value.kind);

        // A refusal waits for nothing.
        settled = 0;
        Assert.Null(SdkFault.Decide(SdkFault.Chain(new OperationFailedException("RxE_INVALID_START_STATE")), Up, () => Up, () => settled++));
        Assert.Equal(0, settled);
    }

    [Fact]
    public void TheChainListsEveryCauseOutermostFirst()
    {
        var chain = SdkFault.Chain(new OperationFailedException("outer", new RpcException("inner")));
        Assert.Equal(new[] { "OperationFailedException", "RpcException" }, chain.Select(l => l.Type));
        Assert.Equal("inner", chain[1].Message);
    }

    [Fact]
    public void ANewServerProcessCountsARestart()
    {
        SdkFault.Observe(new[] { 900001 });
        var mid = SdkFault.Restarts;
        SdkFault.Observe(new[] { 900001 });
        SdkFault.Observe(Array.Empty<int>()); // stopped: not a restart yet
        Assert.Equal(mid, SdkFault.Restarts);
        SdkFault.Observe(new[] { 900002 });
        Assert.Equal(mid + 1, SdkFault.Restarts);
    }
}

// Fable on #1766: a controller write is judged by where it failed.
public class SdkWriteFaultTests
{
    static readonly int[] Up = { 4242 };

    static (int status, string kind, string message, bool fatal) Write(Exception ex, Func<int[]?>? pids = null, Action? settle = null) =>
        SdkFault.WriteFault(SdkFault.Chain(ex), Up, pids ?? (() => Up), settle ?? (() => { }));

    // Classes logixd also throws itself are not its refusals inside a
    // write: never conflict, not_found or bad_request (read as "did not
    // take" or "session gone, import again"). ObjectDisposed derives from
    // InvalidOperation.
    [Theory]
    [InlineData(typeof(ObjectDisposedException))]
    [InlineData(typeof(InvalidOperationException))]
    [InlineData(typeof(FileNotFoundException))]
    [InlineData(typeof(ArgumentException))]
    [InlineData(typeof(NullReferenceException))]
    public void ANonSdkExceptionInAWriteIsFatal(Type t)
    {
        var ex = t == typeof(ObjectDisposedException)
            ? new ObjectDisposedException("LogixProject")
            : (Exception)Activator.CreateInstance(t, "x")!;
        var got = Write(ex);
        Assert.True(got.fatal, $"{t.Name}: {got.kind}");
        Assert.DoesNotContain(got.kind, new[] { "conflict", "not_found", "bad_request", "operation_failed" });
    }

    // A crash in words no list knows: the second look finds the service
    // gone. Asked even when nothing in the failure says channel.
    [Fact]
    public void AnUnknownWordingStillLooksAtTheServiceTwice()
    {
        var looks = new Queue<int[]?>(new[] { Up, Array.Empty<int>() });
        var settled = 0;
        var got = Write(new OperationFailedException("Something nobody has seen."), () => looks.Dequeue(), () => settled++);
        Assert.Equal(("sdk_service_stopped", true), (got.kind, got.fatal));
        Assert.Equal(1, settled);
    }

    // The SDK's own refusal, the service up at both looks, keeps its kind.
    [Fact]
    public void AnSdkRefusalInAWriteStaysARefusal()
    {
        var settled = 0;
        var got = Write(new OperationFailedException("RxE_INVALID_START_STATE - Invalid start state."), settle: () => settled++);
        Assert.Equal(("operation_failed", false, 409), (got.kind, got.fatal, got.status));
        Assert.Equal(1, settled);
        Assert.Equal(("operation_not_performed", true), (Write(new OperationNotPerformedException("x")).kind, Write(new OperationNotPerformedException("x")).fatal));
    }

    [Theory]
    [InlineData("Error reading next message. HttpIOException: The response ended prematurely.")]
    [InlineData("incomplete MESSAGE received")]
    public void HttpStreamWordsAreTheChannel(string m) =>
        Assert.Equal("sdk_aborted", Write(new OperationFailedException(m)).kind);

    // A transport class by what it derives from, anywhere in the chain,
    // the later inners of an AggregateException included.
    [Fact]
    public void TransportClassesAreFoundByTheirBases()
    {
        Assert.Equal("sdk_aborted", Write(new OperationFailedException("x", new EndOfStreamException("eof"))).kind);
        var agg = new AggregateException(new Exception("first"), new RpcException("second"));
        Assert.Equal("sdk_aborted", Write(new OperationFailedException("x", agg)).kind);
        // Not a missing file under the SDK's refusal.
        Assert.Equal("operation_failed", Write(new OperationFailedException("x", new FileNotFoundException("gone"))).kind);
    }

    // Any process that held the project gone, even if another remains.
    [Fact]
    public void AnyLostServerProcessIsTheServiceDown() =>
        Assert.NotNull(SdkFault.ServiceDown(new[] { 1, 2 }, new[] { 2, 3 }));
}

// Program.cs links the SDK and cannot be compiled here: its wiring of
// SdkFault is pinned as text, like EndpointGuardTests does.
public class SdkFaultWiringTests
{
    static string Program([System.Runtime.CompilerServices.CallerFilePath] string here = "") =>
        File.ReadAllText(Path.Combine(Path.GetDirectoryName(here)!, "..", "logixd", "Program.cs")).Replace("\r\n", "\n");

    static string Body(string src, string signature)
    {
        var at = src.IndexOf(signature, StringComparison.Ordinal);
        Assert.True(at >= 0, "Program.cs has no " + signature);
        var open = src.IndexOf('{', at);
        var depth = 0;
        for (var i = open; i < src.Length; i++)
        {
            if (src[i] == '{') depth++;
            if (src[i] == '}' && --depth == 0) return src[open..(i + 1)];
        }
        throw new Xunit.Sdk.XunitException("unbalanced " + signature);
    }

    // Every failure is asked of the service and the channel before its
    // class decides, and the answer they give is fatal.
    [Fact]
    public void FailAsksTheServiceBeforeTheClassDecides()
    {
        var fail = Body(Program(), "static IResult Fail(Exception ex, CollectingLogger? log, int[]? before = null)");
        var decide = fail.IndexOf("SdkFault.Decide(", StringComparison.Ordinal);
        var byClass = fail.IndexOf("ex switch", StringComparison.Ordinal);
        Assert.True(decide >= 0 && byClass > decide, "Fail must call SdkFault.Decide before `ex switch`");
        Assert.Contains("fatal = true", fail[decide..byClass]);
        // Reviewed forms: only logixd's own refusals, by exact class, skip
        // the question.
        Assert.Contains("\n    if (!ours && SdkFault.Decide(chain, before ?? SdkFault.CallPids.Value, SdkFault.ServerPids,", fail);
        Assert.Contains("var ours = ex is CommPathRefusedException or PlanMismatchException or ArgumentException\n" +
            "        || ex.GetType() == typeof(FileNotFoundException) || ex.GetType() == typeof(InvalidOperationException);", fail);
        // A write's failure is judged by its origin, first.
        var write = fail.IndexOf("if (ex is ControllerWriteFault { InnerException: { } inner })", StringComparison.Ordinal);
        Assert.True(write >= 0 && write < decide, "Fail must judge a ControllerWriteFault first");
        Assert.Contains("SdkFault.WriteFault(wchain, before ?? SdkFault.CallPids.Value, SdkFault.ServerPids, () => Thread.Sleep(1500));", fail);
        Assert.Contains("fatal = w.fatal", fail);
    }

    // Whatever escapes a controller write is wrapped, never rethrown bare.
    [Fact]
    public void AControllerWriteWrapsWhatEscapesIt()
    {
        var body = Body(Program(), "async Task<object?> ControllerWrite(");
        Assert.Contains("throw new ControllerWriteFault(what, ex);", body);
        Assert.DoesNotContain("throw;", body);
    }

    // A session's failure is judged against the LdSdkServer that opened
    // its project; a call without one against the PIDs when it began.
    [Fact]
    public void SessionsAndCallsCarryTheirBaseline()
    {
        var src = Program();
        Assert.Contains("return Fail(ex, s.Log, s.SdkPids);", Body(src, "async Task<IResult> WithSession("));
        Assert.Contains("SdkFault.CallPids.Value = SdkFault.ServerPids();", src);
        Assert.Contains("before ?? SdkFault.CallPids.Value", src);
        Assert.Contains("sdkService = SdkFault.ServiceState(", Body(src, "app.MapGet(\"/v1/health\""));
    }
}
