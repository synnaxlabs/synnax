# 148 Linked Cores

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-30
- **Related**: [RFC 0102 - Deployment updates](0102-deployment-updates.md),
  [RFC 0135 - Configuration as code](0135-configuration-as-code.md),
  [RFC 0144 - Retention rules](0144-retention-rules.md)

## 0 Summary

Several Synnax Cores work as one. A person at one Core sees, changes, and operates the
Cores that it links to. A Core can keep a copy of the data of another Core, and a backup
of its records. Each Core keeps working when it is cut off.

Another Core is one more thing outside this Core. So the links stand at doors that a
Core already has: a pass-through at the edge of the network, a service that copies what
its rules say, and one that keeps backups. No other service knows of them.

## 1 Motivation

People run one Core beside each machine, such as a test rig or a plant line, so that the
machine works with no network. Its data then stays beside it. To compare two machines, a
person exports files. To look at a machine from the office, a person needs an address
and a login for each Core. When the computer beside a machine is lost, its records and
its data are lost with it.

## 2 Principles

It relies on principles 1, 2, 5, 6, 10, and 11 of `docs/agents`. It adds five rules:

1. **One data space**: A person looks for a channel, a test, or a schematic, not for the
   Core that holds it. A Core shows in Settings, and where something is broken or out of
   date. No list has a column, a filter, or a group for a Core.
2. **A Core stores only its own records**: A copy belongs to the Core that received it.
3. **Links stay at the edge**: A change to the Core for links must make sense in a Core
   with no links. `depguard` refuses an import of `core/pkg/service/link` anywhere but
   in the layer root, its API package, the API error codec, and its own packages
   (`.golangci.yaml`).
4. **Nothing waits for a link**: Nothing that crosses a link starts, stops, or deploys
   anything by itself. A person does.
5. **A late command fails**: Nothing stores it or sends it again.

## 3 Design

### 3.0 Letting another Core in

An admin of Core A makes a user for Core B, gives it a role, and gives its API key to
the admin of Core B. That role is the limit of the link. Two things are new, and both
make sense with no links.

**A narrowed session.** A login can carry a scope, and the session then does only what
both its user's role and the scope allow.

```oracle
Scope struct {
    name        string        // Who uses the session, for control and for logs.
    permissions Permission[]  // Types of records, and the actions on them.
}
```

- `access.Subject` holds the user and the scope, and each check of a policy takes it.
- A narrowed session is not its user. It owns none of the user's records. It reads and
  changes no password, API key, or session, and it changes no user, role, or policy.
  Without this rule it could widen itself.
- A permission names types of records, never one record, because keys mean nothing on
  another Core.

**A name.** An admin gives a Core a name. It is a record of its own
(`schemas/synnax/core.oracle`). The connectivity check returns it before a login. A Core
needs a name before it holds a link, because the other Core shows it: "Alice, through
Core B".

### 3.1 The link record

```oracle
Link struct {
    key    Key = create
    handle handle.Handle = ""   // Names the link in files and scripts. Unique.
    name   string       // What people here call the other Core. Unique.
    route  Route
    secret secret.Key   // The other Core's API key for this one.
}

Route union on type {
    dial {              // This Core connects to the other one.
        address   net.Address
        transport tls.Transport = tls
        user      user.Key?     // Set when the other Core may also call this one.
    }
    answer { user user.Key }    // The other Core connects here, as this user.
}
```

- Its stored type is `core_link`. A user is in one link at most. A user and a secret
  refuse a delete while a link names them.
- `answer` is for a Core behind a firewall, which nobody can dial. That Core dials out
  with a link of its own that names a user.
- Of the built-in roles, only Owner creates, changes, or deletes a link, because it
  names a user and a key. A person needs `retrieve` on a link to go through it, which
  Engineer, Operator, and Viewer have.
- The status of a link is `connecting`, `connected`, `other_release`, `disconnected`, or
  `shut_down`, with the version at the last contact. A Core that stops in good order
  says goodbye, so its link shows no warning.

### 3.2 The connection

`core/pkg/service/link/conn` makes one kind of connection, which either side can dial.
The Core that dials uses the port that serves the Console, logs in, and keeps the
connection by an HTTP upgrade. The connection then carries HTTP/2. Calls and copies
share it, and neither side knows who dialed.

- **Age of data**: A byte that comes out left the other Core at most 1 s ago, or the
  connection ends. Each side sends a beat every 50 ms, and the other side returns it in
  line with its data. So the proof needs no shared clock. The pings of HTTP/2 pass on a
  link that is slow but never silent.
