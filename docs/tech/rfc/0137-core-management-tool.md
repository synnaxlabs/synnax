# 137 Core management tool

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-23
- **Related**:
  [RFC 0045 - Serving Core on multiple listeners with per-listener certificates](0045-core-multi-listener-per-listener-certs.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0063 - Synnax Desktop](0063-synnax-desktop.md),
  [RFC 0102 - Deployment updates](0102-deployment-updates.md)

## 0 Summary

This plan takes 14 PRs, one for each phase of §8.

People who never open a terminal can install, watch, start, stop, and update the Core on
Windows and macOS. A small tool, installed with the Core, does it: an icon in the
Windows notification area or the macOS menu bar, and one window. The Core stays a
background service that records with the tool closed and with nobody logged in.

Four parts make it possible:

- The Core writes its state to a file that every local user can read, so the tool tells
  why the Core stopped, even when it cannot answer.
- The operating system, not a new Synnax process, decides who may start and who may
  change the Core.
- The Core carries the tool inside its binary, so each update brings the matching tool.
- macOS gets a Core service and a signed installer, which it does not have today.

The Console then gets the same health, log, and restart controls for an administrator,
and can update the Core when three conditions hold (§6). That reverses RFC 0102
decision 4.

## 1 Motivation

- **Windows**: An installer exists, but after it, every step is a command: the state,
  the reason of a failed start, an update, and the first password, which sits in a file
  that only an administrator can open.
- **macOS**: The Core has no service and no installer. `synnax service` fails with "the
  Core service runs only on Linux and Windows" (`core/cmd/service/service_other.go`).
- **A stopped Core is silent**: The Console shows that it cannot connect. It cannot show
  why, because the Core that knows is not there.
- **No encryption**: The Windows installer starts every Core with `--insecure`
  (`.github/scripts/windows_installer.nsi:127`).

The design meets four bars: from download to a licensed, logged-in Core in under 5
minutes with no terminal; the reason of a stop within 30 seconds; recording that never
depends on the tool; and no internet need except for the license key.

## 2 Vocabulary

- **Tool**: The Core management tool. Its name on screen is "Synnax Core".
- **Panel**: What opens from the icon.
- **Status folder**: The folder of §4.0, which local users read and only administrators
  write.
- **Hold**: A stop by an administrator that also blocks a start, until an administrator
  starts the Core again.
- **Activity**: The tasks that run, and the client writers that save data and belong to
  no task. The screen calls it "recording".

## 3 Principles

1. **The operating system is the gate**: Rights on the service, UAC, and macOS
   Authorization decide. No Synnax process takes a password or keeps a list of users.
2. **The `synnax` binary does every change**: The tool asks for it. A command and a
   button take the same path, so a script can do all that the tool does.
3. **The Core never waits for the tool**: The tool can crash, hang, or be missing.
4. **One writer for each file**: The Core, the updater, and the service commands each
   write their own.
5. **Say what is true**: When the tool cannot tell the state, it says so, and never
   shows "Stopped" for "no answer".

These apply architecture principles 1 (one-way boundaries), 2 (deep modules), and 6 (a
costly seam earns its place), and principle 12 (friction against safety).

## 4 The Core on its computer

### 4.0 The status folder

A new package, `core/pkg/host`, holds what the Core tells its own computer. It owns the
status folder: `%ProgramData%\Synnax\status` on Windows and
`/Library/Application Support/synnax-core/status` on macOS. Local users can read it.
SYSTEM or root, and administrators, can write it. The rest of the config folder stays
closed to local users.

| File          | Writer                | Holds                                               |
| ------------- | --------------------- | --------------------------------------------------- |
| `core.json`   | The Core              | Version, phase, process, addresses, cause, activity |
| `hold.json`   | `synnax service stop` | Who stopped the Core, and when                      |
| `update.json` | `synnax update`       | Versions, step, and result of the last update       |

`core.json` has one phase: `starting`, `running`, `stopping`, `stopped`, or `failed`.
The Core writes it at each change of phase or activity, to a temporary file that it
renames into place. A write that fails logs a warning and never stops the Core. Nothing
on the frame path touches it.

- **Cause**: One of a closed set of kinds, each with its own fields: the port is in use
  (port, name of the program that holds it), the disk is full, the data is locked or
  newer than the Core, the config is wrong (the key), the certificate is bad, or another
  error (its text). The kinds come from the errors that `core/cmd/exit` already sorts
  into exit codes. The tool gives each kind its own words and its own button.
- **Shape**: The three shapes are declared in Oracle, which generates the Go writer
  types and the TypeScript parsers. They hold no history and need no migration: each
  start writes a full file, and a tool that meets a field it does not know ignores it.
