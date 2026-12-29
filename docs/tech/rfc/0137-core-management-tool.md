# 137 Core management tool

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-23
- **Related**:
  [RFC 0045 - Serving Core on multiple listeners with per-listener certificates](0045-core-multi-listener-per-listener-certs.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0063 - Synnax Desktop](0063-synnax-desktop.md),
  [RFC 0102 - Deployment updates](0102-deployment-updates.md)

Plan review: 2026-12-23, revised: 7 PRs, and fixes to the first update, undo, elevated
input, restart, encryption, and trust. Phases 8 to 10: 2026-12-28, revised: still 3 PRs,
and fixes to the copies of the log, the restart on Windows, the limit to one network,
and the move of the data. Phase 11: 2026-12-29, revised: still 1 PR, and fixes to the
config file of an older Core, the settings that come along, the way back, and the order
of the stop.

## 0 Summary

This plan takes 11 PRs, one for each phase of §8. Phases 1 to 10 are on `main`. Phase 11
gives an installed Core the data of an older one that a person started by hand (§5.8).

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

The Console then shows an administrator the same health and log, can restart the Core,
and can update it when three conditions hold (§6). That reverses RFC 0102 decision 4.

## 1 Motivation

- **Windows**: An installer exists, but after it, every step is a command: the state,
  the reason of a failed start, an update, and the first password, which sits in a file
  that only an administrator can open.
- **macOS**: The Core has no installer, and in 0.62 no `synnax service` command.
- **A stopped Core is silent**: The Console shows that it cannot connect. It cannot show
  why, because the Core that knows is not there.
- **No encryption**: The Windows installer starts every Core with `--insecure`
  (`.github/scripts/windows_installer.nsi`).

The design meets four bars: from download to a licensed, logged-in Core in under 5
minutes with no terminal; the reason of a stop within 30 seconds; recording that never
depends on the tool; and no internet need except for the license key.

## 2 Vocabulary

- **Tool**: The Core management tool. Its name on screen is "Synnax Core Manager". The
  Core, its service, and the installed product are "Synnax Core".
- **Panel**: What opens from the icon.
- **State folder**: The folder of §4.0, which local users read and only administrators
  write.
- **Hold**: A stop by an administrator that also blocks a start, until an administrator
  starts the Core again.
- **Activity**: The tasks that run, and the client writers that save data and belong to
  no task. The screen calls it "recording".

## 3 Principles

1. **The operating system is the gate**: Rights on the service, UAC, and macOS
   Authorization decide. No Synnax process takes an administrator's password or keeps a
   list of users.
2. **The `synnax` binary does every change**: The tool asks for it. A command and a
   button take the same path, so a script can do all that the tool does.
3. **Only a lasting change needs an administrator**: To look at the Core, and to bring
   it back, needs nobody's permission. To keep it stopped, or to change its version or
   its settings, does.
4. **The Core never waits for the tool**: The tool can crash, hang, or be missing.
5. **One writer for each file**: The Core, the updater, and the service commands each
   write their own. One exception: while the Core does not run, `synnax service set`
   writes the setting "Updates from the Console" to `core.json`, because the tool cannot
   read the config file and no start of the Core follows.
6. **Say what is true**: When the tool cannot tell the state, it says so, and never
   shows "Stopped" for "no answer".

These apply architecture principles 1 (one-way boundaries), 2 (deep modules), and 6 (a
costly seam earns its place), and principle 12 (friction against safety).

## 4 The Core on its computer

### 4.0 The state folder

A new package, `core/pkg/installation`, holds what an installed Core tells its own
computer. It owns the state folder: `%ProgramData%\Synnax\state` on Windows and
`/Library/Application Support/synnax-core/state` on macOS. Local users can read it, and
only SYSTEM or root, and administrators, can write it. The Core sets its owner and
rights at each start, because Windows lets any user create a folder under
`%ProgramData%` first. The rest of the config folder stays closed, and the Core closes
it before it opens its state and its logs. For the same reason, an install on Windows
stops before it changes anything when another account owns the config folder or
something directly in it, or can change `config.yaml`.

| File          | Writer           | Holds                                                                                                                     |
| ------------- | ---------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `core.json`   | The Core         | Version, data folder, phase, process, addresses, CA certificate, cause, activity, disk, first password, go back, settings |
| `hold.json`   | `synnax service` | Who stopped the Core, when, and the old start type                                                                        |
| `update.json` | `synnax update`  | Versions, step, and result of the last update                                                                             |
| `move.json`   | `synnax service` | Both folders, the process, the progress, and the result of the last move of the data (§5.7, §5.8)                         |
| `synnax.log`  | The Core         | The last 10 to 20 MB of the log, with each secret of the config file removed                                              |
| `crash.log`   | The Core         | The text of the last Go panic, with the same secrets removed                                                              |
| `config.yaml` | The Core         | The config file that the Core started with, with each secret removed                                                      |

`core.json` has one phase: `starting`, `running`, `stopping`, `stopped`, or `failed`.
The Core writes it at a change of phase or activity, at most once a second, to a
temporary file that it renames into place. A write that fails logs a warning and never
stops the Core. Nothing on the frame path touches it.

- **Data folder**: The absolute path from the config that the Core started with, for the
  window (§5.1). It is in the first state already, so it also shows when the start
  fails. It is empty when the Core keeps its data in memory, and when it could not read
  its config file.
- **Cause**: One of a closed set of kinds, each with its own fields: the port is in use
  (port, name of the program that holds it), the disk is full, the data is locked or
  refused, the config is wrong (the key), the certificate is bad, the Driver cannot
  load, or another error (its text). `core/cmd/exit` sorts data, config, and Driver
  errors today; the port, the disk, and the certificate are new. The state also holds
  the last step that the start reached, for "Checks" in the window. The step `serve`
  tells that the Core served, so a later stop is no failed start. `starting` keeps the
  last cause, so a Core that restarts again and again does not flicker.
- **Addresses**: Where the Core listens. When other computers can connect and an address
  is only `localhost` or a wildcard, it also holds the name of the computer, which the
  tool and the Console show to them.
