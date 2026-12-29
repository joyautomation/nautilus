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
            // Stale: a hardware load ran since, which may have given the
            // CPU another certificate, or TIA trusted one blindly (#2218).
            public bool Stale;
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

        // HardwareLoaded notes that a download which loads the hardware ran
        // to address: it may have replaced the CPU's certificate, so the
        // one trusted before vouches for no later pin (Earlier). Refusal
        // still counts it: TIA keeps that trust until its instance ends.
        public void HardwareLoaded(string address)
        {
            lock (mu)
            {
                Entry e;
                if (byAddress.TryGetValue(address ?? "", out e)) e.Stale = true;
            }
        }

        // BlindlyTrusted notes that TIA trusted a certificate blindly: it may
        // ride on that from now, for any CPU, so what was compared before
        // vouches for no later pin. A pin compared after it does.
        public void BlindlyTrusted()
        {
            lock (mu)
            {
                foreach (Entry e in byAddress.Values) e.Stale = true;
            }
        }

        // IsStale is whether instance trusts a certificate for address that
        // a hardware load may have replaced since.
        public bool IsStale(object instance, string address)
        {
            Entry e;
            lock (mu)
            {
                return byAddress.TryGetValue(address ?? "", out e) && ReferenceEquals(e.Instance, instance) && e.Stale;
            }
        }

        // Earlier is whether an operation in instance already compared pin
        // with what the CPU at address presented, with no hardware load and
        // no blind trust since.
        public bool Earlier(object instance, string address, string pin)
        {
            Entry e;
            lock (mu)
            {
                if (string.IsNullOrEmpty(pin) || !byAddress.TryGetValue(address ?? "", out e)) return false;
                return ReferenceEquals(e.Instance, instance) && !e.Stale && string.Equals(e.Fingerprint, pin, StringComparison.Ordinal);
            }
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
        // for gets an audit line that says so. Whether the pin holds all
        // the same is PinGate's to say.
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

    // PinGate says what one operation's pinned certificate was compared
    // with (#2218). TIA asks no certificate question for a CPU whose
    // certificate it trusts already, so a pin may go through an operation
    // compared with nothing, a stale one too. A pin holds only when
    //   - TIA presented exactly it in this operation (Compared);
    //   - TIA presented exactly it to an earlier operation in this TIA
    //     instance, with no hardware load or blind trust since (Earlier); or
    //   - TIA asked nothing because the project holds the certificate, and
    //     the project's is exactly it (Project).
    // Anything else refuses the operation (Refusal).
    public sealed class PinGate
    {
        // What the reply's certificateCheck says; "" for no pin.
        public const string Compared = "compared", Earlier = "compared-earlier", Project = "compared-project";

        readonly string pin, address, project, unreadable;
        readonly bool earlier, stale, blind;

        // earlier is PinnedTrusts.Earlier, stale its IsStale: pinning another
        // certificate then takes a new instance (PinnedTrusts.Refusal), so
        // the refusal says to restart the agent. project is the SHA-256 of the
        // certificate the TIA project holds for the CPU's communication, ""
        // when it holds none or tiad could not read it (unreadable: why).
        // blind is whether the instance trusted any certificate blindly:
        // TIA may then ask nothing because of that, so the project's
        // certificate says nothing about the CPU's.
        public PinGate(string pin, string address, bool earlier, bool stale, bool blind, string project, string unreadable)
        {
            this.pin = pin ?? "";
            this.address = address ?? "";
            this.earlier = earlier;
            this.stale = stale;
            this.blind = blind;
            this.project = project ?? "";
            this.unreadable = unreadable ?? "";
        }

        // Refused is the error of an operation refused for why. Its kind
        // says nothing was loaded (DeployStatus.Of).
        public static TiadException Refused(string why)
        {
            return new TiadException(409, Kinds.CertificateNotCompared, why);
        }

        // How is what the pin was compared with, "" for nothing (or no
        // pin). use is the operation's, null when it went nowhere online.
        // A certificate question answered no leaves "".
        public string How(LoginUse use)
        {
            if (pin == "") return "";
            if (use != null && use.Pinned == pin) return Compared;
            if (use != null && use.AskedTls) return "";
            if (earlier) return Earlier;
            if (!blind && project == pin) return Project;
            return "";
        }

        // Refusal is null when the pin holds, or there is none; else why
        // the operation is refused and what to do.
        public string Refusal(LoginUse use)
        {
            if (pin == "" || How(use) != "") return null;
            string s = "the pinned certificate SHA-256 " + pin + " was compared with nothing: TIA asked no certificate question going online to " + address +
                ", because it trusts the CPU's certificate already";
            if (blind) return s + " or trusted one blindly in this TIA instance. Close every session (the agent then retires the instance) or restart the agent, then try again";
            if (project != "") return s + ". The TIA project holds the certificate SHA-256 " + project + " for this CPU, not the pinned one. If that is the CPU's certificate, " +
                (stale ? "restart the agent and pin it instead (this TIA instance still trusts the one from before the hardware load, and refuses another pin)" : "pin it instead") + ", or pin none";
            return s + ", and tiad could not read the certificate the TIA project holds for this CPU (" + (unreadable == "" ? "the project holds none" : unreadable) + "). Check the CPU's certificate, then pin none to go on with the one TIA trusts";
        }
    }
}
