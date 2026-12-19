# 135 Configuration as code

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-19
- **Related**:
  [RFC 0039 - Server-side metadata import/export](0039-server-side-import-export.md),
  [RFC 0052 - Server-side bundle import/export](0052-server-side-bundle-import-export.md),
  [RFC 0081 - Typed devices](0081-typed-devices.md),
  [RFC 0114 - Schematic symbol model](0114-schematic-symbol-model.md),
  [RFC 0119 - Channel names, references, and records](0119-channel-names-references-and-records.md),
  [RFC 0120 - Channel storage and time](0120-channel-storage-and-time.md)

## 0 Summary

A Core's configuration becomes a tree of JSON files that a team keeps in Git. The Core
stays the truth: the Console and the files are two ways to edit it, and Git records
history. A person applies files with `sy apply` or with Pull in the Console, after a
plan that shows every change. Each project, and the Core-wide part, applies and records
its commit alone, so teams that share one Core work apart. Files hold no keys: the Core
matches a record by its folder and its name. Milestone 1 makes the whole configuration
go through files and back. Milestone 2 puts a Git repository in the Core, so the Console
can pull, commit, and push, and a range can record the commits in force while it was
recorded.

## 1 Motivation

Today a person can export one record or a project bundle and import it again (RFC 0039,
RFC 0052). Import always makes new keys (RFC 0039 §6.6), so an import is a copy, never
an update. Three tasks have no path:

- An instrumentation engineer changes 40 channel scales for stand 3 and wants a
  colleague to review the change before it reaches the stand.
- A test engineer asks what the configuration was during last week's hot-fire range.
- An admin rebuilds a Core after a disk failure, or brings up stand 4 from the files of
  stand 3.

A fleet customer runs many stands on one Core, each with its own team. A change for one
stand must not reach the others.

## 2 Vocabulary

- **Configuration**: The records a person sets up for a Core: channels, devices, tasks,
  Arc programs, views, enumerations, named colors, custom symbols, ICDs, labels, roles,
  policies, and secret names. Not ranges, statuses, recorded data, users, API keys,
  secret values, or hardware facts that the Driver finds.
- **Tier**: Whether a record belongs to one project or to the whole Core (Core-wide).
- **Unit**: One project, or the Core-wide part. The unit of apply and of commit.
- **Tree**: The folder of files that holds a Core's configuration.
- **Apply**: Make one unit of the Core match the tree, after a plan.
- **Copy**: Bring records from another Core's tree as new records. A copy never deletes.
- **Plan**: Every record that an apply or a copy touches, with the choice for each (RFC
  0119 §2).
- **Path space**: The paths that a project's records can name: the project's own records
  and the Core-wide records.
- **Wiring**: The map on a device from each port or address to the channel that it reads
  or writes.

## 3 Principles

1. **The Core is the truth**: The Console and the files are two writers, and Git records
   history. An apply shows each Console edit that it would overwrite.
2. **A person starts every change**: Files reach the Core, and commits reach Git, only
   by a person's action after a plan. Nothing pulls, applies, commits, or deploys on its
   own.
3. **Names in files, keys in the Core**: A file names each record by its folder and
   name, and each link by path or name (stored-data principle 11.3).
4. **Links go one way**: A project record points at its own project or at Core-wide
   records. A Core-wide record points only at Core-wide records (architecture principle
   1, applied to data).
5. **One home for each fact**: Wiring lives on the device. Hardware facts stay in the
   Core (stored-data principle 10.1).
6. **One write path**: Apply, copy, and restore go through the import plan of SY-6721,
   so every route checks links the same way (stored-data principle 11.7).

## 4 Design

### 4.0 The tree

Core-wide records sit at the root of the tree by type. Each project repeats the same
layout under `projects/<project>/`:

```
synnax.json                                  {"format": 1}
channels/site/power/channels.json
colors/status/colors.json
devices/site/plc.json
enumerations/valve_state.json
projects/stand_3/project.json
projects/stand_3/channels/pressure/channels.json
projects/stand_3/devices/mod1.json
projects/stand_3/tasks/daq_analog_read.json
projects/stand_3/arc/pressure_interlock.json
projects/stand_3/arc/pressure_interlock.arc
projects/stand_3/schematics/overview.json
```

- **One file per record**: Folders in the tree are the record's folders in the Core. A
  channel folder is one `channels.json`, since a folder can hold thousands of channels.
  An Arc program keeps its source in its own `.arc` file.
