<#
.SYNOPSIS
    Install tiad, the nautilus agent for TIA Portal Openness, on a TIA machine.

.DESCRIPTION
    Builds tiad from source with the machine's stock .NET Framework compiler
    (C# 5; no SDK, no NuGet, no network), then: the Openness group, the
    Openness allowlist entry, the token, an interactive scheduled task, and a
    check with health and probe. Idempotent: re-running it rebuilds and
    upgrades.

    Run it in an ELEVATED Windows PowerShell on the TIA machine, from a copy
    of tools/tiad (it compiles core\ and host\ beside it):

        .\install-tiad.ps1 -NoTia          # installed, but TIA can never start
        .\install-tiad.ps1 -Targets 192.0.2.10
        .\install-tiad.ps1 -Targets 192.0.2.10 -Ui   # TIA's window, viewing only
        .\install-tiad.ps1 -Uninstall

    The verify step calls health and probe only. Neither ever starts TIA, so
    installing costs no trial time. With -NoTia the agent refuses every call
    that needs TIA (the tia gate fails): use it until TIA may start.

    The task runs the agent in a headless console, so no console window
    opens on the desktop; what the agent prints is in the two log files.

    With -Ui (TIAD_UI=1) TIA Portal starts with its user interface on the
    logged-on console desktop, for viewing only: a block can be shown in
    TIA's editor (POST /v1/sessions/{id}/show), and every download is
    refused. Re-run without -Ui to download again: the re-run stops the
    TIA Portal window the old agent started, which would otherwise hold
    the agent's log files open and keep the new agent from starting.

.NOTES
    - tiad.exe never references Siemens.Engineering. The TIA side,
      tiad.Openness.dll, is built against the registered Openness public
      API and loaded on the first call that needs TIA. With -NoTia it is
      not built, and a copy left by an earlier install is removed, so
      nothing installed can start TIA.
    - TIA's Openness allowlist is checked against the exe's path, last write
      time and SHA-256, so the entry is rewritten after every build. That
      the entry spares the consent prompt is verified at the first TIA
      start.
    - Interactive at logon, not a service: TIA and its licence manager are
      expected to want a desktop session, as logixd's SDK does. Someone (or
      autologon) must be logged in at the console.
    - The token is only ever in a file (TIAD_TOKEN_FILE), never on a command
      line or in the runner.
#>
[CmdletBinding()]
param(
    [int]    $Port       = 8190,
    # One IPv4 address: loopback, or this machine's address on a trusted
    # network such as a tailnet. Never 0.0.0.0.
    [string] $Listen     = '127.0.0.1',
    [string] $InstallDir = 'C:\Program Files\tiad',
    [string] $WorkDir    = 'C:\tiad-work',
    # The only CPU addresses tiad may go online or download to (comma separated).
    [string] $Targets    = '',
    # Overridable so a second install does not unregister the first.
    [string] $TaskName   = 'tiad',
    # The PC interface TIA reaches CPUs through (TIAD_PC_INTERFACE), when TIA
    # lists more than one in PN/IE mode.
    [string] $PcInterface = '',
    # Fail the tia gate, and build no tiad.Openness.dll: no call can start
    # TIA (and the trial clock).
    [switch] $NoTia,
    # TIA Portal with its user interface (TIAD_UI=1): viewing only, every
    # download refused.
    [switch] $Ui,
    [switch] $Uninstall
)

$ErrorActionPreference = 'Stop'

function Say  ($m) { Write-Host "  $m" }
function Ok   ($m) { Write-Host "  [ok]   $m" -ForegroundColor Green }
function Warn ($m) { Write-Host "  [warn] $m" -ForegroundColor Yellow }
function Die  ($m) { Write-Host "  [fail] $m" -ForegroundColor Red; exit 1 }