- **Data on the way**: At most 64 KiB, or a full line looks late. With 128 KiB, a line
  of 2 Mbit/s that was full both ways was cut in 10 of 20 tries, and with 64 KiB in
  none.
- **Speed**: The bound also limits the speed to 64 KiB for each round trip, which is
  0.65 MB/s at 100 ms. 200 channels of `float32` at 1 kHz need 0.8 MB/s, so they fit a
  local network, and a far line needs fewer samples.
- **One connection for each user and direction**: A link over which both Cores call has
  two. A new one waits up to 2 s for the old one to end. A second Core with the same key
  is refused.
- **Releases**: Between two minor releases, a link comes up but passes only an update.
  Its state is `other_release`, and the status names both releases. The Core that sends
  a call refuses each one that is not on a fixed list: the connectivity check, the login
  with its renewal and its logout, a read of the state of the installation, and an
  update with its resume and its cancel (Phase 20). Each Core on the way checks only the
  next one, so the list also reaches a Core of another release behind a Core of the same
  one. Over a link between two minor releases, no call goes on to a second link. The
  login asks only for the rights that the list needs. The first release that has links
  holds this list, because the older of two Cores needs it too. A later release can add
  a field to a call of the list, but never removes one, renames one, or changes its
  type. A Core also takes a request without the new field. A later release can add a
  value, such as a new step of an update. So the client that updates linked Cores reads
  only the fields that it needs, and takes a value that it does not know. Open: whether
  a request to update a Driver, and a read of its state, cross too.

### 3.3 The pass-through

`/api/v1/link/{key}/...` on Core B is the API of Core A. Core B hands over the bytes and
holds no type of Core A.

- Core B checks the session of the person as on any route. It then opens a narrowed
  session on Core A for that person, with the policies that the person has on Core B for
  whole types of records. A policy on single records does not cross. It opens a new
  session when they change.
- The token of the person never leaves Core B. Only a short list of headers crosses each
  way.
- An answer of Core A reaches the browser from the address of Core B, where the person
  is logged in. So it is always data, never a page: Core B sets `nosniff` and a content
  policy that allows nothing.
- A path can name up to 8 links, and each Core on the way narrows the session by its own
  role.
- A call that never left Core B fails with `sy.link.down`, or with `sy.link.release`
  when the other Core has another minor release. A call that Core A may have acted on
  fails with `freighter.interrupted`. The Console never says that such a command failed.
- In TypeScript and Python, `client.links.open(...)` returns an ordinary client of the
  other Core.

### 3.4 Replication: channels and samples

A link alone copies nothing. A policy on the Core that gets the copies says what it
keeps of each linked Core. It makes one rule on each Core that sends, and only that rule
decides what is copied, as retention rules say what a Core keeps (RFC 0144). Nothing
starts or stops, and there is no task: a new channel in a covered folder is copied by
itself.

```oracle
Policy struct {                // On the Core that gets the copies.
    key     Key
    saved   telem.TimeStamp    // Only the Core sets it. Each save is later.
    every   bool = false       // Also everything of each Core that no entry names.
    cores   Source[]
    samples Samples
}

Source struct {
    core       uuid            // The cluster key of the Core that sends.
    everything bool = false
    targets    resource.ID[]   // Parts of that Core.
    except     resource.ID[]
}

Rule struct {
    key        Key
    link       link.Key       // The Core that gets the copies. The rule goes with it.
    policy     PolicyKey      // The policy on that Core that made the rule.
    everything bool = false   // Every channel that no nearer rule covers.
    targets    resource.ID[]  // Projects, folders, and channels.
    except     resource.ID[]  // The parts inside the targets that stay out.
    samples    Samples        // All of them, or one value for each group of samples.
}

Destination struct {
    link         link.Key
    from         telem.TimeStamp = 0
    keep_deleted bool = false      // Keep there what a person deletes here.
    projects     ProjectPair[]     // Where a person picked another project there.
}
```

- **Which rule applies**: A link has one rule at most for each target, and one for
  everything. The nearest target answers whole for a channel, and only the `except` of
  its rule counts. A nearer target inside a part that is left out still answers for its
  own part.
- **A target that a person deletes**: It leaves the rule. A rule that loses its last
  target stays and copies nothing. It never grows to the whole Core, so `everything` is
  a field of its own. A save refuses a new rule that names nothing.