- **File names**: A lowercase, disk-safe copy of the record's `name`, with a suffix on a
  clash, as `imex.Claims` does today (`core/pkg/service/imex/bundle.go:52`). The file
  name is for the disk. The `name` inside the file is the identity.
- **Format**: JSON in one fixed form: snake_case fields, a fixed field order, and every
  field written. The same records always give the same bytes, so Git shows only real
  changes. Oracle generates a JSON Schema for editors. `synnax.json` holds the format
  version.
- **Not in the tree**: Racks, ranges, statuses, users, API keys, secret values, and the
  hardware facts of §4.3.

### 4.1 Projects and tiers

| Type                                             | Tier                      |
| ------------------------------------------------ | ------------------------- |
| Views (schematic, line plot, log, table)         | One project, or Core-wide |
| Tasks and Arc programs                           | One project, or Core-wide |
| Channels and channel folders                     | One project, or Core-wide |
| Devices                                          | One project, or Core-wide |
| Enumerations, named colors, custom symbols, ICDs | One project, or Core-wide |
| Racks, ranges, labels, secrets, access records   | Always Core-wide          |

Each two-tier type gets an optional `project project.Key` field. It is an ownership
field, apart from the record's `group` placement (stored-data principle 10.9). Views
have this field today (`schemas/synnax/schematic.oracle:1029`), and the new fields copy
its shape. A folder takes the tier of its top parent, as a group move already moves its
records to the project of the new top parent (`schemas/synnax/group.oracle:65-72`).

A device folder is the exception. It sits under the device's rack (`@group pinned`,
`schemas/synnax/ni_device.oracle:125-133`), and racks are always Core-wide, so a device
folder takes no tier. A person sets a device's project apart from its folder, and a
device file names its folder from its rack down.

A project delete goes through the RFC 0119 delete plan. Today that plan deletes only
channels and tasks (`core/pkg/service/layer.go:1808-1811`), and the project field
cascades. A cascade outside the plan would delete channels and tasks without their
deleters: a running task would not stop, and recorded data would go with no plan. So
Phase 2 adds projects to the plan, and the plan lists every record that a project takes
with it.

A record with no project is Core-wide, so every existing task, Arc program, channel,
device, and shared item starts Core-wide. A device that the Driver finds starts
Core-wide, and a person moves it into a project. A project filters lists in the Console,
but never hides a running task.

### 4.2 Paths, names, and links

**Paths**: RFC 0119 §4.2 roots every channel path at the Core. This RFC amends it: the
path of a project channel starts at its project's channel tree. `pressure.pt_01` in
`stand_3` and `pressure.pt_01` in `stand_4` are two channels. A project file or an Arc
program in the project names a path in the project's path space, with no prefix and no
search order. Arc text and calculations in a project resolve in the same path space, so
the channel resolver (`core/pkg/service/channel/resolver`) takes the unit of the record
that it compiles.

**Lookups outside a project**: A client, a writer, a streamer, or a Console search that
names no project matches the path in every unit. RFC 0119 §4.2 says that no lookup is
ambiguous, and two projects that hold one path make that false. A path that two units
hold fails and names both, as RFC 0120 §4.9 item 4 does for a channel path and a device
path. How a client names a project is part of the design that §8 defers.

**One owner for each top-level name**: The Core refuses a create, rename, or move that
would give a project and the Core-wide tier the same top-level channel folder or channel
name. The error names the project. So the first segment of a path names exactly one
tier, and no full path can mean two channels. Today the sibling index keys on the parent
and the name in each scope (`core/pkg/service/group/sibling.go:21-45`), with nothing
that compares two tree roots. It also leaves out a folder whose parent is not a folder
(`:87-117`), so the top-level folders of a project need a place in it.

**The tier check**: A Gorp unique index maps one value to one entry
(`gorp/unique.go:79`), so it cannot say "a Core-wide name clashes with every project,
and projects never clash with each other". The tier check is NEW: one Gorp check, beside
the unique index, that takes a name and an owner and refuses a write when the other tier
holds the name. Its nearest analog is the unique index. Top-level channel names and
device names use the same check.

**Device names**: A device name is unique in its project's path space: two projects may
each hold `mod1`, but `mod1` cannot be both a project device and a Core-wide device. RFC
0120 §4.9 item 4 now says the same (PR #12663), and no built code enforces it yet (only
`serial` has a unique index). The tier check enforces it. A search across the Core shows
the project beside each device.