$GroupName    = 'Siemens TIA Openness'
$OpennessKey  = 'SOFTWARE\Siemens\Automation\Openness\21.0'
$PublicApiKey = "$OpennessKey\PublicAPI\21.0.0.0\net48"
$AllowListKey = 'SOFTWARE\Siemens\Automation\Openness\AllowList'
$ExeName      = 'tiad.exe'
$CfgDir       = Join-Path $env:ProgramData 'tiad'
$TokenFile    = Join-Path $CfgDir "$TaskName.token"
$AccessKeyFile = Join-Path $CfgDir "$TaskName.access-key"
$PinsDir      = Join-Path $CfgDir 'pins'
$DeploysDir   = Join-Path $CfgDir 'deploys'
$FwGroup      = "tiad $TaskName"

# The agent runs elevated, so everything it runs, reads or works in is
# writable by Administrators and SYSTEM only: otherwise any local user could
# swap a file under it. Accounts go by SID, never by (localized) name.
$SidAdmins = New-Object Security.Principal.SecurityIdentifier 'S-1-5-32-544'
$SidSystem = New-Object Security.Principal.SecurityIdentifier 'S-1-5-18'
$SidUser   = [Security.Principal.WindowsIdentity]::GetCurrent().User

function OwnerSid ($path) { (Get-Acl -LiteralPath $path).GetOwner([Security.Principal.SecurityIdentifier]) }

function IsReparse ($path) {
    ([IO.File]::GetAttributes($path) -band [IO.FileAttributes]::ReparsePoint) -ne 0
}

# Trusted owners: Administrators, SYSTEM, and the account running this (an
# elevated administrator, which owns what its earlier installs made).
function Trusted ($sid) { $sid -eq $SidAdmins -or $sid -eq $SidSystem -or $sid -eq $SidUser }

# LockedAcl is the security every locked path gets: Administrators the
# owner, and Administrators and SYSTEM the only entries, with inheritance
# from the parent off.
function LockedAcl ([switch] $Dir) {
    if ($Dir) {
        $acl = New-Object Security.AccessControl.DirectorySecurity
        $inherit = [Security.AccessControl.InheritanceFlags]'ContainerInherit, ObjectInherit'
    } else {
        $acl = New-Object Security.AccessControl.FileSecurity
        $inherit = [Security.AccessControl.InheritanceFlags]::None
    }
    $acl.SetOwner($SidAdmins)
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($sid in $SidAdmins, $SidSystem) {
        $acl.AddAccessRule((New-Object Security.AccessControl.FileSystemAccessRule($sid, 'FullControl', $inherit, 'None', 'Allow')))
    }
    return $acl
}

function Lock ($path, [switch] $Dir) {
    Set-Acl -LiteralPath $path -AclObject (LockedAcl -Dir:$Dir)
}

# NotLocked says why path is not exactly as Lock leaves it, or returns
# nothing when it is: not a link, owned by Administrators, protected, and
# only Administrators and SYSTEM.
function NotLocked ($path) {
    if (IsReparse $path) { return "it is a link or junction" }
    $acl = Get-Acl -LiteralPath $path
    if ($acl.GetOwner([Security.Principal.SecurityIdentifier]) -ne $SidAdmins) { return "Administrators do not own it" }
    if (-not $acl.AreAccessRulesProtected) { return "it inherits from its parent" }
    foreach ($r in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
        if ($r.IdentityReference -ne $SidAdmins -and $r.IdentityReference -ne $SidSystem) { return "it grants $($r.IdentityReference)" }
    }
}

# Links counts a file's names (hard links), or returns 0 when it cannot.
function Links ($path) {
    $names = @(& "$env:WINDIR\System32\fsutil.exe" hardlink list $path 2>$null)
    if ($LASTEXITCODE -ne 0) { return 0 }
    return $names.Count
}

