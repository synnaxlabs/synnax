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
plan that shows every change. Each project, and the Global tier, applies and records its
commit alone, so teams that share one Core work apart. No file holds the key of its
record: the Core matches a record by its folder and its handle, a short text such as
`daq_read` that the name does not change. Milestone 1 makes the whole configuration go
through files and back. Milestone 2 puts a Git repository in the Core, so the Console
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

- **Configuration**: The records a person sets up for a Core: channels, calculations,
  devices, tasks, Arc programs, views, shared panels, enumerations, named colors,
  scales, text styles, custom symbols, ICDs, labels, roles, policies, certificates, and
  secret names. Not ranges, statuses, recorded data, users, API keys, secret values, or
  hardware facts that the Driver finds.
- **Handle**: The short text that files, links, and Arc text name a record by. It is
  unique in the record's folder or unit. The name of a record is for people and can
  repeat.
- **Tier**: Whether a record belongs to one project or to the whole Core (Global). A
  global record is a record in no project.
- **Unit**: One project, or the Global tier. The unit of apply and of commit.
- **Tree**: The folder of files that holds a Core's configuration.
- **Apply**: Make one unit of the Core match the tree, after a plan.
- **Copy**: Bring records from another Core's tree as new records. A copy never deletes.
- **Plan**: Every record that an apply or a copy touches, with the choice for each (RFC
  0119 §2).
- **Path space**: The paths that a project's records can name: the project's own records
  and the global records.
- **Wiring**: The link from a port or an address of a device to the channel that a task
  reads into or writes from there.

## 3 Principles

1. **The Core is the truth**: The Console and the files are two writers, and Git records
   history. An apply shows each Console edit that it would overwrite.
2. **A person starts every change**: Files reach the Core, and commits reach Git, only
   by a person's action after a plan. Nothing pulls, applies, commits, or deploys on its
   own.
3. **Names in files, keys in the Core**: A file names each record by its folder and
   name, and each link by path or name (stored-data principle 11.3). Only the parts
   inside a record keep their keys (§4.0).
4. **Links go one way**: A project record points at its own project or at global
   records. A global record points only at global records (architecture principle 1,
   applied to data).
5. **One home for each fact**: Wiring lives in the task. Hardware facts stay in the Core
   (stored-data principle 10.1).
6. **One write path**: Apply, copy, and restore go through the import plan of SY-6721,
   so every route checks links the same way (stored-data principle 11.7).

## 4 Design

### 4.0 The tree

Global records sit at the root of the tree by type. Each project repeats the same layout
under `projects/<project>/`:

```
synnax.json                                  {"format": 1}
retention.json
channels/site/folder.json
channels/site/power/channels.json
colors/status/colors.json
devices/site/plc.json
enumerations/valve_state.json
projects/stand_3/project.json
projects/stand_3/scales/pt-104.json
projects/stand_3/channels/pressure/channels.json
projects/stand_3/devices/mod1.json
projects/stand_3/tasks/daq_analog_read.json
projects/stand_3/arc/pressure_interlock.json
projects/stand_3/arc/pressure_interlock.arc
projects/stand_3/schematics/overview.json
projects/stand_3/panels/operations.json
```

- **One file per record**: Folders in the tree are the record's folders in the Core.
  Some types differ. A channel folder is one `channels.json`, since a folder can hold
  thousands of channels, and a palette is one `colors.json`. A calculation sits in the
  entry of its output channel, since it has no name or folder of its own
  (`schemas/synnax/calculation.oracle:141-144`). An Arc program in text mode keeps its
  source in its own `.arc` file. An ICD file names its enumerations by path and carries
  none, although an ICD export carries them today.
- **File names**: The record's `handle`, then `.json`. The rules of §4.2 make a handle
  safe on every disk, so the file name is the handle, and the file does not repeat it.
  An entry of a `channels.json` or a `colors.json` has no file of its own, so it holds
  its `handle`. The two files of an Arc program share one handle.
- **Folder names**: A folder's handle. When the folder has a name that differs from its
  handle, it holds a `folder.json` with that `name`. A folder with no records is not in
  the tree, and an apply that empties a folder deletes it.
- **Names**: The `name` in a file is plain content. Two records in one folder can share
  a name, and a changed name is a change to one line of one file. A file with no `name`
  takes its handle as the name.
- **Keys**: No file holds the key of its record. A part inside a record, such as a task
  entry, a schematic node, or an ICD message, keeps its key, as an ICD import does today
  (`core/pkg/service/icd/imex.go:92-94`). So a binding that names an ICD message by key
  still finds it (`schemas/synnax/mqtt_broker.oracle:93`). Two ICDs can hold one message
  key, as when stand 4 is a copy of stand 3, because the key is unique only in its ICD
  (`schemas/synnax/icd.oracle:486`). That is safe: a task names the ICD beside the
  message (`schemas/synnax/mqtt.oracle:144`), and a binding only tells apart the reads
  and writes of its own device. So no code may look up a part by its key alone. The Core
  gives a key to a part that a person writes with none, and a missing key alone is never
  a change.
- **Format**: JSON in one fixed form: snake_case fields, a fixed field order, and
  defaults written out. A date that is a day, such as the next calibration of a scale,
  is text: `"2026-11-03"`. The same records always give the same bytes, so Git shows
  only real changes. Oracle generates a JSON Schema for editors. `synnax.json` holds the
  format version.
- **Type**: Each file carries the `type` of its record, as an export does today
  (`core/pkg/service/imex/imex.go:119`). A device file needs it most, since `devices/`
  holds every device type.
- **Fields that people set**: A file holds only these. The schema marks each field that
  stays in the Core. These are a rack, a field that the Driver or the Core writes, such
  as a task's `config_hash` (`schemas/synnax/task.oracle:97`), and a link to a record
  outside the tree, such as the ranges of a line plot
  (`schemas/synnax/lineplot.oracle:254`). Export leaves a marked field out, and apply
  keeps the record's value, so it never shows as a change or a conflict. The plan lists
  each marked link that a new record starts without. The status of a PagerDuty alert
  (`schemas/synnax/pagerduty.oracle:23`) is not marked: a file holds its key until the
  handle work settles how a file names a status. Wiring is never marked. The mark is
  NEW. Its nearest analog is `@go wire omit`, which keeps a secret's value off the wire.
- **Units of channels**: The file of an Arc or a calculation lists the unit of each
  channel that it uses, in `units`, so its numbers keep their meaning on another Core. A
  channel that the file does not name keeps the unit of the stored record. In a new
  record, it has the unit that the channel has now.
- **Built-in records**: Every Core has the built-in colors, each with a fixed key, and a
  person can edit one (stored-data principle 10.14). Its handle comes from its shipped
  name, and `builtin` marks its file, so one with a new name is not created twice. A
  built-in color stays global. Built-in enumerations and text styles work the same way.
  Built-in roles and policies are not in the tree, since the Core refuses a change to
  them (`core/pkg/service/access/rbac/policy/writer.go:43-95`).
