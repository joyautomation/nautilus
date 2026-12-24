# logixd — the Logix Designer SDK, over HTTP

`logixd` is a small agent that runs on a Windows machine with Studio 5000
and the Logix Designer SDK installed, and exposes that SDK as JSON over
HTTP so nautilus can drive a Logix project from anywhere.

## Why it has to exist

The SDK is a gRPC service bound to `127.0.0.1` only, reachable exclusively
through its .NET client (the Python SDK is pythonnet over the same DLL).
There is no remote protocol and no Go binding. See
`docs/design/logix-sdk-api.md` §2.

So the choice is "run everything on Windows" or "put an agent next to the
licence". This is the agent.

## What it adds over calling the SDK directly

All four come from the SDK's own documented behaviour, and all four are
things a caller would otherwise have to get right by itself:

| | |
|---|---|
| **Serialized opens** | The SDK forbids opening two projects at once — a Logix Designer restriction. Operations on *different* open projects still run in parallel. |
| **One writer per project** | The SDK copies the project server-side and leaves your file unlocked, so two savers silently clobber. `logixd` refuses to open a path another session holds. |
| **Events on every reply** | A failed partial import says almost nothing through its exception and a great deal through the SDK's event stream. Both ride along, on success and failure. |
| **A licensing probe that names the gate** | The SDK needs three independent things (FactoryTalk activation, a FlexNet feature, a CodeMeter entitlement) and each fails differently. Whichever fails first masks the others. |

## Packaging: what does NOT work

Before reaching for the obvious simplification, two things were measured on
the reference host and both fail:

| Attempt | Result |
|---|---|
| **Self-contained publish** (`--self-contained`, no .NET SDK or `DOTNET_ROOT` needed) | **Worse.** `create-project` fails whether `DOTNET_ROOT` is set or not. Best explanation: `FtspAdapterLDSDK.exe` is a 32-bit apphost that resolves `hostfxr` **from its own directory**, and a self-contained publish fills that directory with an x64 runtime. Shipping it would ship the trap. |
| **Clearing `DOTNET_ROOT` in-process at startup** so children do not inherit it | **Not sufficient.** The warning fires, the variable is cleared, and the adapter still fails — something upstream of this process's environment carries it. |

**The only configuration verified green end to end is a
framework-dependent build launched with `DOTNET_ROOT_X64` and no plain
`DOTNET_ROOT`.** Ship that.

## Install

From a release, one command in an **elevated** PowerShell does all of it,
including a private .NET 10 SDK when the machine has none:

```powershell
irm https://github.com/joyautomation/nautilus/releases/latest/download/install-logixd.ps1 | iex
```

`install-logixd.ps1` fetches the release's `logixd.zip` (this directory plus a
`VERSION` file, stamped into the build and reported by `GET /v1/health`) and
runs `install.ps1` from it, passing any options through. It is source, never
a binary: the SDK's client package is Rockwell's and is only on the licensed
machine. From a clone:

`install.ps1` does the whole setup and proves it worked. Run it in an
**elevated** PowerShell on the licensed Windows machine:

```powershell
cd tools\logixd
.\install.ps1 -CommAllow 'AB_ETHIP-1\10.0.0.5'          # loopback, port 8188
.\install.ps1 -Listen 0.0.0.0 -Port 8188 -CommAllow 'AB_ETHIP-1\10.0.0.5'  # reachable from your workstation
.\install.ps1 -Uninstall
```

`-CommAllow` names the controllers (comm paths, comma-separated) the agent may
reach. Without it the agent reads from any controller but refuses every
controller write: downloads, mode changes, online edits, online tag writes.

Every controller write is logged at its start and its end
(`controller write download on session ...: started`, then `finished` or
`failed`). When `naut` sends the audit entry it journalled for a download or
a Program-mode change, the lines also name it:
`controller write download on session s1 (audit entry 01J9..., by os:alice): started`.
The id and user come from the `X-Nautilus-Audit-Id` and `X-Nautilus-Audit-User`
request headers; they are capped, stripped of control characters, and used for
nothing but the log, so a write here with no matching entry in the project's
journal stands out. An older `naut` sends neither and the lines read as before.

It runs preflight, builds, mints a token, registers the scheduled task, adds
a firewall rule if it is not on loopback, then starts the agent and prints
the licensing probe gate by gate. Re-running it is an upgrade: the old agent
is stopped first.

