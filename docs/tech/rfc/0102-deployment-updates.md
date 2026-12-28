# 102 Deployment updates

- **Author**: Emiliano Bonilla
- **Date**: 2026-11-04
- **Related**: [RFC 0058 - Release workflow](0058-release-workflow.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0063 - Synnax Desktop](0063-synnax-desktop.md)

## 0 Summary

A deployment is one Core with the Consoles and external Drivers that connect to it. The
Core version becomes the version of the whole deployment. An admin updates the Core with
one command, `synnax update`. Each Console then offers the update that the Core serves,
and each Driver updates itself from the Core. A Console or Driver on another minor stops
work and says how to fix it. The Core backs up its metadata when its version changes,
undoes an update that fails before it serves, and refuses data that a newer Core wrote.
Only users with `update` on `builtin:version` can move a Console past its Core.

## 1 Motivation

- **A Console update took a test cell offline**: At an enterprise customer, someone
  clicked "Update" in the Console. The Console moved to a minor that the Core was not
  on, and runs "just didn't do anything". The customer asked that only admins can start
  updates, because a test cell may stop only in a scheduled window.
- **A mismatch only warns**: Every client warns and stays connected
  (`pluto/src/synnax/Provider.tsx:91-109`, `client/cpp/connection/checker.cpp:134-154`).
  The Core never checks a client version.
- **Nothing ties the Console to its Core**: Every 30 s the Console checks for the newest
  stable Console of any minor, and any user can install it
  (`console/src/platform/version/Updater.tsx:22-52`).
- **A Core update is manual**: `site/docs/src/pages/reference/enterprise/upgrade.mdx`
  lists eight steps, among them a hand copy of the data directory. Linux has no service.
- **The Core has no backup and no downgrade check**: It records no version on disk. Gorp
  skips applied migrations that it does not know (`gorp/migrate.go:88-109`), and Cesium
  ignores a channel version newer than its own
  (`cesium/internal/migrate/migrate.go:72`). An older Core reads newer data wrong.
- **External Drivers are invisible and manual**: No Driver reports its version
  (`schemas/synnax/rack.oracle:40-66`). Only Linux has a supervised service; Windows and
  macOS Drivers run in a terminal (`driver/daemon/daemon_noop.cpp:29-40`).

## 2 Principles

1. **The Core version is the deployment version**: No Console or Driver changes version
   until an admin updates the Core. Then each one follows the Core.
2. **A mismatch stops work where people can see it**: A warning that lets work go on is
   the failure that this RFC removes.
3. **The Core protects its own data at start**: Every update path (`synnax update`, the
   Windows installer, a Docker pull, a binary replaced by hand, Synnax Desktop) starts
   the same Core, so the backup, the downgrade check, and the undo of a failed update
   run there.
4. **Updates work without internet**: Test-cell networks and air-gapped sites update
   from the Core, and an admin adds release files to a Core by hand (§3.5).

## 3 Design

### 3.0 The recorded version

The Core writes its version to `<data>/VERSION`. In `storage.OpenLayer`, after
`acquireLock` and before `openKV` (`core/pkg/storage/layer.go:223-233`), it compares
that version with its own:

| Recorded version | Action                                                        |
| ---------------- | ------------------------------------------------------------- |
| Same             | Opens.                                                        |
| Older or none    | Backs up (§3.1), migrates, then commits or undoes the update. |
| Newer            | Stops with the error below.                                   |

The error reads: "Data was last opened by Core 0.60.1. Run Core 0.60.1 or newer, or undo
the update with `synnax update undo`."

The Core writes the file and an `UPDATING` marker right after the backup, before any
migration runs, so an older Core refuses the half-migrated data. Once the Core opens the
data, and before it serves clients, it commits the update by removing the marker. The
commit also needs the license to cover the new version when it covered the old one
(`core/pkg/service/license/service.go:426-471`). A failure before the commit restores
the backup (§3.1) and exits with: "Update to Core 0.61.0 failed: no space left on
device. The data is back at Core 0.60.1. Run Core 0.60.1, or fix the cause and run
`synnax update retry`." No client writes before the commit, so the undo loses nothing. A
stop request before the commit restores the backup and records no failure, so the next
start updates the data again. A start that finds the marker after a crash treats the
earlier start as failed, as Mender does after a reboot before its commit.