# Assert-Tree refuses a tree that holds a link or junction, or anything
# another account owns. It never follows a link.
function Assert-Tree ($root) {
    $todo = New-Object System.Collections.Stack
    $todo.Push($root)
    while ($todo.Count -gt 0) {
        $d = $todo.Pop()
        foreach ($e in [IO.Directory]::EnumerateFileSystemEntries($d)) {
            if (IsReparse $e) { Die "$e is a link or junction: remove it, then re-run" }
            if (-not (Trusted (OwnerSid $e))) { Die "$e is owned by another account: remove it, then re-run" }
            if ([IO.Directory]::Exists($e)) { $todo.Push($e) }
        }
    }
}

# Secure-Dir makes path a directory that only Administrators and SYSTEM can
# change. A new one is created locked, so nobody else ever holds it. An
# existing one must not be a link, nor made by another account. Once
# locked, the directory itself is checked again (it could have been swapped
# for a junction before the lock), and then what is inside, now that nobody
# else can add to it.
function Secure-Dir ($path) {
    if (Test-Path -LiteralPath $path) {
        if (IsReparse $path) { Die "$path is a link or junction: remove it, then re-run" }
        if (-not [IO.Directory]::Exists($path)) { Die "$path is not a directory" }
        if (-not (Trusted (OwnerSid $path))) { Die "$path was made by another account: remove it, then re-run" }
        Lock $path -Dir
    } else {
        [void][IO.Directory]::CreateDirectory($path, (LockedAcl -Dir))
    }
    $why = NotLocked $path
    if ($why) { Die "$path is not locked after locking it ($why): remove it, then re-run" }
    Assert-Tree $path
}

# Remove-Firewall removes every firewall rule of this install, whatever
# port it was made for (and, for the default task, 0.1.0's rule names).
function Remove-Firewall {
    $rules = @(Get-NetFirewallRule -Group $FwGroup -EA SilentlyContinue)
    if ($TaskName -eq 'tiad') { $rules += @(Get-NetFirewallRule -DisplayName 'tiad (*)' -EA SilentlyContinue) }
    foreach ($r in $rules) { Remove-NetFirewallRule -Name $r.Name }
    return $rules.Count
}

# HKLM in the 64-bit view, where TIA writes and reads its keys, whichever
# PowerShell runs this.
function Hklm { [Microsoft.Win32.RegistryKey]::OpenBaseKey('LocalMachine', 'Registry64') }

function RegValue ($key, $name) {
    $k = (Hklm).OpenSubKey($key)
    if (-not $k) { return $null }
    try { return $k.GetValue($name) } finally { $k.Close() }
}

