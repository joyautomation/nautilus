// Licence reads an SDK failure for a missing licence (#2154). A machine whose
// Studio 5000 licence is gone still answers GetProcessorTypes, and refuses
// every open, create and upload with "No valid license", so the probe's
// verdict needs the create call's own words. Only those words: the same call
// also times out now and then on a machine that works, and that must not
// decide anything.
// This file links no Rockwell type, so tools/logixd.Tests compiles it.
// logix/logixd/client.go reads the same words for an older logixd.

namespace Logixd;

public static class Licence
{
    public const string Remedy =
        "The Logix Designer licence on this machine is missing or has expired (a grace period " +
        "ends without a warning here). Activate it in FactoryTalk Activation Manager, check it " +
        "with FTACmdUtility listAvailable, then re-run the probe. Until then every project " +
        "open, create and upload fails.";

    /// <summary>The SDK's own message when a failure is a licence refusal,
    /// from the innermost exception that says it (a wrapper repeats it in
    /// longer words); null when it is not one.</summary>
    public static string? Refusal(Exception ex) =>
        SdkFault.Chain(ex).Select(l => l.Message).LastOrDefault(m =>
            m.Contains("license", StringComparison.OrdinalIgnoreCase) ||
            m.Contains("licence", StringComparison.OrdinalIgnoreCase));
}