- **What it shows**: Names of tasks and client writers, versions, and addresses. It
  holds no key, user name, or channel value. A local user can already see the state by
  the locked rule of §4.2.

A file works where the alternatives do not. An API call or a pipe cannot answer when the
Core is down, and an answer without a login on the network would show task names to
everyone who reaches the port.

A crash leaves `running` in the file. The tool therefore checks it against the operating
system: the service state on Windows, and the process ID with its start time on macOS.
When they differ, the Core "stopped by itself", at the last time the file was written.

### 4.1 The service keeps itself current

At each start as a service, the Core makes three things match its own version: the
settings of its service (§4.2 and §4.3), the status folder, and the tool (§5.2). The
installer, `synnax update` from an older release, and an update from the Console
therefore all end in the same state, with no step that only one of them runs. The Core
already closes its folders to local users this way.

### 4.2 Who may do what

| Action                                       | Anyone logged in | Administrator |
| -------------------------------------------- | ---------------- | ------------- |
| See the state, the cause, and the recordings | Yes              | Yes           |
| Start a stopped Core                         | Yes              | Yes           |
| Start a Core on hold                         | No               | Yes           |
| Stop, restart, update, go back, settings     | No               | Yes           |
| Cancel an update that waits                  | No               | Yes           |
| Log and support file                         | No               | Yes           |

- **Start on Windows**: The service gives interactive users the start right (`RP`) and
  no other new right. No Synnax process stands between, so there is nothing to attack.
- **Changes on Windows**: The tool opens the signed `synnax.exe` through UAC, once for
  each action. The tool itself never holds administrator rights.
- **Start and changes on macOS**: launchd gives no user the right to start a system job.
  A small root program, the control job, does it. launchd starts it when the tool
  connects to its Unix socket, and it exits after one request. It accepts a fixed list
  of verbs, each of which calls one `synnax` command with no text from the caller,
  except a version that it parses first. `start` needs nothing. Every other verb needs a
  macOS Authorization right, `com.synnaxlabs.core.manage`, that the tool gets with Touch
  ID or a password and the control job checks. A root helper with a longer life or a
  wider protocol was rejected: that class has the longest list of public failures.
- **Hold**: `synnax service stop --hold` stops the Core, writes `hold.json`, and turns
  the service off in the operating system (start type Disabled, or `launchctl disable`).
  A start then fails natively, also after a reboot. `synnax service start` by an
  administrator removes the hold and restores the start type, which the file keeps.
  Every stop from the tool is a hold. Without the flag, `stop` acts as it does today.

### 4.3 Restart after an error

On Linux, systemd restarts a Core that exits with an error, except for exit codes 65 and
78, which a restart cannot fix. On Windows, a Core that stops with an error stays down,
because the service lacks the failure flag for a stop that is not a crash. The Windows
service gets that flag. For codes 65 and 78 it reports a clean stop to Windows and puts
the cause in `core.json`, so Windows does not try again and again. macOS uses
`KeepAlive` with `SuccessfulExit: false` in the same way.

### 4.4 The macOS service

`synnax service` gains macOS, with the shape of the Driver's service
(`driver/daemon/daemon_darwin.cpp`): a job `com.synnaxlabs.core` in
`/Library/LaunchDaemons`, run as root, with the binary, `config.yaml`, data, and logs
under `/Library/Application Support/synnax-core`. `ExitTimeOut` is 120 s, because
launchd otherwise kills a Core that still flushes. `/usr/local/bin/synnax` links to the
binary. `synnax update` then works on macOS with no other change, because it goes
through `service.Stop`, `Start`, and `Lookup`.

FileVault stops a Mac at its login screen after a power loss, before any service runs.
The tool says so in the window when FileVault is on, and the docs say how to turn on a
start after a power failure.

## 5 The tool

### 5.0 Home and technology

The tool is a Tauri program in a new package, `manager/`, beside `console/`. It draws
with Lyra only, not Pluto. Its Rust side reads the status folder, watches the service,
owns the icon, and asks for elevated actions. A flavor of the Console was rejected: it
would bring the bundle, the login, and the update path of the Console to a window with
five buttons. Two native programs, Win32 and AppKit, were rejected: they double the work
and cannot share the look.

`Mark` and the Windows title bar buttons move from the Console to Lyra, because two
programs now draw them.

### 5.1 What it shows

The panel and the window follow the approved demo: a 280 px panel in the form of the
Console's Core menu, and a fixed 420 by 540 window on the standard background, with no
image or effect. A question, such as a stop, takes over the window.