- **Activity**: `core/pkg/service/activity` computes it from the task statuses and a new
  list of open writers that save data. The API layer adds each writer to the list,
  because it knows which writers belong to a client. A task names itself as the source
  of its writers' control subject (`driver/common/read_task.h:275`), so no task counts
  twice. Each entry holds a name and when it started. For a writer, that is when it
  opened. For a task, it is when the Core first saw the task running, because the Driver
  sets the time of a status again on each later one, such as a warning. A task also
  holds whether it starts again by itself, from its stored **Auto start**. It says no
  when the config has no such setting: a wrong "starts again" would leave a recording
  off with nobody told. The scans of a Driver have no such setting, and they are
  internal, so they are not in the list.
- **Disk**: The size of the telemetry, which the storage layer already measures each
  minute, and the free and the whole space of its disk. The size leaves out the
  key-value store, which is small.
- **Settings**: What §5.6 shows, as the Core reads it from its config file at its start.
  It has no listener when the file has several, or one with several networks, because
  the window cannot change those.
- **The log and the config file**: They are copies, because the folder of the originals
  stays closed: an old log can hold what an old version wrote. The Core removes the
  secrets before it writes a line, with the list that the support file already uses,
  which shows a value only when its key is known to hold no secret. It opens the copies
  only after it sets the rights of the state folder, and makes them readable, because
  the log library makes a file for its owner only. `synnax service log` and
  `support-file` read the copies for every caller, and `status` reads the copy of the
  config file for a caller who cannot open the original. Access to the original log was
  rejected for the same reason, and a verb of the control job because Windows has no
  such job.
- **Full disk**: Whether the Core saves nothing because its disk is full. The storage
  layer finds that out and reports it as a fault, and the reporter of faults passes it
  on, so nothing reads the disk a second time. If the full disk has no room for a
  temporary file, the Core writes this state over the old one.
- **Shape**: The shapes of the `.json` files are declared in Oracle, which generates the
  Go types and the TypeScript parsers. They need no migration: each start writes a full
  file, and a reader ignores a field it does not know.
- **What it shows**: Names of tasks and client writers, versions, addresses, the CA
  certificate with its SHA-256 and its last day, the path of the data folder, and the
  administrator behind a hold. It holds no private key, password, or channel value. The
  log also shows what the Core logs, such as user names. Only the secrets of the config
  file are removed from it, so no log line may hold another one.
- **A stale file**: `core.json` counts only while its process ID and start time match
  the process of the service, which any user can read. If the service has no process and
  the file says `starting` or `running`, the Core "stopped by itself" at the last write.
  If the service runs another process, the tool shows the state of the service with no
  details.
- **A crash**: It cannot write its cause, so Go writes the text of a panic to a file in
  the closed log folder (`debug.SetCrashOutput`). Nothing can remove a secret from that
  text on its way, so the next start, which follows by itself (§4.3), writes the copy in
  the state folder.

An API call or a pipe was rejected: neither can answer when the Core is down, and an
answer without a login would show task names to everyone who reaches the port.

### 4.1 The service keeps itself current

Once it serves, a Core that runs as a service makes the settings of its service (§4.2,
§4.3) and the tool (§5.2) match its own version. `synnax service install` does the same,
so a new install has the tool to say why its first start failed. The installer,
`synnax update`, and an update from the Console therefore all end in the same state.

The Core waits until it serves because the old binary drives the first update. When the
new Core fails, the old updater puts the old Core back, and leaves no tool that the old
Core cannot answer. The restart after an error (§4.3) is the exception: a Core turns it
on before it starts, so that Windows also starts a new Core again that has never served.

An undo on Windows to a Core from before the tool removes the tool and the state folder
as its last step, and the window says so first. The start right and the restart setting
stay, and an old Core works with both. macOS has no such case, because its service is
new.

### 4.2 Who may do what

| Action                                       | Anyone logged in | Administrator |
| -------------------------------------------- | ---------------- | ------------- |
| See the state, the cause, and the recordings | Yes              | Yes           |
| Read the log, save a support file            | Yes              | Yes           |
| Start a stopped Core, restart a Core         | Yes              | Yes           |
| Start a Core on hold                         | No               | Yes           |
| Stop, update, go back                        | No               | Yes           |
| Change the settings, move the data           | No               | Yes           |
| Use the data of an older Core                | No               | Yes           |
| Cancel an update that waits, or a move       | No               | Yes           |
| Allow a version again that failed            | No               | Yes           |
| Finish the first setup, uninstall            | No               | Yes           |

A person at the computer can already switch it off, so a rule against a restart protects
nothing, and it keeps a shift with no administrator from bringing a hung Core back. A
restart ends with a running Core. A stop does not, so it stays with the administrator.
The window shows no lock: the system asks for the password when it needs one. On
Windows, the button that opens the UAC question has the shield, as Windows asks.

- **Windows**: The service gives interactive users the start right (`RP`), and no other
  new right. For a restart, the tool starts `synnax service restart` with the rights of
  the user, and that command sends the service a control code of its own, which Windows
  lets each local user do (`CR`). The Core then starts the restart as a process of its
  own, as it does for the Console (§6). The stop right was rejected, because Windows
  cannot tie it to a start.
- **What the code cannot do**: Windows delivers it only while the service runs, not
  while it starts or stops. So no user can end an update of the data, and a start that
  hangs needs an administrator. The command learns only that the code arrived. It then
  watches `core.json`, and says so when no stop follows in 15 s. When the Core refuses,
  it logs why.
- **UAC**: For every other action, the tool opens the program of the service through
  UAC, once for each. Windows names that program, and only an administrator can change
  it. The tool never holds administrator rights.
- **macOS**: launchd gives no user the right to start a system job, so a root program
  must. That is the control job: the `synnax` binary with a hidden command, which
  launchd starts when a program connects to its Unix socket, and which exits after one
  request. It accepts a fixed list of verbs. An update, an undo, the first setup, the
  uninstall, a move, and `use-data` (§5.8) each start one `synnax` command, which
  outlives the job. The job does the others itself, with the functions behind the
  commands. The only arguments are a version, or the names and values of settings, which
  the job checks first. The folder of a move follows as bytes, because a path can hold a
  space. `start` and `restart` need nothing. Every other verb needs a macOS
  Authorization right, `com.synnaxlabs.core.manage`, that the tool gets with Touch ID or
  a password and the control job checks. The four verbs of the Core itself are the
  exception: start the update that waits, and update now, update when idle, and resume
  for the Console (§6). The job takes them only from root, which it reads from the
  socket, and parses the version again. A root helper with a longer life or a wider
  protocol was rejected: that class has the longest list of public failures.