function Assert-Admin {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    if (-not (New-Object Security.Principal.WindowsPrincipal $id).IsInRole(
              [Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Die "run this in an ELEVATED PowerShell: it writes HKLM, registers a task and sets ACLs"
    }
}

# Get-AgentTia lists the TIA Portal processes the agents $agents started,
# their own children included. A TIA started with its window (-Ui) outlives
# its agent, and it holds the agent's log files open (it inherits
# run-tiad.bat's redirections), so the next agent of this task could not
# start. Only processes named Siemens.Automation.Portal are listed.
function Get-AgentTia([int[]] $agents) {
    $all = @(Get-CimInstance Win32_Process -EA SilentlyContinue)
    $found = @()
    $parents = @($agents)
    while ($parents.Count -gt 0) {
        $kids = @($all | Where-Object { $parents -contains [int]$_.ParentProcessId -and $found.ProcessId -notcontains $_.ProcessId })
        $found += $kids
        $parents = @($kids | ForEach-Object { [int]$_.ProcessId })
    }
    @($found | Where-Object { $_.Name -like 'Siemens.Automation.Portal*' })
}

# Stop a running agent of this install, and the TIA Portal it started, and
# wait for its port.
function Stop-Tiad {
    $exe = Join-Path $InstallDir $ExeName
    $agents = @(Get-CimInstance Win32_Process -Filter "Name='$ExeName'" -EA SilentlyContinue |
        Where-Object { $_.ExecutablePath -and $_.ExecutablePath -ieq $exe })
    # Listed before the agent stops: afterwards nothing ties them to it.
    $tia = @(Get-AgentTia @($agents | ForEach-Object { [int]$_.ProcessId }))
    if (Get-ScheduledTask -TaskName $TaskName -EA SilentlyContinue) {
        Stop-ScheduledTask -TaskName $TaskName -EA SilentlyContinue
    }
    $agents | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -EA SilentlyContinue }
    foreach ($t in $tia) {
        # The same process still (a pid can be reused): name and start time.
        $now = Get-CimInstance Win32_Process -Filter "ProcessId=$($t.ProcessId)" -EA SilentlyContinue
        if ($now -and $now.Name -eq $t.Name -and $now.CreationDate -eq $t.CreationDate) {
            Stop-Process -Id $t.ProcessId -Force -EA SilentlyContinue
            Say "stopped TIA Portal (pid $($t.ProcessId)), which the old agent started"
        }
    }
    foreach ($c in @(Get-NetTCPConnection -State Listen -LocalPort $Port -EA SilentlyContinue)) {
        $owner = Get-Process -Id $c.OwningProcess -EA SilentlyContinue
        if ($owner -and $owner.ProcessName -eq 'tiad') {
            Stop-Process -Id $owner.Id -Force -EA SilentlyContinue
        } elseif ($owner) {
            Warn "port $Port is held by $($owner.ProcessName) (pid $($owner.Id)), which is not tiad: not touching it"
        }
    }
    foreach ($i in 1..15) {
        if (-not (Get-NetTCPConnection -State Listen -LocalPort $Port -EA SilentlyContinue)) { return $true }
        Start-Sleep -Milliseconds 400
    }
    return $false
}

# Remove-AllowEntry deletes this install's allowlist entry, and the exe's
# key once no entry is left in it.
function Remove-AllowEntry {
    $exeKey = "$AllowListKey\$ExeName"
    $h = Hklm
    $k = $h.OpenSubKey($exeKey, $true)
    if (-not $k) { return }
    try {
        if ($k.GetSubKeyNames() -contains $TaskName) { $k.DeleteSubKeyTree($TaskName) }
        $left = $k.GetSubKeyNames().Count + $k.GetValueNames().Count
    } finally { $k.Close() }
    if ($left -eq 0) { $h.DeleteSubKey($exeKey) }
}

# ---------------------------------------------------------------- uninstall
if ($Uninstall) {
    Write-Host "`nRemoving tiad`n"
    Assert-Admin
    [void](Stop-Tiad)
    if (Get-ScheduledTask -TaskName $TaskName -EA SilentlyContinue) {
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
        Ok "scheduled task removed"
    }
    Remove-AllowEntry
    Ok "Openness allowlist entry removed"
    $n = Remove-Firewall
    if ($n -gt 0) { Ok "$n firewall rule(s) removed" }
    if (Test-Path $InstallDir) { Remove-Item $InstallDir -Recurse -Force; Ok "$InstallDir removed" }
    # The token grants downloads to a CPU: never leave it behind.
    if (Test-Path $TokenFile) { Remove-Item $TokenFile -Force; Ok "token removed" }
    Say "left alone: $WorkDir, the logs, the device pins ($PinsDir), the deploy record ($DeploysDir) and the access-record key ($AccessKeyFile) in $CfgDir, and the Openness group membership"
    exit 0
}

Write-Host "`nInstalling tiad`n"
Assert-Admin

# ------------------------------------------------------------ 1. preflight
Write-Host "1. Preflight"
$ip = $null
if (-not [Net.IPAddress]::TryParse($Listen, [ref] $ip) -or $ip.AddressFamily -ne 'InterNetwork' -or $ip.ToString() -ne $Listen) {
    Die "-Listen must be one IPv4 address (127.0.0.1, or this machine's address on a trusted network such as a tailnet), not '$Listen'"
}
if ($ip.Equals([Net.IPAddress]::Any)) {
    Die "-Listen 0.0.0.0 listens on every interface: give the one address to listen on"
}
$loopback = [Net.IPAddress]::IsLoopback($ip)
if (-not $loopback -and -not (Get-NetIPAddress -AddressFamily IPv4 -IPAddress $Listen -EA SilentlyContinue)) {
    Die "-Listen $Listen is not an address of this machine"
}
Ok "listening on $Listen"
# It goes into the runner as one cmd variable: nothing cmd would expand.
if ($PcInterface -cnotmatch '^[A-Za-z0-9 ()._#,:/\-]*$') {
    Die "-PcInterface may hold letters, digits, spaces and ()._#,:/\- only"
}
$v = RegValue $OpennessKey 'PortalVersion'
if ($v -ne 'V21') { Die "TIA Portal V21 with Openness is not registered (HKLM\$OpennessKey PortalVersion: '$v')" }
$base = RegValue $PublicApiKey 'Siemens.Engineering.Base'
if (-not $base -or -not (Test-Path $base)) { Die "the Openness V21 net48 public API is not where HKLM\$PublicApiKey says ('$base')" }
Ok "TIA Portal V21, Openness public API at $(Split-Path $base)"

$csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
if (-not (Test-Path $csc)) { Die "the .NET Framework 4 compiler is missing: $csc" }
Ok ".NET Framework compiler at $csc"

$src = $PSScriptRoot
foreach ($d in 'core', 'host') {
    if (-not (Test-Path (Join-Path $src "$d\*.cs"))) { Die "no $d\*.cs beside this script: run it from a copy of tools/tiad" }
}

$user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
if (-not (Get-LocalGroup -Name $GroupName -EA SilentlyContinue)) {
    Die "there is no '$GroupName' group: install TIA Openness"
}
$member = Get-LocalGroupMember -Group $GroupName -EA SilentlyContinue | Where-Object { $_.Name -ieq $user }
if ($member) {
    Ok "$user is in '$GroupName'"
} else {
    Add-LocalGroupMember -Group $GroupName -Member $user
    Warn "added $user to '$GroupName': log off and on before the openness-group gate passes"
}

# ---------------------------------------------------------------- 2. build
Write-Host "`n2. Build"
if (-not (Stop-Tiad)) { Warn "port $Port is still held after stopping the old agent; continuing" }
# The task runs what is here elevated: lock it before building into it.
Secure-Dir $InstallDir
$common = @('/nologo', '/langversion:5', '/warnaserror+', '/r:System.Web.Extensions.dll', '/r:System.Xml.dll')
$core = Join-Path $InstallDir 'tiad-core.dll'
$exe  = Join-Path $InstallDir $ExeName
& $csc @common /target:library "/out:$core" (Join-Path $src 'core\*.cs')
if ($LASTEXITCODE -ne 0) { Die "building tiad-core.dll failed" }
& $csc @common /target:exe "/out:$exe" "/r:$core" (Join-Path $src 'host\*.cs')
if ($LASTEXITCODE -ne 0) { Die "building $ExeName failed" }
Ok "built $exe (C# 5, stock csc)"
$opn = Join-Path $InstallDir 'tiad.Openness.dll'
if ($NoTia) {
    if (Test-Path -LiteralPath $opn) { Remove-Item -LiteralPath $opn -Force }
    Ok "tiad.Openness.dll not built (-NoTia): nothing installed can start TIA"
} else {
    if (-not (Test-Path (Join-Path $src 'openness\*.cs'))) { Die "no openness\*.cs beside this script: run it from a copy of tools/tiad" }
    $api = Split-Path $base
    & $csc @common /target:library "/out:$opn" "/r:$core" "/r:$api\Siemens.Engineering.Base.dll" "/r:$api\Siemens.Engineering.Step7.dll" (Join-Path $src 'openness\*.cs')
    if ($LASTEXITCODE -ne 0) { Die "building tiad.Openness.dll failed" }
    Ok "built $opn against the Openness public API: TIA starts at the first call that needs it"
}

# ------------------------------------------------------ 3. Openness allowlist
Write-Host "`n3. Openness allowlist"
# The Openness allowlist entry TIA requires: the full path, the last write
# time in UTC to the millisecond, and the SHA-256 hash, in base64.
$fi = Get-Item $exe
$stamp = $fi.LastWriteTimeUtc.ToString('yyyy/MM/dd HH:mm:ss.fff', [Globalization.CultureInfo]::InvariantCulture)
$sha = [Security.Cryptography.SHA256]::Create()
$fs = [IO.File]::OpenRead($exe)
try { $hash = [Convert]::ToBase64String($sha.ComputeHash($fs)) } finally { $fs.Close() }
Remove-AllowEntry
$k = (Hklm).CreateSubKey("$AllowListKey\$ExeName\$TaskName")
try {
    $k.SetValue('Path', $fi.FullName, 'String')
    $k.SetValue('DateModified', $stamp, 'String')
    $k.SetValue('FileHash', $hash, 'String')
} finally { $k.Close() }
Ok "HKLM\$AllowListKey\$ExeName\$TaskName names this build"

# ---------------------------------------------------------------- 4. token
Write-Host "`n4. Token"
# The directory is locked before the token is written into it, so the token
# is never readable by anyone else, not even for a moment.
Secure-Dir $CfgDir
if (Test-Path -LiteralPath $TokenFile) {
    # Reuse only a token exactly as this script leaves one: locked (which a
    # token from before 0.1.0's fixes, briefly readable, is not), one name
    # (a hard link would make another file's contents the token), and 64
    # hex characters. Anything else may be known to someone: replace it.
    $why = NotLocked $TokenFile
    if (-not $why -and (Links $TokenFile) -ne 1) { $why = "it has another name (a hard link)" }
    if (-not $why -and [IO.File]::ReadAllText($TokenFile) -cnotmatch '^[0-9a-f]{64}$') { $why = "it is not a token this script wrote" }
    if ($why) {
        Remove-Item -LiteralPath $TokenFile -Force
        Warn "replaced the token file: $why"
    }
}
if (Test-Path -LiteralPath $TokenFile) {
    Ok "reusing the existing token"
} else {
    $b = New-Object byte[] 32
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
    $text = [Text.Encoding]::ASCII.GetBytes((($b | ForEach-Object { $_.ToString('x2') }) -join ''))
    # Created new (never through an existing name) and locked from the start.
    $fs = New-Object IO.FileStream($TokenFile, [IO.FileMode]::CreateNew, [Security.AccessControl.FileSystemRights]::FullControl,
        [IO.FileShare]::None, 4096, [IO.FileOptions]::None, (LockedAcl))
    try { $fs.Write($text, 0, $text.Length) } finally { $fs.Close() }
    Ok "generated a new token"
}
$why = NotLocked $TokenFile
if ($why) { Die "the token file is not locked ($why)" }
Ok "token at $TokenFile (Administrators and SYSTEM only; the agent runs elevated)"
# The access-record key signs tiad's record of the Full access password it
# set in a project. It is kept across reinstalls (and an uninstall), like
# the pins: a new key makes every earlier record another key's. Locked and
# checked like the token; anything else is replaced, which only costs the
# records (fullAccessRecordOnly re-records them).
if (Test-Path -LiteralPath $AccessKeyFile) {
    $why = NotLocked $AccessKeyFile
    if (-not $why -and (Links $AccessKeyFile) -ne 1) { $why = "it has another name (a hard link)" }
    if (-not $why -and [IO.File]::ReadAllText($AccessKeyFile) -cnotmatch '^[0-9a-f]{64}$') { $why = "it is not a key this script wrote" }
    if ($why) {
        Remove-Item -LiteralPath $AccessKeyFile -Force
        Warn "replaced the access-record key: $why (earlier records now read as another key's)"
    }
}
if (Test-Path -LiteralPath $AccessKeyFile) {
    Ok "reusing the existing access-record key"
} else {
    $b = New-Object byte[] 32
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
    $text = [Text.Encoding]::ASCII.GetBytes((($b | ForEach-Object { $_.ToString('x2') }) -join ''))
    $fs = New-Object IO.FileStream($AccessKeyFile, [IO.FileMode]::CreateNew, [Security.AccessControl.FileSystemRights]::FullControl,
        [IO.FileShare]::None, 4096, [IO.FileOptions]::None, (LockedAcl))
    try { $fs.Write($text, 0, $text.Length) } finally { $fs.Close() }
    Ok "generated a new access-record key"
}
$why = NotLocked $AccessKeyFile
if ($why) { Die "the access-record key is not locked ($why)" }

# --------------------------------------------------------------- 5. runner
Write-Host "`n5. Scheduled task"
# The elevated agent writes projects here: nobody else may plant a file or
# a junction in it.
Secure-Dir $WorkDir
# The device pins decide which CPU the agent trusts: locked like the token,
# outside the work dir, and never wiped, so a reinstall (which is also how
# the agent restarts) keeps every pin.
Secure-Dir $PinsDir
Ok "device pins in $PinsDir (kept across reinstalls)"
# The deploy record says what each CPU was loaded with: every deploy's
# project archive and the journal. Locked like the pins, outside the work
# dir, and never wiped.
Secure-Dir $DeploysDir
Ok "deploy record in $DeploysDir (kept across reinstalls)"
$bat = Join-Path $InstallDir 'run-tiad.bat'
$noTiaLine = if ($NoTia) { 'set TIAD_NO_TIA=1' } else { 'set TIAD_NO_TIA=' }
$uiLine = if ($Ui) { 'set TIAD_UI=1' } else { 'set TIAD_UI=' }
@"
@echo off
rem Written by install-tiad.ps1. The token is in TIAD_TOKEN_FILE, never here.
set TIAD_ADDR=http://${Listen}:${Port}
set TIAD_TOKEN=
set TIAD_TOKEN_FILE=$TokenFile
set TIAD_ACCESS_KEY_FILE=$AccessKeyFile
set TIAD_WORKDIR=$WorkDir
set TIAD_PINS_DIR=$PinsDir
set TIAD_DEPLOYS_DIR=$DeploysDir
set TIAD_TARGETS=$Targets
$noTiaLine
$uiLine
set "TIAD_PC_INTERFACE=$PcInterface"
set TIAD_EXIT_ON_STDIN=
set TIAD_EXIT_WITH_CONSOLE=1
cd /d "$InstallDir"
"$exe" >> "$CfgDir\$TaskName.out.log" 2>> "$CfgDir\$TaskName.err.log"
"@ | Set-Content -Path $bat -Encoding ascii

if (Get-ScheduledTask -TaskName $TaskName -EA SilentlyContinue) {
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
}
# Highest: HttpListener binds without a urlacl for an administrator.
# A headless console: an interactive task's cmd.exe otherwise opens a
# window on the desktop, on top of TIA's with -Ui. No window is ever made
# (nothing flashes, and no hidden show state reaches TIA), the runner's
# redirections still fill the logs, and the task lasts as long as the agent. Stopping the task ends only
# conhost.exe, so the agent watches it and ends too (TIAD_EXIT_WITH_CONSOLE).
$action    = New-ScheduledTaskAction  -Execute "$env:WINDIR\System32\conhost.exe" -Argument "--headless `"$env:WINDIR\System32\cmd.exe`" /c `"$bat`""
$trigger   = New-ScheduledTaskTrigger -AtLogOn -User $user
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Highest
$settings  = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero)
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
    -Description 'nautilus tiad: TIA Portal Openness agent' | Out-Null