- **Not in the tree**: Racks, ranges, statuses, users, API keys, secret values, draft
  panels, saved filters of a list (`schemas/synnax/view.oracle`), internal tasks,
  built-in channels, built-in roles and policies, and the hardware facts of §4.3.

**Retention rules.** A rule (RFC 0144) sits in the file of its target, in the field
`retention`: the project's `project.json`, the channel folder's `folder.json`, or the
channel's entry in `channels.json`. The rule of the whole Core is a file of its own,
`retention.json` at the root of the tree. So a rule has no name and no key, and it
follows its target to a new name or a new folder. `retention_version` stands beside the
field, as `calculation_version` does:

```json
{
  "retention_version": 0,
  "name": "site",
  "retention": {
    "keep": "30d",
    "keep_longer": [{ "label": "Acceptance", "keep": "forever" }, { "keep": "180d" }]
  }
}
```

- **Times are text**: `"30d"`, `"1d 12h"`, or `"forever"`. Other files hold a span as
  nanoseconds, but a person reads and edits this one, and a wrong digit deletes data.
- **Both fields are required**: A rule with no `keep` would keep data forever, and one
  with no `keep_longer` would delete the data of ranges.
- **Labels are paths**: An entry with no `label` keeps the data inside any range. A
  label that the Core does not have fails the plan, and an export that cannot name a
  label fails, since the rule means something else without it.
- **Other fields fail**: A field of a `folder.json` or a `project.json` that no file
  holds is an error, so a misspelled rule never passes in silence.

### 4.1 Projects and tiers

| Type                                                         | Tier                   |
| ------------------------------------------------------------ | ---------------------- |
| Views (schematic, line plot, log, table), shared panels      | One project, or Global |
| Tasks; Arc programs, modules, and folders                    | One project, or Global |
| Channels and channel folders                                 | One project, or Global |
| Devices                                                      | One project, or Global |
| Enumerations, scales, named colors, custom symbols, ICDs     | One project, or Global |
| Text styles                                                  | One project, or Global |
| Racks, ranges, labels, secrets, certificates, access records | Always Global          |

Each two-tier type gets an optional `project project.Key` field. It is an ownership
field, apart from the record's `group` placement (stored-data principle 10.9). Views
have this field today (`schemas/synnax/schematic.oracle:1061`), and the new fields copy
its shape. A folder takes the tier of its top parent, as a group move already moves its
records to the project of the new top parent (`schemas/synnax/group.oracle:65-72`).

A device folder is the exception. It sits under the device's rack (`@group pinned`,
`schemas/synnax/ni_device.oracle:125-133`), and racks are always global, so a device
folder takes no tier. A person sets a device's project apart from its folder, and a
device file names its folder from its rack down.

A project delete goes through the RFC 0119 delete plan. Today that plan deletes only
channels and tasks (`core/pkg/service/layer.go:1808-1811`), and the project field
cascades. A cascade outside the plan would delete channels and tasks without their
deleters: a running task would not stop, and recorded data would go with no plan. So
Phase 2 adds projects to the plan, and the plan lists every record that a project takes
with it.

A record with no project is global, so every existing task, Arc program, channel,
device, and shared item starts global. A device that the Driver finds joins the project
of its chassis or master. With no such project, it starts global, and a person moves it
into one. A project filters lists in the Console, but never hides a running task.

A move between tiers needs `update` on the record and on each project that it leaves or
joins. Nothing can grant access to the Global tier, since it is no record.

A chassis or master that moves into a project takes its modules or slaves with it. A
module or slave that changes project through its chassis or master needs `update` on
that chassis or master, and not on the projects. The Driver writes such a move after a
scan, and it has no access to projects. So a role that can edit devices but no project
can also move a module to another project through its chassis. Of the built-in roles,
only the Driver can. A module or slave keeps its project when its new chassis or master
is global. When a task of the project that it would leave uses it, the Core refuses the
move (§4.2), and the scan task shows the error until a person changes that task.

### 4.2 Paths, names, and links

**Handles**: Every record that a file holds or names has a `handle`: channels, folders,
Arc programs and folders, tasks, devices, views, panels, shared items, access records,
credentials, and projects. A path is the handles of the folders from the top down, then
the handle of the record, joined by `.`. No handle holds a `.`, so a path has one
reading.

A handle is a valid Python identifier: letters, digits, and `_`, with no digit first. A
create refuses a keyword of Python or of Arc. The handle of a channel, an Arc program,
or an Arc folder has at most 128 characters, and every other handle has at most 63.

A person can type capitals, and the Core keeps them. Two handles that differ only in
case are one: a create refuses `ox_tank_pt` beside `Ox_Tank_PT`, and a lookup by a
handle or a path ignores case. So no two files clash on a disk that ignores case. Arc
compiles are the exception. An Arc identifier has a case, so text in another case fails,
and for a channel the error names the stored path. When the names of two Arc modules or
folders in one folder differ only in case, the upgrade adds a number to the handle of
one, and the imports of it follow.

Some words cannot name a file: `folder`, whose file holds the name of a folder, and the
device names of Windows (`con`, `prn`, `aux`, `nul`, `com1` to `com9`, `lpt1` to
`lpt9`). No record but a channel takes one as its handle, and the Core puts `_` before
one that it makes from a name. The upgrade does this for an Arc module or folder with
such a name too, and the imports of it follow.

**Where a handle comes from**: A create can give one. When it gives none, the Core makes
one from the name. It drops accents, folds to lowercase, turns each stretch of other
characters into one `_`, trims, puts `_` before a first digit, and takes the first free
suffix (`_2`, `_3`). A name with no letter or digit gives the word for the type. A
channel takes no suffix and no such word: its create fails. A create that gives a taken
handle fails, and the error names the holder. An import that makes a copy takes the
first free suffix instead.

**The name of a new channel in a task**: It is a path, and each part is free text. The
last part gives the channel its handle and stays as its name, so `tank.Pressure (bar)`
makes `tank.pressure_bar` with the name "Pressure (bar)". Each part before it finds a
folder by its handle, in any case, or by the handle that the part gives. A deploy makes
a folder that does not exist, with the part as its name, and refuses one whose handle a
channel has. The default name of an integration is one part, also when it holds a `.`. A
deploy adds the first free suffix to a taken handle of a channel.

**A changed name**: The handle follows the name until a person sets a handle that
differs. No field records this. On a rename, the Core compares the handle with the one
that it makes for the old record, ignoring case. When they are equal, or when there was
no name, the handle becomes what the Core makes for the new name. A suffix or a rack
name that the Core added counts as equal, except on a channel, which never gets one.
When the new handle is taken, a record takes the one that a create gives it: with the
name of its rack if it has one, then with the first free suffix. A channel keeps its
handle, since scripts name it, and the plan names the holder. A new name that gives no
handle changes only the name. A followed handle is a changed handle in every other way,
so an export moves the file of the record. A found device follows too, though its handle
came from its alias: a rename of `NI 9205` to `Thrust load cells` changes `cdaq1mod3` to
`thrust_load_cells`.

