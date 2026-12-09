using Xunit;

// IdentityProbe caps probes in flight with one static semaphore (4, shared by
// ListIdentity and the routed read). xUnit runs test classes in parallel, so
// a probe test running beside another class's probes would be refused with
// "not asked: the agent had 4 probes in flight" (#1569). Every test class that
// drives IdentityProbe.ProbeAsync/RouteAsync joins this collection, which runs
// alone and one class at a time. The cap itself is unchanged.
[CollectionDefinition(IdentityProbes.Name, DisableParallelization = true)]
public sealed class IdentityProbes
{
    public const string Name = "identity-probes";
}