After an undo, the Core records the failed version in `<data>/UPDATE_FAILED`. A later
start of that version refuses at once, with no backup and no migration, so a Docker,
systemd, or Windows service restart does not loop. Another version updates as normal.
`synnax update retry` removes the record. A `0.0.0` dev Core neither checks nor writes
`VERSION`, as in the client checks (RFC 0058 §2.2).

### 3.1 Backups and undo

The backup copies `kv/` and the `meta.json` of every Cesium channel into one archive,
`<data>/backups/<unix seconds>-<old version>.tar`, with a `.partial` name until it is
done. One archive needs one sync: for 10,000 channels and 500 MB of `kv/`, a sync for
each file took 48 s, and the archive took 4 s. It keeps the newest 3. A failed copy
stops the Core from starting. Telemetry files stay out: Cesium migrations must not write
them (`cesium/internal/migrate/migrate.go:70`), and they can be terabytes. A Cesium
migration test fails when a migration changes a telemetry file. A release that changes
the telemetry format must also handle undo for that update. The embedded Driver key
stays out too: a Driver whose saved key fails after an undo makes a new one
(`core/pkg/driver/driver.go:480-517`). This is the Synnax Desktop backup
(`console/src-tauri/src/supervisor/backup.rs`) moved into the Core, and the Desktop copy
is deleted. The `--no-update-backup` start flag turns off the backup, and with it the
undo of a failed update, for sites that snapshot the data directory before each update.
The downgrade check still runs.

`synnax update undo` runs with the Core stopped. It puts back the newest backup, or the
one it names, writes its version to `VERSION`, and prints the Core version to run. With
no name, when `VERSION` already holds the newest backup's version, the last update is
already undone and the undo restores no data. In that case, it puts back `<binary>.old`
(§3.2) when that binary is the backup's version, or, for a backup with no version, when
it is older than `<binary>`. If not, it refuses. Data with no `VERSION` file was last
opened by a Core before 0.61.0, so its backup is named `<unix seconds>-before-0.61.0`. A
backup that a 0.61 Core named `<unix seconds>-unknown` lists the same way. Its undo
removes `VERSION` and cannot name the Core to run. A second undo sees the missing file
as `before-0.61.0`, so the update reads as already undone. `synnax update history` lists
the backups. An undo writes a marker first and removes it last. While the marker exists,
the Core does not start and tells the user to run the undo again. It moves aside the
Cesium directory of each channel that has no `meta.json` in the backup. The channel key
counter lives in `kv/` (`core/pkg/distribution/channel/counter.go:22-38`), so it gives
out those keys again, and Cesium refuses a duplicate key (`cesium/channel.go:157-164`).
Telemetry written to known channels after the backup stays.

_(Amended by RFC 0121 §9.0: after the update that converts Cesium to segments and a
pointer log, an undo loses the telemetry written since that update. The undo restores
the metadata store and each `meta.json`, and moves aside each channel directory that the
backup does not hold. From 0.63, the undo first renames the files of the new layout to
`.undone` names, so the old binary opens the root. The undo of `core/v0.62.0` leaves
them. Either undo restores the old version, so the next start of the new binary is a
converting update again: it runs `synnax repair --convert` itself where the undo left
the new layout, raises a warning status, and converts. No step is manual. A person runs
`--convert` or `--adopt` only when the database identity in the metadata store is lost
or restored with no update in progress. The `.undone` files hold the telemetry that the
undo lost, and nothing removes them: a person deletes them by hand. The undo of an
update that has not committed lost no telemetry, so the new binary then removes the
files of its own conversion in place of the rename, where it can prove that they are its
own (RFC 0121 §9.0). Only the new binary's undo warns and asks first; the old binary's
undo cannot, so the Core raises a warning status after the converting open, and the
release notes say it too. A later update that keeps the Cesium formats backs up no
Cesium file. From RFC 0121 Phase 8 a restore accepts such a backup and runs no
`RestoreMeta` for it, so its undo restores only the metadata store, and the telemetry
stays.)_

