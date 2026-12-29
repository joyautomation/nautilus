// Errors.cs: the failures tiad answers with (docs/design/siemens-ide.md section 3.2).
//
// C# 5 only: this source is compiled on the TIA machine by the stock
// .NET Framework csc, which knows nothing newer. No string interpolation,
// no ?., no nameof, no expression-bodied members.

using System;

namespace Tiad
{
    // Kinds are the error.kind values of the envelope. The Go client
    // (siemens/tiad) has the same list.
    public static class Kinds
    {
        public const string BadRequest = "bad_request";
        public const string Unauthorized = "unauthorized";
        public const string NotFound = "not_found";
        public const string Busy = "busy";
        public const string Gate = "gate";
        public const string TargetRefused = "target_refused";
        public const string DecisionRequired = "decision_required";
        public const string Declined = "declined";
        public const string CompileFailed = "compile_failed";
        public const string OperationFailed = "operation_failed";
        // NotCompiled refuses a download of a project changed since its
        // last full compile. Nothing reached TIA.
        public const string NotCompiled = "not_compiled";
        // OutcomeUnknown: a download may have loaded the CPU, or not. The
        // only next step is a compare.
        public const string OutcomeUnknown = "outcome_unknown";
        // DeviceChanged refuses an online call to a CPU whose identity
        // differs from its device pin (section 3.8).
        public const string DeviceChanged = "device_changed";
        // DeviceUnverified refuses an online call to a pinned CPU whose
        // identity tiad cannot read, so the pin cannot be checked.
        public const string DeviceUnverified = "device_unverified";
        // CertificateNotCompared refuses an operation whose pinned
        // certificate was compared with nothing (PinGate, #2218). A
        // download refused with it loaded nothing.
        public const string CertificateNotCompared = "certificate_not_compared";
        // CpuMismatch refuses an apply whose spec does not fit the
        // project's CPU (name, order, firmware) or whose kept devices
        // collide with the spec. Its data holds the project's cpu.
        public const string CpuMismatch = "cpu_mismatch";
        // UncleanSession refuses an apply or a save after an apply or an
        // upload failed part-way on the session: close it without saving.
        public const string UncleanSession = "unclean_session";
        // ForeignBlock refuses a software import whose sources declare a
        // program block that exists outside the import's group: TIA would
        // replace it (Ownership.cs). Nothing was imported.
        public const string ForeignBlock = "foreign_block";
        // FingerprintUnavailable refuses a fingerprint read of a CPU whose
        // access control is on (FingerprintRule, #1336): TIA's fingerprint
        // service would need a blind trust and a password-only logon, which
        // tiad does not send. The message names verify. A deploy or verify
        // reports it as fingerprintUnavailable, never as an error.
        public const string FingerprintUnavailable = "fingerprint_unavailable";
    }

    // TiadException is a failure that becomes an error envelope: its HTTP
    // status, kind and message, and optionally data (the questions of a
    // refused download, the result of a failed compile).
    public sealed class TiadException : Exception
    {
        public readonly int Status;
        public readonly string Kind;
        public readonly bool Fatal;
        public readonly object Payload;

        public TiadException(int status, string kind, string message)
            : this(status, kind, message, null, false)
        {
        }

        public TiadException(int status, string kind, string message, object data, bool fatal)
            : base(message)
        {
            Status = status;
            Kind = kind;
            Payload = data;
            Fatal = fatal;
        }

        // Fmt formats only when there are arguments: a message built by
        // concatenation may hold a { or } of a name, which string.Format
        // would throw on (#1568).
        static string Fmt(string format, object[] args)
        {
            return args == null || args.Length == 0 ? format : string.Format(format, args);
        }

        public static TiadException BadRequest(string format, params object[] args)
        {
            return new TiadException(400, Kinds.BadRequest, Fmt(format, args));
        }

        public static TiadException NotFound(string format, params object[] args)
        {
            return new TiadException(404, Kinds.NotFound, Fmt(format, args));
        }
    }

    // ConfigException is a configuration the agent refuses to start with.
    public sealed class ConfigException : Exception
    {
        public ConfigException(string message) : base(message)
        {
        }
    }
}