**Unique names in a folder**: A file matches its record by folder and name, so every
type in the tree needs a unique name in its folder. Today only channels and channel
folders have one (`@group namespaced`, `schemas/synnax/channel.oracle:120-126`). The
names of tasks, Arc programs, views, enumerations, named colors, custom symbols, and
ICDs become unique in their folder, or in their unit when the type has no folder.
Labels, roles, policies, secret names, and projects become unique in the Core. A
migration at Core start renames each duplicate with a numbered suffix and reports the
renames in one status.

**Links go one way**: A project record points at its own project's records or at
Core-wide records. A Core-wide record points only at Core-wide records. Nothing points
from one project into another. Access policies and ranges are not configuration, and
they may point anywhere. Gorp checks this rule in the write, beside the unique and
acyclic checks (`gorp/reference.go:116-129`). The schema marks each record's owner field
and each link that the rule covers, so Gorp knows owners, not projects. A move between
tiers that would break the rule is refused, and the plan lists the links in the way.

### 4.3 Devices and wiring

A device file holds only what people set: name, identifier, folder, and wiring. Rack,
serial, model, resource name, alias, chassis, and ports stay in the Core, because the
Driver owns them (`driver/common/sync.h:86-91`).

```json
// projects/stand_3/devices/mod1.json
{ "name": "Mod1", "identifier": "S3M1",
  "analog_input": { "0": "pressure.pt_01", "1": "pressure.pt_02" } }

// projects/stand_3/tasks/daq_analog_read.json, one entry
{ "type": "ai_voltage", "device": "Mod1", "port": 0,
  "range": { "lower": 0, "upper": 10 }, "scale": { "type": "linear", "slope": 50 } }
```

- **Wiring lives on the device**: The device maps each port, or each Modbus location, to
  a channel path (RFC 0081 port maps). A task entry names the device and the port, and
  how to sample it. Apply fills the task config's `channel` field from the device. The
  config keeps that copy until a follow-up to RFC 0120 Phase 54 removes it.
- **Missing channels**: Wiring that names a path that no channel file and no record
  defines creates the channel at that path on apply. The create step that RFC 0120 Phase
  54 adds at task save gives its data type, and the path takes the place of the name and
  folder that the step proposes. A task entry for a port with no wiring gets a channel
  from the same step, in the device's folder in the device's project. The next export
  writes each one into its folder file and into the device's wiring.
- **Matching hardware**: On a rebuilt Core or after a copy, the plan lists each file
  device with no match. A person matches each one to found hardware once. The Console
  may suggest a match by device type and port count. A file device that the Core lacks
  is created and shows "not found" until a person matches it.

### 4.4 Apply

`sy apply projects/stand_3` applies one project. `sy apply .` applies the Core-wide
part.

- **Three trees**: An apply reads the unit's files at the commit last applied (the
  base), the unit's files now (the target), and the Core's records. A record changed
  only in the files takes the file. A record changed only in the Core keeps the Core's
  version. A record changed in both is a conflict: the plan shows the Console edit that
  the file would overwrite, and the default takes the file.
- **Base files**: In milestone 1 the Core holds no repository. `sy apply` reads the base
  from the checkout's Git at the unit's stored commit, sends the base and the target,
  and the Core makes the plan. In milestone 2 the Core reads both from its own
  repository. `sy apply` refuses a unit folder with uncommitted changes, because a range
  attaches the unit's commit as the record of what was applied (§4.6). The plan warns
  when the commit is not on the remote branch, since a range that attaches it cannot
  open it later.
- **Renames**: A `name` changed inside a file whose path did not change is a rename. A
  name change and a file move together show as a delete and a create, with a "Pair as
  rename" choice.
- **Deletes**: Apply deletes a record only when its file was in the base and is gone
  now. A record with no file is kept. A delete of a record changed in the Core since the
  base is a conflict. Deletes go through the RFC 0119 delete plan, and a delete that
  removes recorded data needs its own yes.
- **Units**: Each unit records the commit it last applied. A project apply that needs a
  Core-wide change names it and stops, and a person with Core-wide access applies the
  Core-wide part first.
- **One transaction**: A unit applies in one Gorp transaction, so one bad record stops
  the whole unit. The channel writer takes a `gorp.Tx` today
  (`core/pkg/service/channel/service.go:369`).
- **No deploy**: Apply changes stored records only. The plan marks each changed running
  task "Changed, not deployed", and a Deploy step follows with a choice for each task.
- **The plan is a Core API**: The import plan of SY-6721 (`PlanImport` and `ApplyImport`
  in `core/pkg/service/imex/session/plan.go:44-69`) grows the matching, renames,
  deletes, and conflicts. The command line and the Console show the same plan.