It also sets **service recovery on `LdSdkService`**: restart after 5 s, twice,
then nothing; the count resets after a day. The SDK service ships without it,
and it can die on its own (an unhandled exception in its keep-alive cleanup,
#1759), which leaves every call failing until someone starts it. Windows
counts failures until a full day passes without one. On a machine where the
service already failed twice that day, the next failure is past both restarts:
`Start-Service LdSdkService` by hand.

Two things it will not let you get wrong:

- **It refuses to install while `DOTNET_ROOT` is set**, and prints the two
  commands that fix it. A plain `DOTNET_ROOT` pointing at an x64 .NET breaks
  FactoryTalk authentication through the 32-bit `FtspAdapterLDSDK.exe`, and
  the only symptom is a `TimeoutException` that names nothing. Use
  `DOTNET_ROOT_X64`.
- **The token is per install** (`%ProgramData%\logixd\<task>.token`,
  administrators only) and is deleted on uninstall. It is a bearer token for
  a service that can download code to a controller.

`-TaskName` installs a second agent alongside the first without disturbing
it — a second SDK revision on one box, or a test.

### The interactive-session constraint

The agent is registered as an **interactive scheduled task at logon, not a
Windows service**, because FactoryTalk authentication does not work from
session 0. Somebody must be logged in at the console for logixd to run, and
after a reboot it will not come back until they are. That is a property of
the SDK, not of the packaging -- see the section above.

## Build

Requires the .NET 10 SDK and the Logix Designer SDK's NuGet package, which
is **not on nuget.org** — the installer drops it beside its examples, and
`nuget.config` points there.

```powershell
dotnet build -c Release -o C:\logixd-bin
```

### Gotcha: the ASP.NET runtime — and why `DOTNET_ROOT` is the wrong fix

`logixd` needs an x64 .NET with the **ASP.NET Core shared framework**, which
a Rockwell box's default install often lacks (the Rockwell stack is x86). If
it starts with *"The framework 'Microsoft.AspNetCore.App' was not found"*,
point it at one that has it — but use the **architecture-specific**
variable:

```powershell
$env:DOTNET_ROOT_X64 = "C:\dotnet10"      # correct
& C:\dotnet10\dotnet.exe C:\logixd-bin\logixd.dll
```

**Do NOT set plain `DOTNET_ROOT`.** It will appear to work — logixd starts,
health responds, `GetProcessorTypes` returns — and then **every SDK call
that needs a FactoryTalk token fails with a bare
`System.TimeoutException` inside `GetTokenForUserAsync`**, with no message,
no error code, and nothing in any Windows or FactoryTalk log.

The reason: the SDK authenticates by creating a named-pipe server and
launching `FtspAdapterLDSDK.exe`, which is a **32-bit** apphost
(`PE32, Intel 80386`) that COM-interops with FactoryTalk Security. A 32-bit
apphost cannot resolve a runtime from an x64 `DOTNET_ROOT`, so it dies
before connecting the pipe and the client waits out its 5-second timeout.
`DOTNET_ROOT_X64` steers only the x64 host and leaves the adapter alone.

This cost a full session to find, and the failure looks exactly like a
licensing or FactoryTalk configuration problem. See
`docs/design/logix-target.md` §19.5.

## Run

```powershell
$env:LOGIXD_ADDR     = "http://127.0.0.1:8188"   # loopback by default
$env:LOGIXD_TOKEN    = "<a long random string>"  # REQUIRED off loopback
$env:LOGIXD_WORKDIR  = "C:\logixd-work"          # the file sandbox
$env:LOGIXD_COMM_ALLOW = "backplane\0,AB_ETHIP-1\10.0.0.5\Backplane\0"
& C:\dotnet10\dotnet.exe C:\logixd-bin\logixd.dll
```

| Variable | Default | Meaning |
|---|---|---|
| `LOGIXD_ADDR` | `http://127.0.0.1:8188` | Bind address. |
| `LOGIXD_TOKEN` | — | Bearer token. **Binding a non-loopback address without one is refused at startup.** |
| `LOGIXD_WORKDIR` | `C:\logixd-work` | Every path in the API is relative to this, and escaping it is rejected. |
| `LOGIXD_COMM_ALLOW` | empty | Comma-separated comm paths this agent may reach. Agent-side config, never a request parameter. Checked against the path a caller sets **and** the path stored in the opened project, before every controller call. Empty: reads reach any controller, and controller **writes are refused** (on any bind) until it is set. Spell a path in the manifest as it is here: case does not matter, but `/` is not `\`. |
| `LOGIXD_IDLE_MINUTES` | `30` | Idle sessions are closed; a leaked one pins a project server-side. |

### Gotcha: it must survive the shell that started it

A process started from an SSH session dies with that session. Detach it —
a scheduled task, a service wrapper, or:

```powershell
Invoke-CimMethod -ClassName Win32_Process -MethodName Create `
  -Arguments @{ CommandLine = "cmd.exe /c C:\logixd-bin\run-logixd.bat" }
```

**It does not need an interactive desktop session.** That was tested: a
`CreateNewProject` timeout looked like session-0 FactoryTalk trouble, and
running the identical probe from an interactive logon produced the identical
timeout. The cause was a missing activation, not the session.

### Firewall

Off loopback you also need an inbound rule, and it should be scoped:

```powershell
New-NetFirewallRule -DisplayName "logixd 8188" -Direction Inbound -Action Allow `
  -Protocol TCP -LocalPort 8188 -RemoteAddress 100.64.0.0/10
```

## Check it works

```powershell
C:\dotnet10\dotnet.exe C:\logixd-bin\logixd.dll probe     # no port bound; exits 1 if unusable
```

or from anywhere:

```bash
naut logix probe --agent http://host:8188 --token-file logixd.token
```

A probe **always answers 200** — "the SDK is unusable" is the answer you
asked for, not a failure to answer. The verdict is `data.usable`.

### Reading a failed probe

**`No valid license`** from `create-project` means the licence is missing or
has expired: `usable` is false and `licence` holds the SDK's words
(`Licence.cs`). Any other `create-project` failure is informational, because
that call also times out now and then on a machine that works.

A **missing FactoryTalk activation can also show up as a bare
`TimeoutException`**, not as a licence error. Check, in this order:

```powershell
FTACmdUtility listAvailable          # no activations at all?
Get-Content "C:\Users\Public\Documents\Rockwell Automation\Activations\Logs\RSsvr.log" -Tail 40
cmu --list-content                   # CodeMeter, where present
```

`flexsvr` reports *absent* and *expired* features identically, so
`UNSUPPORTED: "..." No such feature exists` means "not licensed here" and
nothing more precise.

## The API

Everything answers the same envelope:

```json
{ "ok": true,  "data": { ... }, "events": [ { "kind": "status", "source": "...", "message": "..." } ] }
{ "ok": false, "error": { "kind": "operation_failed", "message": "...", "type": "OperationFailedException", "fatal": false } }
```

`fatal` is the SDK's own distinction, and callers act on it:
`OperationFailed` means the request or the controller's state was wrong and
you can fix it; `OperationNotPerformed` means the SDK or the channel broke
and the session is dead. `chain` lists the exception and its causes,
outermost first.

The class alone does not settle it (#1759). The Logix Designer SDK service
(`LdSdkService`, process `LdSdkServer.exe`) can die under a call, and the SDK
then reports even a crash as `OperationFailed` ("The request was aborted.").
So before the class decides, logixd checks the service and the channel. Both
answers below are `fatal: true`, and a caller treats a write that gets one as
**in doubt**:

| kind | status | when |
|---|---|---|
| `sdk_service_stopped` | 503 | `LdSdkServer` is not running, or a process that held the session's project is gone (it died and came back). logixd looks again 1.5 s after a broken call, because a killed server is still listed for a moment. |
| `sdk_aborted` | 502 | the service still runs, but the call's channel broke: a transport exception anywhere in the chain, by its class or one it derives from (gRPC, HTTP, socket, I/O but not a missing file, timeout), or the words for that, case ignored ("The request was aborted", "Could not reach LdSdkService", "Unable to complete connection to LdSdkService", "Error reading next message", "The response ended prematurely", gRPC status texts). |

A **controller write** (a mode change, a download, an online import) is
judged by where it failed, not by its class: whatever escapes one is
`ControllerWriteFault`, and logixd asks about the service twice (1.5 s
apart) whatever the failure says, because a crash can surface in words no
list knows. Only the SDK's refusal classes keep their kind in a write:
`OperationFailed` stays `operation_failed` (non-fatal), and
`OperationNotPerformed` stays fatal. Anything else thrown inside a write is
`internal`, fatal: an `ObjectDisposedException`, `InvalidOperationException`
or `FileNotFoundException` from the SDK is never read as logixd's own
`conflict`, `not_found` or `bad_request`.

What stays non-fatal is a bare `OperationFailed` the SDK raises from the
controller's or the project's answer while the service runs. Measured on
Echo: `RxE_INVALID_START_STATE` (a plain download to a controller in Run) and
`RxCL_E_CHANGE_LOG_HAS_WRAPPED` (going online to a project whose change log no
longer matches the controller's). Each refuses the call before it starts.
logixd never restarts the service; `/v1/health` reports `sdkService`
(`running`, `stopped`, `unknown`) and `sdkServiceRestarts`, the times it saw
a new `LdSdkServer` since it started.

| Method | Path | |
|---|---|---|
| GET | `/v1/health` | version, SDK client version, open sessions, the SDK service's state |
| GET | `/v1/probe` | the licensing gates |
| GET | `/v1/linx-config` | the raw FactoryTalk Linx configuration — parsed into comm paths in Go (`logix/logixd/linx.go`), because the agent runs on the machine hardest to test on |
| POST | `/v1/list-identity` | `{"address":"10.0.0.5"}`: one unicast ListIdentity (TCP 44818, 2 s, reply capped at 512 bytes, 4 in flight) and the raw reply, parsed in Go (`logix/logixd/identity.go`). Only an address that is the first hop of a `LOGIXD_COMM_ALLOW` path or, with no list, one FT Linx saved; anything else is 403 (`Identity.cs`) |
| POST | `/v1/route-identity` | `{"commPath":"AB_ETH-1\\10.0.0.5\\Backplane\\2"}`: the identity of the controller at the END of a routed path (#1762): RegisterSession at the first hop, one Unconnected Send carrying Get_Attributes_All on Identity 1 (nothing else, whatever the request), UnRegisterSession; same timeout, cap and slots as list-identity. Raw SendRRData reply, parsed in Go. With a `LOGIXD_COMM_ALLOW` the whole path must be in it; with none, its first hop and every `A\<ip>` hop must be addresses FT Linx saved. Hops: `Backplane\<slot>` and `A\<IPv4>`, 1 to 4; anything else is 403 |
| GET/PUT/DELETE | `/v1/files/{path}` | the work-directory sandbox |
| GET | `/v1/files`, `/v1/workdir` | listing, root |
| POST/GET/DELETE | `/v1/sessions[/{id}]` | open, list, close a project |
| POST | `/v1/create` | new project |
| POST | `/v1/convert` | ACD ↔ L5K ↔ L5X, by extension. Answers the written file's `sha256` |
| POST | `/v1/upload-to-new` | upload a controller into a new project |
| POST | `/v1/sessions/{id}/save` | save, or save-as another format. Answers the written file's `sha256` |
| POST | `/v1/sessions/{id}/build` | compile (v37+) |
| GET | `/v1/sessions/{id}/executables` | every routine and AOI, as XPaths |
| POST | `/v1/sessions/{id}/partial-export` | component → L5X |
| POST | `/v1/sessions/{id}/partial-import` | L5X → project, **offline only** |
| POST | `/v1/sessions/{id}/partial-import-with-target` | component import, **online capable** |
| POST | `/v1/sessions/{id}/import-rungs` | rung range, **online capable** |
| POST/GET | `/v1/sessions/{id}/comm-path`, `/state`, `/online`, `/offline`, `/mode` | controller connection |
| POST | `/v1/sessions/{id}/download` | **stops the controller**. `expect` says what its plan was made on: [checked first](#the-check-before-a-download) |
| POST | `/v1/sessions/{id}/tag/get`, `/tag/set` | one tag, offline or online |

### The online-edit endpoints

`import-rungs` and `partial-import-with-target` take an `onlineOption`:

- `LeaveEdits` — leave the change as pending offline edits (test)
- `AcceptEdits` — accept and send it down to the controller, **without
  assembling**. Accepted edits then lock the program: every later online
  import fails with `XMLSrv_E_PIE_CONTROLLER_EDITS_EXIST_FOR_PROGRAM`, and
  the SDK cannot assemble or cancel them (Studio or a download can).
  nautilus never sends it (`naut logix push --accept` is refused, #1645).
- `FinalizeEdits` — accept, send down, and assemble if the controller is in Run

It is **ignored for an offline import**, which is why `naut logix push`
refuses `--finalize` without a `--comm-path`: otherwise the
option is silently dropped and the command reports success over a change
that never landed.

## Safety posture

- Loopback by default; a routable bind **requires** a token.
- `LOGIXD_COMM_ALLOW` is held here, not passed in — a pipeline cannot name
  a controller the operator has not blessed. It is checked against the comm
  path stored in the project too (#1639): an ACD uploaded from another
  controller keeps that controller's path, and `/online`, `/mode`,
  `/download`, the online imports and online tag access refuse it (403
  `forbidden`) before the SDK is called. With an empty list the agent
  refuses controller writes on any bind, loopback included (a loopback
  agent is often reached through an ssh tunnel), naming the variable to set
  (`install.ps1 -CommAllow`). A set-but-empty list (`","`) and Kestrel
  endpoint configuration are refused at startup. Whether a token is
  required still depends on the bind: any URL in `LOGIXD_ADDR` that is not
  `localhost` or a loopback IP is routable.
  Not covered: opening an **ACD** (any endpoint that opens one, `/convert`
  included) makes the SDK send one CIP ListIdentity datagram (UDP 44818) to
  the controller in its stored comm path, before logixd can read that path.
  It reads nothing and writes nothing; opening an L5X sends nothing
  (measured on Echo, #1639).
- The file sandbox compares the *fully resolved* path against the root, so
  traversal and absolute paths are rejected rather than string-matched.
- `download` never changes the controller mode unless explicitly asked
  (`ensureProgramMode`), because the SDK will happily try and fail, and
  because nobody should stop a line by omission.
- A controller write, once started (`download` with its mode change,
  `POST /mode`, the two online imports), runs to its end on
  `CancellationToken.None`, never the request's token: a caller that goes
  away mid-write does not stop it half-way (#1409). The agent logs
  `controller write ... started` / `finished` / `failed`; the caller
  learns the outcome by uploading. Waiting for the session stays
  cancellable, since nothing is written yet. Closing a session (`DELETE`,
  the idle reaper) waits for the operation in flight: disposing the
  project under a download breaks it half-way. A graceful agent stop waits
  too, within the host's shutdown limit (untested); a killed agent does
  not. A write the SDK never returns from holds its session until the
  agent is restarted.

None of that makes this safe to expose to a plant network. It is an agent
for a trusted host on a trusted link.

## The check before a download

`POST /download` and `POST /mode` may carry `expect`, what the caller's plan
was made on. Right before the write, under the session's lock, logixd compares
it with what is there (`PlanCheck.cs`). Every field is optional:

| Field | Compared with |
|---|---|
| `sha256` | the file, hashed at `POST /v1/sessions` while it was held against writers and the SDK copied it. The SDK never reads the file again |
| `changes` | how many calls changed the open project since: imports and tag writes, failed ones too (not a build, not a comm path) |
| `commPath` | the path stored in the open project; case does not matter, nor `/` or `\` |
| `serial`, `vendor`, `product` | the Identity object of whatever device answers at the end of that path |
| `controller` | the name of the project it holds: class 0x64, instance 1 |
| `state` | `run` or `stopped`, from a controller's Identity status word |

Anything that answers and differs is 409 `plan_mismatch`, every difference in
the message and named in `differs`, and the controller was not asked to change.
With `state: stopped` expected, a controller whose only difference is that it
says it runs is asked again for about 3 s first: it may have been stopped a
moment ago. Anything that does not
answer, or that `expect` leaves out, is no refusal: both calls answer `check`,
with `checked` and `notChecked` (each with why). A request without `expect`
goes as it always did. `/v1/health` says `checksPlan: true`; an older logixd
ignores `expect`.

The two reads are fixed requests (`Identity.cs`), each sent once, only over a
path `/v1/route-identity` would take. A path that ends at its first hop is
asked with ListIdentity, and its project's name is not read. The status
word's values were measured on an emulated 5580 (v38): Run `3060`, Program
`3070`, Test `B060` (stopped); any other counts as not answered. So does any
answer of class 0x64 that is not a Logix name.

What it cannot see: a controller swapped between these reads and the SDK's own
connection, and other logic on the same controller.

## Tests

- `logix/logixd/client_test.go` — the Go client, against a fake agent.
- `tools/logixd.Tests` — the allowlist (`CommGuard.cs`), the check before a
  download (`PlanCheck.cs`) and a scan of
  `Program.cs` that fails when an endpoint reaches a controller without
  asking it, or an SDK call is unclassified. Needs no Rockwell software:
  `dotnet test tools/logixd.Tests` (CI job `logixd-guard`).
- `logix/logixd/integration_test.go` — against a real one:
  - `TestAgent*` needs **no licence** and must pass wherever `logixd` runs.
  - `TestSDK*` asks the probe first and **skips** with the failing gate
    named, so an unlicensed machine reports "skipped", never a red build.

```bash
NAUTILUS_LOGIXD_URL=http://host:8188 NAUTILUS_LOGIXD_TOKEN=... \
  go test ./logix/logixd/ -run 'TestAgent|TestSDK' -v
```

The online-edit test additionally wants `NAUTILUS_LOGIXD_COMM_PATH` and
`NAUTILUS_LOGIXD_PROJECT`. It exports a routine's own rungs and imports them
straight back with `FinalizeEdits`, so the change is a semantic no-op while
the path exercised is the real online-edit cycle.
