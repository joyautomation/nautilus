// PinnedTrusts.cs: the certificate tiad trusted as pinned, per CPU address
// and TIA instance (#2177).
//
// TIA keeps a certificate trust for the life of its instance and asks no
// TLS question again for that CPU, so a later operation's pin would be
// compared with nothing. tiad records the fingerprint it answered Trusted
// as the pinned one, and refuses a later operation in the same instance
// whose pin differs from it, before anything reaches the CPU.
using System;
using System.Collections.Generic;

namespace Tiad
{
    // PinnedTrusts holds, per CPU address, the fingerprint an operation
    // answered trusted-pinned and the TIA instance (its ITia, by
    // reference) it was answered in. A record of another instance counts
    // as none: a new instance trusts nothing. In memory only; the agent's
    // restart forgets everything.
    public sealed class PinnedTrusts
    {
        sealed class Entry
        {
            public object Instance;
            public string Fingerprint, Call, Since;
        }

        readonly object mu = new object();
        readonly Dictionary<string, Entry> byAddress = new Dictionary<string, Entry>(StringComparer.Ordinal);

        // Record notes that call, in instance, trusted fingerprint as the
        // pinned certificate of the CPU at address.
        public void Record(object instance, string address, string fingerprint, string call)
        {
            if (instance == null || string.IsNullOrEmpty(address) || string.IsNullOrEmpty(fingerprint)) return;
            lock (mu)
            {
                byAddress[address] = new Entry { Instance = instance, Fingerprint = fingerprint, Call = call ?? "", Since = DateTime.UtcNow.ToString("o") };
            }
            Log.Line("audit pinned-trust recorded call={0} address={1} fingerprint={2}", call, Json.Quote(address), Json.Quote(fingerprint));
        }

        // Recorded is the fingerprint trusted as pinned for address in
        // instance, "" for none.
        public string Recorded(object instance, string address)
        {
            Entry e;
            lock (mu)
            {
                if (!byAddress.TryGetValue(address ?? "", out e)) return "";
            }
            return ReferenceEquals(e.Instance, instance) ? e.Fingerprint : "";
        }

        // Refusal is null when an operation pinning pin may go online to
        // address in instance, or why not: this instance trusted another
        // certificate for that CPU, and TIA would ride on that trust without
        // asking, so pin would be compared with nothing. No pin, or no
        // record in this instance, refuses nothing.
        public string Refusal(object instance, string address, string pin)
        {
            if (string.IsNullOrEmpty(pin)) return null;
            string had = Recorded(instance, address);
            if (had == "" || string.Equals(had, pin, StringComparison.Ordinal)) return null;
            return "this agent's TIA instance already trusts the certificate SHA-256 " + had + " for the CPU at " + address +
                ", not the pinned " + pin + ": TIA would ride on that trust without asking, so the pin could not be compared. " +
                "Check the CPU's certificate; to trust another one, restart the agent for a TIA instance that trusts nothing; nothing was sent to the CPU";
        }

        // After notes what an operation's online handlers did (use): a
        // pinned trust is recorded; a pin TIA asked no certificate question
        // for gets an audit line that says it was not compared.
        public void After(object instance, string address, LoginUse use)
        {
            if (use == null) return;
            if (use.Pinned != "") Record(instance, address, use.Pinned, use.Call);
            else if (use.TrustCertificate != "" && !use.AskedTls)
            {
                Log.Line("{0}", CertificatePin.NotCompared(use.Call, address, use.TrustCertificate, Recorded(instance, address)));
            }
        }
    }
}