**A changed handle**: Every stored link holds a key, so links follow. A change to the
handle of a channel or a channel folder has the plan of RFC 0119 §4.11, which rewrites
Arc text. When the path of an Arc module changes, by a new handle or a move, the Core
writes the new path into each import of it, in the same write. The import keeps the name
that its text uses, as `import lib.ox_tank as tank`. An importer that no longer sees the
module keeps the old path, and its compile names it. The Core keeps no alias for the old
handle.

**A found device**: The Core makes the handle when a scan creates the record, from what
tells the device apart on its rack. An NI chassis or device takes its NI MAX alias, so
`cDAQ1Mod3` is `cdaq1mod3`, and it keeps the name `NI 9205`. A LabJack takes its model
and the end of its serial. An EtherCAT slave takes the handle of its master and its own
name. When another rack has that handle, the rack's name goes after it:
`cdaq1mod3_stand_b_pc`. A module has the rack in its handle when its chassis does. A new
alias changes no handle, and neither does a new rack name or a new handle of the master.
After one of these, the Core can no longer tell that it made the handle, so a new name
keeps it too. In all other cases a new name changes a handle that the Core made. The
alias stays in its own field.

**A status**: A status that a record owns has no handle. A file names it through its
owner: `{"task": "daq_read"}`. A status with no owner has a handle that is unique in the
Core. Arc `status.set` finds a status by key, then by handle, then by name, so a v0.62
program still sets the status that it set before.

**Paths**: RFC 0119 §4.2 roots every channel path at the Core. This RFC amends it: the
path of a project channel starts at its project's channel tree. `pressure.pt_01` in
`stand_3` and `pressure.pt_01` in `stand_4` are two channels. A project file or an Arc
program in the project names a path in the project's path space, with no prefix and no
search order. Arc text and calculations in a project resolve in the same path space, so
the channel resolver (`core/pkg/service/channel/resolver`) takes the unit of the record
that it compiles. The path of an Arc module, such as `filters.lowpass`, works the same
way.

**Two keys gain the owner**: The sibling index and the tombstone index both key a path
by its folder and handle, with the zero key at the top
(`core/pkg/service/group/sibling.go:24`, `core/pkg/service/channel/tombstone.go:43-56`).
So the top-level `pressure` folder of `stand_4` would clash with the one in `stand_3`,
and a new `pt_01` in `stand_4` would take the links of a `pt_01` deleted from `stand_3`.
Both keys gain the owning project. Only an entry at the top of a tree needs it, since a
folder key already names one folder. A tombstone at the top of a project stores the
project and deletes with it. A heal never crosses two owners, and a move between tiers
moves the folder's tombstones too. A top-level channel folder of a project has the
project as its parent, as a view folder does. The sibling index exempts such a folder
today (`sibling.go:87-117`), and it must take it in.

**Arc handles gain the owner**: Every Arc program and folder sits below one root folder,
and the handle check and the module lookup start there with no owner
(`core/pkg/service/arc/placement.go:141-190`,
`core/pkg/service/arc/modules.go:141-181`). So two projects could not each hold a
`pressure_interlock`. The one root stays, and the `project` field of each entry tells
the projects apart. An entry deeper down has the project of its folder, and a move
between tiers sets the project of all that a folder holds. Such a move is a path change,
so it checks every importer again (`core/pkg/service/arc/dispatch.go:128`). Phase 2 adds
two rules with the field:

- **Handles**: Directly below the root, the check refuses a handle that the same project
  or the other tier holds.
- **Sight**: A program sees the entries of its own project and the global ones. So each
  lookup by import path takes the unit of the program that it reads for: a compile, a
  module hash, the module list of the editor, and the editor's own checks. The search
  for the programs that import a module (`core/pkg/service/arc/importers.go:77`) goes
  the other way and finds each program that sees the module. So a change to a global
  module reaches its importers in every project.

The language server reads the unit from the stored record that a document's URI names
(`core/pkg/service/arc/service.go:501`). The form that creates a calculation is the
exception, since the record does not exist yet. There the unit is the one that the form
will save the calculation in: the tier of its folder, or, with no folder, the project
that the form was opened in, and Global outside a project. When a person changes where
it will be saved, the completions and errors follow at once. An edit form uses the
stored channel, as above. Phase 7 builds this.

**The path walk**: `MatchPaths` (`core/pkg/service/channel/path.go:35`) walks one tree
from one root today. For a record of a project, it walks from the project's root and
from the Global root. For a global record, it walks from the Global root only.

**Lookups outside a project**: A client, a writer, a streamer, or a Console search that
names no project matches the path in every unit. RFC 0119 §4.2 says that no lookup is
ambiguous, and two projects that hold one path make that false. The lookup reads the
owners of the first segment from the tier check, then walks from each. A path that two
units hold fails and names both. A client names a project to get one match (Phase 6).

**One owner for each top-level handle**: The Core refuses a create, rename, or move that
would give a project and the Global tier the same top-level handle for two folders of
one tree, or for two records of one type. The error names the project. So in one
project's path space, the first segment of a path names one tier, and a path names at
most one record of a type. Two projects may hold the same path. The rule covers every
two-tier type, since a file names channels, modules, shared items, and views by path.

**The tier check**: A Gorp unique index maps one value to one entry
(`gorp/unique.go:79`), so it cannot say "a global handle clashes with every project, and
projects never clash with each other". The tier check is NEW: the scoped unique check
that RFC 0120 §4.9 item 4 asks for. It keeps the owners of each handle, and refuses a
write when the same owner or the other tier holds the handle. Its nearest analog is the
unique index. Top-level handles and device handles use the same check.

**Device handles**: A device handle is unique in its project's path space: two projects
may each hold `mod1`, but `mod1` cannot be both a project device and a global device.
RFC 0120 §4.9 item 4 says the same. The tier check enforces it. A search across the Core
shows the project beside each device. The rule for a found device is above.

**Unique handles in a folder**: A file matches its record by its path, so a handle is
unique in its folder, or in its unit when the type has no folder. Labels, roles,
policies, secrets, certificates, and projects have a handle that is unique in the Core.
A name is unique nowhere. A migration at Core start gives each stored record a handle:

1. A channel, an Arc module, or an Arc folder whose name fits the rule takes it as its
   handle, in the case that it has. A channel takes a keyword too, and an Arc module or
   folder takes it with `_` in front. When the names of two Arc modules or folders in
   one folder differ only in case, one of them gets a number. The channel has no name
   until a person writes one, and it shows its handle.
2. Every other record takes the handle that a create makes from its name, and keeps the
   name.
3. When two records want one handle, a built-in takes it first, then a global record,
   then the lowest key. Between channels, the highest key takes it, since v0.62 read
   that one (RFC 0119 §4.9). A channel chooses before a folder beside it, and an Arc
   module or folder before a program. A handle made for an Arc also avoids one that
   differs only in case, and the name of a standard module.
4. A device that a scan found takes the handle of "A found device" above, and the lowest
   rack chooses first. An NI device that a person renamed follows step 2.
5. A channel that gets a handle other than its old name goes through the text pass of
   RFC 0119 §4.9, so stored Arc text and calculations follow. When an Arc module or
   folder gets a handle other than its name, each import of it follows.