- **What holds for a Core as a whole**: The destination holds it, not each rule. Else a
  rule for one folder could turn off `keep_deleted` by accident, and a delete here would
  take the only other copy.
- **How a policy gets to a Core**: At each connection and after each save, the Core that
  gets the copies sends all of its policies, and those deleted, in one call. The other
  Core does only what is newer than the last order that it did. So a Core with no
  connection at a save still gets it, and a policy lost in a restore changes no rule.
- **Who edits them**: Owners and Engineers, on the Core that gets the copies. They need
  the right to read every link and every sample there. The Core that sends also checks
  the user of the link: it must be allowed to create and update rules, and to read the
  samples. There a person can delete a rule, but not make or change one. The rule stays
  deleted until its policy is saved again. A person with rights only on the Core that
  sends asks an administrator of the other one.
- **What a person sees**: A status for each link says how far the policies are, and
  names each refusal and each part that the other Core does not have.
- **Before a save**: A preview says how many channels newly cross, how large their
  samples are, how many bytes came in the last hour, and which channels stop.
- **Before an ungroup or a move**: The plan of an ungroup names each rule that changes.
  Not built yet: a move names them too, and both name the channels that newly cross.
- **What the Core remembers**: How far each copy is, and what a person deleted there. It
  goes with the link, not with the last rule. So a rule that comes back brings nothing
  back that a person deleted there. To send all of it again, a person copies again.
- **One link for each Core**: The status of a second link to a Core says why it copies
  nothing.
- **What it leaves out**: Virtual channels, the metrics of the Core, and copies. So data
  never goes in a loop, and data from Core A reaches Core C only over a link between the
  two. A channel that Synnax made for its own work is copied only by a rule that names
  it. A calculated channel stays on its Core, and a person can stream it through the
  link.
- **Origin**: A copy stores the cluster key of the Core that made it and the key there.
  The pair is unique, so the Core finds its copies by it, and people can move them.
- **Place**: A channel goes to the project with the same name, which is made when it is
  missing, at its own path. A Global channel goes to Global. The pair then holds by key.
  A path that something else holds is not copied, and the status names it. It never
  mixes two sources in one channel. Open: the default place is the project of the same
  name, at the same path.
- **One writer for each field**: The Core that made a channel writes its name, data
  type, description, and units. The copy follows changes about each 5 s.
- **Units**: A copy has the units of its origin under the same keys, and keeps an entry
  that only it has. A person sets the unit of a copy on the Core that it comes from.
  After a rebuild from an older backup, this Core can lack the unit of a channel. The
  copy then keeps its unit, and new samples go there with an unknown one until a person
  sets it here. A read-back brings back the units of its samples, but not the label of
  the data from before units, which would also cover what came since.
- **Live first**: New samples go as this Core commits them, in one writer. What a cut or
  a slow line held back becomes a late span, and a second writer sends it behind the
  live samples. A live sample waits 2 s at most.
- **Never twice**: The other Core refuses a time that it holds. This Core then asks
  which times those are, and sends the rest.
- **Same gaps**: The copy ends a domain where the original ends one. Without that,
  samples written later into an old gap would never arrive.
- **Deletes**: A delete by a person crosses, unless `keep_deleted` is set or no rule
  covers the channel. Both must allow it when the person deletes, and again when the
  delete goes out. So a person can stop a copy and clean up here without a loss there. A
  delete by a retention rule does not cross, and neither does a loss in storage. For
  this, `framer.HistoryChange` says why samples went. A channel that a person deleted
  there stays deleted.
- **Hold**: A retention rule keeps what a copy still has to send, also when nothing of
  the channel crossed yet. The status names the hold and its reason. A full disk does
  not hold, and the status names the time that the copy lacks.
- **Status**: It says what waits to be copied, and not what a copy holds. A copy keeps
  what the policy said when the samples crossed. While a copy starts, and after a change
  of what it covers, the status says that this Core still compares.
- **Averages and extremes** (Phase 17): A rule can send the average, or the minimum and
  maximum, of each N samples. They come from stored samples, in whole groups, so they
  arrive some seconds later. A group is made again when its samples change. The copy
  notes that it held such values, so they never come back as samples (§3.7).

### 3.5 Replication: ranges

A Core with a rule also copies each range that was made on it and ends after `from`,
under the same key. There is no setting: a forgotten label must not lose a test.