- **Errors**: Each error names the file and the field path.

### 4.5 Copies

A copy brings a tree, or one project's folder, from another Core as new records. It
never deletes. Device files travel, with their wiring and without hardware facts: the
plan lists each copied device, and a person matches it to found hardware on the target
once (§4.3). Racks, hardware facts, and secret values never travel. The copy binds
secrets by name, and the plan lists each one with no match. An Arc program names its
rack by hostname.

A copy carries each custom symbol, named color, and enumeration that its views use. On
the target, a missing one is created. One at the same path with other contents keeps the
target's version by default, and the plan offers the copied one with its uses. This
departs from RFC 0114's rule that a schematic import carries no symbols, because a
copied view with missing symbols is broken.

### 4.6 Ranges and old versions

A person attaches the commit of every unit to a range. At attach, the Core warns when a
deployed task or Arc program differs from its commit.

The Console opens an old version read-only from the Core's repository, with the shared
records as they were. A channel renamed since then is found by following each rename
through the commits. A path that the search cannot follow shows "Channel not found" with
a picker. A restore makes a new commit, "Restored X from Y", and applies it through the
plan. A restored channel keeps its key, and any other restored record gets a new key
(§6.16). Running tasks change only on a deploy. Old files lift through every later
format migration.

### 4.7 Git in the Core

Milestone 2 adds a Git repository to the Core.

- **Setting**: Repository, branch, and folder. The folder defaults to the root, so two
  Cores can share one branch with a folder each.
- **Credentials**: The Core reaches its remote over HTTPS with a credential that belongs
  to no person and reaches one repository. On GitHub, the customer makes a GitHub App;
  the Core keeps its private key in the secret service and makes one-hour tokens. On
  GitLab, a project access token, and the Console warns before it expires. Other hosts
  take a token or an SSH key.
- **Fetch**: The Core fetches about every 60 s to show new commits for each unit. A
  fetch changes no records and no running tasks.
- **Pull**: A person pulls one unit. The Core shows the plan of §4.4, then applies.
- **Commit and push**: The commit dialog lists changed records by project, each with a
  check box. A commit names the signed-in Synnax user as its author. A push is a
  separate action. When the branch is protected, the commit goes to a new branch, and
  the Console shows the link to open a pull request.
- **Review**: Review happens in pull requests on the Git host. The Core adds no approval
  step.
- **Stored commits**: The Core stores commit hashes, never branch names.

## 5 Implementation phases

25 PRs: 18 for milestone 1 and 7 for milestone 2. Phases 1 to 8 change the Core's
records and rules, and each is useful alone. Phases 9 to 18 build the tree. Phase 5 lets
channels sit in a project and keeps every path owned by one tier in the same PR, since a
project channel with no owner rule makes paths ambiguous. Phase 11 also needs RFC 0120
Phase 54, which puts a device's channels in the device's project. Phase 14 adds the
record of §6.15.