Channels and channel folders get their handles in the migrations of the channel table,
before the step that writes paths into Arc text. So that step writes handles, and each
text changes once. Every other record gets its handle in the last migration, after the
steps that make or edit records.

**Links go one way**: A project record points at its own project's records or at global
records. A global record points only at global records. Nothing points from one project
into another. Three types may point anywhere: a range and the record of a deployed Arc
program, which are not configuration, and an access policy, which controls access to the
records that it names. A policy's file names each record by type, project, and path. On
a rebuilt Core, the Global tier applies before the projects exist. So its plan leaves
out each policy that names a missing record and lists it, and the next apply of the
Global tier creates it. Gorp checks this rule in the write, beside the unique and
acyclic checks (`gorp/reference.go:116-129`). The schema marks each record's owner
field, so Gorp knows owners, not projects. The rule covers each link by default, and the
tables of ranges and of deployed programs are marked as exempt, so a new link type
cannot forget the rule. A move between tiers that would break the rule is refused, and
the plan lists the links in the way. Arc text holds paths, not links, so it stops no
move of its program: the next compile looks up each path in the new tier. The check
covers only the links that a write adds, so a link that an older release stored keeps
working, such as a panel's link to a view of another project. No path can name its
target, so an export leaves the link out and lists it, and an apply keeps the record's
link, as for a marked field (§4.0). The tabs of a panel and the pages of a schematic are
checked only when a write adds one. A panel moves alone, and most of its tabs show views
of the project that it leaves, so a move keeps them.

### 4.3 Devices and wiring

A device file holds the fields that people set (§4.0). Devices come in two kinds:

| Kind                | Types                                                                                                  | In the file                                                                        | Only in the Core                                                                                            |
| ------------------- | ------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Found by the Driver | NI chassis and device, LabJack, EtherCAT master and slave                                              | Name, identifier, and settings such as the startup parameters of an EtherCAT slave | Rack, serial, model, resource name, alias, chassis, the port list of a scan, and all else that a scan reads |
| Set up by a person  | CAN bus, HTTP, Kafka, Logix, Modbus, MQTT, OPC UA, RTSP camera, serial port, Sift, TCP, UDP, WebSocket | Name, and the connection, with each secret and certificate by name                 | Rack, and the server trust of an OPC UA server                                                              |

The Driver keeps the first kind in step with its scans, and writes only the fields in
the last column (`driver/common/sync.h:93-95`). The folder of a device shows only in the
path of its file, never in the text of the file. No scan finds the second kind, but the
Driver writes the server trust of an OPC UA server. With `first_use`, it pins the first
certificate that the server shows (`schemas/synnax/opcua_server.oracle:92-123`). The pin
is this Core's own record of the server, as `known_hosts` is for SSH. So the whole
`server_trust` field stays in the Core. A server created from a file starts at
`first_use`. An apply that changes the address keeps the pin, so the Driver refuses
another server until a person resets the trust.

```json
// projects/stand_3/devices/mod1.json
{ "type": "ni_device", "name": "Mod 1 (bay 2)", "identifier": "S3M1" }

// projects/stand_3/tasks/daq_analog_read.json, one entry
{ "type": "ai_voltage", "key": "ai_0", "device": "mod1", "port": 0,
  "channel": "pressure.pt_01", "range": { "lower": 0, "upper": 10 },
  "scale": "PT-104" }
```

- **Wiring lives in the task**: A task entry names the device, the port or the address,
  how to sample it, and the path of its channel. It is the only link between a port and
  a channel, so no device record and no device file holds a channel (RFC 0120 §4.9 item
  3).
- **Missing channels**: An apply refuses a path that no channel file and no record
  defines, and the error names the path (stored-data principle 11.3). A task entry can
  leave its channel out, so a person can wire new hardware in one file. The next deploy
  then makes the channel at the path that the name of the entry gives (RFC 0120 §4.9
  item 3). The next export writes each one into its folder file and into the file of the
  task.
- **A found device with no record**: The Core never creates one from a file. An NI
  device, for example, requires a rack, a model, and a resource name
  (`schemas/synnax/ni_device.oracle:31`), and only a scan knows them. On a rebuilt Core
  or after a copy, the plan lists each such file, and a person matches it once to a
  device that the Driver found. That device is global, or already in the project through
  its chassis or master. The apply writes the file's fields to that record and moves a
  global one into the unit. That move needs `update` on the device and on the project
  (§4.1). A person without it leaves the device out, or asks someone who has it to move
  the device first. The plan then matches the file to that project device. The Console
  may suggest a match by device type and port count.
- **A set-up device with no record**: The apply creates it from the file. Its rack is
  required too (`schemas/synnax/modbus_server.oracle:425`), so a person picks the rack
  in the plan. A Core with one rack needs no pick.
- **Secrets and certificates**: Each has two sources, the Core or a file on a rack. The
  file of a stored secret holds its name and no value. When the Core lacks that secret,
  the plan names it, and a person creates it before the apply. The file of a stored
  certificate holds its public chain, and its private key as the name of a secret. For a
  secret or a certificate in a file on a rack, the tree holds the name of that file,
  never its contents, and a person picks the rack in the plan, as for a set-up device. A
  certificate that only a pin uses is not in the tree.
- **The rack of a task**: No file names a rack, because a rack has no stable name: the
  Driver names a new one after its computer (`driver/rack/remote.cpp:71-72`). A task
  stays on the rack that it has. A new task goes to the rack of its device. A new task
  with no device, such as the task of an Arc automation, goes to the Core's only rack,
  or a person picks one in the plan. That task has no file of its own: the Arc file
  holds its settings, such as auto start and performance.
- **Left out**: A person may leave a device out, such as a module that is not connected
  yet. The apply then skips the device and the tasks that use it, and stores nothing for
  them. Each later plan lists them again (§4.4).

### 4.4 Apply

`sy apply projects/stand_3` applies one project. `sy apply .` applies the Global tier.

- **Finding the project**: The Core finds the project by the folder that its stored
  commit names (§6.15), then by the handle that the folder has. So a project with a new
  name keeps its folder and its files. When a person moves the folder, neither matches.
  The plan then asks: create a project, or pick the one that the files belong to. It
  offers first a project whose stored folder is no longer in the tree. It also asks when
  the stored commit and the handle point at different projects. A path with no
  `project.json` is an error, so no apply deletes a project.
- **Three trees**: An apply reads three trees. The base is the unit's files at the
  commit last applied, read from the folder that held the unit then. The target is the
  unit's files now. The third is the Core's records. A record changed only in the files
  takes the file. A record changed only in the Core keeps the Core's version. A record
  changed in both is a conflict: the plan shows the Console edit that the file would
  overwrite, and the default takes the file. A record whose file and Core version are
  equal is never a conflict. That is the normal case after a person exports or commits a
  Console edit, a squash merge included.
- **A file with no record**: When the base and the target hold the same file but the
  Core has no record, a person deleted the record in the Console, or left it out of an
  earlier apply (§4.3). The plan lists it and leaves it out by default, and a person can
  create or match it there. It does the same when the file changed since the base, and
  marks a conflict. A person can also pair the file with a record that has no file,
  which is how a file finds a record whose handle changed in the Console.