| State               | Icon badge | Main button                               |
| ------------------- | ---------- | ----------------------------------------- |
| Running             | None       | Open Console                              |
| Running, update out | Arrow      | Open Console                              |
| Starting, stopping  | Three dots | None                                      |
| Updating            | Three dots | None; the steps show                      |
| Stopped on hold     | Square     | Start Core, with the administrator shield |
| Stopped by itself   | "!"        | Start Core                                |
| Cannot start        | "!"        | Try again, and the fix for the cause      |
| Cannot tell         | "?"        | Open Console, and Check again             |
| Just installed      | "!"        | Finish setup                              |

- Every badge differs by shape, so it reads without color, and at 100 % on Windows.
- A stop or restart names what it interrupts. It also names the tasks that will not
  start again by themselves, which are those with **Auto start** off.
- The icon can be hidden by the user or the system, so the window also opens from the
  Start menu or Applications.
- "Log" opens a copy of the recent log that an administrator approves. The demo's "Data
  folder" button goes: Windows Explorer would offer to give that user lasting access to
  the folder that the Core has just closed. The window shows the path with a copy
  button.

### 5.2 How it gets onto the computer

The Core binary embeds the signed tool, as it embeds the Driver and the served Console,
on Windows and macOS builds only. At a service start (§4.1), the Core unpacks it when
the version on disk differs: to a `Manager` folder beside `synnax.exe`, or to
`/Applications/Synnax Core.app`. It then calls `register` on the tool, which writes its
own Start menu entry and login entry (the `Run` key of the computer, or a file in
`/Library/LaunchAgents`). A tool that sees a newer version on disk starts itself again.
`synnax service uninstall` removes the tool.

This keeps `synnax update` the only path that changes a Core. An installer for each
update was rejected, because it would be a second one.

The tool never asks for WebView2 from the internet. The Windows installer carries
Microsoft's offline WebView2 installer and uses it only when the runtime is missing, as
on some Windows Server versions. The download grows from 112 MB to about 240 MB. A
second, offline installer was rejected: the user who needs it finds out too late.

### 5.3 First setup

1. The installer ends by opening the tool, which shows "Finish setup".
2. The window asks for a password for the `synnax` user. An administrator approves.
3. `synnax service setup` logs in to the Core with the `root-password` file, sets the
   new password through the API, and deletes the file. The password goes to it through a
   pipe that only that user and administrators can open, never on a command line.
4. The Console opens in the browser at the login form, then shows the license screen of
   RFC 0062 §5.5.

The demo let the Console ask for the password. That needs a one-time login code, a new
way into the Core, so the tool asks instead.

### 5.4 Updates

The tool reads the same release feed as the Console's notice, once a day and on "Check
for updates". With no internet, "Update from a file…" takes a downloaded binary.

- **Now**: `synnax update <version>`, with its checks, backup, and undo of RFC 0102. The
  updater writes its step to `update.json`, and the window shows it.
- **After recording**: `synnax update <version> --when-idle` downloads and checks the
  binary at once, so a failure shows while the person is there. It then writes
  `update.json` as waiting. The Core starts the updater when it has had no activity for
  30 s. A wait lasts until an administrator cancels it, and survives a restart.
- **Go back**: `synnax update undo`, as today.

The updater stops the Core, so the Core cannot be its parent. On Windows the Core starts
it as a process of its own. On macOS it is a second launchd job,
`com.synnaxlabs.core.update`, that the Core asks launchd to start.

### 5.5 Support file

`synnax service support-file` writes one archive: versions, the status folder, the
service state, the last 10 MB of logs, the update history, the free disk space, and
`config.yaml` with every secret value replaced. The person chooses where to save it, and
nothing is sent anywhere.

## 6 The Console

An administrator in the Console sees a **Core** page in Settings, on every platform
where the Core runs as a service: state, version, uptime, address, last backup, free
disk space, recent log lines, the support file, and Restart. A new API package,
`core/pkg/api/host`, serves it. Every operation needs `update` on `builtin:version`, the
grant that marks an administrator of the Core in RFC 0102 decision 8. Install, start,
stop, and "why it does not start" stay in the tool, because a Core that is down cannot
serve them.

**Update the Core** appears on that page when three conditions hold:

1. The Core runs as an installed service, on Windows or macOS.
2. An administrator of the computer turned on "Allow updates from the Console" in the
   tool. It is off by default, and is a key in `config.yaml`.
3. The connection of that Console is encrypted.

The Core checks them, not the Console. It then takes the path of §5.4: the same signed
download, wait, backup, and undo. RFC 0102 decision 4 rejected this button because a
grant in the Console is weaker than rights on the host. Condition 2 answers that: the
host's administrator gives the right. The page never offers a file, so a stolen Console
login can only install a version that Synnax signed, and never an older one.

## 7 Encryption

### 7.0 Plain on this computer, encrypted beyond it