### 3.2 `synnax update`

`synnax update <version>` downloads the signed Core for the host from `core/vX.Y.Z`.
`synnax update --file <path>` takes a Core binary. It needs admin rights on the host,
which is the access control for a Core update.

1. Stops the Core service. A Core that runs in a terminal must be stopped by hand first.
2. Keeps the old binary as `<binary>.old` and puts the new one in its place.
3. Starts the Core, which backs up, migrates, and commits or undoes the update (§3.0).
4. Waits for the commit, up to `--timeout` (10 minutes by default). If the Core undoes
   the update, puts the old binary back and starts the old Core. At the timeout, it
   leaves the new Core to finish and exits non-zero. The message tells the admin to run
   `synnax update undo` if the Core undoes the update later.

`synnax update undo` also puts `<binary>.old` back when it is the version of the
restored backup or, for a backup with no version, when it is older than `<binary>`. When
the Core already undid the update, the undo only puts the binary back (§3.1).

Linux gets `synnax service install|uninstall|start|stop|status`, a systemd unit shaped
after `core/cmd/service/service_windows.go`. The Windows installer runs the same update
code instead of its own stop, replace, and start
(`.github/scripts/windows_installer.nsi:81-133`). Docker users pull and re-create. The
Core still backs up and undoes a failed update (§3.0), and the admin then runs the old
image. When a Core release exists past the connected Core, users with `update` on
`builtin:version` see a notice with the command for their Core.

### 3.3 Console updates

The Core build downloads the updater files of the Console release whose web Console it
embeds (`.github/workflows/build.synnax.yaml:684-691`): `Synnax.app.tar.gz` (15 MB), the
NSIS setup (13 MB), and their signatures. The Core serves a manifest for them at
`<core>/console/update/latest.json`. Updates never need the internet.

While connected, the Console checks its Core's manifest. A Rust command sets the
endpoint and version comparator at runtime (`tauri-plugin-updater` 2.14.1,
`src/updater.rs:246,277`), and the rule stays in TypeScript in
`console/src/platform/version/`. The Console offers the update when its minor differs
from the Core's, in either direction, or when the Core's Console is a newer patch.
`dangerousInsecureTransportProtocol` is on, because the Windows installer starts every
Core with `--insecure` (`.github/scripts/windows_installer.nsi:117`). The updater still
requires a valid signature (`console/src-tauri/tauri.conf.json:34-38`). The signature
does not cover the version in the manifest, so on an `--insecure` link an attacker in
the middle can serve an older signed build. That risk is accepted: the Console must take
older builds to match an older Core, and that attacker can already send commands.

A user with `update` on the built-in object `builtin:version` also sees the newest
stable Console from `docs.synnaxlabs.com/releases/console/latest.json` when it is past
the Core's minor. A confirmation names the break first. Only Owner has `update` on
built-in objects by default, as for `builtin:license`
(`core/pkg/api/license/license.go:90-117`). The Console checks it with `access.granted`.
This update comes from the docs site, not the Core, so only the Console can check it.
The check stops accidents; anyone with OS rights can still run an installer.

Synnax Desktop keeps its own updater, because its Core is embedded.

### 3.4 The mismatch screen

Every check of the TypeScript client already reports `clientServerCompatible`
(`client/ts/src/connection/status.ts:307`), and the client keeps checking. When it is
false, `Version.Guard` in `console/src/app/window/guard/Guard.tsx` shows a full window
in place of the workspace: "Console 0.61.0 cannot work with Core 0.60.1". The guard sits
outside `License.Guard`: on an unlicensed Core, the user opens the matching web Console
to activate the license. When the Core reports a matching version, the screen lifts by
itself. The actions are "Update Console" (the §3.3 update, up or down), "Open in
browser" (the Console that the Core serves, which always matches), and the Core list. A
web page that the selected Core served reloads instead, because that Core serves the
Console that matches it. A page from any other origin shows the screen. The mismatch
warning, its notification actions (`console/src/feature/core/notifications.tsx:22-47`),
and the "Version mismatch" badge are deleted.

### 3.5 Drivers