- **Export with a missing record**: Export and the commit dialog list each file with no
  record, and keep it. They delete it only when a person says so, since the record may
  be one that the Console deleted or one that an apply left out.
- **Base files**: In milestone 1 the Core holds no repository. `sy apply` reads the base
  from the checkout's Git at the unit's stored commit, sends the base and the target,
  and the Core makes the plan. In milestone 2 the Core reads both from its own
  repository. `sy apply` refuses a unit folder with uncommitted changes, because a range
  attaches the unit's commit as the record of what was applied (§4.6). The plan warns
  when the commit is not on the remote's default branch, since a squash merge or a
  deleted branch can drop it.
- **No base**: A first apply and a rebuilt Core have no stored commit, so the base is
  empty. With an empty base, the plan deletes nothing and shows no renames. Each record
  that a file matches and that differs is a conflict. When the unit has a stored commit
  that the checkout cannot read, `sy apply` refuses and names the commit. The error says
  to fetch the full history, since a CI checkout often holds one commit. If no remote
  holds the commit now, `sy apply --no-base` applies with an empty base.
- **Two applies at once**: The request names the stored commit that its base came from,
  and the plan token covers it. Inside the transaction, the Core reads the stored commit
  again. If another apply changed it, the apply fails with `PlanChangedError` before any
  write, and the person plans again. So a stored commit always names what was applied.
- **Matching and renames**: The Core pairs the base files with the target files by path
  first. Paths start at the unit's folder, so a project folder that moved changes no
  pair. A changed name is a change to the record, never a rename. Only a changed handle
  is one: in one folder, a base file and a target file with no pair and the same content
  are a rename. In a `channels.json` or a `colors.json`, one entry that is gone and one
  new entry that differ only in the handle are a rename. A calculation is one too when
  it differs only in the new paths of the channels that it names. When one folder is
  gone and one new folder holds the same records, the plan shows one folder rename. When
  more than one pair fits, or when a file also moves to another folder, the plan shows a
  delete and a create with a "Pair as rename" choice.
- **Deletes**: Apply deletes a record only when its file was in the base and is gone
  now. A record with no file is kept. A delete of a record changed in the Core since the
  base is a conflict. Deletes go through the RFC 0119 delete plan, and a delete that
  removes recorded data needs its own yes.
- **Retention rules**: A rule has a line of its own beside its target's, such as
  `channels/site/folder.json:retention`, so a person can take one and leave the other. A
  rule writes after every other record and before the deletes, since it can name a new
  label or drop the last use of an old one. The Core finds the rule of each channel
  before the writes and after them. When the apply shortens how long the Core keeps the
  data of a channel that holds some, each line that causes it says for how many
  channels, and a person must pick it: a rule, a channel that moves under another rule,
  or a folder that moves. The test runs again for the picked lines, since a line that a
  person leaves out can make another one shorten the time. A rule needs the right to
  delete the samples of its channels, as in the API (RFC 0144 §3.5).
- **Units**: Each unit records the commit it last applied. A project apply that needs a
  global change names it and stops, and a person with global access applies the Global
  tier first. The one exception is a match that moves a found device into the project
  (§4.3), for a person with `update` on the device and on the project.
- **One transaction**: A unit applies in one Gorp transaction, so one bad record stops
  the whole unit. The channel writer takes a `gorp.Tx` today
  (`core/pkg/service/channel/service.go:369`).
- **No deploy**: Apply changes stored records only. The plan marks each changed running
  task "Changed, not deployed", and a Deploy step follows with a choice for each task.
- **The plan is a Core API**: The import plan of SY-6721 (`PlanImport` and `ApplyImport`
  in `core/pkg/service/imex/session/plan.go:44-69`) grows the matching, renames,
  deletes, and conflicts. The command line and the Console show the same plan.
- **Old files**: The Core brings each file through the migrations of its type before it
  compares or writes the record. A file from before trees, such as one that v0.62
  exported, imports as it does by itself, and its links hold keys.
- **Errors**: Each error names the file and the field path. A field that its record does
  not have is an error in a file at the newest version, so a misspelled field never
  passes in silence.

### 4.5 Copies

A copy brings a tree, or one project's folder, from another Core as new records. It
never deletes. Device files travel without hardware facts, and the task files carry the
wiring. The plan lists each copied device, and a person matches it to found hardware on
the target once (§4.3). A device that a person set up travels with its connection, which
still points at the source's equipment. So the plan shows each copied connection, and a
person confirms or changes it before the copy applies. Racks, hardware facts, and secret
values never travel. The copy binds secrets and certificates by name. The plan lists
each link with no match on the target, such as a secret or a global channel.

A copy carries each global record that its files name, such as a named color, a custom
symbol, or a view that a panel shows. It also carries each Arc module that the text of
its Arcs imports, since that text would not compile without it. A copy of a whole tree
keeps the tier of each one. A copy of one project makes each one a record of the new
project, so it needs no global access. On the target, a missing one is created. One at
the same path with other contents keeps the target's version by default, and the plan
offers the copied one with its uses. This departs from RFC 0114's rule that a schematic
import carries no symbols, because a copied view with missing symbols is broken.

A copy makes the retention rules of the project and of its folders and channels. It
leaves out a rule that names a label the target does not have, one whose samples the
person cannot delete, and the rule of the whole Core. The import lists each one that it
leaves out.

A copied Arc is not deployed, and the import lists each one that was. A copied task
keeps its auto start, so a stand that moves to a new Core comes back after a restart.
When a task of the target already starts on the same device, the copy's auto start is
off. The import lists the tasks of both kinds.

### 4.6 Ranges and old versions

A person attaches the commit of every unit to a range. The range stores the time of the
attach and, for each unit, its project, its commit, and its folder from the root of the
repository, since the tree can move later. On a Core that follows no repository, the
folder starts at the root of the tree. The range also stores whether the records of the
unit differed from its commit, as they do before a push. The value is absent when the
Core did not compare them, and the Console then shows "not checked". A second attach
replaces the first, and an attach fails when no unit has a commit. The range keeps the
commit of a project that is deleted later. A reader sees only the commits of projects
that they can retrieve.

At attach, the Core warns for each unit that has no stored commit, whose records differ
from it, or that the Core could not compare. It also names the running tasks, Arc
programs included, that a new deploy would change. A person waits for the attach, so the
fetch and the compares take about 4 s together, and at most 3 s of that is for the Git
host. A unit that the Core had no time left for counts as not compared, and so does one
that applies a commit during the attach. A Core that follows no repository has nowhere
to fetch a commit from, so it warns of no missing commit and compares nothing.

The Console opens an old version read-only from the Core's repository, with the shared
records as they were. A channel renamed since then is found by following each rename
through the commits. A path that the search cannot follow shows "Channel not found" with
a picker.