A new install serves TLS with a certificate that the Core makes (`--auto-cert`). A
browser on the same computer would then warn about it on the first screen a new user
sees. So a listener gets one new key, `plain_loopback`: a connection from the computer
itself may skip TLS, on the same port. All other connections need it. The server already
tells plain HTTP from TLS on one port, to redirect it (`core/pkg/server/server.go`,
`serveSecure`). Desktop already runs plain on loopback (RFC 0063). Putting the Core's CA
in the trust store of the computer was rejected: a CA key on disk that the whole
computer trusts is a risk, and macOS refuses it without a dialog.

The certificate covers the name of the computer, which the Core reads at start. The
installer passes `--auto-cert` in place of `--insecure`. An existing install keeps its
config: it stays plain until an administrator turns on "Encrypt connections" in the
tool, which says that scripts and Consoles on other computers must then use TLS.

### 7.1 Other computers

- **Firewall**: The Windows installer adds no firewall rule today, so another computer
  cannot connect until someone makes one by hand. The tool gets a switch, "Let other
  computers connect", which adds or removes one rule for the port of the Core on private
  and domain networks. It is off after an install.
- **Trust in the Console**: The desktop Console cannot connect to a Core with its own
  certificate until a person installs `ca.crt` in the operating system. Instead, the
  Console shows a short code of that CA and asks the person to compare it with the code
  in the tool. When they accept, the Console keeps the CA for that Core only, and its
  TLS proxy (`console/src-tauri/src/tls_proxy.rs`) checks every later connection against
  it. A changed CA fails with a clear message, and never asks again in passing. SSH
  works this way.
- **Clients and browsers**: They keep today's step, `ca.crt`. The tool saves a copy.

## 8 Implementation phases

Two fixes land first, outside this plan: the Windows installer keeps the service with
`/S`, and the Core closes its folders to local users. A CI job installs the real Windows
installer and tests it, and each Windows phase adds its cases to it. Each macOS phase is
checked on a real Mac before it queues, and phases 6 and 8 also on a second Mac with no
Synnax on it. Each phase ships its docs page and release note.

Phase 4 starts by proving the two parts of the design with no precedent here: a panel
that opens over a full-screen program and on a second display on macOS, and a Lyra
window without Pluto. A failure there changes the technology before more is built on it.

| Phase | Scope                                               | Touches                                                          | Depends on |
| ----- | --------------------------------------------------- | ---------------------------------------------------------------- | ---------- |
| 1     | Write the state of the Core for local users         | `core/pkg/host`, `core/cmd/start`, `core/cmd/service`, `schemas` | -          |
| 2     | Let users start the Windows service, and restart it | `core/cmd/service`, `core/cmd/exit`                              | 1          |
| 3     | Run the Core as a macOS service                     | `core/cmd/service`, `core/cmd/update`                            | 1          |
| 4     | Add the tool with its icon, panel, and window       | `manager`, `lyra`, `console`                                     | 1          |
| 5     | Install the tool with the Core                      | `core/pkg/manager`, `core/pkg/host`, `.github`                   | 2, 4       |
| 6     | Stop, restart, and hold the Core from the tool      | `manager`, `core/cmd/service`                                    | 3, 5       |
| 7     | Update the Core from the tool                       | `core/cmd/update`, `core/pkg/host`, `manager`                    | 6          |
| 8     | Ship a signed macOS installer                       | `.github`                                                        | 3, 5       |
| 9     | Encrypt new installs                                | `core/pkg/server`, `core/cmd/listener`, `.github`, `manager`     | 6          |
| 10    | Trust the certificate of a Core in the Console      | `console`                                                        | 9          |
| 11    | Finish the first setup in the tool                  | `core/cmd/service`, `manager`                                    | 6          |
| 12    | Save a support file and open the log                | `core/cmd/service`, `core/pkg/host`, `manager`                   | 6          |
| 13    | Show the health of the Core in the Console          | `core/pkg/api/host`, `client/ts`, `console`                      | 12         |
| 14    | Update the Core from the Console                    | `core/pkg/api/host`, `client/ts`, `console`, `manager`           | 7, 10, 13  |

### 8.0 Compatibility

An existing Windows install gets the tool, the start right, and the restart at its first
start on the new version. Its port, data, encryption, and start type do not change. No
stored record changes shape. `config.yaml` gains optional keys, which an older Core
ignores after `synnax update undo`; phase 9 pins that with a spec. Linux gains only
`core.json` and the Console page.

## 9 What this RFC does not cover

- **Many Cores in one place**: SY-3037.
- **Linux**: The tool does not run there. A package and systemd serve its users.
- **Backup and restore of telemetry**: RFC 0102 decision 7 keeps it out.
- **The standalone Driver**: It keeps its own service and update path.