The rack gains a `version` field (`schemas/synnax/rack.oracle:40`), which the Driver
writes with the rack record at each connect (`driver/rack/remote.cpp:116`). The Console
shows it on the rack.

CI writes the Driver version into each Core at build time, as it does the Core version.
The Core serves the files of Driver releases at `<core>/driver/update/<file>`, where
`<file>` is the name of the file in its release, such as `synnax-driver-v0.63.0-linux`,
or that name plus `.ed25519` or `.mldsa` for a signature. The name holds the version, so
a Core can also serve the release that comes next.

The Core keeps the files in `<data>/drivers/<version>/<file>/`, which backups skip. When
a Driver first asks for a file of the Core's own Driver version, the Core downloads it
from `driver/vX.Y.Z` with both signatures and checks them. The three files move into
place with one rename of their folder, so a reader sees all of them or none. The route
needs no login, so a request never makes the Core download another version. At start,
the Core removes all but the three newest of the older versions, so a Core that goes
back still finds its Drivers. A build with no Driver version, such as a source build,
reports Driver `0.0.0` and downloads none. The `--no-driver-download` start flag turns
the download off.

`synnax driver add <file>...` adds Driver releases to a Core with no internet. It checks
both signatures and writes the files as the owner of the data folder. A bundle of the
Core and its Drivers was rejected: it holds about 310 MB for every host, and most need
one Driver.

At each connect, a Driver on another minor than the Core's Driver, or on an older patch,
downloads the Core's Driver, checks both signatures, and replaces itself, as the Console
does (§3.3). A newer Driver hotfix stays. By itself, it updates only while no task runs
and before the tasks that start on their own. A Core update ends each Driver's stream,
and the Driver reconnects with its tasks still running (`driver/rack/rack.cpp`). The
version check and the update run at that connect, before any other task starts. A Driver
with a running task waits for a person, and its rack status names the way in the Console
when the minors differ. On the same minor, the tasks wait at most 30 s for the release
to be ready. Then the Driver goes on with its version and tries again at its next
connect. The tasks also wait for the install of a release that is ready, which gives up
after 90 s on Linux. A Driver that its service did not start, or that is not the binary
its service starts, never updates.

A person can also update or restart a Driver from the Console. The Driver asks its Core
every 5 s for such a request, also when their minors differ. The request names the tasks
that the person agreed to stop. The Core keeps it in memory, and it ends when the Driver
starts again or does not ask for 30 s, so a request never acts late.

A service manager counts a requested restart as a failure, and systemd and the init
script refuse a fourth start in a minute. So the Driver gets the release ready at once,
but installs it and restarts only after it ran for a minute. Then no earlier start
counts. An update at a connect has the same limit after two crashes, but does not wait,
because that would hold back the tasks at each start of the computer. Windows waits 5,
10, then 20 s before a start, and counts again from 5 s when two failures are more than
30 s apart. So a requested restart waits 5 s each time, and a crash loop up to 20 s.

The Driver does these steps in order, and its tasks go on until the last one:

1. Downloads the release from the Core and checks both signatures.
2. Starts the new binary once with the `version` command and compares the version.
3. Asks the Core again. It goes on only when the request still stands and no other task
   started.
4. Puts the new binary in place.
5. Stops its tasks and exits with an error, so its service starts it again. If another
   task started during step 4, it goes on, and its next start uses the new binary.

| Platform    | Who puts the binary in place | What starts the Driver again          |
| ----------- | ---------------------------- | ------------------------------------- |
| Linux       | A root oneshot               | `Restart=` in the unit                |
| NI Linux RT | The Driver, which is root    | The supervisor in the init script     |
| Windows     | The Driver, as LocalSystem   | The recovery actions of the service   |
| macOS       | The Driver, which is root    | `KeepAlive` of the launchd service    |
| By hand     | Nobody: no self-update       | The rack status names what to install |

An update replaces only the binary. A change to a unit, the init script, or the settings
of the service arrives with the next `install`, so a new binary must work with the older
ones.