A restore applies the old files as a new target through the plan, so it can conflict,
refuse, or be canceled like any apply. Each line takes the old file by default, also
over a record that only the Console changed: to drop those edits is what a restore is
for. The plan marks each such line and counts the edits that no commit holds, and a
person can keep any of them. The delete of recorded data still needs a pick. Only a
restore that applies makes a commit, "Restored X from Y", in the transaction of the
records. So a restore that fails changes no record and makes no commit, and no later
push carries it. The Core fetches a commit that it does not hold before the transaction
opens. A restore leaves the unit's stored commit as it was, and only a push moves it
(§4.7). So the next pull sees the restored records as Console edits and keeps them. A
restored record gets a new key, a channel included (§6.16). Running tasks change only on
a deploy. Old files lift through every later format migration.

At attach, the Core fetches each commit that it does not hold. It never deletes a Git
object, so a later squash merge or a deleted branch does not lose the commit. The attach
warns when it cannot fetch one.

### 4.7 Git in the Core

Milestone 2 adds a Git repository to the Core.

- **Setting**: Repository, branch, and folder. The folder defaults to the root, so two
  Cores can share one branch with a folder each.
- **Credentials**: The Core reaches its remote over HTTPS with a credential that belongs
  to no person and reaches one repository. On GitHub, the customer makes a GitHub App;
  the Core keeps its private key in the secret service and makes one-hour tokens. On
  GitLab, a project access token, and the Console warns before it expires. Other hosts
  take a token or an SSH key.
- **Library**: go-git, in Go alone, so the Core needs no Git binary. On a tree of 10,000
  channels in 351 files, a commit of one changed file takes about 1 ms of CPU, and a
  read of the whole tree about 17 ms.
- **Store**: The repository lives in the Core's metadata, one entry for each Git object
  and each ref, not in a folder of files. So the metadata backup, a restore, and the
  undo of an update cover the history, and a ref moves in one transaction with the
  record that names its commit. A folder would need its own backup and restore, and
  go-git never syncs its files to disk.
- **One writer at a time**: The repository is bare, so no two people share a worktree or
  an index. A ref moves only inside a transaction of the metadata store, and those go
  one at a time. That is the one lock on the refs. No transaction waits for the network,
  because an open one stops every other metadata write. So a fetch, a pull, or a push
  does its network work first. The transaction that then moves the ref checks that the
  ref is still where the work read it, and the work starts again if not. After a few
  attempts it stops, and the Core raises a status that names the ref. The last
  transaction of a push does not start again, because the host has the commits by then.
  It moves each ref that is still where the push read it. A commit starts from the tree
  at the head of the branch and replaces only the files that the person checked. So two
  teams that commit at the same moment make two commits in order.
- **Fetch**: The Core fetches about every 60 s to show new commits for each unit. A
  fetch changes no records and no running tasks. It stores the commits of a download
  last, so a commit that the Core holds always has its files.
- **Behind**: After its start, a fetch, or an apply, the Core compares the files of each
  unit at its stored commit with the followed branch. A hidden file and a file that is
  not JSON, such as a README, do not count at the top of a unit, because an apply passes
  over them. The number it shows is the changes that the branch got since it last held
  those files. A merge is one change, as a squash is. A plain count of the commits after
  the stored one is wrong when a squash replaced that commit, or when somebody took a
  change back. A unit whose files the branch never held shows that instead of a number.
  The Core computes the list and stores none of it.
- **Pull**: A person pulls one unit, from the remote's head of the branch that the Core
  follows. The Core shows the plan of §4.4, then applies. The plan fetches the branch,
  and the apply takes the commit of the plan, so a push between the two changes nothing.
  A pull never goes back: when the branch holds the unit's stored commit after the
  commit of the pull, the person must plan again.
- **Rights on single projects**: Git does not say whose files a folder holds. So a
  person can pull or restore a folder that a project they can retrieve last applied from
  or pushed to. Any other folder of a project, also one in another tree of the
  repository, needs the retrieve of every project. An apply is a denial when a project
  that the person cannot retrieve last applied from the folder or pushed to it, and no
  project they can retrieve did. One gap stays: a person can apply their own project
  from a folder that no project has now, or push it there, and then read what Git holds
  of the folder, old commits included. Those files hold no secret value, and the stored
  commit names the person who applied or pushed.
- **Commit and push**: The commit dialog lists changed records by project, each with a
  check box. When the Core already knows that Git has another change of a checked file,
  the commit fails with "pull first" and stores nothing. The records stay as they are,
  and the pull shows both changes. A commit names the signed-in Synnax user as its
  author. A push is a separate action. When the branch is protected, the commit goes to
  a new branch, and the Console shows the link to open a pull request. When the remote
  refuses a push because its branch moved, the Core fetches and makes a merge commit if
  the two sides changed different files. If both changed one file, as when the branch
  moved after the last fetch, the push goes to a new branch, as for a protected branch,
  and the Core's copy of the followed branch returns to the head of the remote's.
- **The stored commit after a push**: When a push reaches the branch that the Core
  follows, the pushed commit becomes the unit's stored commit, if the branch held no
  other change to the unit since the stored one. For a unit with no stored commit, this
  holds when the branch had no files of the unit. A range attached next then holds it.
  In every other case the stored commit stays: before the push, while a pull request is
  open, when the branch held another change, and when the answer of the host to a push
  was lost. The next pull then keeps the Console edits that are not on the branch, since
  only the Core changed them. It finds the merged ones equal, so they do not conflict.
  If the stored commit moved before the merge, that pull would undo the edits.
- **Review**: Review happens in pull requests on the Git host. The Core adds no approval
  step.
- **Stored commits**: The Core stores commit hashes, never branch names. So it never
  rewrites a commit. It never deletes a Git object, so a stored commit needs no ref.

## 5 Implementation phases

37 PRs: 21 for milestone 1, 7 for milestone 2, and 9 for handles. Phases 1 to 10 change
the Core's records and rules, and each is useful alone. Phases 11 to 21 build the tree.
Phases 5, 6, and 7 go in that order for a reason: paths gain an owner, then clients can
name a project, then a channel can sit in one. So no release between them holds a path
that a client cannot name. Phase 17 adds the record of §6.15. Phase 1 also adds the mark
of §4.0 and the fold in `Claims`. Phase 2 also keys Arc names and module lookups by
project. Phase 12 also writes calculations and `folder.json`, and Phase 15 writes
`project.json` and `synnax.json`. Scales, retention rules (RFC 0144), and text styles
(RFC 0147) are newer than this plan. A PR for each puts them in the tree files after
Phase 21.

Phases 29 to 36 give each record a handle (§4.2), and they land before 0.63, so no
stable release holds a tree of names. Phase 37 can land later. Phase 13 can land before
or after Phase 33. The later one of the two writes device files by handle.