Compatibility: the new `project` fields are optional, so stored records upgrade as
Core-wide records. Phase 8 migrates duplicate names at Core start. Bundles from v0.62
hold keys, and they still import as copies through the legacy path. The path format of
SY-6540 (#10874) shipped in no stable release, so Phase 5 may change it. Phase 17 adds
specs that apply a tree from the last stable release.

| Phase | Scope                                                    | Touches                                                                                                                                                                        | Depends on              |
| ----- | -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------- |
| 1     | Write the same bytes on every export                     | `core/pkg/service/imex`, `core/pkg/api/imex`                                                                                                                                   | -                       |
| 2     | Add a project to tasks and Arc, and plan project deletes | `schemas/synnax/task.oracle`, `schemas/synnax/arc.oracle`, `core/pkg/service/task`, `core/pkg/service/arc`, `core/pkg/service/impact`                                          | -                       |
| 3     | Add an optional project to every typed device            | `schemas/synnax`, `core/pkg/service`                                                                                                                                           | -                       |
| 4     | Add an optional project to shared items                  | `schemas/synnax/enumeration.oracle`, `schemas/synnax/color.oracle`, `schemas/synnax/symbol.oracle`, `schemas/synnax/icd.oracle`                                                | -                       |
| 5     | Put channels in projects and resolve paths per project   | `gorp`, `schemas/synnax/channel.oracle`, `core/pkg/service/group`, `core/pkg/service/channel`, `core/pkg/service/arc`, `core/pkg/service/calculation`, `client/ts/src/channel` | 2                       |
| 6     | Keep device names unique in a project's path space       | `schemas/synnax`, `core/pkg/service`                                                                                                                                           | 3, 5                    |
| 7     | Refuse links from one project into another               | `gorp`, `oracle`, `schemas/synnax`                                                                                                                                             | 2, 3, 4, 5              |
| 8     | Keep record names unique in their folder or unit         | `schemas/synnax`, `core/pkg/service`                                                                                                                                           | 2, 4                    |
| 9     | Match files by folder and name in the import plan        | `core/pkg/service/imex`                                                                                                                                                        | 1                       |
| 10    | Export and import channel folder files                   | `core/pkg/service/channel`, `core/pkg/service/imex`                                                                                                                            | 5, 9                    |
| 11    | Export and import device files with wiring               | `core/pkg/service`, `core/pkg/service/imex`                                                                                                                                    | 3, 6, 9                 |
| 12    | Write files for labels, shared items, access, secrets    | `core/pkg/service`, `core/pkg/service/imex`                                                                                                                                    | 4, 9                    |
| 13    | Carry shared records in a copy                           | `core/pkg/service/imex`, `console/src`                                                                                                                                         | 12                      |
| 14    | Store the commit that each unit last applied             | `schemas/synnax`, `core/pkg/service`                                                                                                                                           | 2                       |
| 15    | Plan and apply one unit with renames and deletes         | `core/pkg/service/imex`, `core/pkg/api/imex`                                                                                                                                   | 5, 7, 8, 10, 11, 12, 14 |
| 16    | Apply and export a tree from `sy` and the clients        | `client/py/synnax/cli`, `client/py/synnax/imex`, `client/ts/src/imex`                                                                                                          | 15                      |
| 17    | Lift tree files through every format migration           | `core/pkg/service/imex`                                                                                                                                                        | 15                      |
| 18    | Generate a JSON Schema for each tree file                | `oracle/plugin`, `schemas/synnax`                                                                                                                                              | 10, 11, 12              |
| 19    | Keep a Git repository in the Core                        | `core/pkg/service/git`, `schemas/synnax`                                                                                                                                       | 15                      |
| 20    | Connect the Core to a Git host with a scoped credential  | `core/pkg/service/git`, `core/pkg/service/secret`, `console/src`                                                                                                               | 19                      |
| 21    | Show how far each unit is behind Git                     | `core/pkg/service/git`, `console/src`                                                                                                                                          | 20                      |
| 22    | Pull a unit through the plan in the Console              | `console/src`, `core/pkg/api/imex`                                                                                                                                             | 21                      |
| 23    | Commit and push changed records from the Console         | `core/pkg/service/git`, `console/src`                                                                                                                                          | 20                      |
| 24    | Attach the commit of every unit to a range               | `schemas/synnax/ranger.oracle`, `core/pkg/service/ranger`, `console/src`                                                                                                       | 14, 19                  |
| 25    | Open and restore an old version                          | `core/pkg/service/git`, `core/pkg/service/imex`, `console/src`                                                                                                                 | 22, 24                  |

## 6 Resolved decisions

1. **The Core is the truth, not Git**: Argo CD and Flux make Git the truth and correct
   the live state to match. Operators edit schematics and tasks in the Console during a
   test, and a tool that undoes those edits breaks the test. Grafana Git Sync is
   two-way, as this design is: "Each repository resource creates bidirectional
   synchronization". The cost is real: the Core and Git can differ, so the Console shows
   the distance.
2. **No keys in files**: Keys in files (an earlier lock, replaced) let an apply update
   by key, but a hand-written file cannot know a key, and a copy to a second Core must
   strip them. RFC 0052 already exports channels by path (#10874). Names unique in their
   folder make the name enough. The cost: a rename in a file needs the base commit to
   find the record (§4.4).
3. **Two tiers**: Project-only records cannot share a cooling-water channel between
   stands. Core-wide-only records let one team's change reach every stand. Two tiers
   serve both, at the cost of an optional `project` field on tasks, Arc programs,
   channels, enumerations, named colors, custom symbols, ICDs, and every typed device.
   Views have the field today.
4. **Links go one way**: Links between projects would let one team's delete break
   another team's view. The cost: no view in one project can show another project's
   channels. A Core-wide view of Core-wide channels serves a site overview.
5. **JSON in v1**: Grafana Git Sync stores "dashboards as JSON files". Metabase writes
   YAML. JSON needs no new parser in the Core. Reading YAML, and writing small edits
   that keep a person's format and comments, is a later goal.
6. **A person starts every apply and pull**: Ignition reloads a project when it scans
   changed files, and a forum report (thread 117340) says a scan restarted gateway
   scripts on every project, "ultimately resulting in equipment downtime". HCP Terraform
   asks for a confirmation by default. Argo CD auto-sync is the rejected option.
7. **Credentials owned by no person**: GitHub turns off deploy keys by default for new
   organizations and recommends "more secure alternatives like GitHub Apps" (changelog,
   2024-10-23). Its installation tokens "expire after 1 hour". Metabase issue 66291
   shows the risk of a credential "owned by a human user".
8. **One unit for each project**: HCP Terraform gives each configuration its own working
   directory in one repository. Grafana's dev and prod instances each sync "a different
   path of the same branch". Argo CD's selective sync "is not recorded in the history",
   so this design records a commit for each unit instead.
9. **Review on the Git host**: Grafana's `branch` workflow opens a pull request.
   Metabase says "no one in Metabase approves them first". An approval step in the Core
   is possible later, and nothing in this design blocks it.
10. **Hardware facts stay in the Core**: A serial number written to a file breaks on a
    rebuilt Core or a copy. Kubernetes keeps status apart from the desired state, and
    Argo CD says the `status` field "cannot be applied as a desired configuration". The
    cost: a rebuilt Core needs one manual match for each device.
11. **Wiring on the device**: RFC 0081 put port maps on typed devices, and RFC 0120 §4.9
    makes the device the one owner of the link from port to channel. CODESYS keeps I/O
    mapping on the device. The cost: a reviewer opens the device file to see what a port
    writes.
12. **Device names unique in a project's path space**: Names unique across the whole
    Core would force every stand to rename identical hardware. The cost: a Core-wide
    search must show the project.
13. **Apply never deploys**: A deploy moves hardware. Apply is a configuration change,
    and a person deploys each task after it.
14. **Top-level names decide the tier**: A check of every full path across two trees
    costs a walk of both trees on each write. A check of top-level names costs one
    lookup and makes every full path unique too. The cost: a project cannot have a
    top-level folder with the name of a Core-wide one. This is stricter than refusing
    only a shared full path, and it keeps every channel folder in one tier. The Git
    prototype (PR #5350, closed unmerged) restarted the running tasks that a pull
    changed. The Git prototype kept keys in files.

15. **One record for each unit's applied commit**: Each unit records the commit it last
    applied in one small record, keyed by its project, with a fixed key for the
    Core-wide unit, as built-in records use. It holds the commit hash, the user, and the
    time, and it deletes with its project. A field on the project was the other option,
    but the Core-wide unit has no record, so the fact would have two homes. AVEVA System
    Platform keeps a DeployedVersion on each instance for the same job.

16. **A restored record keeps its key only if it is a channel**: A deleted channel
    leaves an RFC 0119 tombstone, so a restored channel keeps its key and its recorded
    data. Any other restored record gets a new key, and the files relink it by name.
    This departs from stored-data principle 11.8 for those records. Every tracked link
    to them refuses, detaches, or cascades on delete, so no stored link holds the old
    key. One loss is known: a panel tab stores a view's ID with no tracked link
    (`schemas/synnax/panel.oracle:54`), so a tab that showed a deleted view stays empty
    after a restore. A tombstone for every type was the other option. It adds a stored
    record to every delete.

## 7 Open questions

1. **The Git library**: The Core has no Git library today (`core/go.mod`). Phase 19
   picks one by measuring a fetch and a commit on a tree of 10,000 channels. The Git
   prototype used go-git, with no Git binary, so go-git is measured first.
2. **Branches**: A Core follows one branch at a time, and branches are changes, not
   environments. This is a start, not a lock, and milestone 2 revisits it.

## 8 What this RFC does not cover

- **Templates**: Each stand's files are written in full. A change to every stand is a
  change to each stand's files. A later design decides how templates work.
- **Console screens for tiers and history**: How the Console shows a record's tier,
  moves a record between tiers, and shows history gets its own UI design before Phases 2
  to 5 reach the Console and before Phase 25.
- **Client project scoping**: How a client, a script, and the Console name a project for
  a lookup, a writer, or a streamer gets its own design with the Console screens. It
  lands before a release ships channels in projects, since a copied project makes each
  of its paths match in two units (§4.2).
- **Automatic apply**: A later opt-in.
- **YAML and small edits**: The later goal in §6.5.
- **A hardware file for each Core**: Can be added later with no migration.