On Linux, the binary moves to `/var/lib/synnax-driver/bin/synnax-driver`. `install`
creates the folder and makes `/usr/local/bin/synnax-driver` a link to the new binary, so
the commands on `PATH` run the binary that the service runs. Root owns the folder and
the binary (`0755`), and the unit does not list the folder in `StateDirectory`, so
nothing that the `synnax` user can write runs as root. To update, the Driver puts the
release file and its signatures in its state directory and creates a trigger file in
`/run/synnax-driver`. A systemd path unit then starts a root oneshot. It takes the
trigger, copies the staged file into a folder that only root can write, so the `synnax`
user cannot swap it after the check, refuses a copy whose signatures do not name a Linux
Driver, and renames the copy over the binary. It writes its answer where only root can
write. The oneshot never stops or starts the Driver: the Driver stops its tasks only
after the answer, so a refused file stops no task. A stop of the service and a reboot
delete the trigger, and the oneshot refuses one that is older than a minute, so a staged
file never acts late. With no answer in time, the Driver takes the trigger back. When
the trigger is gone and no answer comes, it reports that the outcome is not known.

The oneshot does not ask the Core for a version, because the `synnax` user can change
the Core address that the Driver reads. So that user can install another genuine, signed
Driver release, an older one too.

On macOS and Windows, the service runs as root or LocalSystem, so `install` copies the
binary to a folder that only admins can change, and the Driver replaces it there. The NI
Linux RT init script runs the Driver as root
(`driver/daemon/daemon_nilinuxrt.cpp:110-112`), so its binary stays in
`/usr/local/bin/synnax-driver`.

Today an early shutdown exits 0 (`driver/cmd/start.cpp:64`), so systemd does not restart
it; that changes to a non-zero exit. Release builds sign each Core and Driver binary
with an Ed25519 key and an ML-DSA-87 key. Each signature covers the file name, the
version, and the hash, and each Core and Driver check requires the file it asked for, so
a signed file of another product, platform, or version fails. The Console updater checks
only its own minisign signature. On an `--insecure` link, an attacker in the middle can
serve a signed Core or Driver binary as the Console installer, and the update fails or
breaks the Console. That attacker can already send commands, so the risk is accepted
(§3.3).

A Driver on another patch that cannot update keeps its tasks running. A Driver on
another minor starts no tasks until it updates. Its rack status says "Driver 0.59.3
cannot work with Core 0.60.1", and the description tells the admin to add the release
with `synnax driver add`. `0.0.0` builds are exempt.

## 4 What this RFC does not cover

- **Multi-node clusters**: Each Core of a cluster is a separate concern.
- **Disaster-recovery backups**: A backup of telemetry while the Core runs needs a
  consistent Cesium snapshot. The docs tell users to stop the Core and copy the data
  directory, or to use filesystem or VM snapshots.
- **Python and TypeScript packages**: pip and npm install them in user environments,
  which the Core cannot reach. They keep their warning.

## 5 Implementation phases

Phases 1 to 4 are low risk and add no update machinery. They make a mismatch visible,
protect the data on every update path that exists today, and show each rack's Driver
version. Phase 5 removes the cause of the test-cell incident. The Driver self-update has
the most risk, so it goes last. Each phase updates the docs pages that it changes.

| Phase | Scope                                                  | Touches                                                                                                           | Depends on |
| ----- | ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Block the Console when its minor differs from the Core | `pluto/src/synnax`, `console/src/app/window`, `console/src/feature/version`, `console/src/platform/version`       | -          |
| 2     | Add Core backups, undo, and the downgrade check        | `core/pkg/storage`, `core/cmd`, `console/src-tauri/src/supervisor`                                                | -          |
| 3     | Report Driver versions and stop tasks on a mismatch    | `schemas/synnax/rack.oracle`, `driver/rack`, `driver/task`, `console/src/feature/rack`                            | -          |
| 4     | Serve the matching Console update from the Core        | `core/pkg/console`, `.github/workflows/build.synnax.yaml`                                                         | -          |
| 5     | Update the Console from its Core                       | `console/src/platform/version`, `console/src-tauri`                                                               | 1, 4       |
| 6     | Undo a failed Core update, and update from a file      | `core/pkg/storage`, `core/cmd`, `.github/scripts/windows_installer.nsi`                                           | 2          |
| 7     | Sign releases and download them in `synnax update`     | `.github/workflows/build.synnax.yaml`, `core/cmd`, `console/src/platform/version`, `site/docs/src/pages/releases` | 6          |
| 8     | Run the Driver as a service on every platform          | `driver/daemon`, `driver/cmd`                                                                                     | -          |
| 9     | Serve Driver releases from the Core                    | `core/pkg/driver`, `core/pkg/release`, `core/cmd`, `.github/workflows/build.synnax.yaml`                          | 7          |
| 10    | Update the Driver from its Core                        | `driver/update`, `driver/rack`, `driver/daemon`                                                                   | 3, 8, 9    |