- **Bytes, never paths**: An elevated command never opens a path that the tool names,
  because that path could lead to a file of the system. A password, an update file, and
  older data cross the socket, or a named pipe on Windows, as bytes. New settings are
  words of the request itself, because none is a path or a secret. The tool reads and
  saves files as its own user, and makes the copy of the log and the support file with a
  `synnax` command that has no more rights than that user. The new folder of a move is
  the one path that an elevated command takes, with the checks of §5.7. Only that user,
  SYSTEM, and administrators can open the pipe, and the command connects so that the
  tool cannot act as an administrator.
- **Hold**: `synnax service stop --hold` stops the Core, writes `hold.json`, and turns
  the service off in the operating system (start type Disabled, or `launchctl disable`),
  also after a reboot. On Windows a user's start then fails natively; on macOS the
  control job checks the hold itself, because launchd sees only root.
  `synnax service start` by an administrator removes the hold. Every stop from the tool
  is a hold; without the flag, `stop` acts as it does today. An update or an undo
  refuses while a hold is on, before it changes a file: an update ends with a start, and
  an undo can put back a Core that has no command to end a hold.
- **What counts as a hold on Windows**: The start type of the service, which only an
  administrator can change. A hold is on only while the service is Disabled, and
  `hold.json` tells who stopped the Core, when, and the start type to restore. A record
  that stays after the service is enabled is not a hold, and a start then only warns
  about it. A service that someone disabled in the Services program, with no record, is
  not a hold either: `synnax service start` says so and how to enable it, and an update
  or an undo acts as it does today.
- **Known limits**: Anyone may start the Core, so starts during a plain `stop` or an
  update can make it time out. To disable the service for that time was rejected: after
  a power cut in the middle, the Core would never start again. A program that keeps a
  file of the state folder open can delay the next write to it on Windows. The state is
  then old, or `stop --hold` fails with the cause, and the Core goes on.
- **A restart during other work**: `synnax service restart` refuses while an update, an
  undo, or a move of the data works, as it does under a hold, so no user can end one in
  the middle. Each of them names its process in its file, so one that a power cut ended
  blocks nothing. An update, an undo, a move, and a save of the settings share the lock
  that keeps two updaters apart today, so only one of them works at a time.

### 4.3 Restart after an error

On Linux, systemd restarts a Core that exits with an error, except for exit codes 65 and
78, which a restart cannot fix. On Windows, a Core that stops with an error stays down,
because the service lacks the failure flag for a stop that is not a crash. The Windows
service gets that flag, and two changes that it needs:

- In 0.62, `Execute` reports the stop twice, first with exit code 0, which can hide the
  error from Windows. It must report once, with the real code.
- For codes 65 and 78 it reports a clean stop and puts the cause in `core.json`, so
  Windows does not try again and again.

Microsoft says that the flag counts from the next start of the computer. Windows applies
it at once: the installer test in CI updates a 0.62 install, and the new Core starts
again after an error with no restart of the computer. macOS uses `KeepAlive` with
`SuccessfulExit: false` in the same way.

### 4.4 The macOS service

`synnax service` gains macOS, with the shape of the Driver's service
(`driver/daemon/daemon_darwin.cpp`): a job `com.synnaxlabs.core` in
`/Library/LaunchDaemons`, run as root, with the binary, `config.yaml`, data, and logs
under `/Library/Application Support/synnax-core`. `ExitTimeOut` is 120 s, because
launchd otherwise kills a Core that still flushes. `/usr/local/bin/synnax` links to the
binary, unless another program is at that path: a script can start that program, so the
install keeps it and prints a warning. `synnax update` then works on macOS with no other
change, because it goes through `service.Stop`, `Start`, and `Lookup`.

FileVault stops a Mac at its login screen after a power loss, before any service runs.
The tool says so in the window when FileVault is on, and the docs say how to turn on a
start after a power failure.

## 5 The tool

### 5.0 Home and technology

The tool is a Tauri program in a new package, `manager/`, beside `console/`. It draws
with Lyra only, not Pluto. Its Rust side reads the state folder, watches the service,
owns the icon, and asks for elevated actions. A flavor of the Console was rejected: it
would bring the bundle, the login, and the update path of the Console to a window with
five buttons. Two native programs, Win32 and AppKit, were rejected: they double the work
and cannot share the look.

`Mark` moves from the Console to Lyra, because two programs now draw it. Windows draws
the title bar of the window, and the border and corners of the panel, in the colors of
the theme.

### 5.1 What it shows

The panel and the window follow the approved demo: a 280 px panel in the form of the
Console's Core menu, and a fixed 420 by 668 window on the standard background, with no
image or effect. A question, such as a stop, takes over the window.

| State               | Icon badge | Main button                               |
| ------------------- | ---------- | ----------------------------------------- |
| Running             | None       | Open Console                              |
| Running, update out | Arrow      | Open Console                              |
| Running, disk full  | "!"        | Open Console                              |
| Starting, stopping  | Three dots | None                                      |
| Updating            | Three dots | None; the steps show                      |
| Stopped on hold     | Square     | Start Core, with the administrator shield |
| Stopped, no hold    | Square     | Start Core                                |
| Stopped by itself   | "!"        | Start Core                                |
| Cannot start        | "!"        | Try again, and the fix for the cause      |
| Cannot tell         | "?"        | Open Console, and Check again             |
| Just installed      | "!"        | Finish setup                              |

- Every badge differs by shape, so it reads without color, and at 100 % on Windows.
- The heading of the window and the first line of the panel hold the name and the
  version of the Core. The window then shows the recordings, the address, the
  certificate code, and the data: its size, the free space, and its folder. Actions that
  a person rarely uses, such as a copy button, show on hover and keep their space.
- The panel removes the icon with "Remove from Menu Bar", or "Remove from system tray"
  on Windows, which are the names that each system uses.
- A stop or restart names what it interrupts. It also names the tasks that will not
  start again by themselves, which are those with **Auto start** off.
- The icon can be hidden by the user or the system, so the window also opens from the
  Start menu or Applications.