- What is added or changed here crosses. What is removed here does not, so a machine
  that empties its disk keeps its ranges on the other Core.
- The Core that made a range writes its name, times, color, and metadata. People on the
  other Core write the rest, such as more labels and more ranges in it.
- A label goes by name. A parent goes before its children.
- A range that a person deleted there is not made again. This Core keeps the ranges that
  it sent, so it can tell.

### 3.6 Backups

- **Make one**: `POST /api/v1/core/backup` streams a backup of the metadata of a running
  Core, from a checkpoint. It holds hashes of passwords and encrypted secrets, but not
  the key that opens them. It holds no samples. It needs `create` on backups, and a
  narrowed session cannot make one. So the user of a link needs that right for the
  backups of its Core.
- **Keep them elsewhere**: A link says whether this Core keeps backups of the other one,
  how often it makes one (24 h), and how many it keeps (7). The files stay when the link
  goes. They lie in a folder for each Core, named by the key of its cluster, so a link
  that leads to another Core later does not mix them. When several links lead to one
  Core, the largest number holds, so a new link never cuts what another one keeps. Only
  the link with the lowest key deletes. A link that never connected can lead to that
  Core too, so nothing is deleted while such a link has a lower key still, and the
  status names it.

### 3.7 Rebuilding a lost Core

`synnax restore <file> --secrets-key-file <file>` puts the records in an empty data
folder.

- It asks a person to confirm that the old Core is off and stays off, because the
  rebuilt Core has its identity.
- Without the secrets key of the backup, the restore allows one reset. The first start
  clears the secret values and the passwords, unless its settings give that key.
- It moves the counters of channel keys forward. Else a new channel could take the key
  of a lost one, and its samples would go to the wrong copy.
- The first start turns off the auto start of every task.
- **Samples come back**: On the rebuilt Core, a person starts a read-back, for all time
  or for a part of it, and can stop it. It needs no rule. The samples go into the
  original channels. A copy that holds averages or extremes (Phase 17) gives nothing
  back. The Core asks once what the other Core holds, takes away what is here, and reads
  the rest, newest part first. What a person deletes here meanwhile does not come back.
  When samples are missing at the end, the status says so, also after a restart, until a
  person asks again or stops it.
- **A receiving Core that was rebuilt**: The connectivity check returns the key of its
  data store. A Core that finds another store there sends again what that Core lost.

### 3.8 Drivers

A Driver belongs to one Core and never knows of links. Through its Core, a person can
read its recent log, restart it, and update it. A Core serves the Driver releases. A
Core with no internet takes them from files with `synnax driver add`, which checks both
signatures (RFC 0102 §3.5).

### 3.9 The Console

- **Settings**: Link two Cores, set up a backup, and see the rules and the state of each
  link. A channel, a folder, and a project have "Replication" beside "Retention rule".
- **One list of Cores**: Settings, About lists every linked Core with its name, its
  worst problem in words, and a release that differs. A linked Core opens the same part
  that shows this Core, through the client of its link. That part shows the free disk
  and the age of the backup where the user of the link may read them, and else leaves
  them out.
- **One tree and one search**: Copied channels and ranges are ordinary items.
  Schematics, tables, plots, Arc programs, and tasks are not copied. They show in the
  paired project and open on the Core that owns them. Open: two folders with the same
  path show as one, and an item changes on its owner.
- **A valve on a far Core**: Open: the control indicator of a schematic says that its
  commands cross a link.
- **Update in order**: The Console updates the chosen Cores one at a time, each with its
  Drivers, and stops at the first that is not healthy. The Cores behind a Core go first,
  and the Core where the person works goes last.

## 4 Compatibility

The name of a Core, the link, the replication rules and destinations, and the progress
of a copy are new shapes. A session gets the optional scope, a channel gets `origin`
(and `reduced` in Phase 17), and a range gets `origin`, each through a migration. The
built-in roles get new policies for links, which the Core creates at its start.

## 5 Limits

- Between two Cores of different minor releases, only an update works.
- The slowest line is 2 Mbit/s, and 3 Mbit/s when both Cores call each other. A
  satellite line, with a round trip of about 600 ms, leaves little room under 1 s.
- While the disk of a Core is full, its new samples reach only the copy.
- Changes made after the last backup are lost. When one of them corrected the label of a
  unit, the older label crosses to the copy again.
- Samples that this Core erased and the other Core kept win. A sample stored here later
  at a time inside that kept stretch does not reach the other Core, and no status says
  so. A person then deletes the whole stretch on the other Core and copies again. To
  delete only the time of the new sample there is not enough.