$mode = if ($NoTia) { 'TIA starts disabled (-NoTia)' } else { 'TIA may start' }
if ($Ui) { $mode += '; TIA shows its window (-Ui): viewing only, downloads refused' }
Ok "task '$TaskName' registered (interactive, at logon, as $user; $mode)"

# ------------------------------------------------------------- 6. firewall
Write-Host "`n6. Firewall"
# Every rule of this install goes first, whatever port it was made for, so a
# reinstall on loopback leaves nothing open.
$n = Remove-Firewall
if ($n -gt 0) { Say "removed $n earlier firewall rule(s)" }
if ($loopback) {
    Say "loopback only: no firewall rule"
} else {
    New-NetFirewallRule -DisplayName "tiad $TaskName ($Port)" -Group $FwGroup -Direction Inbound -Action Allow -Protocol TCP `
        -LocalAddress $Listen -LocalPort $Port -Profile Private,Domain | Out-Null
    Warn "opened TCP ${Listen}:$Port (Private, Domain). This agent can DOWNLOAD to a CPU: keep it off untrusted networks"
}

# --------------------------------------------------------------- 7. verify
Write-Host "`n7. Verify (health and probe only: neither starts TIA)"
Start-ScheduledTask -TaskName $TaskName
$hdr = @{ Authorization = "Bearer $((Get-Content -LiteralPath $TokenFile -Raw).Trim())" }
# The address it listens on: on a tailnet address, 127.0.0.1 never answers.
$agent = "http://${Listen}:$Port"
$up = $false
foreach ($i in 1..20) {
    Start-Sleep -Seconds 1
    try { $h = Invoke-RestMethod "$agent/v1/health" -Headers $hdr -TimeoutSec 5; $up = $true; break } catch { }
}
if (-not $up) {
    Warn "tiad did not answer on $agent. Is someone logged in at the console? An interactive task starts only then."
    Say  "logs: $CfgDir\$TaskName.out.log and $CfgDir\$TaskName.err.log"
    # A log another process holds open makes run-tiad.bat fail before
    # tiad starts: most likely a TIA Portal an earlier agent started.
    foreach ($l in @("$CfgDir\$TaskName.out.log", "$CfgDir\$TaskName.err.log")) {
        try {
            $f = [IO.File]::Open($l, 'Append', 'Write', 'Read')
            $f.Close()
        } catch [IO.IOException] {
            $held = @(Get-CimInstance Win32_Process -EA SilentlyContinue | Where-Object { $_.Name -like 'Siemens.Automation.Portal*' } | ForEach-Object { $_.ProcessId })
            Warn "$l is held open by another process, so the agent cannot start; TIA Portal runs as pid(s) $($held -join ', '): close the one an earlier agent started, then Start-ScheduledTask $TaskName"
            break
        } catch { }
    }
    exit 1
}
Ok "tiad $($h.data.version) answering on $agent (TIA $($h.data.tia), Openness $($h.data.openness))"
$probe = Invoke-RestMethod "$agent/v1/probe" -Headers $hdr -TimeoutSec 30
foreach ($g in $probe.data.gates) {
    $line = "$($g.name) [$($g.state)]: $($g.detail)"
    if ($g.state -eq 'ok') { Ok $line } else { Warn $line; if ($g.remedy) { Say "         $($g.remedy)" } }
}
if ($probe.data.usable) { Ok "usable" } else { Warn "not usable yet: see the gates above" }

Write-Host ""
Write-Host "Done. Point naut at it:" -ForegroundColor Green
Write-Host "    NAUTILUS_TIAD_URL=$agent"
Write-Host "    NAUTILUS_TIAD_TOKEN_FILE=<a copy of $TokenFile>"
Write-Host ""