- "Just installed" shows only while the password in the `root-password` file still logs
  in, which the Core checks at start and after each change of that password. `core.json`
  then names the username. An old install that changed the password but kept the file
  never shows it. A full disk shows first, above the field for the password.
- The path of the data folder opens Finder or File Explorer with the folder selected,
  not open: only an administrator can open it, and File Explorer would offer lasting
  access. When the user cannot see the folder either, the tool selects the closest one
  on the path that they can see.

### 5.2 How it gets onto the computer

The Core binary embeds the signed tool, as it embeds the Driver
(`core/pkg/driver/embed.go`), on Windows and macOS builds only. The Core unpacks it
(§4.1) when the version on disk differs, older or newer: to a `Manager` folder beside
the program of the service, or to `/Applications/Synnax Core Manager.app`. On Windows it
renames a running tool aside first, as `synnax update` does with the Core. It then calls
`register` on the tool, which writes its Start menu entry and login entry (the `Run` key
of the computer, or a file in `/Library/LaunchAgents`) and exits with no window. A tool
that sees another version on disk starts itself again. `synnax service uninstall`
removes the tool. An installer for each update was rejected: `synnax update` stays the
only path that changes a Core. So on Windows, the Core writes its version in the list of
installed programs at each start. Its entry there is "Synnax Core", because the Console
has "Synnax", and Windows lists only one program for a name.

The tool never asks for WebView2 from the internet. The Windows installer carries
Microsoft's offline WebView2 installer and uses it only when the runtime is missing, as
on some Windows Server versions. The download grows from 112 MB to about 240 MB. A
second, offline installer was rejected: the user who needs it finds out too late.
`synnax update` brings no WebView2, so on such a computer the icon still shows the
state, and a click opens a system message that names the installer.

The macOS installer is a package that holds the signed Core and one script. The script
calls `synnax service install` and `synnax service start`, so it repeats none of their
logic. When a service exists, it gives the Core of the package to the update that waits
until nothing records (§5.4). The job of §4.2 installs that update, because macOS stops
the script of a package after 10 minutes. Installer refuses an Intel processor and an
older package before the script starts. An install with the `installer` command opens
nothing.

### 5.3 First setup

1. The installer ends by opening the tool, which shows "Finish setup". When the computer
   has the data of an older Core, the tool offers that data first (§5.8).
2. The window asks for a password for the `synnax` user. An administrator approves.
3. `synnax service setup` logs in to the Core with the `root-password` file, sets the
   new password through the API, and deletes the file. The password never stands on a
   command line (§4.2). The Core has no license yet, so the license gate of RFC 0062
   §5.3 lets a logged in user set a password.
4. The Console opens in the browser at the login form, then shows the license screen of
   RFC 0062 §5.5.

The demo let the Console ask for the password. That needs a one-time login code, a new
way into the Core, so the tool asks instead.

A person with no terminal uninstalls a Mac Core in the window of the tool, since macOS
lists no packages in its settings. The data and the settings stay.

### 5.4 Updates

The tool reads the feed behind the Console's notice
(`docs.synnaxlabs.com/releases/core/latest.json`), once a day and on "Check for
updates".

- **Now**: `synnax update <version>`, with its checks, backup, and undo of RFC 0102. The
  updater writes its step to `update.json`, and the window shows it. The new Core
  commits the update before it opens its port. When another program holds the port, the
  update stays, because the old Core needs the same port. The updater names the program,
  and the service starts the Core again until the port is free.
- **From a file**: "Update from a file…" needs no internet. `synnax update --file`
  executes the binary that a person names with no signature check, unless they add
  `--signed`. For a file from the tool, the command always checks its own copy for the
  code signature of Synnax (Authenticode, or Developer ID) before it executes it.
- **After recording**: `synnax update <version> --when-idle` downloads and checks the
  binary at once, so a failure shows while the person is there. It then writes
  `update.json` as waiting. The Core starts the updater when it has had no activity for
  30 s. The wait survives a restart and ends with `synnax update cancel`. The window
  names what it waits for and offers to update now, because a task with **Auto start**
  may never stop.
- **Allow again**: `synnax update retry`. The Core refuses a version whose update it
  undid. `update.json` then says that the version is refused, and the box with the
  failure in the window has a button that allows it again. After **Dismiss**, the
  version line has that button. The command and the button both remove that failure from
  `update.json`.
- **Go back**: `synnax update undo`. Today it needs a stopped Core, and asks in a
  terminal before it loses telemetry. For a service, it gains the stop and start of
  `synnax update`. The window reads the older version and the loss from `core.json`,
  asks the question itself, and passes `--yes`.

The updater stops the Core, so the Core cannot be its parent. On Windows the Core starts
it as a process of its own. On macOS the Core sends the request to the control job,
which sees that root calls and asks for no Authorization right. An update from the
Console (§6) takes the same two paths. `update.json` has one writer: an updater that the
Core starts while another one works, or while an update waits, changes nothing in it and
exits, and the Core gives the cause to the Console.

### 5.5 Support file

`synnax service support-file` writes one archive, like the diagnostics of Desktop (RFC
0063): versions, the state folder, the service state, the last 10 MB of logs,
`crash.log`, the last update, the free disk space, and `config.yaml` with every secret
value replaced. On Windows and macOS, all of it comes from the state folder (§4.0) and
from what any user can ask the system, so the command needs no administrator. It adds
the list of backups only for a caller who can read the data folder. The person chooses
where to save it, and nothing is sent anywhere. "Log" opens a copy of the recent log in
the same way.

### 5.6 Settings

"Settings" opens a page in the window with what people change in `config.yaml` today:
the networks, the port, TLS, the folder of the data, the free space to keep, the
built-in Driver, updates from the Console (§6), and the detail of the log. The rest
stays in the file. An editor for the whole file in the window was rejected: it repeats
the text editor that the person has.

- **One save**: The page changes nothing until **Save and restart**, and then all of it
  with one question for an administrator and one restart. `synnax service set` therefore
  takes several settings, `synnax service set port 9091 encryption on`. It checks all
  before it writes the file once, and puts the old file back when the Core does not
  start. The page keeps what the person typed. It sends only what the person changed, so
  a save keeps a change that someone made in the file. Only updates from the Console
  need no restart.
- **Recordings**: The save button says how many recordings it interrupts, and asks
  first. A stopped Core gets **Save and start**. While a hold is on, the page saves
  nothing that needs a restart, and says why.