- For about 1 s after a change of any rule, of the settings of a link such as
  `keep_deleted`, or of any channel or folder, the Core does not yet know which deletes
  cross. Samples that a person deletes here in that time stay on the other Core when,
  within that time, the Core stops or somebody makes another such change. A person then
  deletes them there too. When somebody imports samples at the times of such a delete,
  and a retention rule erases them here, all in that time, neither Core has them.
- When the session on the other Core ends in the moment between its check and the
  handshake of a stream, the client gets the reason of the other Core, and does not log
  in again by itself.
- A store that lost samples but kept its identity, such as an old image of a disk, is
  not seen. To send everything again, a person copies again.

## 6 Out of scope

- One plot with channels of two projects. One Core with two machines has the same limit,
  so it is not about links. Channels that both Cores copy into one project share a plot.
- One schematic that commands two Cores. A control must name its Core first.
- A second Core that takes over by itself.
- One login for many Cores.

## 7 Checks

- `integration/tests/client/linked_cores.py` links three real Cores and cuts, slows, and
  hangs their lines. A command that waits in a line that hangs never comes out late.
- The specs of the copy compare both Cores after cuts, restarts, deletes, and late
  writes: no sample is missing, and none is there twice.
- Before the copy ships, ten Cores that each send 200 channels at 1 kHz to one Core are
  measured: the delay of a live sample, and the CPU and memory of that Core.

## 8 Implementation phases

The work builds on the branch `linked-cores`, and it goes to `main` after 0.63. Phases 1
to 16 are on the branch. Phases 9, 12, and 16 took more than one PR each.

| Phase | Scope                                                 | Touches                                                                  | Depends on |
| ----- | ----------------------------------------------------- | ------------------------------------------------------------------------ | ---------- |
| 1     | Give a Core a name                                    | `core/pkg/service/core`, `schemas/synnax`                                | -          |
| 2     | Narrow a session to a list of permissions             | `core/pkg/service/access`, `core/pkg/service/auth`, `core/pkg/api`       | -          |
| 3     | Add a raw route and serve a given connection          | `core/pkg/server`, `freighter/go/http`                                   | -          |
| 4     | Store links and connect to a linked Core              | `core/pkg/service/link`, `core/pkg/api/link`, `schemas/synnax`, `client` | 1, 3       |
| 5     | Pass calls of people to a linked Core                 | `core/pkg/service/link`, `core/pkg/transport/http`, `client`             | 2, 4       |
| 6     | Test three linked Cores with network faults           | `integration`                                                            | 5          |
| 7     | Manage links in the Console                           | `console/src`                                                            | 5          |
| 8     | Share the late data list and report deletes           | `core/pkg/service/sift`, `core/pkg/distribution/framer`, `cesium`        | -          |
| 9     | Copy channels, samples, and ranges to a linked Core   | `core/pkg/service/link/replication`, `schemas/synnax`, `client`          | 4, 8       |
| 10    | Set up replication in the Console                     | `console/src`                                                            | 7, 9       |
| 11    | Back up a running Core                                | `core/pkg/storage`, `core/pkg/api/core`, `client`, `console/src`         | -          |
| 12    | Keep backups of a linked Core                         | `core/pkg/service/link/backup`, `console/src`                            | 4, 11      |
| 13    | Read the recent log of a Driver from its Core         | `driver/log`, `core/pkg/service/rack`, `console/src`                     | -          |
| 14    | Serve Driver releases from the Core                   | `core/pkg/driver`, `core/pkg/release`                                    | -          |
| 15    | Update or restart a Driver from its Core              | `driver/update`, `core/pkg/service/rack`, `console/src`                  | 14         |
| 16    | Rebuild a lost Core from its backup and its copies    | `core/pkg/storage`, `core/cmd/restore`, `core/pkg/service/link`          | 10, 11     |
| 17    | Copy averages and extremes                            | `core/pkg/service/link/replication`, `schemas/synnax`, `console/src`     | 9          |
| 18    | Show the state of every linked Core in Settings       | `console/src`                                                            | 7, 12      |
| 19    | Show items of linked Cores in one tree and one search | `console/src`, `pluto/src`                                               | 7, 9       |
| 20    | Update linked Cores in order                          | `core/pkg/service/link`, `console/src`, `site/docs`                      | 15, 16, 18 |