Compatibility: the new `project` fields are optional, so stored records upgrade as
global records. Phases 8 and 10 migrate the names that break the first form of the rules
of §4.2 at Core start, Phases 29 to 32 fill the handles in their place, and Phase 9
keeps stored links as they are. Bundles from v0.62 hold keys, and they still import as
copies through the legacy path. The path format of SY-6540 (#10874) shipped in no stable
release, so Phase 12 may change it. Phase 20 adds specs that apply a tree from the last
stable release, and single files that v0.62 exported.

| Phase | Scope                                                     | Touches                                                                                                                                                                                        | Depends on                   |
| ----- | --------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| 1     | Write the same bytes on every export                      | `oracle`, `schemas/synnax`, `core/pkg/service/imex`, `core/pkg/api/imex`                                                                                                                       | -                            |
| 2     | Add a project to tasks and Arc, and plan project deletes  | `schemas/synnax/task.oracle`, `schemas/synnax/arc.oracle`, `schemas/synnax/arc_folder.oracle`, `core/pkg/service/task`, `core/pkg/service/arc`, `core/pkg/service/impact`                      | -                            |
| 3     | Add an optional project to every typed device             | `schemas/synnax`, `core/pkg/service`                                                                                                                                                           | -                            |
| 4     | Add an optional project to shared items                   | `schemas/synnax/enumeration.oracle`, `schemas/synnax/color.oracle`, `schemas/synnax/symbol.oracle`, `schemas/synnax/icd.oracle`                                                                | -                            |
| 5     | Key channel paths and tombstones by their owner           | `gorp`, `schemas/synnax/channel.oracle`, `core/pkg/service/group`, `core/pkg/service/channel`                                                                                                  | -                            |
| 6     | Name a project in a channel lookup from every client      | `core/pkg/api`, `client/ts/src`, `client/py/synnax`, `client/cpp`, `console/src`                                                                                                               | 5                            |
| 7     | Put channels in projects                                  | `schemas/synnax/channel.oracle`, `core/pkg/service/channel`, `core/pkg/service/arc`, `core/pkg/service/calculation`, `client/ts/src/channel`, `pluto/src/code`, `console/src/platform/channel` | 2, 5, 6                      |
| 8     | Keep device names unique in a project's path space        | `schemas/synnax`, `core/pkg/service`, `driver/common`, `driver/ni`                                                                                                                             | 3, 5                         |
| 9     | Refuse links from one project into another                | `gorp`, `oracle`, `schemas/synnax`                                                                                                                                                             | 2, 3, 4, 7                   |
| 10    | Keep record names unique in their folder or unit          | `schemas/synnax`, `core/pkg/service`                                                                                                                                                           | 2, 4, 5                      |
| 11    | Match files by folder and name in the import plan         | `core/pkg/service/imex`                                                                                                                                                                        | 1                            |
| 12    | Export and import channel folder files                    | `core/pkg/service/channel`, `core/pkg/service/calculation`, `core/pkg/service/imex`                                                                                                            | 7, 11                        |
| 13    | Export and import device files                            | `core/pkg/service`, `core/pkg/service/imex`                                                                                                                                                    | 3, 7, 8, 10, 11              |
| 14    | Write files for labels, shared items, access, credentials | `core/pkg/service`, `core/pkg/service/imex`                                                                                                                                                    | 4, 10, 11                    |
| 15    | Write files for tasks, Arc, views, panels, and projects   | `core/pkg/service`, `core/pkg/service/imex`, `core/pkg/api/imex`                                                                                                                               | 2, 7, 10, 11, 13, 14         |
| 16    | Carry shared records in a copy                            | `core/pkg/service/imex`, `console/src`                                                                                                                                                         | 14, 15                       |
| 17    | Store the commit that each unit last applied              | `schemas/synnax`, `core/pkg/service`                                                                                                                                                           | 2                            |
| 18    | Plan and apply one unit with renames and deletes          | `core/pkg/service/imex`, `core/pkg/api/imex`                                                                                                                                                   | 7, 9, 10, 12, 13, 14, 15, 17 |
| 19    | Apply and export a tree from `sy` and the clients         | `client/py/synnax/cli`, `client/py/synnax/imex`, `client/ts/src/imex`                                                                                                                          | 18                           |
| 20    | Lift tree files through every format migration            | `core/pkg/service/imex`                                                                                                                                                                        | 18                           |
| 21    | Generate a JSON Schema for each tree file                 | `oracle/plugin`, `schemas/synnax`                                                                                                                                                              | 12, 13, 14, 15               |
| 22    | Keep a Git repository in the Core                         | `core/pkg/service/git`, `schemas/synnax`                                                                                                                                                       | 18                           |
| 23    | Connect the Core to a Git host with a scoped credential   | `schemas/synnax`, `core/pkg/service/git/remote`, `core/pkg/api/git/remote`, `client/ts`, `client/py`                                                                                           | 22                           |
| 24    | Show how far each unit is behind Git                      | `core/pkg/service/git`, `core/pkg/service/commit`, `core/pkg/api`, `schemas/synnax`, `client/ts`, `client/py`, `console/src`                                                                   | 23                           |
| 25    | Pull a unit through the plan in the Console               | `console/src`, `core/pkg/api/imex`                                                                                                                                                             | 24                           |
| 26    | Commit and push changed records from the Console          | `schemas/synnax`, `core/pkg/service/git`, `core/pkg/api`, `client/ts`, `client/py`, `console/src`                                                                                              | 23                           |
| 27    | Attach the commit of every unit to a range                | `schemas/synnax/ranger.oracle`, `core/pkg/service/ranger`, `console/src`                                                                                                                       | 17, 23, 26                   |
| 28    | Open and restore an old version                           | `core/pkg/service/git`, `core/pkg/service/imex`, `core/pkg/service/channel`, `console/src`                                                                                                     | 25, 26, 27                   |
| 29    | Give projects, access, and credentials a handle           | `oracle/plugin/go/query`, `schemas/synnax`, `core/pkg/service/group`, `core/pkg/service`                                                                                                       | 10                           |
| 30    | Give tasks, devices, views, items, and folders a handle   | `schemas/synnax`, `core/pkg/service`                                                                                                                                                           | 29                           |
| 31    | Give Arc programs and folders a handle                    | `schemas/synnax/arc.oracle`, `schemas/synnax/arc_folder.oracle`, `core/pkg/service/arc`                                                                                                        | 29                           |
| 32    | Make a channel's tag its handle                           | `schemas/synnax/channel.oracle`, `core/pkg/service/channel`, `core/pkg/api/channel`, `client`, `console/src`, `pluto/src`, `driver`, `integration`                                             | 30                           |
| 33    | Name files and Git folders by handle                      | `core/pkg/service/imex`, `core/pkg/service/git`, `core/pkg/service/project`, `client/py/synnax`                                                                                                | 26, 30, 31                   |
| 34    | Name channels in files by handle                          | `core/pkg/service/imex`                                                                                                                                                                        | 32, 33                       |
| 35    | Let names repeat                                          | `core/pkg/service`, `core/pkg/api`, `client`, `console/src`, `pluto/src`, `driver`, `integration`                                                                                              | 33                           |
| 36    | Show and edit a handle in the Console                     | `console/src`, `pluto/src`                                                                                                                                                                     | 32, 35                       |
| 37    | Give a status with no owner a handle                      | `schemas/synnax`, `core/pkg/service/status`, `core/pkg/service/arc/status`, `core/pkg/service/imex`, `client`                                                                                  | 29, 33                       |

## 6 Resolved decisions

1. **The Core is the truth, not Git**: Argo CD and Flux make Git the truth and correct
   the live state to match. Operators edit schematics and tasks in the Console during a
   test, and a tool that undoes those edits breaks the test. Grafana Git Sync is
   two-way, as this design is: "Each repository resource creates bidirectional
   synchronization". The cost is real: the Core and Git can differ, so the Console shows
   the distance.
2. **No record keys in files**: Keys in files (an earlier lock, replaced) let an apply
   update by key, but a hand-written file cannot know a key, and a copy to a second Core
   must strip them. RFC 0052 already exports channels by path (#10874). Handles unique
   in their folder make the handle enough. The cost: a changed handle in a file needs
   the base commit to find the record (§4.4). The Git prototype (PR #5350, closed
   unmerged) kept keys in files.
3. **Two tiers**: Project-only records cannot share a cooling-water channel between
   stands. Global-only records let one team's change reach every stand. Two tiers serve
   both, at the cost of an optional `project` field on tasks, Arc programs and folders,
   channels, enumerations, named colors, scales, text styles, custom symbols, ICDs, and
   every typed device. Views and panels have the field today.
4. **Links go one way**: Links between projects would let one team's delete break
   another team's view. The cost: no view in one project can show another project's
   channels. A global view of global channels serves a site overview.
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
    cost: on a rebuilt Core, a person matches each found device and picks a rack for
    each set-up one. A placeholder record for a device with no match was the other
    option. It makes the rack and the model optional for every reader, only to store an
    unfinished state (stored-data principle 10.13).
11. **Wiring in the task**: A task entry already names the device, the port, and the
    scale of a channel, so a map on the device would be a second copy of the link. RFC
    0081 put such port maps on typed devices, and CODESYS keeps I/O mapping on the
    device. RFC 0120 §4.9 takes the port maps off. The cost: a reviewer opens the files
    of the tasks to see what uses a port.
12. **Device handles unique in a project's path space**: Handles unique across the whole
    Core would force every stand to rename identical hardware. The cost: a search of the
    whole Core must show the project.
13. **Apply never deploys**: A deploy moves hardware. Apply is a configuration change,
    and a person deploys each task after it. The Git prototype restarted the running
    tasks that a pull changed.
14. **Top-level handles decide the tier**: A check of every full path across two trees
    costs a walk of both trees on each write. A check of top-level handles costs one
    lookup and keeps the paths of the two tiers apart. The cost: a project cannot have a
    top-level folder with the handle of a global one. This is stricter than refusing
    only a shared full path, and it keeps every channel folder in one tier.
15. **One record for each unit's applied commit**: Each unit records the commit it last
    applied, or last pushed to the branch it follows (§4.7), in one small record, keyed
    by its project, with a fixed key for the Global unit, as built-in records use. It
    holds the commit hash, the unit's path in the tree at that commit, the user, and the
    time, and it deletes with its project. The path is there because a person can move
    the folder in Git, and a changed handle moves the folder of the project. The base is
    then in the old one. A commit from the Core (§4.7) keeps the folder. A field on the
    project was the other option, but the Global unit has no record, so the fact would
    have two homes. AVEVA System Platform keeps a DeployedVersion on each instance for
    the same job.
16. **A restored record gets a new key**: The files relink it by name. This departs from
    stored-data principle 11.8. Every tracked link to a record refuses, detaches, or
    cascades on delete, so no stored link holds the old key. One loss is known: a panel
    tab stores a view's ID with no tracked link (`schemas/synnax/panel.oracle:54`), so a
    tab that showed a deleted view stays empty after a restore. A tombstone for every
    type was the other option. It adds a stored record to every delete. A restored
    channel gets a new key too. Its tombstone sits at the path that the channel had at
    its delete, and the heal of a create looks only at the new path
    (`core/pkg/service/channel/tombstone.go:380`). So the restore follows the channel's
    renames through the commits to that path, as §4.6 does for an old version, and heals
    the tombstone there onto the new key (RFC 0119 §4.12). A delete at that path
    replaces the tombstone there (`core/pkg/service/channel/tombstone.go:128-135`), and
    the files hold no keys, so the tombstone can be that of a later channel deleted at
    the same path. So every heal that a restore makes, at the found path and at the
    restored path, is planned as `channel/tree` plans the heals of a move
    (`core/pkg/service/channel/tree/move.go:304`, RFC 0119 §4.12). The plan lists each
    tombstone and each holder that the heal would move, with `retarget` by default or
    `keep`, and the tombstone goes whatever the picks. `Service.Heals` plans only for
    live channels that move or rename (`core/pkg/service/channel/tombstone.go:434`), and
    the create's own heal takes the defaults (`core/pkg/service/channel/writer.go:521`).
    So Phase 28 adds a plan of the heals of a channel not yet created, a create option
    that hands the heal the plan's picks, and a heal from the found path when it differs
    from the restored one. These three parts wait for the design that names channels by
    handles, and until then a restored channel heals the tombstone at its own path. As
    in every heal, a schematic's command fields and a graph-mode Arc's write inputs keep
    the old key, so the plan lists each holder that keeps one, and it shows a deleted
    channel until a person picks one. When no tombstone is at the found path, because a
    rename that no commit holds moved the channel or a later live channel took the path
    and its links, the restore heals nothing from that path, and the plan says so. The
    delete already dropped the recorded data
    (`core/pkg/service/channel/writer.go:1183`), so the old key would bring none back. A
    script that names the old key fails and needs the new one, and a lookup by path
    keeps working. Reuse of the deleted key was the other option, and the Core has no
    way to reuse one today.
17. **A handle beside the name**: One text for both jobs (the design until 2026-12-28)
    made each name unique and moved files on each rename. A key in files was refused in
    2: a person cannot read or write one. Kubernetes, Terraform, Grafana, Salesforce,
    and Home Assistant each keep a readable handle apart from a label. The cost: one
    more field on 39 types, and a person can see two texts for one record.
18. **No alias for an old handle**: WordPress and GitHub keep one. The cost is a stored
    list and handles that look free and are not. Links inside the Core hold keys, so an
    alias helps only text outside it.

## 7 Open questions

1. **Branches**: A Core follows one branch at a time, and branches are changes, not
   environments. This is a start, not a lock, and milestone 2 revisits it.

## 8 What this RFC does not cover

- **Templates**: Each stand's files are written in full. A change to every stand is a
  change to each stand's files. A later design decides how templates work.
- **Console screens for tiers and history**: How the Console shows a record's tier,
  moves a record between tiers, and shows history gets its own UI design before Phases 2
  to 7 reach the Console and before Phase 28.
- **The shape of client project scoping**: How a client, a script, and the Console name
  a project for a lookup, a writer, or a streamer gets its own design with the Console
  screens. Phase 6 builds it, before a channel can sit in a project (Phase 7).
- **Automatic apply**: A later opt-in.
- **YAML and small edits**: The later goal in §6.5.
- **A hardware file for each Core**: Can be added later with no migration.