- **The keys**: `synnax service set` takes `networks` (§7.1) in place of
  `other-computers`, with `none`, `all`, or one network. It takes three new keys:
  `disk-reserve`, `driver`, and `verbose`. A `disk-reserve` of `default` gives the
  choice back to the Core. The key `debug` was rejected for the detail of the log,
  because it also opens the debug endpoints of the Core. No stable release has
  `other-computers`.
- **The networks**: The tool reads them from the system, so the list also shows while
  the Core is stopped. A network of the file stays in the list while its cable is out.
- **A file that the page cannot change**: With several listeners, or several networks
  for one, the page shows that the file decides, in place of the network fields. With a
  file that the Core cannot read, the page shows the error of the Core.
- **The settings file**: "Show settings file" selects `config.yaml` in Finder. On
  Windows, where its folder is closed, "Open settings file" opens it in Notepad through
  UAC. On macOS, the file stays readable for administrators only, so TextEdit cannot
  open it, and the docs name `sudo nano`. To let the group of administrators write it
  was rejected: any program of such a user could then make the Core, which is root,
  write where it wants. The Core uses a change to the file after a restart.

### 5.7 Move the data

**Move…** in the settings asks for a folder, and `synnax service move <folder>` moves
the data there. A move by hand needs a terminal, because the folder is closed. It is a
command of its own, not a setting of `synnax service set`, because it takes hours, not
one restart. The copy is a function of `core/pkg/storage`, which knows the files and
their lock.