Compatibility: a data directory from any stable release has no `VERSION` file, so its
first start backs up and writes one. Consoles from before this RFC keep polling
`releases/console/latest.json`, which stays. A Driver from before this RFC needs one
manual update to a release with phase 10.

## 6 Resolved decisions

1. **The Core bounds Console updates**: The rule lives in Console TypeScript, not in the
   Tauri updater. A desktop shell that loads its UI from the Core (the Ignition launcher
   model) was rejected; the shell and UI would need a stable contract.
2. **Admins may break the pair**: A mismatch is a normal step of every update. Only
   accidental breaks are stopped. A permission on the update button alone was rejected,
   because the default path must already be safe.
3. **A mismatch blocks**: A read-only mode was rejected; a Console that cannot trust the
   wire format should not show data from it.
4. **Core updates run on the host**: A Console button was rejected. The Core cannot
   replace itself in Docker or in a terminal (TeamCity's UI update has the same Docker
   limit), and host admin rights are already the right gate. Ignition also updates
   through an installer on the Gateway host. The word is "update" everywhere, as in the
   Console.
5. **The backup and the undo of a failed update run in the Core**: Steps inside
   `synnax update` were rejected, because the installer, Docker, and hand updates would
   skip them. Mender, snapd, and the Home Assistant Supervisor undo from outside the
   process, because a new binary cannot bring back the old one. The Core cannot either,
   but it can put the data back, and no client writes before the commit. MySQL, Gitea,
   and Grafana migrate at start and leave recovery to a backup.
6. **Downgrades are refused by version**: Per-layer checks for unknown migrations were
   rejected; they need code in Gorp, Cesium, and Pebble for downgrades that the docs
   already do not support. Postgres refuses data from another version the same way
   (`PG_VERSION`).
7. **Undo is in, general backup is out**: The §3.0 error needs `synnax update undo`. A
   metadata-only `synnax backup` would answer disaster recovery only in part, and the
   name would promise more. Disaster recovery belongs to snapshot tools such as Veeam
   (§4).
8. **`builtin:version` is the admin permission**: A check on the Owner role name was
   rejected; no Console code checks role names, and custom admin roles would fail.
9. **The Core serves the matching Console**: A docs-site route for the newest release on
   a minor was rejected. With it, a Console patch could reach an operator PC before the
   admin updates the Core. The cost is that a Console hotfix needs a Core patch; every
   Console patch since 0.59 already had one. This replaces the independent Console
   hotfix of RFC 0058 §2.2.
10. **Drivers update themselves from the Core**: A per-host `synnax-driver update` was
    rejected; the admin would visit every DAQ PC and cRIO after each Core update.
11. **The Core downloads Drivers on demand**: Downloading all four platforms in
    `synnax update` was rejected; other update paths skip it, and every Core would keep
    about 310 MB it may not use.
12. **A Driver on another minor runs no tasks**: With hardware, a wrong output is worse
    than no output.
13. **A failed version is not retried by itself**: A retry at each start was rejected.
    Restart policies would loop, and each pass would push a good backup out of the 3
    kept. snapd also skips a revision that it reverted.
14. **The Core and Driver share their signing keys**: The Console has its own. A key per
    product was rejected. All the keys would live in the same CI secrets, so one leak
    would expose all of them. The filename check in §3.5 stops one product's file from
    passing as another's in the Core and Driver checks.
15. **The Driver version is set at build time**: Reading it from the embedded binary was
    rejected; a Core built without the `driver` tag has no binary to read.