- **Copy, then stop**: The Core still records while its data is copied, and again until
  little is left to copy. The Core then stops, the files that changed are copied, the
  config file gets the new folder, and the Core starts. PostgreSQL documents the same
  method for a
  [backup with little downtime](https://www.postgresql.org/docs/current/backup-file.html).
  The Core stops for the time of the last copy, not for the hours that the first one can
  take. That copy reads the open file of each channel that records, up to 1 GB each, and
  writes little of it. So it takes seconds for most Cores, and longer for one that
  records many fast channels.
- **What a copy does**: It reads a file again when its size or time changed, or when
  that time was less than 2 s before the last copy. It writes only the parts of 1 MiB
  whose hash changed. To copy only what is new at the end of a file was rejected,
  because the Core can write over an earlier part. It removes what the Core removed, and
  syncs each file before the config file changes. It leaves out the `LOCK` files: on
  Windows no other program can open them, and on macOS a program that closes one also
  gives up its own lock on it. On Windows, it opens each file so that the Core can still
  rename and remove it. It refuses data that holds a link, because the target can be on
  another disk.
- **The lock**: From the stop until the Core serves again, the move holds the lock of
  the old data. A Core that a user starts in between, and that read the old config file,
  then fails with "the data is locked", and records nothing that the copy would miss.
  The move also holds the lock of the updater the whole time, so no update and no change
  of the settings starts during it. An update that waits goes on waiting.
- **Its own process**: A log out ends the programs that a person started, and a first
  copy can take the night. So the command only checks the folder and writes `move.json`.
  It then starts a process that does the move. On macOS this is a process in a session
  of its own, and the control job hands the request of the tool to such a command. On
  Windows a log out ends each process of the person, so it is a service of its own,
  `SynnaxCoreMove`, which removes itself at the end. To let the service of the Core
  start the process was rejected, because that service cannot when it is stopped or off.
- **The new folder**: The command makes it, or takes an empty one, and closes it as the
  Core closes its data folder. The tool makes `Synnax Core` in the folder that the
  person picks, unless that folder is empty. The command refuses a relative path, a
  folder in the old one, the root of a disk, a network drive, a disk that keeps no
  access rights, a disk without room for the data and the free space to keep, and a
  folder above it that a user who is not an administrator can move. macOS sets a new
  external disk to ignore the owner of a file, so the error says how to turn that off.
  The command measures the data itself, because the size in `core.json` leaves out the
  key-value store and the backups. The Core and other programs fill the disk during a
  long copy, so the copy also ends before it takes the free space to keep.
- **The privacy settings of macOS**: They can keep a background program from an external
  disk, whatever rights it has. The error then names the program and **Full Disk
  Access**.
- **A disk that is not there**: The Core of a service starts only when the folder above
  its data exists, and after a move, only when the data folder itself does. It says that
  the folder is not there, and the system tries again until the disk is mounted. Before,
  it made an empty store on the disk of the system, and the data seemed to be gone.
- **The end**: The Core starts with the new folder, also when it did not run before,
  unless an administrator stopped it. The old folder stays until the person deletes it,
  and the window shows where it is.
- **A failure**: The move stops the Core, puts the config file back, starts the Core
  with the old data, and removes the new copy. When a power cut ends the move, the Core
  starts with the old data. A file `MOVING` marks a copy that the Core does not use, so
  the next move removes such a copy, and no folder of a person. The mark goes before the
  config file names the folder, so no move removes a folder that the Core used.
- **A cancel**: An administrator can cancel a move that copies, with **Cancel** in the
  window or `synnax service move --cancel`. The command writes the file `move-cancel` in
  the state folder, which the process of the move looks for each second, and waits until
  that process has removed the copy and the record. The process looks one last time
  after it recorded that it needs the Core stopped, and the command refuses from then
  on. To end the process with a signal was rejected: it could leave the Core stopped. An
  uninstall cancels a move first.
- **Progress**: `move.json` holds the bytes copied and the whole size, so each user of
  the computer sees the move and none can restart the Core in the middle. An
  administrator can still stop it. A stopped Core can start (§4.2) until the last part
  of the copy, which needs it stopped.

### 5.8 Use the data of an older Core

Until 0.62, macOS had no service, so each person there started the Core by hand, and
some do on Windows. The installed Core starts with data of its own, so their data seems
to be gone. The tool finds it, and the installed Core works on with a copy.

```
Data of an older Core
~/Desktop/synnax-data
48 GB, last used today, running now

[ Use this data ]   Choose another folder…   Start empty
```

- **When it shows**: Until the first setup ends, also while the new Core cannot start
  because an older one holds its port. An installer with a window no longer warns or
  fails because of an older Core, since the tool opens next. Later, **More** has "Use
  data from an older Core…". It asks first, because what the new Core recorded then
  stays behind in its folder.
- **How it finds the data**: `synnax service find-data` has the rights of the person and
  changes nothing. It reads the folder, the arguments, and the `SYNNAX_` variables of
  each Core that runs, then the config files of a Core up to 0.62:
  `/usr/local/synnax/config.yaml`, and `.synnax` in the home folder for an empty
  `--config`. It then looks for folders named `synnax-data`: with Spotlight on macOS,
  where a search of its own would make the system ask about each private folder, and in
  the home folder and on the top of each disk on Windows. A folder counts only with the
  stores of a Core, `kv` and `cesium`. The Core of Desktop (RFC 0063) does not count.
- **The person decides**: The tool takes no folder by itself, also not when it finds
  only one. The Core that runs comes first, then the data that was used last.
- **A copy, never the folder itself**: The new Core converts the data, and an older Core
  cannot read it after that. The older folder stays as it is. The copy gets a new folder
  beside the data of the new Core. The tool checks the room before the older Core stops.
  With too little, the person can first move the new data to a larger disk (§5.7).
- **The person reads, and the service writes**: macOS can keep a background program from
  the Desktop, Documents, and Downloads folders, whatever its rights, and asks the
  person when a program in a window opens them. So `synnax service send-data` reads the
  folder with the rights of the person, and the tool sends its output to
  `synnax service use-data`, which has the rights of the service. The output is a tar
  archive, like a backup of the Core. Its first entry has the settings and the size of
  the rest, so an archive that ends early fails. `use-data` checks each name and makes
  each file itself, so no link and no owner reaches the service. A copy in a folder that
  both can open was rejected, because a program of the person can still change it.
- **The older Core stops first**: The tool asks, names what ends, and gets the rights of
  an administrator before anything stops. `send-data --stop` then stops the older Core,
  as Ctrl+C does, and holds the lock of its data until the end. Without `--stop`, it
  refuses a folder that a Core works on, so a Core that started after the search never
  stops by surprise. When it cannot stop the Core, such as for a Core of another user,
  the error says how to stop it. Nothing records until the new Core serves. To copy
  while the older Core works was rejected: the two halves would have to compare each
  file, for a step that a computer takes once.
- **Its settings come along**: The new Core gets the address, the encryption with its
  certificates, the license, the name of the root user, the key of the stored secrets,
  and the settings of the Driver, and Windows the firewall rules (§7.1). `use-data`
  takes a fixed list, and no path: the content of a file comes in place of its path.
  When neither a Core that runs nor a config file names the folder, the new Core keeps
  its own settings. The result then says that only this computer can connect, with a
  button to change that.
- **The switch**: The rest is a move (§5.7), with the same record, lock, bar, cancel,
  and way back. The config file changes once, and the certificates get a new folder, so
  the old file brings all of it back. The tool must stay open for the copy. After a
  failure or a cancel, the person can start the older Core again, once the new one gives
  its port back. So the record of a canceled copy stays, without an error, and the tool
  says this until the person dismisses it. The older users come along, so the first
  setup asks for no password. When the root user still has the shared password of 0.62,
  the page for the first password follows, with "Keep the current password".
- **In a terminal**: `sudo synnax service use-data [--stop] <folder>` does both halves.
  The other two commands are hidden.

## 6 The Console

An administrator in the Console sees a **Core** page in Settings, on every platform
where the Core runs as a service: state, version, uptime, address, last backup, free
disk space, recent log lines, the support file, and Restart. A new API package,
`core/pkg/api/installation`, serves it. Every operation needs `update` on
`builtin:version`, the grant that marks an administrator of the Core in RFC 0102
decision 8. Install, start, stop, and "why it does not start" stay in the tool, because
a Core that is down cannot serve them.

Only the TypeScript client has these operations, because only the Console uses them. A
script on the computer of the Core has `synnax service` and `synnax update`. The API is
the same for each client, so the Python client can add them with no change of the Core.

Restart needs no new right. On Linux and macOS, the Core exits with code 1, and systemd
or launchd starts it again. On Windows, it starts `synnax service restart` as a process
of its own, because Microsoft does not promise that the failure flag counts before the
next start of the computer (§4.3).

**Update the Core** appears on that page when three conditions hold:

1. The Core runs as an installed service, on Windows or macOS. On Linux the service user
   cannot replace the binary.
2. An administrator of the computer turned on "Updates from the Console" in the tool. It
   is off by default, and is the key `console-updates` in `config.yaml`, which the Core
   reads again for each request.
3. The connection of that Console is encrypted: TLS that ends at the Core. A plain
   connection from the same computer (§7.0) does not count, because a proxy or a tunnel
   there looks the same. A person at that computer uses the tool.

The Core checks them, not the Console. It then takes the path of §5.4: the same signed
download, wait, backup, and undo. RFC 0102 decision 4 rejected this button because the
Core cannot replace itself in Docker or in a terminal, which condition 1 answers, and
because administrator rights on the host are the right gate, which condition 2 keeps.
The page never offers a file, so a stolen Console login can only install a version that
Synnax signed, and never an older one. Updating now in place of a wait, and the cancel
of a wait, need the same three conditions.

An update that waits installs also when "Updates from the Console" goes off in the
meantime: the Core took it while it was allowed, and the tool shows it with **Cancel
update**. The Core refuses a version whose update it undid, and starts no updater for
it, so `update.json` keeps the cause of the failure. The page then names the way to
allow that version again, but has no button for it, because an administrator of the
computer decides that: the tool, or `synnax update retry` on Linux.

The Console reads the newest version from the feed of §5.4, and the Core makes no
request of its own for it. When the Console cannot read the feed, the page says so and
names the two ways that are left, both on the computer of the Core: the tool, and an
update from a file.

## 7 Encryption

### 7.0 Plain on this computer, encrypted beyond it

A new install serves TLS with a certificate that the Core makes. A browser on the same
computer would then warn about it on the first screen a new user sees. So a listener
gets one new key, `plain-loopback`: a connection from a loopback address may skip TLS,
on the same port. All other connections need it. Desktop already runs plain on loopback
(RFC 0063). Putting the Core's CA in the trust store of the computer was rejected: a CA
key on disk that the whole computer trusts is a risk, and macOS refuses it without a
dialog.

The installers write the list form of `listen` (RFC 0045), with `source: auto` and
`plain-loopback`, in place of `--insecure`. The Core refuses `--auto-cert` beside a
list. Two parts change:

- `serveSecure` (`core/pkg/server/server.go`) splits plain HTTP/1 from TLS today, only
  to redirect it. It must serve it to a loopback client, and also match plain HTTP/2,
  which gRPC needs. The embedded Driver connects without TLS, at the loopback address of
  such a listener. A standalone Driver or a C++ client on that computer connects as its
  own configuration says. The Core judges the address of the peer of the connection,
  never a header or a name that the client sends. A reverse proxy on the computer is
  therefore a loopback client too, and the docs say so.
- The `auto` source signs only for the host of the listener, which is `localhost`. It
  must also cover the name and the addresses of the computer. The network can give an
  address after the start, so the source reads them again when a client reaches an
  address that the certificate does not cover. The names in a certificate come only from
  the computer itself, never from the client. One signing serves all handshakes that
  wait for it, and when it fails, the old certificate stays with a warning.

An existing install stays plain until an administrator sets "Security" to TLS in the
tool, which says that scripts and Consoles on other computers must then use TLS, and
restarts the Core.

- **Lifetimes**: A CA that the Core makes is valid for 20 years, because each new CA
  makes every person compare a code again. The certificate that it signs is valid for
  one year, and the Core renews it with no restart. A CA that exists keeps its date. The
  tool, `synnax service status`, and the log warn 60 days before it ends, and say what
  to do.
- **Certificates of the operator**: The certificate folder can hold a CA or a node pair
  that the operator put there. Turning on encryption makes only the pairs that are
  missing, for version 0.62 after an undo, and never changes a file. When only one file
  of a pair exists, the change stops and names it. An install with `--encrypt` checks
  the CA pair in the same way, because an `auto` listener replaces a `ca.key` that has
  no `ca.crt`.
- **A wrong clock**: A computer with an empty clock battery starts years back, before
  the start of its CA. The Core still starts and records: the embedded Driver needs no
  certificate on a listener with `plain-loopback`. Other computers cannot connect, and
  the same three places say so, and tell the person to check the date. Each compares the
  dates of the CA with the clock when it shows them, so the warning goes away with the
  cause. The Core signs a new certificate by itself. An ended CA has the same effect. A
  Core without `plain-loopback`, or on one address of a network, does not start with
  such a CA, because its Driver must verify the certificate there: another program can
  hold the port on 127.0.0.1. A missing `ca.key` also stops the start, because a person
  removed it, and a new CA in silence would hide that.
- **The port on loopback**: macOS and Windows let a second program bind a port on
  127.0.0.1 while the Core holds it on every interface. That program then gets the
  connections of this computer, without TLS. So on both, the Core also binds 127.0.0.1
  and ::1 itself, before it binds every interface, and does not start when another
  program holds one of them. A Core that serves only this computer does not start either
  while a program holds the port on every interface, such as an old Core that a person
  started by hand: it would take the connections of that program, and the data would
  seem to be gone. Linux refuses such a second bind by itself.
- **The first setup** (§5.3) sends two passwords. On a Core with TLS, the command
  accepts only the CA of that Core, which it reads from the certificate folder, before
  it sends anything. A person who installs the service with `--insecure` gives that
  proof up: the command then trusts what answers on the port.

### 7.1 Other computers

- **Reach**: A new install listens on loopback only, with the `loopback` key that
  Desktop uses. "Connections from" in the settings (§5.6) has three choices: this
  computer only, all networks, or one network of this computer. A choice other than the
  first removes the key, and on Windows adds firewall rules, which a person makes by
  hand today. The rules name the program of the service, not its port: a rule for a port
  opens it for each program, and goes stale when the port changes. They let in any
  address on private and domain networks, and only the local subnet on public ones:
  Windows calls a network that it cannot identify public, and a hardware network with no
  gateway often is. The rules have fixed names, so the Core never changes a rule that a
  person made. An existing install already listens beyond loopback, so the window shows
  "All networks", and offers the rules when they are missing.
- **One network**: The Core binds every interface, whatever host its `listen` address
  names (`bindAddress` in `core/pkg/server/server.go`). So a listener gets one new key,
  `networks`, a list of networks such as `192.168.1.0/24`. The Core closes a connection
  before it reads from it, unless it comes from this computer, or both its ends are on
  an interface with an address in one of these networks. The address of this computer
  alone is not enough, because macOS and Linux also take a packet for one network from
  another. A client behind a router is on no network of this computer, so only the
  address that it connects to counts, and a firewall must do the rest. The Driver and
  each program on this computer connect to any of its addresses, as today. The Core
  reads the interfaces for each connection from another computer, so it needs no restart
  for a cable or a new address. A bind to the address of the network was rejected: the
  Core would not start while the cable is out, and an install with such an address today
  would lose its other networks.
- **A wrong list**: The Core does not start with an empty list, with a value that is no
  network, or with `networks` beside `loopback`. To ignore it, as the Core does with a
  key that it does not know, would open every network.
- **License**: A Desktop license works only on a Core that listens on loopback, so the
  page says that other computers need an Enterprise license.
- **Trust in the Console**: The desktop Console cannot connect to a Core with its own
  certificate until a person installs `ca.crt` in the operating system. Instead, the
  Console shows a short code of that CA and asks the person to compare it with the code
  in the tool. The code has 80 bits of the SHA-256 of the CA certificate, in 16
  characters. When they accept, the Console keeps the whole SHA-256 for that Core only.
  The Core sends its CA with each handshake: the Console takes the certificate with that
  hash as the only root, and still checks the signature, the dates, and the host name.
  The host name is safe to check, because the Core signs for each name and address of
  its computer. A changed CA fails with a clear message, and never asks again in
  passing. SSH works this way. A Core that does not send its CA, such as version 0.62,
  has no code, and needs `ca.crt` as today.
- **What that needs**: The Core sends its certificate without the CA today
  (`core/pkg/security/cert/factory.go`), so it must send both, and a new `node.crt`
  holds the CA after the certificate. Version 0.62 sends no CA for `source: auto`. After
  an undo to it, a Console that compared a code cannot connect, so the docs tell a
  person to set "Security" to none first. The TLS proxy of the Console
  (`console/src-tauri/src/tls_proxy.rs`) carries only CNSA 2.0 connections, with one CA
  file for all Cores. It must also carry the Cores that a person accepted, each with its
  own CA and the default algorithms.
- **Clients and browsers**: They keep today's step, `ca.crt`. The tool saves a copy.
- **Browser Console**: A web page cannot read the certificate of a Core, so only the
  desktop Console compares a code.

## 8 Implementation phases

Two fixes land first, outside this plan: the Windows installer keeps the service with
`/S`, and the Core closes its folders to local users, which §4.0 relies on. A CI job
installs the real Windows installer and tests it, and each Windows phase adds its cases
to it. Each macOS phase is checked on a real Mac before it queues, and phases 2 and 4
also on a second Mac with no Synnax on it. Each phase ships its docs page and release
note. A phase that touches a security boundary puts it in commits of its own, which the
PR description names.

- **Phase 1** has its callers at once: `synnax service status` prints the state, the
  cause, and the activity to any user of Windows or macOS, and `synnax service start` by
  a normal user goes through the start right or the control job.
- **Phase 2** starts by proving the two parts of the design with no precedent here: a
  panel that opens over a full-screen program and on a second display on macOS, and a
  Lyra window without Pluto. A failure there changes the technology before more is built
  on it. It adds the verbs of the control job that need an administrator.
- **Phase 4** comes before phase 5, so that phase 5 changes both installers at once.
- **Phase 8** gives the tool its name on screen, in each installer, and in the docs.
- **Phase 9** brings the new layout of the panel and the window with the settings page,
  because the page replaces the switches of the old window.
- **Phase 10** moves the data of a Core that records, on Windows and on a Mac. On the
  Mac it also tries an external disk, because macOS can keep a background program from
  one.
- **Phase 11** first proves, on a Mac with the default privacy settings, that the
  background program cannot read a folder on the Desktop, and that `send-data` from the
  tool can. If both can, the archive goes, and `use-data` copies as a move does. The
  test of each installer starts from a 0.62 Core that runs, with recorded data, a user,
  its own certificates, and another port than the default. A spec opens the data of each
  stable release that the new Core can still read.
- **Phases 8 to 11** ship in the same stable release as phases 1 to 7, so the old names,
  verbs, and settings need no compatibility.

| Phase | Scope                                               | Touches                                                                                                                                                                                                                  | Depends on |
| ----- | --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Run the Core as a service that reports its state    | `core/pkg/installation`, `core/pkg/service/activity`, `core/pkg/api/framer`, `core/cmd/start`, `core/cmd/exit`, `core/cmd/service`, `core/cmd/update`, `schemas`                                                         | -          |
| 2     | Add the tool and install it with the Core           | `manager`, `lyra`, `console`, `core/pkg/manager`, `core/cmd/service`, `core/cmd/update`, `.github`                                                                                                                       | 1          |
| 3     | Update the Core from the tool                       | `core/cmd/update`, `core/cmd/service`, `core/pkg/installation`, `manager`                                                                                                                                                | 2          |
| 4     | Ship a macOS installer and finish setup in the tool | `.github`, `core/cmd/service`, `core/cmd/start`, `core/cmd/update`, `core/pkg/api`, `core/pkg/installation`, `core/pkg/service/setup`, `manager`, `schemas`, `site`                                                      | 3          |
| 5     | Encrypt new installs and trust them in the Console  | `core/pkg/server`, `core/pkg/security`, `core/cmd/listener`, `core/cmd/service`, `.github`, `manager`, `console`                                                                                                         | 4          |
| 6     | Show the health and log of the Core in the Console  | `client/ts`, `console`, `core/cmd/instrumentation`, `core/cmd/service`, `core/cmd/start`, `core/pkg/api`, `core/pkg/installation`, `core/pkg/service/fault`, `core/pkg/transport`, `manager`, `pluto`, `schemas`, `site` | 2          |
| 7     | Update the Core from the Console                    | `client/ts`, `console`, `core/cmd/service`, `core/cmd/start`, `core/cmd/update`, `core/pkg/api`, `core/pkg/installation`, `core/pkg/transport`, `manager`, `schemas`, `site`                                             | 3, 5, 6    |
| 8     | Let each user restart the Core and read its log     | `core/cmd/service`, `core/cmd/update`, `core/pkg/installation`, `core/pkg/manager`, `manager`, `console`, `.github`, `site`                                                                                              | 7          |
| 9     | Change the settings of the Core in the tool         | `core/cmd/listener`, `core/cmd/service`, `core/cmd/start`, `core/cmd/update`, `core/pkg/installation`, `core/pkg/server`, `core/pkg/storage`, `client/ts`, `console`, `manager`, `schemas`, `docs/agents/ux`, `site`     | 8          |
| 10    | Move the data of the Core from the tool             | `.github`, `core/cmd/exit`, `core/cmd/service`, `core/pkg/installation`, `core/pkg/storage`, `x/go/io/fs`, `client/ts`, `manager`, `schemas`, `docs/agents/ux`, `site`                                                   | 9          |
| 11    | Use the data of an older Core                       | `.github`, `core/cmd/service`, `core/pkg/installation`, `core/pkg/storage`, `client/ts`, `manager`, `schemas`, `docs/agents/ux`, `site`                                                                                  | 10         |

### 8.0 Compatibility

An existing Windows install gets the restart setting from phase 1 when the new version
starts. Once that version serves, the install also gets the start right from phase 1 and
the tool from phase 2. Its port, data, encryption, and start type do not change. No
stored record changes shape. `config.yaml` gains optional keys, which an older Core
ignores after an undo: it then redirects plain connections from the same computer to
TLS, as today. Phase 5 pins that with a spec. `networks` needs a warning: Core 0.62
ignores it and serves every network, so the window says so before an undo to that
version. Phase 2 tests three paths against the last stable release: an update, an update
that fails, and an undo. Linux gains only the Console page and
`synnax service support-file`.

## 9 What this RFC does not cover

- **Many Cores in one place**: SY-3037.
- **Linux**: The tool does not run there. A package and systemd serve its users.
- **Backup and restore of telemetry**: RFC 0102 decision 7 keeps it out.
- **The standalone Driver**: It keeps its own service and update path.
- **Sleep**: A computer that sleeps when idle stops the recording, as it does today. The
  docs say how to turn that off.
