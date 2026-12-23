# 121 Cesium - Segments and pointer log

- **Author**: Emiliano Bonilla
- **Date**: 2026-11-19
- **Related**:
  [RFC 0001 - Cesium - Channel segment storage engine](0001-cesium-segment-storage.md),
  [RFC 0086 - Cesium - Domains that start at their first timestamp](0086-cesium-domain-start.md),
  [RFC 0095 - Cesium - Historical writes next to a live writer](0095-cesium-historical-writes.md),
  [RFC 0102 - Deployment updates](0102-deployment-updates.md)

## 0 Summary

Cesium acknowledges a commit before the commit is on disk, stores no checksum, and keeps
its own copy of each channel's name, type, and index. This RFC makes Cesium a store of
bytes: the channel table in Gorp is the only channel registry. Samples live in segment
files, with one data type and one clock per segment, and one append-only pointer log
records which bytes the database holds. A commit is visible at once, and durable after
one sync of each dirty segment and one sync of the log. Every checksum binds its bytes
to a file, an offset, a format version, and a segment's type and clock. The log, heads,
parts, check files, rewrites, and repair always check; data reads check only under
`--check-reads` (§8). Every I/O, clock, and random source is injected, so one run key
replays a run. The conversion changes no old file, and an undo after it loses later
telemetry (§9.0). Each code cite is at `main` commit `715fdee9d7f`, unless the text
names another one or a tag.

## 1 Motivation

- **A commit is acknowledged before it is on disk**: On the old layout, writes never
  sync. A commit persists no pointers (`cesium/writer_open.go:120-121`). The framer
  persists them on its persist interval through `Writer.Sync`
  (`core/pkg/distribution/framer/writer/session.go:370-384`), by a write in place with
  no checksum (`cesium/internal/domain/index_persist.go:151-161`).
- **A clock and its channels commit one by one**: A crash leaves data with no stamps,
  and `TruncateToIndex` deletes that data at the next open (`cesium/open.go:294`).
- **Storage and the channel records commit apart**: The Core creates storage channels
  before the Gorp commit, and a failed commit does not undo them
  (`core/pkg/service/channel/writer.go:38-43`, `:982-991`). Phase 5 moved the storage
  delete after the commit (`:1184-1240`), so a delete no longer loses data and keeps the
  record.
- **Cesium holds facts that belong to the Core**: A virtual flag and a concurrency
  setting (`cesium/internal/channel/channel.go:65-74`). Sessions and write control left
  Cesium in Phase 5 (#8654, #8879). It also fixes one type and one index per channel for
  life (RFC 0120).

## 2 Vocabulary

- **Clock**: A key whose stored samples are `int64` nanosecond stamps that do not fall
  within each segment (RFC 0120). A new write must rise strictly. Data that
  `core/v0.62.0` stored can repeat a stamp, and the conversion keeps it (§9 step 3). A
  data sample takes its time by position from its clock. A **clock write** is one write
  of a clock and the data channels that it timed.
- **Group**: The keys of a writer that share one clock in each frame. Cesium picks the
  clock of each group at open (§5.8), and no record outside Cesium holds it.
- **Segment**: A file of samples of one key, with one data type, one clock key, and one
  format version. It is open, or sealed and never changed again.
- **Stretch**: Samples of a clock that follow one another with no gap. Today's code
  calls it a domain.
- **Progression**: Stamps that rise by one fixed step, stored as the first stamp, its
  position, and the step; the next entry's position gives the count (§5.1).
- **Pointer**: A committed byte range of a segment, with its time range, its sample
  count, and the alignment of its first sample.
- **Head**, **part**, and **generation**: A checkpoint is a head (recent state) and
  parts (sealed history). A generation names one log file and the head it follows.
- **Visible**, **durable**, and **run key**: A visible commit can be read. A durable one
  survives a crash. A run key fixes every random choice of a test run.

## 3 Principles

1. **Cesium stores bytes**: Existence, names, sessions, and control belong to the Core.
2. **The log is the authority**: A byte of a segment is part of the database only when a
   durable log record covers it. No file size and no directory listing says more.
3. **A durable byte is written once**: Nothing below a durable length is written again
   with other bytes. A change is a new file and a log record. The one exception is
   recovery, which writes again, unchanged, the bytes it read (§5.5).
4. **One home per fact**: The type, clock key, and version of stored data live on the
   segment record. The channel record holds the type of new writes only.
5. **The system stays operational**: Integrity work (syncs, checks, repair) adds no cost
   to the live write and stream path. A storage fault raises a status and never stops
   the Core, and the Core gets past start damage by itself (§6). A failed background
   `Sync` keeps its writer and stream running (§4.2), and a write that cannot store
   fails as on `main` (§5.4). A bad data block fails its read. Cesium's one refusal to
   open is the identity check (§9.0), whose two ways on keep different data. From RFC
   0120 Phase 50, a clock that has a channel record must never take a write, since the
   write would put stamps in a user's channel. The Core then starts with an error status
   that names the channel, the framer refuses writes to that channel, and continuation
   never picks its key, since the Core names such keys to Cesium before any writer opens
   (§5.8).

## 4 The seam with the Core

### 4.0 Gorp is the only channel registry

Cesium learns a key from the first segment created for it and forgets the key when its
last segment is dropped. `CreateChannel`, `RetrieveChannel`, and `RetrieveChannels` go
(`cesium/channel.go:40`, `:151`, `:127`), and so do the call to storage on create
(`core/pkg/service/channel/writer.go:984`) and the test node's create
(`core/pkg/distribution/testutil/node.go:62`). `RenameChannels` left Cesium with the
channel names (#8663).

- **Create checks**: Phase 8 moves the checks that `CreateChannel` runs on each channel
  that the Core leases (`cesium/internal/channel/channel.go:117-141`,
  `cesium/channel.go:364-415`) into the validation of the channel service, with the same
  messages and one spec per message: every leased channel has a data type, virtual ones
  too (`cesium/internal/channel/channel.go:120`), a data channel names an index, an
  index channel is of type timestamp and names no other index, a virtual channel names
  no index and is no index (`:121-123`), and the named index exists, is an index, and is
  not virtual. Gorp checks that the index exists in the write, through the reference of
  §4.1 step 2. A calculation's `<name>_time` is a free virtual index that the Core never
  leases, so these checks never see it. RFC 0120 Phase 44 drops the check that a data
  channel names an index, and Phase 50 drops the index checks; the data type check
  stays.
- **Channel lookup**: The iterator of the framer reads channels from Cesium
  (`core/pkg/distribution/framer/iterator/storage.go:159`). The framer takes a lookup
  that the channel service provides: for a key, the declared type (RFC 0120), the
  live-only flag, and the index key until RFC 0120 Phase 50 retires it. The framer opens
  before the channel service, so the lookup arrives through the late-bound seam
  (`core/pkg/distribution/framer/service.go:183-190`), not through the framer's config.
  The seam already gives the channel service's resolver to the writer and the deleter;
  the iterator and the type and live-only facts are what remain.
- **Errors carry keys**: A Cesium error carries the key, never a name
  (`cesium/internal/channel/errors.go:45` today). The framer passes the error up
  unchanged. The service layer and the API map a key to a channel path.

### 4.1 Delete order, `Keys`, and the Core guard

Cesium's lifecycle is two calls: `Delete` and `Keys`. All delete policy is the Core's.

1. The channel service takes a delete claim on the keys from the framer as the
   transaction commits (`core/pkg/distribution/framer/service.go:196`,
   `core/pkg/service/channel/writer.go:1218-1222`). The claim is released when the
   transaction ends without a commit. The claim fails while a writer holds one of the
   keys, and it blocks writer opens on them while it is held.
2. In the Gorp transaction, the service deletes the records. Until RFC 0120 Phase 50,
   Gorp refuses the delete of an index channel that a kept channel outside the delete
   names as its index, through the restrict reference from a data channel to its index
   (`core/pkg/service/channel/index.go:16-29`), so no data channel loses the clock it
   writes. Gorp checks the reference in the write, and a transaction holds the Gorp lock
   (`gorp/registry.go:93-95`), so a create that names the index cannot pass the check
   unseen. Only once that delete succeeds does it save a pending-drop note
   (`core/pkg/service/channel/writer.go:1208-1215`) with the keys whose record the
   transaction deleted, never a requested key that had none, so a delete route cannot
   remove a kept key. A refused delete saves no note and drops nothing, even when the
   transaction commits other writes.
3. The service commits the Gorp transaction.
4. After the commit, a worker of the channel service calls `DB.Delete` with the keys,
   clears the note, then releases the claim. A public hook, `gorp.AfterEnd`
   (`gorp/gorp.go:354`), queues the keys
   (`core/pkg/service/channel/writer.go:1224-1238`). It runs once, after the store
   commit returns, so the record delete is durable before `Delete` can run, and it
   reports whether the transaction committed. It is not built on `txState.OnCleanup`
   (`gorp/gorp.go:378`), which runs when the writes become visible, before the WAL sync
   (`x/go/kv/pebblekv/pebblekv.go:113-124`). `Delete` never refuses. It first waits
   until no pointer of each key is visible and not durable, which the writer's
   background `Sync` ends by an ack or by the failure path (§5.4), so no Commit of a key
   follows its Drop, as after a cross-clock handoff. On a failing log the wait returns
   the log's error, and the note keeps the keys for the next start. It returns once a
   delete intent for each key is durable in Cesium's own log, and the key is then gone
   to new writers and iterators. An iterator already open on the key fails at its next
   call with `ErrChannelNotFound`, which names the key, and the data that it returned
   before stays valid. It removes the segments of the key when reader pins drop. A
   `Delete` of a key that holds no data or has a live intent writes nothing. An error of
   `Delete` raises a status, and the note keeps the keys for the next start. A removal
   that fails after `Delete` returns goes to the injected error handler (§7): the Core
   raises the same status, and the next open removes the files.
5. At start, before a writer opens, the Core calls `Delete` for each note and clears it
   (`core/pkg/service/channel/storage.go:80`). It then reads `DB.Keys`: each key that
   Cesium holds data for, with its last stamp and whether its intent is live, and the
   other keys whose kept segments name it as their clock, where a key with a live intent
   counts as gone, as in `DB.Clocks`. Before any create, the channel service raises each
   key counter above the highest key of its own range that `Keys` returns: the channel
   counter over the local keys of the host's lease, and the clock counter over the clock
   range (RFC 0120 §4.0). So an undo to a release without clock keys never moves a local
   key past 2^20. From RFC 0120 Phase 50 the channel record stores its key whole (RFC
   0119 §4.0), and one counter of whole keys rises above every key below `0xFFF00000`
   that `Keys` returns, the keys of other leases included (RFC 0120 §4.0). So a key that
   `Keys` returns is never given to a new channel after an undo or a lost metadata tail.
   A key with a record, a clock, and a key whose intent is live are accounted for. From
   RFC 0120 Phase 50, a clock that has a record takes the open rule of principle 5 (RFC
   0120 §4.10), and the channel service deletes each entry of the retired index table
   whose key `Keys` no longer lists, so an entry ends with its clock after a delete, a
   `synnax purge`, or a range delete. An entry holds no data, so this is no delete on
   absence. Any other key with data is kept: the Core raises a warning status whose
   description names the keys and their bytes and says: restore the records from a
   backup to keep the data, or stop the Core and run `synnax purge <keys>` to remove it.
   A missing record can come from a restored backup or lost metadata, never only from a
   delete, so the Core deletes a key only from a note, never on absence. No writer or
   reader reaches a kept key: the framer and the API reach a key only through its
   record.
6. The command `synnax purge` runs with the Core stopped: it takes the directory lock,
   opens storage, and lists the kept keys and their bytes. With keys, it refuses any key
   that has a record or is not kept, and any key that a kept segment of another key
   names as its clock, naming that key, and calls `Delete` on the rest. A route would
   put a remote delete of telemetry on the wire, and a start flag stays in a service
   file and purges every later kept key unseen.

`Delete` keeps one rule: stamps stay while a kept segment of another key names their key
as its clock, and the intent of such a key stays until they go. Meanwhile a read of a
data key reads those stamps through its own segments. `DeleteTimeRange` refuses a clock
key while a live pointer of another key names it, as today (`cesium/delete.go:399-407`).

**The end of a clock** (RFC 0120 Phase 27): A clock that has no record ends with its
last user. `DB.Clocks` (NEW) takes keys and an optional time range (below). With no
range, it returns each clock that their segments name and that no segment of a key
outside the call names, in memory or in parts, other than the clock's own, where a key
with a live intent counts as gone. The Core asks at the storage delete, not in step 2:
the drops worker, the notes at start, and `synnax purge` each call `DB.Clocks` with the
keys of one delete, drop each clock that has a record, and pass the rest in the same
`Delete` call, so one log entry holds the Intents of the keys and of their clocks. The
note keeps its shape and holds no clock, and no keys of open notes go to `DB.Clocks`.
Two deletes, one after another, of the keys of one clock end it: at the second, the
first key has an intent and counts as gone, also while a reader pins its Drop. A failed
`DB.Clocks` or record lookup is a failed storage delete: the note stays, and the next
start asks again. `DB.Clocks` is a hint. A channel delete waits for each delete in
flight on its clocks, and loads their users in parts, before it takes the lock of the
DB. Under the lock it only checks again, and begins again when a delete or a part came
since. In its check step, the state owner leaves out of the entry each clock that a
writer claims, or that a key outside the delete uses in memory or in parts, and does not
refuse the delete for it. Cesium logs the Drop of a clock after the Drops of the keys
that it times. No writer can make a new user of an ended clock while the claim is held:
continuation picks only a clock that a key of the group already names. A range delete
also ends each clock that it leaves with no user, with its Intent and no note. With a
time range, `DB.Clocks` returns each clock that the keys' segments in that range name,
and can return more for a part that is not packed: the begin of the delete keeps only
the clocks that a segment of the keys names in the range. The Core passes each such
clock that has no record to `DeleteTimeRange` in an argument of clocks to cut, apart
from the keys, since Cesium keeps no channel records to tell them apart. The refusal
above applies only to the keys: in the same entry as the Tombstones of the keys, Cesium
logs a Tombstone of the clock over each part of the range that no live pointer of
another key names, no writer claims, and no visible sample that is not durable uses
(§5.6). When no live pointer of another key stays on the clock after the entry, the
entry ends the whole clock, not only the range. So the stamps that a key used outside
the range before a channel delete took it do not stay. A clock whose last user goes
keeps no live pointer, its segments unlink, and Cesium forgets the key with its last
segment (§4.0). The stamps that only a deleted key used stay until the clock's last user
goes, which a channel delete or a range delete reaches, so a clock with stamps and no
user arises on no path, the open check's cut and repair's clock range included. The end
of a clock reads no key range, since from RFC 0120 Phase 50 channels and clocks share
one counter, and a spec keeps a channel made after Phase 50 whole across a restart and
an undo. Specs: a channel delete of `a`, then a range delete of the clock's other key
`b`, whose entry ends the clock; two deletes, one after another, of one clock's keys;
and a 7-day script whose keys share a clock in alternate calls, whose channel delete is
one entry. Before RFC 0120 Phase 50 an index channel has a record, so its stamps stay
until its own delete.

**The intent on the old layout** (Phase 5): The root holds one append-only file,
`delete-intents`, which is never renamed or rewritten, since a rename is not durable
where `SyncDir` does nothing (§13 item 4). Each append is one batch: an 8-byte header
(record count, then a CRC32C of the batch's file offset and every record of it), then
8-byte records (the key, then flags, bit 0: the intent is cleared; `uint32` each).
`Delete` appends the batch of one call with one `WriteAt` and one sync, so a batch of
deletes costs one sync, and a crash that keeps some blocks of a batch fails its CRC as a
whole. A failed sync closes the file, and every later `Delete` fails until the next
start, which calls it again from the notes. `Delete` marks the key gone at once, so a
new writer or iterator on it fails, and when its last open iterator closes removes its
data files, then its metadata files, then its directory unless it holds `.undone` files
(§9.0), then appends and syncs a clear record. A key that a kept directory's `meta.json`
names as its index keeps its files, as on the new layout. An open skips a channel
directory whose key has an intent, so a directory that a removal cut short never stops
an open. It still loads such a directory when a kept directory's `meta.json` names it as
its index. The open finishes the drop of each key with a live intent once no kept
directory names it. Only the last batch can tear: an open cuts a torn last batch, and a
bad batch before a valid one raises a status. When no intent stays live, the open
truncates the file to 0 and syncs it, which needs no rename; a crash leaves the old
length or 0, and both hold no live intent. A delete costs at most 32 bytes of file
between two truncations. The old binary warns about the unknown root file and ignores it
(`cesium/open.go:129-135`).

| Crash after                       | State at the next start    | What happens                                                |
| --------------------------------- | -------------------------- | ----------------------------------------------------------- |
| The commit, before `Delete`       | Note, no record, no intent | The Core calls `Delete` from the note                       |
| A torn append of an intent        | Note; the batch fails      | The open ignores the batch; the Core calls `Delete` again   |
| Part of the removal               | Intent, some files         | The open skips the directory and finishes the drop          |
| A clear record, torn              | The intent stays           | The open drops the key again, which finds nothing to remove |
| `Delete` returns, before the note | Note, intent or no data    | `Delete` writes nothing, and the note clears                |

**The intent on the new layout** (Phase 6 on): An Intent record (type 10) in the pointer
log; `Delete` returns at its log sync. Its body is the key, then zero. The Drop record
clears the intent of its key. A head holds every live intent in section 9, so an intent
outlives a switch. The conversion carries the records of `delete-intents` into section 9
of the first head. The files of a key go after its Drop, so a crash between the two
leaves a directory that no intent names. When that directory holds an entry other than a
segment, check, undone, or channel file, such as a file of the old layout, the removal
first writes the empty file `0000000000000000.dropped` in it and syncs both, then logs
the Drop. An open removes each directory with that file and no segment. The removal
takes the file last, after a sync of the other removals. An undo renames the file as it
does each file of the new layout.

### 4.2 The Cesium API

| Call                                                                  | Status                                                                                                                                                                   | Contract                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `Open`, `DB.Run`                                                      | Kept                                                                                                                                                                     | `Open` takes the database identity that the Core holds (`WithIdentity`, NEW) and a function that stores a new one (`WithIdentityStore`, NEW; §9.0), and runs recovery or the conversion; options inject the file system, clock, random source, the executor of owner steps and syncs, and a handler of errors that no call returns (§7), and set `WithReadsChecked` (`cesium/options.go:201`) and `WithVersion0Rewritable` (NEW), both false by default. `Run` runs the owners of §7 until its context ends                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `DB.Identity`                                                         | NEW                                                                                                                                                                      | Returns the database identity, whether this open converted the old layout, each file that the conversion left unread or emptied, with its time range, and each channel directory that it skipped, with the reason, for the Core's statuses (§9). The Core stored it in the metadata store before the conversion wrote head 1 (§9.0)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `DB.OpenWriter`                                                       | Changed                                                                                                                                                                  | From RFC 0120 Phase 25 (one clock key before it), takes the groups (`Group`, NEW: its keys; the key whose stored stamps time them, or zero; and `Index`, until RFC 0120 Phase 50 the index key that is the group's clock, or zero), the type of each key, `Adaptive` (NEW: the one group may arrive in part, and a key that pauses often moves to a clock of its own), a start, `Bounded` (the claim grows with commits, as in `cesium/internal/unary/writer.go:129-134`), and `Unstored` (`cesium/writer_open.go:62-73`, for a stream-only write of a stored channel: it checks, stamps, and commits as any writer, takes no claim, writes no bytes, and streams with a number from 2^31 up that steps once per session, §5.7). Picks the clock of each group (§5.8), which `Writer.Clocks` (NEW) returns in the order of the groups. Refuses an overlap (§5.8)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `Writer.Write`, `Writer.Commit`                                       | Changed                                                                                                                                                                  | `Write` appends with no sync and returns the frame with alignments set. `Commit` makes the written samples visible and returns the end stamp. Both take the skip predicate of Phase 5 (§12); in test builds, a call into Cesium from inside it panics (`x/go/invariants`). `Commit` never syncs (§5.4). The framer persists a session as `main` does (`core/pkg/distribution/framer/writer/session.go:370-384`): it calls `Sync` after each commit with auto commit off, and after each auto commit with an auto persist interval of -1 (`writer.AlwaysIndexPersistOnAutoCommit`), and its background `Sync` covers the other auto commits on their interval (below). It answers such a commit only after the `Sync`, so the drainer, which commits with auto commit off, moves its offset only over durable samples, and the Kafka read task, which persists each auto commit, keeps RFC 0079's rule that an ack means the samples are on disk; a spec fills the disk during a drain A writer of data against stored stamps keeps the samples that it writes before the clock stamps its start, and stores them once those stamps are stored (§5.4). When the bytes that it keeps would pass the entry limit, `Write` refuses the frame with `ErrSamplesDropped` and the count of the refused samples of each key, and keeps the samples that it already held.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `Writer.Sync`, `Writer.Close`                                         | `Sync` on `main` (`cesium/writer.go:81`), `Close` changed                                                                                                                | `Sync` makes every commit of the writer durable and returns when the log is durable through its entries. It is safe beside `Write` and `Commit`: under a short lock it moves the writer's entry to the end of its pending list (NEW) and waits with no lock, so a `Commit` during the wait goes into a new entry. It syncs the segments that the list names, then queues the list to the log owner in order. An entry stays in the list, reachable under the lock, until it is queued (§5.4). `Close` does the same and releases the claims and its segments after its last entry is acked. It also syncs each segment that it wrote since its last sync, past the committed length too, so after a clean close no byte past a durable end is dirty. While the log is failing (§6), it takes §5.4 step 4 for its unacked entries, as every writer does, returns the error, and releases its claims and its segments; step 4 has sealed each segment that those entries name, so no writer takes one over On a writer of data against stored stamps, `Close` returns `ErrSamplesDropped`, with the count of each channel, for the samples that a commit asked to store and that no stored stamp times by then. It never drops them in silence.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `Writer.EndStretch`                                                   | NEW, replaces `EndDomain`                                                                                                                                                | Takes no keys. Commits, then ends the stretch of each of the writer's clocks (RFC 0095 §4.2)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `DB.Handoff`                                                          | On `main` (`cesium/writer_handoff.go:32`) as the hand of one writer of a clock to its next holder; the move of keys between writers below arrives with RFC 0120 Phase 25 | Pointer log only; on the old layout it fails. Moves keys from one writer to another as one event. The writer that loses a key commits its samples of the key first, then the claim moves, so no sample waits across the move. A same-clock handoff moves each key and open segment of the loser on that clock to the gainer at once; the gainer's predicate skips keys its session lacks (§12), so records move with segments (invariant 6). The loser keeps the segments a pause move left until `Close`, as no gainer can write the clock before then. Under the locks of both writers, taken in order of writer identity, the gainer takes the loser's records of that clock that are not yet queued, from the pending list and then the entry, in order. They go to the end of the gainer's pending list, ahead of its current entry, as a run of entries cut at the 4 MiB limit (§5.4, invariant 8). Records that the loser already queued are ahead of them in the log owner's queue. So the log keeps commit order, no sync waits, and the moved records become durable with the gainer's entries. The loser's `Sync` and `Close` then no longer cover them, so the framer keeps the sync acks of the old holder true: while moved records of the old holder are not durable, the next `Sync` of its session syncs the gainer's writer once, which the pending list lets run beside the gainer's writes. A failure of their segments sends its status to both sessions. On another clock the key continues the segment that the gainer's open made ready for it (§5.8), and the loser keeps its own segment of the key until its `Close` (§5.4, invariant 6). A handoff starts a new stretch. A key that stays, which is a key on another clock, keeps its uncommitted samples for the next commit. Stored data can refuse a commit, never a handoff. The old holder's commit does no I/O, but it can fail. A failed commit breaks the old holder's writer, so its session fails on every clock and its client opens a new writer. The keys still move, and the new holder goes on (D-931). A later `Sync` that fails takes back every sample it covered, the old holder's included, as any visible sample that no `Sync` covered is lost (§5.4), returns the error to the session that called it, and raises one Core status through the error handler of §7 that names the channels and the time range. Each other session whose commits it covered gets the error at its next commit, sync, or close, as on `main`. The loser's `Close` counts in the same error the samples of a moved key that had no stamp at the move. |
| `DB.SetRecordedClocks`                                                | NEW                                                                                                                                                                      | From RFC 0120 Phase 50. Takes the clocks that have a channel record, which continuation and pause moves never pick (§5.8). The Core calls it after its start check and before any writer opens                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `DB.Types`                                                            | NEW                                                                                                                                                                      | Takes a key and a time range, and returns the types of the key's segments in it, from the pointer sets with no data read. Sift widens a flow's type from it (RFC 0120 §4.6)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `DB.OpenIterator`, `DB.Read`                                          | Kept                                                                                                                                                                     | One series per pointer, in time order, with its stored type, clock key, and alignment. A series runs from its pointer's first stamp to its last stamp plus 1 ns, so the left part of a series that a delete cuts ends 1 ns after its last kept stamp. `cesium.Iterator` is the one iterator: the stream iterator left Cesium in #8058, and the framer builds its stream stage over `cesium.Iterator`. Each read step loads every key of the read on one clock, and that clock, from one state step. A cursor never offers a range outside its current load                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `DB.DeleteTimeRange`                                                  | Kept                                                                                                                                                                     | §5.6                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `DB.Delete`, `DB.Keys`, `DB.Clocks`                                   | `Delete` and `Keys` on `main` (`cesium/delete.go:96`, `cesium/channel.go:435`), `Clocks` NEW                                                                             | §4.1. `DB.Clocks` arrives with RFC 0120 Phase 27                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `cesium.Repair`                                                       | NEW                                                                                                                                                                      | `Repair(ctx, dir, confirm, opts...)` runs §6.0 on a closed database: it builds the report of step 4, calls `confirm` with it, and writes only when `confirm` returns true                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `DB.OnHistoryChange`                                                  | Kept (`cesium/history.go:32`)                                                                                                                                            | Reports a time range for a commit before the newest stored stamp of its key (a backfill), for a delete, and for each take-back of §5.4 step 4 that removes visible samples, after a failed sync, a refused entry, or a failing log. Compaction and progression encoding change no sample and report nothing. Cesium calls the handlers only after it releases its own locks, and a live commit that is not a backfill does no extra work                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `DB.Write`, `DB.WriteSeries`                                          | Gone                                                                                                                                                                     | Gone from `main`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| Relay, streamer, stream writer, control, virtual channels, meta files | Gone                                                                                                                                                                     | The relay, the streamer, and the stream writer left Cesium in #8654, control in #8879, and virtual channels in #9081. `cesium/internal/meta` goes. The framer runs sessions, the relay, virtual channels, and control                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |

The error `ErrCorrupt` exists inside Cesium (`cesium/internal/place/place.go:23`), and
`cesium` exports it (NEW). The framer calls `Sync` on the interval of auto commit from a
background task per writer, so a write and the relay never wait for a sync, and a failed
`Sync` raises a status and keeps the writer and its stream running. Its `EndDomain`
command keeps its name. From RFC 0120 Phase 25 the framer opens one Cesium writer per
session, over all of its groups. Before it, on the pointer log, it opens one per live
clock, for the session that holds the clock (§12). On a control handoff, its region
owner calls `DB.Handoff` as one event (RFC 0120 §4.8).

### 4.3 Package boundaries

| Package                                               | Owns                                                                                                                                                                                   | May import                                 | Must not import                      |
| ----------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------ | ------------------------------------ |
| `x/go/io/fs`                                          | `FS`, `File`, `SyncDir`, the memory file system                                                                                                                                        | The standard library, `x/go`               | `cesium`, `core`                     |
| `x/go/io/fs/testutil/fault` (on `main`)               | The fault file system                                                                                                                                                                  | `x/go/io/fs`                               | No production package imports it     |
| `x/go/telem`                                          | `Alignment`, and the constant that splits its numbers at 2^31                                                                                                                          | The standard library                       | `cesium`, `core`                     |
| `cesium`                                              | The API of §4.2, open and recovery order, the four owners of §7, the background passes, `Repair`, the clock of each group, alignment numbers of unstored samples of stored keys        | `cesium/internal`, `x/go`                  | `core`, `gorp`, OS-specific code     |
| `cesium/internal/claim` (on `main`)                   | The time ranges that the writers of one channel hold, and the join, with no authority                                                                                                  | `x/go/telem`                               | Every other `cesium` package         |
| `cesium/internal/place` (on `main`)                   | The place, the CRC rule of §5.0, and `ErrCorrupt`                                                                                                                                      | The standard library                       | Every other `cesium` package         |
| `cesium/internal/segment` (on `main`)                 | Segment files, checked reads, the progression codec, the handle budget, the sync pool                                                                                                  | `place`, `x/go/io/fs`, `x/go/telem`        | `log`, `state`, `checkpoint`         |
| `cesium/internal/log` (on `main`)                     | The log file, frames, the record codec                                                                                                                                                 | `place`, `x/go/io/fs`                      | `segment`, `state`, `checkpoint`     |
| `cesium/internal/state` (on `main`)                   | Pointer sets, claims, the counters, and the rules that apply or refuse a record                                                                                                        | `log`, `claim`, `channel`, `x/go/telem`    | `segment`, `checkpoint`              |
| `core/cmd/purge` (on `main`), `core/cmd/repair` (NEW) | The offline commands, the directory lock, the prompt                                                                                                                                   | `core/pkg/storage`, `cesium`               | `cesium/internal`                    |
| `cesium/internal/checkpoint` (on `main`)              | Heads, parts, the part cache, the files of logs                                                                                                                                        | `place`, `state`, `log`, `x/go/io/fs`      | `segment`                            |
| `cesium/internal/convert` (NEW)                       | The old-layout reader and the first head and log                                                                                                                                       | `state`, `checkpoint`, `log`, `x/go/io/fs` | `segment`                            |
| `core/pkg/distribution/framer`                        | Sessions, relay, the stream stage, virtual channels, control (`core/pkg/distribution/framer/writer/controller`, on `channel.Key`), the delete claim, alignment numbers of virtual keys | `cesium`, channel key types                | `cesium/internal`, the service layer |
| `core/pkg/service/channel`                            | Channel records, delete order, the pending-drop notes, the clocks a delete ends, the start check of §4.1, the retired index table, the lookup it gives the framer                      | `gorp`, `cesium`, the framer               | `cesium/internal`                    |

`log` decodes structure only: lengths, counts bounded by lengths, zero fields, and
record types. `state` applies the value rules of §5.2, with the segment format versions
that `cesium` gives it, since it may not import `segment`.

## 5 Storage

### 5.0 Files and the place rule

The root holds `<g>.log` (the pointer log of generation `g`, 64 MiB), `<g>.head`, and
`<p>.part` (a part, with its own identity `p`). A channel directory holds
`<key>/<S>.seg` (segment `S`), `<key>/<N>.domain` (an old data file, used in place as a
version 0 segment), `<key>/<S>.chk` (its check file), and `<key>/channel`. Each new file
but `channel` is named with 16 hex digits, a dot, and an extension, here and in each
later version, so the undo of an older release finds kinds of file that it does not know
(§9.0). No file of the old layout has such a name, and a file that a repair or an undo
renames gets a second extension. The channel file replaces `meta.json` on the new layout
until Phase 8 removes the channel list (§4.0): an 8-byte header (the body length, then a
CRC32C of the length and the body over a place of kind 6) and the encoded channel. It
holds no clock flag (§5.8). A clock that has no record has a directory with segments and
no channel file: the log writer makes the directory and syncs the root before the Create
record of its first segment, and open loads a directory with no channel file as such a
clock when the state holds at least one segment of its key and each is a clock segment
of that key. With no segment, the directory is a create or a removal that a crash cut
short: when it holds only segment, check, and undone files, or the mark of a Drop
(§4.1), open removes it as a drop does, which keeps each undone file (§9.0). Else open
loads the key as torn, so a later create can write over it. A channel file that fails
its check, or data segments with no channel file, still skip the key with a report. Open
then skips that key alone: a data channel whose clock it skips still reads and deletes,
since each segment names its clock and the clock's segments hold the stamps. A writer on
that clock, and a create of a channel on it, are refused. `<g>`, `<p>`, and `<S>` are 16
lowercase hex digits, and `<key>` is decimal (`cesium/delete.go:69`). All integers are
little-endian. Cesium renames no file while it runs, so no rename crosses two
directories. `SyncDir` of the directory follows each create and each remove that a later
step depends on. A file is unlinked only after a durable head or a durable later frame
covers the record that makes it dead, and no reader pins it, so the cut of an acked
frame (§6, fault 5d) never leaves a live segment with no file.

Every checksum is CRC32C (Castagnoli, initial value and final XOR `0xFFFFFFFF`) over a
32-byte place and then the covered bytes. The place is never stored.

| Offset | Size | Type     | Meaning                                                                    |
| ------ | ---- | -------- | -------------------------------------------------------------------------- |
| 0      | 8    | `uint64` | Database identity, drawn once from the injected random source              |
| 8      | 8    | `uint64` | File identity: a segment identity, a generation, a part identity, or a key |
| 16     | 8    | `uint64` | File offset of the first covered byte                                      |
| 24     | 1    | `uint8`  | Kind: 1 segment, 2 check file, 3 log, 4 head, 5 part, 6 channel file       |
| 25     | 1    | `uint8`  | Segment kind: its data type code (RFC 0120). Other kinds: zero             |
| 26     | 2    | `uint16` | Format version of the file                                                 |
| 28     | 4    | `uint32` | Segment kind: its clock key. Other kinds: zero                             |

A block of another database, file, offset, kind, version, type, or clock fails its
check. The type code and the clock key of a segment are stored only in the Create record
and the checkpoint; the place makes every checked block prove them with no second copy,
and lets repair find them (§6.0). The log reserves segment identities (`uint64`, from 1)
and alignment counts (§5.7) before use, and a head records the limit of part identities,
so a crash never gives a value out twice. A generation rises by one per switch.

### 5.1 Segment file

A segment file has no header. File offset 0 is sample byte 0. The Create record in the
log, and the segment record of the checkpoint, are the one home of the data type, clock
key, and format version. Every length and offset in a record or a pointer counts stream
bytes: sample bytes with no trailers.

**Version 1, raw samples**: The sample stream is cut into blocks of `B` = 65,536 bytes.
A trailer of `T` bytes follows each full block: 4 for a fixed-density type, 16 for a
variable type. Stream offset `x` is at file offset `x + T * floor(x / B)`.

| Structure        | Offset | Size   | Type     | Meaning                                                                                                                                |
| ---------------- | ------ | ------ | -------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| Block            | 0      | 65,536 | bytes    | Samples. A fixed-density sample never crosses a block. A variable sample is a `uint32` length and then its bytes, and can cross blocks |
| Fixed trailer    | 65,536 | 4      | `uint32` | `crc` of the block. Place offset: the file offset of the block                                                                         |
| Variable trailer | 65,536 | 4      | `uint32` | `first_pos`: position of the first sample that starts in the block, or of the next sample                                              |
| Variable trailer | 65,540 | 4      | `uint32` | `first_off`: where that sample starts in the block, or `0xFFFFFFFF`                                                                    |
| Variable trailer | 65,544 | 4      | `uint32` | `crc` of the block                                                                                                                     |
| Variable trailer | 65,548 | 4      | `uint32` | `tcrc` of the 12 bytes before it. Place offset: the file offset of the trailer                                                         |

The unfinished last block has no trailer. Its checksum is `tail_crc`: the running CRC of
the block, stored in the log with each commit. A writer continues from that value.

- **Limits**: A segment seals at 2^30 sample bytes, at 7 days between its first and last
  stamp, at 4,096 pointers (all config defaults), before 2^32 samples, on a change of
  type or clock key, after an unclean stop, and after a failed sync. Files are not
  preallocated: the file length is never data.
- **Write**: `WriteAt` at the end, split at block ends, with the trailer of a full block
  in the same append. A failed write or a refused commit puts the length and the running
  CRC back to the last commit.
- **Read**: One `ReadAt` per block, into the result at its final place, then the check.
  The tail is read from its block start to the committed length and checked against
  `tail_crc`. On a mismatch the reader reads once more, then returns `ErrCorrupt` with
  key, segment, and offset, and no byte of the block, as for a missing file. For a
  variable type, a search of the trailers finds a sample's block.
- **Handles**: The handle of a writer's open segment stays open while the writer holds
  the segment, outside any limit, as each writer's open file does today. One budget of
  1,024 handles bounds the others, of readers and background passes, and replaces the
  cap per channel (`cesium/internal/domain/db.go:81-86`). A handle with unsynced bytes
  is synced before the budget closes it, in the job that needs the slot. A sync that
  fails, from any caller, marks the segment failed (§5.4). One sync of a file runs at a
  time, under a sync lock of the file that no write takes (§5.4, invariant 5). A failed
  sync sets the mark before it releases the lock, so the next sync of the file returns
  the same error, also when the disk reports the failure to one handle only, and a write
  never waits for a sync. The directory sync of a new segment takes the same lock.

**Version 2, a sealed clock as progressions**: The compactor rewrites a sealed version 1
clock segment when the result is at most half the size. The encoding refuses a repeated
stamp, so a converted clock that repeats one stays at version 1. The file is a version 1
block stream that holds a raw area, an entry table, fences, and a footer, in that order.
Every rewrite, of version 1 or 2, pads its output with zeros to a whole number of
blocks, so each byte is checked by a trailer and none by a `tail_crc` alone; a version 2
footer ends its last block.

| Structure | Offset | Size        | Type          | Meaning                                                                                                                              |
| --------- | ------ | ----------- | ------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Raw area  | 0      | `8 × n_raw` | `int64` each  | The stamps that no progression holds, in order, then zeros to a multiple of 16                                                       |
| Entry     | 0      | 8           | `int64`       | Stamp of the first sample of the entry                                                                                               |
| Entry     | 8      | 4           | `uint32`      | Position of that sample in the segment                                                                                               |
| Entry     | 12     | 4           | `uint32`      | Bit 31 clear: a progression, with the step in ns (1 to 2^31 - 1). Bit 31 set: raw, with the index of its first stamp in the raw area |
| Fence     | 0      | 8           | `int64`       | Stamp of the first entry that starts in a block of the table. One fence per such block                                               |
| Fence     | 8      | 4           | `uint32`      | Position of that entry                                                                                                               |
| Footer    | 0      | 8           | `int64`       | Last stamp of the segment                                                                                                            |
| Footer    | 8      | 12          | `uint32` each | `n_entries`, `n_samples`, `n_raw`                                                                                                    |

A progression holds 5 stamps or more, a raw entry at most 8,192, and an entry ends where
the next one starts. A pointer into a version 2 segment keeps the offsets that its
stamps would have raw, so a rewrite changes no pointer. A reader loads the footer and
the fences with the handle, finds a time or a position with one checked block of the
table, and still returns full `int64` stamps. The Driver uses one whole-nanosecond step
inside a write (`x/cpp/telem/series.h:1319-1343`), so the worst case is one progression
per write: 16 bytes for 125 stamps on a 25 kHz clock.

**Version 0, an old file in place**: `<key>/<N>.domain` is a sealed segment with a new
identity, no blocks, and a stream offset equal to its file offset. Its reads are
unchecked until the check pass reaches it. The pass runs in the background, newest files
first, under a rate limit, and ends after about 2 × old bytes / rate. It gets its
segments from the orphan pass, which reads each record of the state and of the parts
once at open (§5.5 step 10). A segment in a part that cannot be read waits for a later
open. The pass reads each block twice, takes a CRC only from two reads that agree,
writes `<S>.chk`, syncs it and its directory, and logs a Check record, which turns the
checks on. In a clock file it also checks the stamps of each pointer. A stamp is bad
when it lies outside the time range of its pointer, below the last kept stamp, or equal
to it right after a bad stamp, so the pointers on the two sides of a cut never share a
stamp. Any other stamp equal to the last kept one stays, since `core/v0.62.0` stored
such repeats. Bad stamps that go on to the end of the file are a crash tail: the pass
logs a Tombstone whose left cut is the first sample of that tail, by alignment, for the
clock and for each key that it times at or past that position. Any other sample with a
bad stamp is cut alone, for the clock and for each key that it times at that position,
by a split of the pointer around it. A clock that ran back leaves a pointer whose stored
last stamp is below an earlier one, at any segment version. So the part before a cut
ends at its last kept stamp, and the state takes a last stamp that rises while it stays
below the first stamp of each later pointer that the entry leaves. In a file of a
variable type, it also walks the length prefixes of each pointer, since a damaged old
index can give a pointer more samples than its bytes hold (§9). Samples past the last
whole one are cut, by position, for that key only. A warning names the channel and the
time range of each cut.

| Offset | Size | Type     | Check file of a version 0 segment of length `len`, from `f`, the block of its first pointer when the pass writes the file, with `n = ceil(len / 65,536) - f` |
| ------ | ---- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `4i`   | 4    | `uint32` | CRC of old file bytes `65,536 (f + i)` to `min(65,536 (f + i + 1), len) - 1`. Place: kind 1, version 0, file offset `65,536 (f + i)`                         |
| `4n`   | 4    | `uint32` | CRC of the `n` entries. Place: kind 2, version 1, file offset `65,536 f`                                                                                     |

The segments that the conversion cuts from one old file (§9) all start at file offset 0,
and each ends at the end of its last pointer. A check file covers only the blocks from
the first pointer of its segment, so the pass reads each block of an old file about
once, not once per segment. The length of the check file gives `f`, and the place of the
last entry binds it. A delete or a rewrite unlinks an old file only when it ends the
last segment that names it, and a drop removes it with its key. The orphan pass and a
repair remove no old file. Each check file goes with its own segment.

While an undo can restore the old layout, compaction and progression encoding skip a
version 0 file, so only a delete or a drop can remove one. An undo restores the old
layout only from an update backup taken from a Core older than the first release that
writes segments, a version constant in the binary that the Phase 8 release sets (RFC
0102 §3.1 keeps the newest 3 backups). So at each start the Core lists its backups and
passes `WithVersion0Rewritable` (NEW, false by default) to `Open` when none of them is
that old. A backup whose name holds no version (`before-0.61.0`,
`core/pkg/storage/version.go:34`) counts as that old. Nothing stores it: the backup list
is the fact. From then, compaction and progression encoding treat a version 0 segment
that has its check file as a sealed version 1 segment, and the compactor takes each one
as a candidate once: they copy its live ranges, checked, to a new segment, and the files
of the old segment go, by the rule above, when their pins drop. The orphan pass names
the ones that parts hold (§5.5 step 10), and the compactor puts back the record of one
at a time. The copy always goes in. When the progressions of a clock fail the half rule
(§5.6), or the encoding refuses a repeated stamp, its copy is version 1, with a Kept
record for the copy in the same entry. So no Kept record names a version 0 segment. A
site that runs with `--no-update-backup` has no such backup and restores its own
snapshot of the whole data directory, so its files are rewritable from the first start.
A binary refuses to open on a format version it does not know.

### 5.2 Pointer log

A log file is 64 MiB of zeros, written and synced before use (§5.3): `fs.FS` has no
allocate call, and a written file gives each log sync no size change. Every entry stops
1 MiB before the end, at the commit limit, except the entries of the delete reserve: a
delete (Tombstone, Intent, Drop), its own Seals, and a Restart. So a delete can be
logged on a full disk of a file system that overwrites in place (§6). A delete's own
Seals are the Seal of an open segment that its Tombstone left with no live pointer
(§5.6), and the Seal that its Tombstone or Drop carries for a segment that §5.4 step 4
sealed in memory: a delete frees nothing until its segment is sealed. The last 64 KiB of
that room take only Restarts and the frames of the open check. Every frame stops two
blocks before the end of the file, so the idle mark after a frame past the commit limit
still fits, and it covers that frame at once. The log owner takes its size as a `Config`
field: 64 MiB in a database, and at least 8 MiB, so a 4 MiB entry fits before three
quarters. `C` makes the file of the next log right after each switch, so a switch at
three quarters finds it ready. A batch goes out as frames of at most 16 MiB, and a frame
never ends past the commit limit unless it holds only entries of the delete reserve, and
never past the end of the file. A frame that would cross three quarters goes to the next
log once its file is ready; until then frames stop at those limits. The first entry that
does not fit before them waits, with every later entry, until the next log is ready, so
the log stays a prefix of queue order; the `Sync` that sent them waits for one file
create, and no `Commit` waits. When the file of the next log fails to be made, the first
commit entry that does not fit is refused instead, and so is every later commit entry
until the next log is ready, so the log stays a prefix of queue order for commits; each
refused writer takes §5.4 step 4 and gets the error, as `main` returns a failed write. A
log write that fails with ENOSPC is refused the same way: it leaves no synced byte in
doubt, so each `Sync` tries the frame again. The entries of the delete reserve still go,
and each `Sync` asks `C` to try the next log again, with one try in flight. The log
owner sends a refusal only after the acks of each entry ahead of it. An entry larger
than a frame is refused, so the compactor and progression encoding try no rewrite whose
Replace would be larger than a frame. The file header is 64 bytes at offset 0, and again
at 4,096. Frames start at 8,192.

| Offset | Size | Type     | Meaning                                                      |
| ------ | ---- | -------- | ------------------------------------------------------------ |
| 0      | 8    | bytes    | Magic `CSPTRLOG`                                             |
| 8      | 2    | `uint16` | Format version, 1                                            |
| 10     | 2    | `uint16` | Flags, zero                                                  |
| 12     | 4    | zero     |                                                              |
| 16     | 8    | `uint64` | Database identity                                            |
| 24     | 8    | `uint64` | Generation                                                   |
| 32     | 8    | `uint64` | Sequence of the first entry in the file                      |
| 40     | 8    | `uint64` | File size. Recovery checks it against the size on disk       |
| 48     | 4    | `uint32` | `crc` field of the last frame of the generation before, or 0 |
| 52     | 8    | `uint64` | Zero                                                         |
| 60     | 4    | `uint32` | CRC of bytes 0 to 59. Place offset: 0 or 4,096               |

A frame is one group commit batch, 16 MiB at most:

| Offset | Size | Type     | Meaning                                                                    |
| ------ | ---- | -------- | -------------------------------------------------------------------------- |
| 0      | 4    | `uint32` | Magic `0x464C5043`                                                         |
| 4      | 4    | `uint32` | `crc` of bytes 8 to the end of the frame. Place offset: the frame's offset |
| 8      | 4    | `uint32` | Bytes of entries after this header                                         |
| 12     | 4    | `uint32` | Entry count. 0 is a mark                                                   |
| 16     | 8    | `uint64` | Sequence of the first entry. Sequences start at 1 and never reset          |
| 24     | 4    | `uint32` | `crc` field of the frame before. First frame: the CRC of the header at 0   |
| 28     | 4    | `uint32` | Flags. Bit 0: a clean close                                                |

An entry is an 8-byte header (`uint32` bytes of records, `uint32` record count) and its
records, and applies all or nothing. A record is an 8-byte header (`uint16` type,
`uint16` zero, `uint32` body bytes) and its body. A body's length is a multiple of 8,
and a decoder refuses another, so every frame starts on the 8-byte grid that the torn
tail rule scans (§5.5). Bit 15 of the type lets an older binary skip a record it does
not know. Without the bit, that binary refuses to open.

| Record        | Offset   | Size | Type                    | Meaning                                                                                                                                                                                                                                                                |
| ------------- | -------- | ---- | ----------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Reserve (1)   | 0        | 16   | `uint64` each           | Segment identity limit, then alignment count limit. The count never wraps, and an alignment number is the count modulo 2^31 - 1, plus 1. Every value given out is below a limit that a durable Reserve holds; the log reserves ahead, so a writer seldom waits for one |
| Create (2)    | 0        | 8    | `uint64`                | Segment identity                                                                                                                                                                                                                                                       |
|               | 8        | 8    | `uint32` each           | Key, then clock key. They are equal for a clock                                                                                                                                                                                                                        |
|               | 16       | 8    | mixed                   | Segment format version (`uint16`), data type code of RFC 0120 (`uint8`), zero (5 bytes)                                                                                                                                                                                |
| Commit (3)    | 0        | 8    | `uint32` each           | Slot count `k`, then the samples that each slot gains                                                                                                                                                                                                                  |
|               | 8        | 8    | `uint64`                | Alignment of the first sample                                                                                                                                                                                                                                          |
|               | 16       | 16   | `int64` each            | Stamp of the first sample, then stamp of the last sample                                                                                                                                                                                                               |
|               | 32 + 16i | 8    | `uint64`                | Slot `i`: segment identity. Slots are in rising order                                                                                                                                                                                                                  |
|               | 40 + 16i | 8    | `uint32` each           | Slot `i`: new committed length, then `tail_crc` there. The range starts at the length before                                                                                                                                                                           |
| Seal (4)      | 0        | 16   | `uint64`, `uint32` each | Segment identity, then its committed length and `tail_crc` there. The segment seals at that length                                                                                                                                                                     |
| Tombstone (5) | 0        | 8    | `uint32` each           | Key, then flags. Bit 0: a left cut. Bit 1: a right cut                                                                                                                                                                                                                 |
|               | 8        | 16   | `int64` each            | Deleted time range. The end is not included                                                                                                                                                                                                                            |
|               | 24       | 32   | cut                     | Left: segment (`uint64`), stream offset and zero (`uint32` each), alignment of the first dead sample (`uint64`), the last live stamp before it (`int64`)                                                                                                               |
|               | 56       | 32   | cut                     | Right: the same fields, for the first live sample, whose stamp it holds                                                                                                                                                                                                |
| Replace (6)   | 0        | 16   | `uint64` each           | Old sealed segment, then new segment, created earlier in the entry and sealed by this record                                                                                                                                                                           |
|               | 16       | 8    | `uint32` each           | Final length of the new segment (a version 2 reader finds the footer there), then its `tail_crc`                                                                                                                                                                       |
|               | 24       | 8    | `uint32` each           | Pointer count, then zero                                                                                                                                                                                                                                               |
|               | 32 + 40j | 40   | pointer                 | Stream offset, byte length, samples, zero (`uint32` each), alignment (`uint64`), first stamp, last stamp (`int64` each)                                                                                                                                                |
| Drop (7)      | 0        | 8    | `uint32` each           | Key, then zero                                                                                                                                                                                                                                                         |
| Restart (8)   | -        | 0    | -                       | No body. Replay seals every open segment at its committed length                                                                                                                                                                                                       |
| Check (9)     | 0        | 8    | `uint64`                | Version 0 segment that now has a check file                                                                                                                                                                                                                            |
|               | 8        | 8    | `uint32`, zero          | Key of the segment, then 4 zero bytes. A decoder refuses a set byte                                                                                                                                                                                                    |
|               | 16       | 8    | `int64`                 | Last stamp of the segment. The pointers of a key never overlap, so this stamp finds the record in a part, live and in a replay                                                                                                                                         |
| Intent (10)   | 0        | 8    | `uint32` each           | Key, then zero. A delete intent (§4.1). The key's Drop clears it                                                                                                                                                                                                       |
| Kept (11)     | 0        | 8    | `uint64`                | Sealed version 1 clock segment whose progression encoding failed the half rule. It is no longer a candidate of encoding                                                                                                                                                |

- **Commit**: One clock write is one Commit: 32 bytes plus 16 per channel. Between two
  syncs, a writer merges a Commit into the newest Commit of its entry that names the
  same segments, when their alignments touch and no Commit between them names one of
  those segments. So a sync sends one Commit per stretch and segment set. Its clock key
  is that of the segments in its slots. A Commit extends the newest pointer of a segment
  when its alignment is the next after that pointer's last sample, and starts a pointer
  if not. Data written against stored stamps has no slot for the clock.
- **Order at a roll**: For its clock, an entry holds the Commits up to the roll, then
  the Seal, then the Create and the Commits after it.
- **Tombstone**: A pointer inside the range dies, unless it holds a cut. A cut is found
  by alignment, not by time, so a pointer whose samples share one stamp still has an
  edge. The pointer with the left cut keeps the samples below it, even when the range
  covers it whole by time, and the pointer with the right cut keeps the bytes from it
  on. A clock Tombstone is valid when its left cut is at or past each timed key's cut by
  alignment. The deleter reads the clock once to find the cuts
  (`cesium/internal/unary/delete.go:151-275` today), so replay needs no clock. The state
  owner refuses a Tombstone whose cut names a segment that is no longer live, and a
  Replace that a later Tombstone or Drop made stale. The caller computes it again. Over
  old history, the deleter also loads the part records of the cut segments (§5.3) and
  sends them with the Tombstone.
- **Write rule**: The log owner writes a frame only after the sync of the frame before
  returned. So each valid frame proves that every byte before it was synced. A frame is
  confirmed when the sync of a later frame returned.
- **Blocks**: No 4 KiB block of the log that holds a confirmed frame is written again. A
  frame starts where the frame before it ends only when that block holds no confirmed
  frame. If not, it starts at the next 4 KiB boundary, as do every mark and the Restart
  after a cut. Replay looks at the end of the last valid frame, then at that boundary.
- **Mark**: After the sync of a frame that holds entries, when nothing is queued, the
  owner writes and syncs a frame with no entry. No ack waits for it. A clean close
  writes one with the clean flag.

### 5.3 Checkpoint

A head and a part use one container. A file is created, set to its exact size with
`Truncate`, written from byte 512 on, and synced. Bytes 0 to 511 are the header sector,
zero until the file is complete and written last. Bytes 512 to 4,095 hold a copy of the
first 896 checksums of the chunk table, then zeros. Sections of fixed-size records
follow from byte 4,096 on, each on an 8-byte boundary, then the section table, 24 bytes
per section: kind and record version (`uint16` each), record size (`uint32`), offset and
record count (`uint64` each). The chunk table ends the file: one `uint32` CRC per 65,536
bytes from 4,096 to its own start, the section table included. Both tables end the file
side by side, so one bad disk sector can take both, and no byte of the body can be used
without them. So the front of the file holds a copy of each. Only the repair of a part
reads them, when the tables at the end fail (§6.0 step 1). A copied checksum needs no
check of its own, since a chunk that matches it proves both. When the chunk table starts
more than 56 MiB past byte 4,096, the chunks past the copy have the table at the end
only.

| Offset | Size | Type          | Header sector                                                                                  |
| ------ | ---- | ------------- | ---------------------------------------------------------------------------------------------- |
| 0      | 8    | bytes         | Magic `CSCHKPT` and one zero byte                                                              |
| 8      | 2    | `uint16`      | Format version, 1                                                                              |
| 10     | 1    | `uint8`       | Kind: 4 head, 5 part                                                                           |
| 11     | 5    | zero          |                                                                                                |
| 16     | 8    | `uint64`      | Database identity                                                                              |
| 24     | 8    | `uint64`      | Head: its generation. Part: its identity                                                       |
| 32     | 8    | `uint64`      | Head: the log sequence that the state covers. Part: the generation of the switch that wrote it |
| 40     | 24   | `uint64` each | Head: the limits of segment identities, alignment counts, and part identities. Part: 0         |
| 64     | 8    | `uint64`      | File length. Recovery checks it against the size on disk                                       |
| 72     | 8    | `uint64`      | Offset of the section table                                                                    |
| 80     | 8    | `uint32` each | Section count, then zero                                                                       |
| 88     | 8    | `uint64`      | Offset of the chunk table                                                                      |
| 96     | 4    | `uint32`      | CRC of the chunk table. Place offset: the offset of the table                                  |
| 100    | 408  | bytes         | A copy of the section table, then zeros                                                        |
| 508    | 4    | `uint32`      | CRC of bytes 0 to 507. Place offset: 0                                                         |

Record order is fixed (keys rising, then identities, then offsets), so the bytes of a
file depend on the state alone. A count is the index of the next record minus its own.

| Section           | Record size | Fields, in order                                                                                                                                                                                                                                                                   |
| ----------------- | ----------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 1 Parts (head)    | 48          | Part identity, generation of the switch that wrote it, file length, lowest and highest pointer time (8 bytes each); offset of its bitmap in section 2 or `0xFFFFFFFF`, header CRC of the part (4 each)                                                                             |
| 2 Dead (head)     | 1           | Bitmap bytes. Bit `i` of the bitmap of a part: segment record `i` of that part is dead                                                                                                                                                                                             |
| 3 Kills (head)    | 24          | Key and flags (4 each; bit 0: every segment of the key), segment identity (8), generation (8). A dead mark for parts of that generation or older that is not yet in a bitmap                                                                                                       |
| 4 Channels (head) | 32          | Key, index of its first segment record, oldest and newest part that hold or can hold the key (indexes in section 1, read by history lookups) (4 each); size of the samples of the key in parts, and a stamp that none of its samples in parts comes after, 0 with no part (8 each) |
| 4 Channels (part) | 8           | Key, index of its first segment record (4 each)                                                                                                                                                                                                                                    |
| 5 Segments        | 32          | Identity (8); clock key, length, `tail_crc`, index of its first pointer record (4 each); format version (2); type code (1); flags (1; bit 0 sealed, bit 1 has a check file, bit 2 kept); old file number `N` of a version 0 segment (2); zero (2)                                  |
| 6 Pointers        | 36          | First stamp, last stamp, alignment (8 each); stream offset, byte length, samples (4 each)                                                                                                                                                                                          |
| 7                 | -           | Not used, so sections 8 and 9 keep their numbers                                                                                                                                                                                                                                   |
| 8 Clocks          | 4           | The distinct clock keys that data segments in the file name, in rising order. `Delete`, `Keys`, and the delete guard read it                                                                                                                                                       |
| 9 Intents (head)  | 4           | The key of each live delete intent (§4.1), in rising order                                                                                                                                                                                                                         |

- **Head**: Every open segment, every sealed segment whose live record no part holds,
  and the dead marks that parts still need. Pointers in the head are cut in memory, so
  they are exact. A segment of the head that waits for a rewrite stays through switches
  until the compactor rewrites it, so a head grows with pending work, not with history.
- **Part**: Sections 4, 5, 6, and 8: sealed segments and their pointers as they were at
  the switch, written once. A kill in the head hides records in parts of its generation
  or older. Each record that changes or ends a sealed segment makes that kill itself: a
  Tombstone, a Replace for its old segment, a Check for the segment that it marks,
  unless the part is bad (§5.5 step 5), and a Drop for every segment of its key. A Kept
  makes none, since no part holds its segment (§5.6). A replay then makes the same kills
  under any threshold of the open. The checkpointer writes a part again, under a new
  identity, only when half of its segments are dead, and those marks then leave the
  head. A kill names no part. So a switch that cannot read the records of a key in a
  part (§6, row 5c) folds everything else, and keeps in section 3 of the head the kills
  of that key from the part's generation on. They still hide its records at each read
  and outlive a restart, and each later delete or rewrite of such a key adds 24 bytes to
  the head. Each later switch tries that fold again, the Core raises a status that names
  the part, and `synnax repair` sets the part aside (§6.0 step 1). Such a part can also
  leave the part range of a key in section 4 too wide, never too narrow, and after a
  restart its size in parts too big, never too small. The next switch that reads the
  part makes both exact. A delete over old history loads its cut segments' records from
  their parts, puts them back in the head, and cuts them there; they stay in memory
  until the next switch.
- **Lazy history**: The engine holds only the state of the head in memory. Reads, the
  claim check of a writer on old time, deletes, and compaction load part chunks through
  a cache. The state keeps the last stamp of each channel in parts, from its record in
  the head. So a commit after it, as each live commit is, reads no part, and a bad part
  stops no live write. A Tombstone that takes every sample from its start on lowers the
  stamp to just before that start. Nothing else lowers it, since a stamp that is too
  high costs only a part read.

**The switch**: `L` is the log owner and `C` the checkpointer. The root holds the live
log `g`, its head, and the newest older head that exists with every log from its
generation on. A switch starts when log `g` is three quarters full. No owner step waits
for another owner's step (§7): each request names the queue that its reply goes to.
While the file of log `g + 1` cannot be made, as on a full disk, log `g` goes on to its
end limits, so a delete can still be logged on a file system that overwrites in place
(§6), and `C` tries again at each later frame.

1. `C`: make the file of log `g + 1` if it is missing or not 64 MiB long: zeros, a sync,
   and `SyncDir` of the root. Remove a leftover file of a name that this switch will
   make. Then tell `L` that the file exists; `L` switches only after that.
2. `L`, after the sync of the last frame of log `g`: write both header copies of log
   `g + 1` and sync. Only after that sync passes, put one request in the state owner's
   queue right after the last entries of log `g`. The state owner keeps a durable view,
   fed by acked entries in log order, apart from the visible view that `Commit`
   publishes, and it answers with the durable view, which covers exactly log `g`. In the
   same step it marks sealed each open segment that no writer holds and that has reached
   a limit of §5.1, or whose first stamp is more than 7 days from the injected clock,
   before or after it, and sends those segments to `L`, which logs a Seal for each in
   log `g + 1`. The first frame of log `g + 1` holds the Seal of each segment that §5.4
   step 4 sealed in memory and that no entry has sealed. Every other unheld open segment
   stays open, so a later session takes it over (§5.8). While the pointers of unheld
   open segments in the durable view pass 16 MiB (a config default), it also seals the
   unheld open segments with the most pointers, largest first. So the head holds open
   segments of at most 4,096 pointers each, unheld ones of at most 7 days and at most 16
   MiB of pointers in all. It sends the durable view, as references to immutable channel
   states, to `C`. `L` sends later batches to log `g + 1`. A crash now recovers from
   head `g` and both logs.
3. `C`, when the sealed records pass 8 MiB or a part must be written again: create
   `<p>.part`, write its body, sync, write its header sector, sync. A part that fails a
   read during its rewrite stays as it is, with its marks in the head. For each sealed
   segment that it still holds, the state keeps in memory its tag, the identity of the
   part that holds its record, and no file stores it. A segment whose tag names a part
   that the last head does not name goes to a new part, since the state still holds its
   records, and the error handler gets an error that names it.
4. `C`: create `<g + 1>.head`, write its body without the records of step 3, sync, and
   `SyncDir` the root. Recovery handles a head with a zero sector (§5.5).
5. `C`: write the header sector of the head and sync. That sync is the commit point.
6. `C`: remove what is older than head `g` and its logs, and `SyncDir` the root. A
   failed remove is tried again at the next switch. A part that neither kept head names
   goes once no read that loaded an earlier state, and no frozen key that names it, can
   use it. If that remove fails, the next open removes the part. `L` then drops the
   segments of step 3.

An error of a head or part file in steps 3 to 5, a sync error included, removes the head
of the attempt, syncs the root, and only then removes its parts. A `SyncDir` error of
the root in any step fails the attempt in the same way. `C` never syncs a file again
after a sync error. Generation `g + 1` then has no head, the older head and its logs
stay, and the next switch writes head `g + 2`. No count of logs refuses the next log
file: only the disk does (§6, fault 8), and `L` asks `C` for the file again until `C`
can make it, so writes go on by themselves once the disk has room. While the last head
has failed, the Core shows one status, which says that checkpoints have stopped, that
the logs grow, and that the next start takes longer. Two heads must pass before the old
logs go, because `C` keeps the older head and every log from it on.

### 5.4 Commit and group commit

The write path keeps eight invariants. Each step below, the handoff (§4.2), the switch
(§5.3), the delete's Seal (§5.6), and pause moves and takeovers (§5.8) keep all eight,
and the specs of the storage phases test each one (§12).

1. **Log order**: The records of one segment reach the log in commit order, and each
   Commit starts at the length where the one before it ended.
2. **Seal last**: A Seal of a segment reaches the log only after every Commit of that
   segment, in the log or ahead of the Seal in the log owner's queue.
3. **One claim**: A key holds at most one live claim (§5.8).
4. **Durable before logged**: An entry is queued only after a sync of each segment that
   its Commits and Creates name passed, and each such sync started after the entry left
   the writer's current entry. A Seal at a durable length needs no sync.
5. **One sync per file**: One sync of a file runs at a time, a failed sync marks the
   file before the next sync of it starts, and that sync returns the same error.
6. **One holder**: Every open segment has at most one holder, the writer that created it
   or took it over, until a same-clock handoff moves it to the gainer in one step or the
   holder's `Close` releases it after its last entry is acked.
7. **The state owner seals for no holder**: The state owner keeps the holder of each
   open segment, and only it seals a segment that no writer holds, in the step that
   serves takeovers.
8. **An entry fits a frame**: A writer entry holds at most 4 MiB.

The steps:

1. `Write` appends to the writer's open segment of each key and advances its running
   CRC, with no sync. The first write of a stretch takes an alignment number (§5.7). A
   write that needs a new segment takes the spare file of the segment that it rolls,
   with the spare's identity, or takes an identity and makes a file when there is none
   (§5.8).
2. `Commit` asks the state owner to check the claim (§5.8) and to publish, for each
   channel, a new immutable pointer set. A reader loads a set, takes no lock, and pins
   the segments it names. The clock and its channels become visible together. `Commit`
   never syncs or waits: an entry past its limit (4 MiB, a quarter of a frame) moves to
   the pending list and wakes the writer's background `Sync`.
3. `Sync` takes the committed length and `tail_crc` of each segment that its pending
   list names, and syncs those files through the pool (§8.0). A new segment file also
   syncs its channel directory, and the root for a new directory, once. No log entry
   names a file before its directory entry is durable: a segment is in the pending list
   from its Create on, so the sync before the entry that holds the Create holds both.
   After its own sync of a segment returns, `Sync` checks the failed mark of that
   segment.
4. The clock write is the unit of failure. When one segment is marked failed, the writer
   sends no Commit: it removes each record of the clock write's segments from its
   pending list and current entry, the visible samples of all its channels, and of each
   key that the clock range timed, leave the pointer sets, and `Sync` returns the error.
   Each segment of the clock write seals at the end of its last Commit that the log
   took, by a Seal entry of its own ahead of the writer's next entry, and keeps its
   spare for its key's next segment (§5.8). A segment whose Create no log write carried,
   as after a refused entry or a failed segment sync, goes with its file. After a log
   sync error the files stay until the next start, which replays the failed frame when
   it is valid on disk, or else removes them in the orphan pass (§6). A writer takes
   this path only for segments that it holds: when a loser's sync fails on a segment
   that a handoff moved, the failed mark stays, and the holder's next `Sync` sees it and
   takes the path. Past the commit limit, and while the log refuses writes for ENOSPC
   (§5.2), the step logs no Seal: it seals each segment in memory only, so no takeover
   passes the seal (§5.8). The Tombstone or Drop that empties such a segment carries its
   Seal in the same entry, so a delete still frees the file with no restart (§5.2). The
   first frame of the next log carries the Seals of the rest (§5.3 step 2). A log that
   refused a Seal writes no clean mark at its close, even after a delete or the next log
   logged that Seal, so the Restart of the next start seals what is left (§5.5 step 9).
   The writer's next write that stores starts new segments.
5. If not, `Sync` queues its pending list to the log owner, in list order, with the
   order of §5.2 inside each entry. An entry is queued only after the syncs of its
   segments pass (invariant 4), so no entry passes an earlier one, and the `Sync` task
   runs again while the list holds entries. A writer of data against stored stamps first
   waits until those stamps are durable. The wait ends with an error when the stamps are
   pulled back.
6. The log owner writes every queued entry as one frame with one `WriteAt`, syncs it,
   and acks each entry, which the state owner then applies to its durable view. There is
   no timer: a batch is what queued while the last sync ran. After a crash the recovered
   state is a prefix of entry order and holds every acked entry. Visible samples that no
   `Sync` covered are lost.

**A store that cannot take a write**: A write, `Commit`, or `Sync` that cannot store,
for space, EIO, a read-only file system, a failing log (§6), or a refused entry, returns
the storage error, and step 4 takes its clock write back. The framer's session keeps the
first error of a request, as `main` does: each later request gets it until the session
closes (`core/pkg/distribution/framer/writer/branch.go:20-23`). The one exception is the
background `Sync`, whose failure raises a status and keeps the writer and its stream
running (§4.2). Every writer gets the error, so the drainer keeps its spool copy (RFC
0113 §3.3). Specs: a full disk, EIO, and a read-only file system each return the error
to a writer, and the Core and its other writers go on.

**Data written before its stamps**: A writer of data against stored stamps can write
before the clock stores the stamp at its start, in any order of the two writers. Its
samples stream at once on an unstored number (§5.7), and the writer keeps their bytes in
memory, with no new record and no change to the checkpoint. A write, a commit, or the
`Close` places them on the stamps once the clock stores them, every key at the same
alignments, and they store as the later samples do. When the writer closes, or a handoff
moves its keys, before those stamps exist, its `Close` returns `ErrSamplesDropped`, a
validation error that names each channel, its count, and its index channel, and says to
write and commit the timestamps first. The Core names both channels. The wire type is
`sy.validation.unstamped`. The bytes kept are bounded by the entry limit: past it,
`Write` refuses the new samples with the same error, and the samples already kept still
land. Specs: an order table of the two writers, each entry checking the stored count,
each value at its own stamp, and the error.

### 5.5 Recovery

1. List the root. Take the newest head whose header sector and chunks pass. Refuse to
   open, with no change, on a head version that the binary does not know. When a header
   sector or a chunk fails on two reads, take the head before it. A head whose database
   identity is not the one the Core passed refuses the open (§9.0).
2. A head whose header sector reads as zeros twice is not complete. Remove it only when
   an older head passes, or in a root that step 3 takes as new. If not, refuse to open
   with `ErrCorrupt`.
3. When no head passes, the root is new only when it holds no more heads and logs than
   an incomplete head 1 and a log 1 of zeros, and no part file and no segment file of a
   channel directory. Only a running log makes those files, so a root that holds one
   lost its heads and logs. A first start that a crash cut short leaves no more than
   that: log 1 gets its header after head 1 is complete, and only a running log makes
   the file of log 2. With a `<key>/meta.json`, such a root runs the conversion (§9).
   Every other root refuses to open with `ErrCorrupt`, and the open changes no file. If
   not, one lost head file would cost the logs and then, through the orphan pass, every
   segment.
4. Check that each part that the head names exists with its length, and read no part
   byte. A part that is missing or has another length is a bad part (§6, row 5c): the
   open goes on, unless a Tombstone needs its records (step 5). Then check the logs
   after the head. Both header copies of a log are synced before its head or the next
   log exists. So the log of each generation from the head in use to the newest head in
   the root must be there with a header that passes, and so must each log below the
   newest log. The newest log can be a file of zeros that no switch used yet. Log 1
   never started, and lost nothing, when neither of its header copies passes, each byte
   after them is zero, and no later head or log is there. It then needs no header. If a
   needed log is not there, synced entries are lost: refuse to open with `ErrCorrupt`.
   Step 2 removes a head only after this check, since that head can be all that shows
   the lost log.
5. Replay the logs from the generation of the head, in order. A header copy must pass
   and hold the generation, the next sequence, and the `crc` of the last valid frame
   before it. A frame is valid when its magic, bounds, sequence, link, and `crc` pass. A
   frame or a header copy that fails is read a second time before recovery decides. A
   frame that fails at the end of the last frame needs no second read when a valid frame
   continues at the next 4 KiB boundary: the writer starts each frame at one offset, so
   no other frame can continue there. A record in a valid frame that breaks a rule of
   §5.2 refuses the open. Replay checks no Commit against a part: its writer made that
   check before it logged. A Replace or a Drop makes its kill with no read of a part: a
   Drop holds the key, and the Create of the new segment of a Replace holds it too. A
   Kept names no segment that a part holds (§5.6). On a bad part, a Check does nothing:
   it ends no record, so a kill would lose the samples of its segment, and the check
   pass of a later open logs it again. A Tombstone names a time range, so it needs the
   records of the part, and the open returns `ErrCorrupt`.
6. At the first position `X` where no valid frame continues log `h`, at the end of the
   last frame or at the next 4 KiB boundary, look at log `h + 1`. A header there that
   passes and links to the last valid frame ends log `h`: go on in log `h + 1`.
7. **Torn tail rule**: If not, read log `h` from `X` to its end twice, and scan the
   8-byte grid for a frame whose magic, bounds, and `crc` pass at its own offset. Its
   link and sequence cannot pass after a bad frame, so the scan does not check them.
   When no header copy of log `h + 1` passes, read that log twice too: its headers are
   durable before its first frame, so it must hold only zeros after them. A frame found
   in log `h`, another byte in log `h + 1`, or a header there that passes with another
   link, proves that synced bytes are bad: refuse to open with `ErrCorrupt` that names
   the generation, offset, and sequence. With nothing found, the bytes from `X` on are a
   torn tail: cut them.
8. Write again, with the same bytes, and sync what recovery read and will build on: the
   last valid frame when it is in the newest log, and both header copies of the newest
   log. A failed sync before the stop can leave them only in the page cache. A frame in
   an older log is durable, since the headers of the next log were synced after it. The
   bytes are equal, so a torn sector of them changes nothing (principle 3). A crash can
   still zero a disk block that a write touches (§6, fault 2). So the header copy that
   fails its check goes first, else the copy at 0, with a sync before the other. The
   last frame takes the risk of one more append: without its rewrite, one failed sync, a
   restart, and a power cut lose that frame and each frame after it. Then sync the head
   in use, and write nothing to it, since head 1 has no older copy until the first
   switch. When head 1 passes and log 1 never started (step 4), only head 1 is there to
   sync. Open then writes both header copies of log 1 and syncs them before the first
   frame of that log, as a switch does for each later log. A new root, the first open
   after a conversion (§9), and a first start that a crash stopped before those headers
   all take this path.
9. Unless log 1 never started (step 4), where no segment is open, write one frame at the
   next 4 KiB boundary and sync it before any segment file changes or any writer opens.
   After a clean mark with room for one more frame, it is a plain mark, so a clean mark
   is the last valid frame only when nothing wrote after it. Otherwise it is one entry
   with the Tombstones of the tail check and then a Restart. The check reads, for each
   segment that the last stop left open, the disk block that holds its durable end: the
   tail against `tail_crc`, and the last full block against its trailer when the disk
   block starts in it. A write past the durable end writes that disk block again, so a
   crash can tear durable bytes in it; after a clean mark no write passed a durable end.
   Only a file that is shorter than its durable length proves a loss. The cut then
   starts at the end of the last full 64 KiB block that the file holds, and open logs a
   Tombstone per pointer from the first sample past it. A cut of a clock goes over the
   same alignments for every key that the clock times, the clock last. A cut of another
   key goes over that key alone, except over the alignments of replayed Commits that
   hold a slot of the clock and a slot past the cut: there every key is cut, so a commit
   that wrote stamps stays whole. A Commit with no slot of the clock wrote against
   stored stamps, so the other keys in it keep their samples. Only the Commits that the
   last open replayed count: a Commit that a head took in, or that a writer made after
   the open, leaves no such proof, and a gap in one key is the worst result. A takeover
   follows the same rule. A failed checksum in a file of full length cuts nothing, since
   it does not prove which bytes are bad. A read error cuts nothing on any segment of
   that clock. A lost trailer leaves its block readable unchecked. The error handler
   (§7) gets an error that lists each cut, each failed check, and each lost trailer.

   When the log is past three quarters and the file of the next log exists at its full
   size, open writes its header first and puts the entry there. When that file is
   missing, the entry goes in the live log's room, and open makes the file only when the
   entry does not fit there. When the write fails, as on a full disk, Open still
   succeeds and serves reads. Every stored write and delete returns the cause, and a
   close writes no mark. Run tries the same entry again before anything else enters the
   log. It does not try again after a failed sync, which fails the log until the next
   start, or when the entry passes the 16 MiB frame limit. No Reserve is written at
   open. When a writer opens with less room below the durable limits than its keys plus
   one identity, or with no alignment, the log reserves a block and the open does not
   wait for it: max(16, keys + 1) values, at most 1,024, and 1,024 after that. A request
   for a value past a durable limit waits for its Reserve, so the first write of a
   writer with more than 1,023 keys can wait for a second block.

10. Open. The orphan pass runs once, on the listing taken at open. It removes every
    `.seg` and `.chk` file in that listing that neither the state nor a live record of a
    part names, at any identity, and no old file (§5.1). It reads each record of the
    parts once for this, and gives each version 0 segment that it finds to the check
    pass or, when it has its check file, to the compactor (§5.1). It removes no file of
    a key that a part it cannot read can hold. A writer that would create a name from
    the listing waits for the pass. In the root it keeps what the switch keeps: the live
    head, the older head, each log from the older generation on, each part that either
    head names, the next log, and every `.damaged` and `.undone` file. The pass then
    cuts version 1 and version 2 segments to their lengths, and no other.
11. When the sealed records of the head pass the part size (8 MiB), or the head is older
    than the live log, open asks the log for one switch (§5.3) and does not wait for it,
    so a switch that cannot run does not keep the database closed. It asks only while
    the live log is fewer than 4 generations past the head. Each ask makes one log,
    which stays when the Core stops before the head commits. Without the limit, a Core
    that stops at each start would fill the disk, and a head whose write stops the Core
    would stop it at each start. From the limit on, the next switch by size or by age
    writes the head. When step 9 put the Restart in the next log, open asks for nothing:
    the checkpointer writes the head of that log first, from the recovered state. A
    switch waits for an entry in the live log, and a mark holds none. So when no segment
    is open, open logs a Restart, which then seals nothing, and the switch runs at once.
    When a segment is open (a clean stop before the switch ran), a Restart would seal a
    segment that a writer can take over, so open logs nothing, and the first commit
    starts the switch. This holds for head 1 of a conversion (§9 step 7) and for any
    other such head.

### 5.6 Seal, deletes, and compaction

- **Seal**: One Seal record, in the next entry of the writer, or in an entry of its own
  on the failure path (§5.4 step 4). Past the commit limit the failure path seals in
  memory, and a delete's entry, the next log, or a Restart logs the Seal later. The file
  is not written.
- **Delete of a time range**: One Tombstone per key. The delete is refused, with the
  claim error, while the claim of an open writer holds part of the range (RFC 0095
  §4.0), or while a pointer in the range is visible and not durable, which also covers a
  Commit that extends a pointer; a pointer outside the range never blocks it. The state
  owner holds both views, so it is one check in one place, and it covers each path that
  moves a claim before a Commit is durable, such as a cross-clock handoff. The file of a
  sealed segment with no live pointer is unlinked, an old file by the rule of §5.1. When
  the state owner applies a Tombstone that leaves an open segment that no writer holds
  with no live pointer, it seals that segment in the same step, the step that serves
  takeovers, and sends the Seal to the log owner (§5.4, invariant 7). So no takeover
  passes the Seal, and the segment unlinks too. From RFC 0120 Phase 27 the Core passes
  each clock that `DB.Clocks` returns for the keys and the range and that has no record
  (§4.1). In the same entry, Cesium logs a Tombstone of the clock over each part of the
  range that no live pointer of another key names, judged by alignment (§5.2), after the
  cuts of the same entry. A part leaves out the reach of each writer claim, a pinned
  claim too and an idle claim not, and each visible sample that is not durable yet,
  since a writer moves its claim before its old stretch is durable. One key can get
  several Tombstones in one entry, one for each free part. A clock is never refused: it
  loses only what is free. A delete claim on each free part makes a writer open that
  reaches it wait. When no live pointer of another key stays on the clock after the
  entry, the entry ends the whole clock with its Intent in place of its Tombstones. A
  range delete logs no other Intent.
- **Compaction**: When a rewrite of a sealed segment would free more than the threshold
  of its length (today `GCConfig`, `cesium/delete.go:36`), with its padding counted, the
  compactor copies the live ranges to a new segment, syncs the file and its directory,
  and logs one entry with a Create and a Replace. Time ranges and alignments do not
  change. Progression encoding is the same copy and Replace. Both skip version 0
  segments unless `WithVersion0Rewritable` (§5.1), pick only a segment whose sealing
  entry is acked, and rewrite one segment to one segment. A version 2 segment is never
  compacted: it holds at most half the bytes of its stamps, and it is unlinked when
  nothing in it is live.
- **Progression try**: A sealed version 1 clock segment with 2 blocks or more live and
  no Kept mark is a candidate of encoding. The compactor tries it once. The try ends in
  a Replace, or in a Kept record when the result is more than half the size or the
  encoding refuses the segment, as for a repeated stamp. When such a try also frees more
  than the threshold, it ends in a Replace with a version 1 copy, and that copy is a
  candidate once more. The head keeps the mark, so the segment can go to a part and is
  never tried again. A segment whose live record a part holds is no candidate of any
  rewrite, also when a later open has other limits or a delete puts the record back
  uncut. The one exception is a version 0 segment that §5.1 makes rewritable: its copy
  always goes in, so a Kept names that copy, which is new, and never the old segment. So
  the head, or the log after it, always holds the segment that a Kept names. A pass does
  the rewrites that free space first, then one try or one copy of a version 0 segment at
  a time, and looks for new space to free between two of them. So a delete on a full
  disk does not wait while the compactor encodes old segments, such as each clock
  segment that the conversion made. The tries go on after the last segment that the pass
  before tried, and wrap around, so a clock that deletes keep changing holds up no
  other.

### 5.7 Alignment

An alignment is a `uint64`: a number in the high 32 bits and a sample index in the low
32 (`x/go/telem/alignment.go:30`). On the old layout, a read takes the list position of
the pointer (`cesium/internal/domain/cursor.go:258-259`, used at
`cesium/internal/unary/iterator.go:950`), and a live write takes 2^31 plus a counter
that starts again at each restart (`x/go/telem/alignment.go:73`, `:92`,
`cesium/internal/unary/open.go:131`). The pointer log already reserves its numbers
through the log (`cesium/internal/state/writer.go:554-565`).

- **One counter**: Numbers come from one 64-bit count for the database, reserved through
  the log. A number is the count modulo 2^31 - 1, plus 1, so it stays in [1, 2^31).
  Numbers from 2^31 up are for data that is not stored, and the constant is in
  `x/go/telem` (`alignment.go:73`). Cesium numbers the unstored samples of a stored key:
  those of an `Unstored` writer, and a sample with no stored stamp. The framer numbers a
  session of virtual keys only (`core/pkg/distribution/framer/writer/free.go:51` today),
  except a calculation's outputs, which keep their primary's numbers (RFC 0120 §4.5). So
  each key takes its numbers from one owner.
- **One step per stretch**: The counter steps at the first sample of a writer session on
  each of its clocks, after `EndStretch`, after a handoff, in place or by a close and an
  open (RFC 0120 decision 23), after a take-back (§5.4 step 4), and before a write that
  would take the stretch past 2^32 - 1 samples. That write starts a new stretch and
  clears the previous step. Readers see a gap about every 71.6 minutes on a 1 MHz clock.
  The first sample of a stretch has index 0. A new segment inside a stretch takes no
  number.
- **Continued stretches**: A session can go on with the stretch of its clock, with no
  new number, only if the whole first write fits in the stretch. The previous session on
  the clock must have written that stretch and closed cleanly. It must have committed
  every alignment it gave and made those commits durable. The first stamp must come
  after the last stamp the state owner keeps for the clock by less than 1.5 times the
  step it keeps. No claim of a writer or a delete and no stored sample of the session's
  keys may lie in that gap. The new session must hold the open segment of the clock
  whose last pointer ends that stretch. In the same state step, the claim of the new
  session moves back to the start of the gap. Its first commit extends that pointer over
  the gap, so the gap stays stored after the session closes, and a later write into it
  is refused as an overlap, as in the pause of one open session. So two stretches of a
  clock never cross in time. The step is the smallest time between two stamps of the
  stretch that follow each other. It holds the gap that a session goes on over, and a
  gap with no step before it, but never a gap that breaks a stretch. One missed sample
  makes a gap two steps long, so the claimed gap holds no time at which a steady
  producer owed a sample, and a later write of a missed sample finds its time free. A
  producer with uneven steps can miss a sample in a gap shorter than 1.5 times each step
  so far, and a later write of that sample is refused. After a backfill, a live session
  fails the gap. A close keeps its stretch only when its last stamp is after the one
  that the clock keeps. A range delete of the stretch's tail and a Seal of the clock's
  segment (§5.1) both end the stretch, since no open pointer then ends it: the next
  session takes a new number. A reader draws one line through a stretch, so the gap rule
  keeps a task stop out of a line, and a loop at a steady rate stays in one. The state
  owner keeps the last number, the next index, the last stamp, and the step of each
  clock in memory only, so after a restart each clock takes a new number at its next
  session. So a `client.write` loop of one stamp per call takes a number at its first
  two calls, at the two calls from a break on, and at each new segment of its clock.
- **Data follows its clock**: The channels of a clock write take the alignment of the
  clock, and data written against stored stamps takes the alignment of the stamp at its
  start. Samples written before the clock stores that stamp stream on an unstored
  number, and store on the alignments of their stamps once those exist (§5.4). Each
  pointer stores the alignment of its first sample, so a live stream and every later
  read agree. A read finds the stamps of a data pointer in its clock by this alignment,
  never by a search for its first stamp, which finds the right sample only while the
  stamps rise. A search by time is only for a bound that the caller gives. A number is
  an identity, not an order in time: a backfill takes a higher number than later data
  (RFC 0120).

Readers treat a break in a clock's alignment as a gap and index 0 as the start of a
stretch: the frame codec merges series whose alignments touch
(`core/pkg/distribution/framer/codec/codec.go:492-501`), and the TypeScript cache starts
a stretch at index 0 (`client/ts/src/framer/cache/join/join.ts:59`). The table holds
sizing assumptions.

| Case                                              | Per day   | Result                                                                      |
| ------------------------------------------------- | --------- | --------------------------------------------------------------------------- |
| 250 clocks, 20 sessions each per day              | 5,000     | 2^31 numbers last 1,176 years                                               |
| 5,000 clocks, 20 sessions each per day            | 100,000   | 2^31 numbers last 58 years                                                  |
| A device that breaks 1,000 clocks once per minute | 1,440,000 | 2^31 numbers last 4.1 years                                                 |
| Segments from the 7-day limit, 5,000 channels     | 714       | 2.6 million files in 10 years                                               |
| Segments from one unclean stop per month          | 167       | 0.6 million files in 10 years                                               |
| 100 script sessions per day, 10 channels each     | 0         | Each takes over its files, across switches                                  |
| 30 command channels, 20 handoffs each per day     | 9         | Handoffs continue open segments: 2 files per channel per week               |
| A 1 Hz burst `client.write` loop of 11 keys       | 232       | Rolls at 4,096 pointers take spares: 0.85 million files in 10 years         |
| A `client.write` loop at 10 Hz of 10 channels     | 2         | Each segment's one spare starts its next segment at 7 days: 11 files a week |
| A `client.write` loop at 10 Hz, 864,000 sessions  | 2         | Two numbers per Core start, and one per new clock segment                   |

A script session continues its clock (§5.8) and takes over its open segments, so one
after a clean close starts no segment, and takes no number when it starts within the gap
of a continued stretch. The Core raises a warning status when the count passes half of
the numbers, and an error status when the numbers start again at 1, and it keeps
recording. A stretch starts at index 0, so a reused number never touches an older
stretch. An iterator ends a chunk before a number that the chunk already holds for its
clock, so no chunk holds two stretches of one number.

### 5.8 One writer per time range

A writer holds one claim per key it writes, its clock key included: the time range it
may write. A live claim runs from its start to the end of time. A claim with `Bounded`
covers one nanosecond at its start and grows to the end of each commit. The claims of a
writer with no start hold no time until its first write. They then start at the first
stamp of that write, once each delete that they reach ends. The start comes before the
write, not at its commit, so no other writer commits over samples that wait for their
commit. Authority, transfers, and control state belong to the framer, which gates its
own writers on them (`core/pkg/distribution/framer/writer`). A key holds at most one
live claim. A session that writes a key that another session's writer holds gets no
claim on it at open. At its first write of the key, the key moves into that session's
writer through `DB.Handoff` (§4.2), the one path that moves a key. A key that moves to a
writer with no start and no write yet is held from the first write of that writer. When
the holder has closed, that first write takes the free claim and takes over the key's
segment as an open does (Segments, below), with the cursor and `tail_crc` that the
holder's `Close` left in the state owner, so it checks nothing on the frame path.
`Close` releases a segment only after the log acks its last entry, or after step 4 seals
it on a failing log (§4.2), so the first write takes over only durable commits.

- **Continuation**: A group with an `Index` takes that key as its clock with no
  continuation (RFC 0120 §4.8). At open, for each other group, Cesium takes as
  candidates the clock of the newest segment of each key of the group (the one with the
  latest last stamp), from the state or from the key's newest part record. A record that
  it cannot read gives no candidate. When an open writer holds that clock, the key's
  newest open segment on a clock that no writer holds stands in, so a session that takes
  a command channel again reuses its clock. It drops a candidate that is a key of the
  group, one that an open writer holds, one that another group of the same open took,
  one whose directory `Open` skipped for a bad or missing channel file, as a create
  refuses that key, one whose last stamp is not before the writer's start, and one that
  the Core named as a clock with a channel record (`DB.SetRecordedClocks`, NEW, from RFC
  0120 Phase 50). The Core calls it after its start check and before any writer opens,
  since that check reads `Keys` from the open database. The group with the most keys on
  one candidate picks first, and on a tie the earlier group of the open. Each group
  takes the candidate that the most of its keys name, then the one with the latest last
  stamp, then the lowest key, and else leases a new key (RFC 0120 §4.0). A key of the
  group on another clock starts a new segment on the chosen clock. The first drop rule
  keeps a group's stamps out of a key that times itself, such as an index channel that
  the migration keeps as a timestamp channel, with no stored flag (RFC 0120 §4.11, hard
  rule 4).
- **One writer per clock**: A clock has at most one live open writer, which holds the
  clock's claim. Until RFC 0120 Phase 50, `Bounded` writers of an `Index` group, such as
  a drainer or a Sparkplug history fill, share that index's clock with the live writer,
  each with open segments of its own, and no handoff moves their keys. A crash spec
  drains a segment while the live writer writes the same index. The state owner keeps
  the writer of each clock and the holder of each open segment
  (`cesium/internal/state/view.go:37-38`).
- **Pauses**: In an `Adaptive` writer, a key pauses at a frame that holds it when its
  last sample does not end at the next stamp of its group. A key that comes back from
  its P-th pause (64) in its open segment, once the writer committed each of its
  samples, is ready. In the first step of the `Write` that holds it, the ready keys
  whose last samples end at one stamp move to one clock, with each committed key of the
  frame that ends there and has at least three quarters of P pauses (48). No key moves
  when every key of its group would, and a `Bounded` or unstored writer moves no key.
  The move reuses a clock that a segment of one of those keys names, with every drop
  rule of continuation, where the group is the moving keys and the writer's start is the
  first stamp of the frame. It picks among the rest as continuation does, and in one
  state owner step takes the clock's claim and takes over the open segments of the keys
  on that clock, as at open. If no clock is left, it leases a key. In the same `Write`,
  as every new segment does, it makes the directory and the files of the keys whose
  segment there is sealed, missing, or of another type. Their open segments on the clock
  they leave stay open, and the writer still holds them (§5.4, invariant 6), so the
  switch cannot seal them ahead of their last Commits. A move back or a later open after
  its `Close` takes them over, and a script that runs again reuses its clocks and files.
  The writer then stores the group's stamps on that clock for each frame that holds one
  of its keys: the one copy of stored stamps, at most one per cohort of keys that moved
  together per frame, until the keys rejoin the group's clock at the next open. A clock
  stores no stamps for a frame in which no key on it has a sample. A move that fails
  before the claims move leaves the keys on their clock, starts their counts again, and
  sends the error to the error handler.
- **Segments**: An open segment belongs to one writer, its holder (§5.4, invariant 6).
  At open, a later session with the same key, type, and clock key takes it over only
  after the commits of the earlier writer are durable, and only when the writer's start
  is after the segment's last stamp, so stamps still rise within it. If not, as for a
  backfill into a gap of an index group, the key starts a new segment on that clock. A
  write can still come before that last stamp: a first write can lie before the writer's
  start, a gained key can hold later samples, and a writer can end a stretch and go back
  in time. Such a write seals the segment and starts a new one, since the repair relies
  on stamps that rise (§5.5). At a handoff, the gainer takes the segment over at once,
  with the loser's records of the clock that are not yet queued (§4.2). Crash tests
  cover it: two open writers, a handoff, the gainer's sync first, then a restart; and a
  handoff while the loser's `Sync` waits on its segment syncs, once with the gainer's
  sync first and once with the loser's segment sync failed after the gainer's sync of
  the same segment passed; and a pause move of keys with old stamps, then a switch
  before the writer's next `Sync`. A takeover appends at the committed length, and a
  takeover of a segment at a §5.1 limit seals it and starts the next segment instead, in
  its spare when it has one. It judges the time limit by the span from the segment's
  first stamp to the writer's start, as the spare step does, so a live session after a
  quiet week seals at open and a backfill session goes on; the switch keeps its own test
  for unheld segments. A spec makes 1,000 `client.write` calls of old, contiguous chunks
  and finds one segment per key. It first checks the tail through the same helper as the
  open check (§5.5 step 9), and for a variable type rebuilds the sample cursor from the
  file. A tail that fails its check takes the path of the open check (§5.5 step 9): a
  short file gets the same Tombstones on every key that the clock times, a failed
  checksum alone cuts nothing, then a Seal, and an error to the error handler (§7). A
  cut that reaches the stamps of samples that the taking writer committed refuses the
  takeover with a validation error instead, since the cut would drop those samples. The
  key then starts a new segment. At a handoff the gainer takes the loser's running CRC
  and sample cursor from memory instead and checks nothing, so a handoff does no file
  I/O on the frame path. Two writers on one key at once have two open segments. A
  background step makes and opens one spare file for each held segment past three
  quarters of a §5.1 limit, by its pointers, its sample bytes, or the span of its
  stamps, and a roll at that limit, or a takeover at it, takes it for the next segment.
  A spare belongs to its segment, not to a session: a close keeps the spare of each
  segment that stays open, and the next takeover inherits it. A segment that §5.4 step 4
  seals keeps its spare for its key's next segment, and the writer's close removes such
  a spare that no segment took. Else only a seal, the roll or takeover that takes it, or
  the orphan pass removes a spare, so each segment makes at most one spare. A spare's
  handle closes with its holder's `Close` and opens again when its roll takes it, as the
  writer's own handle, outside the budget. A spare takes its identity when the step
  makes it, since a file name is its identity and no file is renamed. A segment that its
  holder no longer writes, such as a left segment of a pause move or a kept segment of a
  cross-clock loser, gets no spare. So a call of a `client.write` loop makes and removes
  no file. A roll with no spare, such as a burst that crosses the last quarter before
  the step runs, makes its file in the write. A writer makes at open the files of its
  new clocks and of each key new to a clock. For a key that another writer holds, the
  open takes over the key's newest open segment on the writer's clock that no writer
  holds, with the checks of a takeover, and makes a file only when there is none. So
  handoffs onto a clock continue one open segment per key until a §5.1 limit, and a move
  back to the loser continues the segment that it kept. The orphan pass (§5.5 step 10)
  removes a spare that a crash leaves.
- **At open**: Cesium refuses a writer whose start lies in stored data of one of its
  keys, a `Bounded` claim that starts inside another claim, and a group whose key of
  stored stamps times itself, naming that key, so no data takes a self-timed key as its
  clock (RFC 0120 §4.11, hard rule 4). These checks run before continuation leases a key
  or makes a file, so a refused open costs neither.
- **At commit**: Cesium refuses a commit whose time range overlaps any stored pointer or
  reaches another claim. The commits of one writer only touch. The stamps that a write
  adds to a segment strictly increase, so out-of-order writes stay refused. Only a
  converted segment can repeat a stamp (§9 step 3).
- **Stored time**: On one key, the time between two stored samples whose alignments
  follow each other counts as stored, also when they lie in two files, as when a stretch
  goes on in a new clock segment. The open, the commit, and continuation check it. A
  conversion gives each stretch of an old index its own number (§9 step 4), so a gap
  between two of them stays free.
- **Data against stored stamps**: Such a writer also pins the clock over its range. The
  pin keeps the stamps from a delete, and the overlap rules skip it. Its commit checks
  one stored stamp per sample and ends where the stretch of its first stamp ends, so the
  writer sends one Commit per stretch. Its `Sync` waits for those stamps (§5.4).

| Case of RFC 0095 §4.0                                    | Decided by | How                                                                                                                                                                                                     |
| -------------------------------------------------------- | ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Start before every other claim: opens                    | Cesium     | No claim holds the start. A second live claim on a key fails at any start: the framer keeps one live writer per key (§5.8, above)                                                                       |
| Start inside another claim, at any authority: fails      | Both       | Cesium refuses a `Bounded` claim. A second live session opens its own Cesium writer with no claim on the key, and its first write of the key moves the key through `DB.Handoff` (above)                 |
| No start, next to a live writer: opens                   | Cesium     | The claim of a `Bounded` writer holds no time yet. Its commit fails when it reaches the live claim. A second live session holds no claim on the key until its first write moves it through `DB.Handoff` |
| A commit reaches a stored domain: write conflict         | Cesium     | The commit overlaps a stored pointer                                                                                                                                                                    |
| A live writer opens over a persist claim: opens          | Cesium     | A live claim skips `Bounded` claims at open. An overlap shows at a commit                                                                                                                               |
| A commit reaches another claim: fails, the other goes on | Cesium     | The commit rule                                                                                                                                                                                         |
| A live writer moves back over uncommitted time: it wins  | Cesium     | The live claim moves back to its first stamp (RFC 0086 §6.0). The `Bounded` commit then fails                                                                                                           |
| A delete reaches committed time of an open writer: fails | Cesium     | `DeleteTimeRange` checks claims, then holds a bounded claim on its range until its Tombstone is durable, so no commit reaches the range in between                                                      |
| The writer opens on a virtual channel: samples drop      | The framer | A virtual channel never reaches Cesium                                                                                                                                                                  |

### 5.9 Struct storage, designed and not built

Format version 3 is reserved for a group of fixed-density channels on one clock in one
file. One record per clock sample holds the stamp and then the sample of each member, in
the order of the Create record. Member `j` of record `p` is at stream offset
`p × R + o_j`, where the record size `R` is 8 plus the densities. Blocks, trailers,
`tail_crc`, seal, and rewrite are those of version 1. The layout admits it because the
place holds a segment identity, not a channel. Its place holds the clock key and type
code 0, and its members live in the Create record only, so repair cannot place one whose
Create was in a bad frame. A clock write of 100 channels then syncs 1 file, not 101, and
a read of one member reads `R / d_j` times the bytes.

## 6 Failure policy

A second read comes before every verdict of lasting corruption, and the verdict needs
two failed reads of the same bytes: failures of two different byte ranges, such as a
frame header and then its body, are two one-time faults, and each range gets its own
second read. No storage fault stops a running Core: Cesium's `Run` never ends for a
write, sync, or `SyncDir` error, and a writer that cannot store gets the error, as on
`main` (§5.4). After a sync error on the log in use, `g`, the log owner never writes or
syncs that log again and acks nothing more, as a failed sync leaves its bytes unknown
(fault 7). Only a sync error reaches this path: EIO, or an ENOSPC that a file system
returns from the sync because it defers block allocation to it. A full disk takes other
paths, so writes go on with no restart once space frees: the next log's file fails to be
made, which is the refusal of §5.2 that each `Sync` tries again; a log write that fails
with ENOSPC is refused the same way (§5.2); and a segment's write or sync fails only its
clock write (§5.4). A log file is written whole before use, so a file system that
overwrites in place (ext4, XFS, NTFS) needs no new block for it, while a copy-on-write
one (APFS, the macOS default, btrfs, ZFS, ReFS) can fail the log's write with ENOSPC.
That includes a write in the delete reserve: the log refuses the delete's entry as any
other (§5.2), so the delete reserve holds only on a file system that overwrites in
place. A spec on each supported platform (Linux ext4 and XFS, macOS APFS, Windows NTFS)
fills the disk, frees space, and writes again with no restart, so a platform whose sync
returns ENOSPC fails that spec loud. Each writer takes §5.4 step 4 for its unacked
entries, every later `Sync` returns the error until the next start, `Close` returns it
and releases its claims (§4.2), and the Core raises a status that says storage is
failing and that a restart after the disk is fixed resumes writes. `Run` goes on, and
reads and other work go on. A failed header sync of a switch log is a sync error on `g`:
the log owner sends no switch request. The file stays, and the next start reads it as
any newest log (§5.5). At the next start, a frame whose sync failed is replayed when it
is valid on disk, as `main` keeps a write whose fsync failed; no later frame was
written, so the log stays a prefix of entry order. A crash in that time loses the
commits since the last durable entry. At start, the Core gets past damage by itself. It
first undoes an update that did not commit (RFC 0102). When `Open` then returns
`ErrCorrupt`, the Core runs `cesium.Repair` (§6.0) once, with a confirm that accepts,
raises a warning status that names what repair could not save, and opens again. A
converting update whose metadata store held no identity before the open served nothing
from the new layout, so it runs `--convert` (§9.0) in place of the repair. A repair that
fails fails the start, unless it failed only in a rename after its commit point: the
Core reports that error and opens. The identity refusal (§9.0) is its own error, and the
Core never repairs past it. The Core also refuses a root whose heads and logs are all
lost, as that repair sets aside every segment file and opens an empty database: the
refusal changes no file and names the two ways on, to put the `.head` and `.log` files
back or to run `synnax repair`. When the refused start is a converting update, its undo
still sets the files of the conversion aside and puts the old layout back. The one
exception is a converting update whose metadata store held no identity: it converts
again, as the old files hold every sample. Cesium does not panic.

| Fault                                                                                         | What the engine sees                                                                                              | What it does                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| --------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 1 Crash                                                                                       | A torn or absent last frame, and segment bytes past committed lengths                                             | Cuts the tail (§5.5) and seals the open segments. Every acked entry is before the cut                                                                                                                                                                                                                                                                                                                                                                                                             |
| 2 Partial survival of unsynced blocks and names                                               | Any mix past a committed length or in a file that no record names, and a torn disk block that holds a durable end | The same cut, then the check of each durable end's disk block (§5.5 step 9). A named segment and its directory entry were synced before its entry was written                                                                                                                                                                                                                                                                                                                                     |
| 3 Torn write                                                                                  | A frame with a missing sector fails its `crc`. No durable byte is written twice with other bytes                  | Cuts the frame as a torn tail. Handles a head with a zero header sector by §5.5 step 2                                                                                                                                                                                                                                                                                                                                                                                                            |
| 4 Lost directory entry                                                                        | A named file is never lost: `SyncDir` comes before the record. A removed file can come back                       | The orphan pass removes it, unless it is an old file (§5.1). A log that a head names and that is missing is damage of that head, which the Core repairs at start. A missing part is as a bad part (row 5c). A missing segment fails its reads with `ErrCorrupt`                                                                                                                                                                                                                                   |
| 5a One-time read fault                                                                        | The second read passes                                                                                            | No loss and no refusal                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| 5b Lasting corruption before the confirmed offset of the log, or of a head                    | A bad frame with a valid frame or a linked header after it, or a bad chunk of a head                              | Log: `Open` returns `ErrCorrupt` and drops nothing, and the Core repairs (§6.0) and opens. Newest head: opens from the head before it and replays its logs. Both heads: as a bad log                                                                                                                                                                                                                                                                                                              |
| 5c Lasting corruption of a data block, a part, or a check file                                | A check that fails on two reads                                                                                   | That read returns `ErrCorrupt` with key, segment, and offset, as does a backfill or a delete that reaches the records of a bad part. The orphan pass removes no file of a channel that the bad part can hold. The engine opens (one exception: §5.5 step 5) and goes on, and the Core raises a status. `synnax repair` sets a bad part aside (§6.0 step 1). A part that the disk cannot read is the same to the engine. A repair reads it again, and a second failed read makes it a bad part too |
| 5d Lasting corruption of any block of the last frame, before a later frame or mark is durable | The last frame fails, and nothing valid follows                                                                   | A torn tail: cut. That frame and the frames that share its first block are lost, durable acks included. A mark closes the window one log sync after the ack                                                                                                                                                                                                                                                                                                                                       |
| 6 Misdirected write, stale bytes                                                              | The place differs, so the check fails where the block landed and where it should be                               | As 5b, 5c, or 5d, by position                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| 7 Sync error                                                                                  | The bytes after the last durable length of that file are unknown                                                  | Segment, or the directory of a new segment: the clock write fails (§5.4), its `Sync` returns the error, and the file is never synced or written again; a new segment whose Create the log did not take goes with its file. A failed `SyncDir` leaves the directory unsynced, so the next segment made in it syncs the directory again. Log: no ack until the next start (above). Head, part, or the root in a switch: the attempt is removed, and the next switch tries again                     |
| 8 Full disk                                                                                   | A write fails with no space                                                                                       | The write returns the error of the file system, as on `main`, and the writer's length and CRC go back to its last durable commit. EIO and a read-only file system return their errors the same way. Reads go on. The log is already written, and its last 1 MiB takes the entries of the delete reserve on a file system that overwrites in place (§5.2, §6)                                                                                                                                      |

**The metadata store**: Gorp runs on Pebble, the only channel registry, and its bounds
are Pebble's (v2.1.7, measured on the crash harness). Lasting corruption of the last 32
KiB block of a WAL loses the commits in that block with no error, as fault 5d does here;
in an earlier block, Pebble refuses to open. A WAL written before the store's format
reaches `FormatWALSyncChunks` has no synced offsets, so corruption anywhere in it cuts
the log with no error, and a new store's first WAL is one (SY-6432). On a file system
that does not keep directory operations in order, a crash while Pebble moves its
manifest marker can leave a store that does not open; ext4, XFS, APFS, and NTFS keep
that order. Pebble reads MANIFEST and OPTIONS once, so a one-time read fault there fails
one start, and the next start opens.

### 6.0 Repair

`cesium.Repair` (NEW) gets past fault 5b. The Core runs it at start when `Open` returns
`ErrCorrupt` (§6), and `synnax repair` (NEW) runs it by hand, with the Core stopped,
under the directory lock, as `synnax purge` does (§4.1). Repair also accepts data whose
update started and never committed: it writes only the format that the data already
uses, so the old version opens the repaired data after the undo that the next start runs
(RFC 0102). When it cannot write that format, it refuses and names the version to use.
Repair reads the heads and needs no identity record. As `pg_resetwal` does, it gets past
the damage; as RocksDB `RepairDB` does, it rebuilds what the files allow; as SQLite
`.recover` does, it lists what it cannot save. Fault 5b means that valid frames follow
the bad one, so repair loses only the records of the bad frame.

| A pointer needs  | Repair finds it in                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Key, clock, type | The Create record or the segment record of a head or part. With neither: the key from the directory name, and the one type code and clock key under which its full blocks pass, or, with no full block, its bytes pass the tail checksum of the first later Commit or Seal that names it, tried over every type code and over the candidate clocks: those of the key's own segments, the key of each orphan, and the clock of the first valid Commit after the damage that names the segment. For a data Commit against stored stamps, that is the clock whose pointers hold its alignment. A data segment also tries the index in its key's channel file, until Phase 8 removes that file. A 32-bit check passes a wrong guess with chance 2^-32, and because CRC32C is linear each other type code has exactly one clock key that passes every block, so the narrow list keeps such keys out, and two passing candidates place nothing |
| Segment, version | The file name, and the place check: a block passes only with its segment identity, offset, and format version                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| Alignment        | The Commit record. A rebuilt extent that no record names takes a fresh alignment number, so it reads as its own stretch and never joins another by mistake                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| Time range       | The Commit record, or the stamps of the clock segment, read from checked blocks                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| Committed length | The Commit record. A rebuilt extent ends at the last full block that passes its check in the clock segment and in every data segment of the clock write                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |

Repair sets a segment aside in one way only, and each step below that sets a segment
aside means this. The segment leaves the state, and the list names its file, with the
time range where it is known. A file `<S>.seg` is renamed `<S>.seg.unrecovered` before
the commit point of step 5. An old file `<N>.domain` stays at its name, since other
segments and an undo can need it (§5.1). Repair renames a segment file in no other way,
and it removes none. It also lists each old file that no segment names after the repair,
since a lost record can be all that named it.

1. Find the damage as recovery does (§5.5 steps 1 to 7). When an open would pass, say so
   and stop, unless a part that the head names is bad: it is missing, or a check or a
   read of it fails twice. Every repair settles each such part, also a repair of a log:
   only then does it know which segment files no record names. With a bad part, it takes
   every part out of the index and puts the live records of each part that reads back in
   the state as sealed segments that no part holds. The head of step 5 then holds them,
   or a new part does, as at a switch (§5.3). Repair also keeps each live record of a
   bad part that reads: its bytes, the record after it, and its pointers lie in chunks
   that match the chunk table or the copy of the table in the first 4 KiB of the part.
   It writes the error of the part into the report, and lists each channel whose live
   records of the part do not read, unless a kill, a later Drop, or a later delete of
   the whole time range of the part covers them. Before the commit point, it renames the
   part `<P>.part.damaged`, and renames each segment file that no kept record names
   `<S>.seg.unrecovered`. When a crash stops a repair before its commit point, the old
   head stays, and the next repair reads the part from its `.damaged` name. After its
   commit point, a repair never adopts a set-aside file back. The Core starts with a bad
   part (§6, row 5c), so a person runs this, unless a Tombstone needs the part (§5.5
   step 5) or the log is bad too.
2. Build the base state. Log damage: the head in use, every frame before the bad frame,
   and every valid frame after it. Lost logs in a row (§5.5 step 4), that of the head in
   use included, count as one bad frame: repair lists them and goes on in the next log
   whose header passes. A log whose two headers fail and that holds a good frame is read
   from that frame on. The check of a frame covers the database, the generation, and the
   offset, so no other frame can pass there, and its sequence shows whether an entry is
   lost. Repair lists that log too, and says that it read the entries. Both heads bad:
   every part whose header sector and chunks pass (a segment in two parts takes the
   record of the newer switch), then each log from the oldest generation whose header
   passes, with the same rule for its bad frames. Before it applies the frames after the
   damage, repair raises the segment identity limit above every identity that those
   frames and the files use, and the alignment count limit by 2^20 past the last durable
   one, more than 1,024 lost Reserves hold, since a Reserve of the bad frame is gone,
   and a fresh number comes from above them. A record that names a segment that the
   state does not hold takes the segment from its place check (the table above). Repair
   places only such a named orphan (a segment file that the state does not hold). Every
   other orphan is set aside (step 4), unless it is empty, as a spare is (§5.8), or a
   record that the replay applied deletes its segment or key: the next open removes that
   file, and repair lists nothing for it. A Tombstone or a data Commit against stored
   stamps that names a rebuilt extent takes its cuts or its alignment again from its
   time range or its first stamp. A record that still breaks a rule of §5.2 only because
   a record of the bad frame is gone is skipped and listed. A Commit is taken slot by
   slot, as a rebuilt commit is: a slot that breaks a rule is left out, and so is every
   slot when the clock's slot breaks one. When a Commit names a segment that the state
   does not hold and no segment of its clock, the unknown segment can be the clock's, so
   the other slots apply only when pointers of the clock hold the alignment of the
   Commit for all its samples. A slot left out still moves its open segment to its
   length and tail checksum, with no pointer, so the next Commit takes none of its
   bytes, and those bytes are listed unplaced. A Commit after the damage shows a lost
   delete, since the state refuses a Commit that overlaps a live pointer before it is
   logged: before it applies, the older live pointers of each of its keys lose the
   samples in its time range, and for a clock each key that it times loses its samples
   at those alignments. This holds also when the Commit cannot be placed, and a slot of
   an unknown key cuts nothing. An extent that repair rebuilt gives way the same way and
   gets shorter, with no delete listed. A cut needs the stamps of the older clock
   segment, so an older sample whose stamp does not read, between the last good stamp
   before the cut and the first good one after it, leaves with the samples that have no
   stamp. A Tombstone of a clock after the damage lies on no live sample of data, since
   a delete of a clock is refused while another key has data there. So each data sample
   at an alignment that it takes out of the clock leaves before it, judged by alignment,
   and is listed as deleted. A segment whose file is gone has no stamps to show a cut:
   it is listed as removed when such a delete takes each sample that the state holds of
   it, and else as a missing file (below). The copies of lost rewrites are matched
   first, since a compaction removes a file too. A valid Replace whose old segment has
   no file takes that segment out of the state. Its copy takes the pointers that the
   Replace states when they pass the checks of a Commit's pointers: the blocks pass, the
   pointers rise inside the copy's length, and none overlaps a live pointer of the key.
   If not, the copy's bytes are listed unplaced. Any other segment whose file is gone,
   sealed or open, leaves the state and is listed: the bad frame can hold the records
   that sealed it and then replaced or deleted it. A missing segment file never fails a
   repair, as it never fails an open (§6, row 4). Once each rebuilt extent and each copy
   has its place, a data sample whose alignment no clock pointer holds leaves the state
   too, since nothing can read it. It is listed with the samples that have no stamp,
   never as a delete, and its file is set aside when none of its samples keeps a place.
   With both heads bad, the records of a log older than a part's switch are skipped for
   that part's segments, which already hold them. A part's live segments were live at
   its switch, and a commit never overlaps a live pointer (§5.8). So when a pointer of
   one overlaps a pointer of an older segment of its key in time, the older segment had
   left the state or lost that range. Only pointers count, never the span of a segment,
   so a backfill into a gap overlaps nothing. When the older segment holds each sample
   of the newer one at the same alignment, the newer one is a rewrite, and the older one
   leaves the state, as it does when its file is gone. When the newer one lacks some of
   those samples, nothing shows if a delete took them, so the older segment is set
   aside. Else the record of a delete is lost, and repair makes that delete again: the
   older segments of the key lose their samples in the time range of the newer pointer,
   and each key that a clock times loses its samples at the same alignments. For a
   clock, no overlap is needed to show such a delete: when an older part holds a sample
   that the newer records of the clock lack, each key that the clock times loses its
   sample at that alignment, since a delete of a clock is refused while another key has
   data there.
3. Rebuild the commits of the bad frame. For each segment, the samples between its
   committed length before the bad frame and the start of the first Commit after it that
   names the segment, skipped or not, are one extent, from the full blocks that pass
   their check in the clock segment and in every data segment of the clock write. The
   extent starts at that length, not at the end of the last pointer: bytes between the
   two are data that a delete cut. A segment that a valid frame seals ends at the Seal's
   length, so samples that a refused commit wrote never return. Past the last pointer of
   an open segment, only the clock extent is placed, to its last full checked block: a
   lost commit may have skipped a data key, and nothing there shows it. An equal count
   does not prove that a data extent and a clock extent are of the same commits, since a
   commit can skip a key, so the alignments must prove it. An extent is proven when the
   first later Commit that names its segment lies as many samples past the last sample
   of the key before the gap as the extent holds, in one stretch. When that stretch
   started in the gap, the distance counts from its first sample. A data extent takes
   the stamps of the clock extent only when both are proven, each is the only extent of
   its key, no segment file of the clock stays unplaced, and the clock has or had no
   other stamp for it. Such a stamp lies after the last sample of the data's segment
   before the gap and before the first stamp of the next Commit of that segment, since
   stamps rise in a segment. It is a free clock sample, one that the clock held before
   the gap at an alignment with no sample of the key, or a stamp that the clock can have
   lost: in an earlier gap that repair did not place, in a skipped Commit, or in a
   segment whose file is gone or that repair cannot see. A later delete of the data or
   of its clock holds the extent back too when it can have taken samples of it: when its
   range holds a time that no known clock pointer covers, after that last sample and
   before the first lost stamp of the clock, or before its own end when the log holds it
   before the next Commit of the segment. Such an earlier delete that reaches past the
   first stamp of that Commit holds the extent back in any case. The log keeps the range
   of a delete and not what it took, so such a delete can also hold back data that was
   right to place. Every other data extent is not placed and is listed. In three cases
   of two faults at once, repair can place data at wrong stamps, and the list does not
   show it:
   - A bad frame lost a delete of the data, and the clock then went on without that
     channel by the same count. A read then returns the data at a wrong stamp, and
     nothing on disk shows it.
   - A bad frame lost a delete of the data alone, the data lay on stamps after the next
     Commit of its segment, and a later delete of the clock alone took those stamps out.
   - A bad frame lost every record of a clock segment whose file is then cut to zero
     bytes. An empty file that no record names is a spare (step 2, §5.8), so repair
     lists nothing for it, and when the clock lost as many stamps in another segment,
     the data goes on those stamps. A fix would hold back the data of each clock that
     has a spare.
4. List, with key, segment, bytes, and the time range where it is known:
   - each rebuilt extent, which takes its own stretch;
   - each rebuilt clock extent past the last pointer of a segment, which may hold
     samples that were written and never committed, and each data extent there, not
     placed;
   - the tail block of a segment whose last commit was in the bad frame, at most 64 KiB,
     since its `tail_crc` was only in that frame;
   - each orphan that repair neither places nor leaves to the orphan pass (step 2), as
     when no valid record after the damage names it, or its full blocks pass for no
     candidate type and clock, or for more than one, or it has no full block and no
     later record whose tail checksum its bytes pass: it is set aside;
   - each segment with no pointer that holds unplaced bytes or only an unchecked tail
     block, unless a Drop drops its key: it is set aside, also when a Seal would bury
     it;
   - each segment whose file is gone, with the name of the file, and each data extent
     that leaves the state with a lost clock segment (step 2). A data segment that then
     keeps no pointer is set aside;
   - each range of a lost delete that repair makes again (step 2);
   - the records of the bad frame that touch no sample: a lost Tombstone brings deleted
     data back, unless a later Commit or clock Tombstone shows it (step 2), a lost
     Replace keeps the old segment, a lost Drop or Intent leaves the key to the start
     check of §4.1, and a lost Check makes the check pass run again. Both heads bad:
     nothing shows the dead marks, kills, and cut segments of the lost heads, so deleted
     samples can come back. Repair lists each key with a segment from a part whose
     switch is older than the oldest log, with the count and the time range of those
     segments.
5. Ask, through the `confirm` call of `cesium.Repair`; nothing is written before it.
   `synnax repair` first names each segment file that is gone, then the data that leaves
   with it, and says to put the files back and run it again, or to go on without that
   data. Then it names each file with unplaced or unchecked bytes, so a person can copy
   it. On yes, rename the `<S>.seg` of each segment that repair sets aside, and sync
   each key directory. Then write a head and a log of the generation one above the
   newest head, the newest log that repair read, and each lost log. The log starts with
   a Restart. Sync each file and the root. An unused log of zeros can have that name,
   and repair makes it again: above it, a repaired log would make it look lost (§5.5
   step 4). The header sector of the new head is the commit point. Only after it, rename
   each damaged log and head with the suffix `.damaged`, and sync the root. When such a
   rename fails, or a crash comes before it, the file keeps its name, and a later switch
   or orphan pass removes it. That costs no sample: a log, a head, and a part hold none,
   and each segment file that repair sets aside has its new name before the commit
   point. The list, which the Core's log already holds, has each record of a bad frame
   that decodes. A copy of the file before the commit point would close this, but it
   needs the size of each bad log again on a disk that can be full, and a failed copy
   would then stop the start. A rename never replaces a file: when the name is in use,
   as after an undo that started the generations again, it adds the next free `.<k>`. A
   crash before the commit point leaves the old heads and logs, and repair runs again
   and reads a file that it renamed under its new name; the orphan pass keeps
   `.damaged`, `.undone`, and `.unrecovered` files. The Core's repair at start asks
   nobody. Its status names at most 20 of the files, and each channel whose deleted
   samples can be back. The Core's log holds the whole list, written before the first
   write of the repair. The orphan pass removes a `<S>.seg` that a person puts back
   after a repair, so the status says to keep a copy.

So repair loses the commit boundaries and the alignments of one frame, the unchecked
tail block of a segment whose last commit was in it, and the deletes and compactions in
it. It places every sample of a checked block that it can time, and lists the others as
unplaced. Unplaced bytes in a file that also holds placed samples do not last: the next
open cuts those past the committed length, and a compaction or a delete drops the rest.
Repair copies none of them, since a copy that finds the disk full would fail the repair
and keep the Core down. The repair at start opens at once, so nobody can copy a file
first.

## 7 Determinism

- **Injected inputs**: The file system (`WithFS`, `cesium/options.go:174`), the clock
  (`WithClock`, `:178`), the random source (`WithRandom`, `:182`), and one executor
  (`WithExecutor`, `:187`), which runs every owner step and every sync of the pool, are
  options on `main`. So is one handler of errors that no call returns
  (`WithErrorHandler`, `:226`), such as a failed late removal (§4.1); with none set,
  Cesium logs them. A job of the executor never waits for another job of it: work that a
  job needs, such as the sync of an evicted handle, runs inside that job. Every sync is
  `File.Sync` (`x/go/io/fs/fs.go:39`): Cesium holds no OS-specific code and no timer.
- **Four owners**: The state owner holds the claims, the pointer sets of every channel,
  and the counters. It never does I/O. The log owner holds the log file. The
  checkpointer holds heads, parts, and log files. The compactor holds rewrites, the
  check pass, and the orphan pass. Each is one goroutine with one queue. A writer owns
  its open segments and reaches all other state through those queues.
- **Replay**: No byte depends on wall time, ambient randomness, or map order. Under
  test, each writer call, reader call, owner step, and sync is one event. A send to an
  owner's queue completes before the harness picks the next event. The harness picks the
  next event from the run key, one at a time, so a run key replays its run.

## 8 Performance targets

A target is a ratio to a floor that a Go benchmark of the standard library measures in
the same run, or to a named benchmark on `main`. The floors are NEW in
`cesium/floor_bench_test.go`, which the bench host keeps off `main`:
`BenchmarkFloorSync` (append and sync, 4 KiB to 1 MiB), `BenchmarkFloorSyncFiles` (1,000
files at a fan-out width), `BenchmarkFloorWrite`, `BenchmarkFloorCopy`, and
`BenchmarkFloorCRC32C`: `F_sync(s)`, `F_files(k)`, `F_write`, `F_copy`, and `F_crc`
below, with `F_cpu` = 1 / (1/`F_copy` + 1/`F_crc`) and `F_block` = the copy and CRC of
65,536 bytes. `BenchmarkFloorReadPage`, in the cold group, gives `F_page`: one 4 KiB
read at a random offset of a cold file. Recovery and the cold scan, with their read
floor `F_read`, run as a cold group of the compare script, with a page cache drop
between its two processes. The method is RFC 0120 §4.13's, run on the bench host against
`main`; no speed gate runs on `main` or in CI. One baseline moves by design: from Phase
6 commits do not sync, so `BenchmarkCommit` falls, and `BenchmarkSync` (NEW) holds the
cost of a sync. Every read (full reads, long streamed reads, point reads, and time
lookups) stays within 15% of `main`, with an aim of 10%, in time, bytes, and allocations
per read, with read checks off, at 1 and 8 readers. A run with checks on is measured and
reported. The block cache splits its lock, so parallel readers scale (Phase 7). A live
auto-commit writer is as fast as on `main`: write-to-stream latency at p50, p99, and
max, and throughput, at 1 kHz, on a 25 kHz card, and in a wide frame of many channels.
The framer's stream stage over `cesium.Iterator` loses nothing against today's stream
iterator in read time, allocations, bytes, and 8 parallel readers.

**Read checks**: Writes always store checksums. The reads that serve iterators check
them only when the Core start flag `--check-reads` (NEW) sets the Cesium option
`WithReadsChecked` (on `main`, `cesium/options.go:201`, false by default). A bad block
then fails only that read, with a typed error. The log, the heads, the parts, the check
files, every rewrite (compaction, progression encoding, the version 0 rewrite, the check
pass), and repair always check, so no bad block gets a new checksum. Every count that a
reader takes from disk is bounded by the bytes of its range before the reader allocates,
so an unchecked bad count fails the read and never asks for more memory than the range
holds. The flag's description says that without it a damaged block returns wrong data
with no error. Writes do not change, so the flag can change at any start with no stored
change. Phase 8 builds the flag.

| Path                                           | Target                                                                                                                                                                                                                                                                                                                                                                 | Napkin sketch                                                                                                                                                                                                                                                                                 |
| ---------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Append and visible commit                      | `BenchmarkWrite`: at most its time on `main` + bytes / `F_crc` + 5%. A series of 1 MiB or more: at least 0.6 × `F_cpu`                                                                                                                                                                                                                                                 | One copy and one CRC pass per byte, and one request to the state owner per commit. A 25 kHz card writes 17,000 B in 33 series: 1.6 µs of CRC at 10 GiB/s                                                                                                                                      |
| `Sync`, one writer                             | p50 at most 2 × (`F_sync(data)` + `F_sync(4 KiB)`), p99 at most 5 ×                                                                                                                                                                                                                                                                                                    | Segment syncs in parallel, then one log write of 32 + 16k bytes and one sync. An isolated commit and its mark use one 4 KiB block of log                                                                                                                                                      |
| Durable interval, 1,000 dirty segments         | At most 1.5 × `F_files(32)` + `F_sync(4 KiB)`, and at most 10% of 1 s on the bench host                                                                                                                                                                                                                                                                                | §8.0                                                                                                                                                                                                                                                                                          |
| Bulk load of 1 GB                              | At least 0.5 × min(`F_write`, `F_cpu`)                                                                                                                                                                                                                                                                                                                                 | 15,259 blocks, one segment sync, one entry                                                                                                                                                                                                                                                    |
| Warm scan, memory file system                  | CPU per byte at most 1.25 × (1/`F_copy` + 1/`F_crc`)                                                                                                                                                                                                                                                                                                                   | A read is the copy and one CRC pass                                                                                                                                                                                                                                                           |
| Point read, wide-stride read, time to position | At most 1.25 × `F_block` per block read                                                                                                                                                                                                                                                                                                                                | A wide-stride read checks one block per kept sample (`cesium/internal/unary/iterator.go:1872-1909`), and Phase 7 adds its benchmark. A time lookup reads one block of a version 2 clock and at most two of a version 1 clock                                                                  |
| Cold scan                                      | At least 0.5 × min(`F_read`, `F_crc`)                                                                                                                                                                                                                                                                                                                                  | One sequential stream per segment                                                                                                                                                                                                                                                             |
| Recovery                                       | At most 3 × bytes read / min(`F_read`, `F_crc`), plus, after an unclean stop, open segments × `F_page` / 32, the width of the pool                                                                                                                                                                                                                                     | A head of a few MB (after a conversion, up to its 1.5 GB until the first switch commits) and at most 64 MiB of log, plus 64 MiB for each head since the last good one that failed or that a stop cut short. Replay keeps the last slot list of each clock, so a slot is a compare and a store |
| Switch                                         | At most 3 × (bytes written and read: new parts, the head, and the heads that `Clean` reads) / min(`F_write`, `F_crc`)                                                                                                                                                                                                                                                  | One walk over the sorted records of the parts and the state, with no map per record. About 26 MB, so about 50 ms, at 100,000 keys of 5 segments each                                                                                                                                          |
| Conversion                                     | At most 2 × (old metadata bytes / `F_read` + (head bytes + log size) / `F_write` + old files × `F_files(32)` / 1,000 + stamp reads × `F_page`), measured in Phase 8. Stamp reads: 2 per old index pointer, up to 27 per data piece that starts inside an index pointer, and 1 per piece that ends inside one. 10,000 channels convert in under a minute on a real disk | 40 million old pointers are 1 GB to read and a head of 1.5 GB. The first switch then writes them once more, as one part. One sync per old file through the pool, most of them clean                                                                                                           |
| Compaction, progression encoding               | `BenchmarkCommit` p99 with a rewrite running: at most 1.2 × its value alone                                                                                                                                                                                                                                                                                            | A background copy under a rate limit                                                                                                                                                                                                                                                          |

### 8.0 1,000 dirty files per interval

A durable interval that syncs 1,000 files one by one takes 1,000 × `F_sync`: the whole 1
s interval at 1 ms per sync on a network disk. So every segment sync goes through one
pool for the database, 32 wide by default: 32 waves, or 32 ms on that disk when a wave
costs about one sync. A new segment adds one `SyncDir` of its channel directory through
the same pool, once in its life, so the first interval after an unclean stop pays 1,000
of them. A drive on which `F_files(32)` itself passes 10% needs struct storage (§5.9).

## 9 Conversion and compatibility

The conversion runs at the first open by the new binary, with the Core down, after the
update backup of RFC 0102.

1. Detect: a `<key>/meta.json` exists, and the root is new by §5.5 step 3 or holds an
   undone layout (§9.0). Remove the root files that an earlier attempt left, and draw
   the database identity. Read only numbered `<N>.domain` files and the metadata files.
   Skip a directory whose name is not a key, and a `<key>-DELETE-<n>` directory that an
   old delete left.
2. Read the `meta.json` and `index.domain` of each key, and `Stat` each data file. Skip
   a virtual channel. The old files hold no checksum, so each is read twice and used
   only when the reads agree; with no two agreeing reads in three, the conversion leaves
   the file unread in place, where an undo still finds it, converts the channel without
   the samples of that file, and `DB.Identity` returns the file, so the Core raises a
   status that names it and its time range. Data that such a clock file timed goes with
   it, by step 3. The old layout never syncs, so a power loss can leave a pointer that
   ends past its file: cut it to the file length, at a whole sample, and log the cut. It
   can also leave a channel directory with no `meta.json`: the conversion skips that
   directory, leaves it in place, and `DB.Identity` returns the directory with its key
   and the reason, so the Core raises a status that names it and stays until a person
   deletes it. A directory that is empty, that holds only `.undone` files (a delete
   after an undo leaves one), or that a delete intent names holds no channel, so it gets
   no status. The conversion does the same as for a missing `meta.json` for a directory
   whose `meta.json` does not decode, does not validate, or names another key, and for a
   data channel whose index directory it skips. Step 8 never removes a skipped
   directory. `core/v0.62.0` rewrites `index.domain` in place with no sync, so a power
   loss can leave each 512-byte sector of it with the bytes of another write, or with
   zeros. 0.63 replaces the file through a synced temporary file and a rename, and
   writes in place only to append or to change the last record
   (`cesium/internal/domain/index_persist.go:195`, `:233`), so only its last records can
   tear. A disk writes a sector whole. So a 26-byte record inside one sector is whole,
   and a record that crosses a sector edge can join two records. The old files hold no
   checksum, so the conversion relies on this limit. The new layout does not: its CRCs
   find a tear at any byte. The rules below cover the files of both. They differ from
   the filter of the 0.63 open (`wholePointers`, `:53`) on purpose: that filter reads no
   stamps, keeps the earlier of two records that overlap, and stops at an empty one, so
   it loses samples that the conversion can place. The two can then show different
   samples of one torn index. The conversion places the records of each file in this
   order, and logs the channel, the file, and the time range of each record that it cuts
   or drops:
   - Whole records first. Of two with the same start and offset, the longer stays. Of
     two that overlap in time over other bytes of one file, the later one in the file
     stays, and the other keeps its samples outside the overlap. Of two that overlap in
     time in two files, neither keeps the overlap. A file number does not tell which
     write came last: the old layout fills a file with room before the newest one, and a
     compacted file has room again. An overlap stops the count of a data record, since
     the two can hold another number of samples there: the part before it counts from
     the start of the record, the part after it from the end when the last stamp is 1 ns
     before the end, and any other part goes. Two that claim the same bytes for other
     times come from a file that the old compaction moved: the stamps decide in a clock
     file, and a data file keeps neither.
   - A delete of `core/v0.62.0` or older can store a lost bound: a start of 0, or an end
     of 1 ns. A clock record then takes that bound from its own first or last stamp. A
     data record with a start of 0 and more stamps than samples takes the last stamps
     before its end, when the index reaches that end: it is a stamp, 1 ns after one, or
     the end of an index record. A data record with an end of 1 ns is one sample, at the
     first stamp at or after its start, when the index lacks no stamp before that one.
     0.63 places such records at its open by the same rule, and keeps each that it
     cannot place, so the conversion can meet both kinds. Such a delete can also store a
     bound one stamp off. A data record with one stamp more than samples, its first
     stamp at its start, its last 1 ns before its end, and no stamp lacking between
     them, starts one stamp later.
   - A crossing record of a clock cut in its start has its place, size, and end from one
     write, so it keeps every stamp there that is before its end. Any other keeps the
     stamps that lie in its time range.
   - A whole data record with fewer stamps than samples takes them from its start, as
     `core/v0.62.0` reads it, when the index lacks no stamp from that start to its first
     stamp, else from its end when its last stamp is 1 ns before its end. Else it goes.
     When it takes them from its start with one sample more than stamps, that sample
     takes the next stamp of the index when the index lacks no stamp up to it and no
     other record holds it. Else that sample goes. It stops at a gap between index
     records, where a delete took stamps of the clock and not yet the samples. This rule
     and the one-stamp rule above move values that `core/v0.62.0` and 0.63 show one
     stamp early, or not at all, to their true times. The release notes name that
     change.
   - A crossing record of a data channel keeps only samples that no whole record holds,
     by where the sector edge cuts it. Cut inside its start: its end, offset, and size
     come from one write, so its last sample takes the last stamp before its end. With
     no stamp 1 ns before its end and one at its start, it counts from its start. Cut
     inside its size: its start and offset come from one write, so its first sample
     takes the first stamp of its range, and it holds as many samples as that range has
     stamps. Both stop at a gap between index records.
   - Cut between those, nothing joins its times to its bytes. With as many samples as
     stamps it stays, unless three signs of a tear between two records meet: unused
     bytes right before it and unused stamps right after it, each for at least its count
     of samples, and more samples between it and the record before it in the data file
     than stamps between the two in the clock file. The third sign does not show with no
     record before it, or when the stamps of the two lie in two clock files. A write
     puts the stamp of each sample in the clock file, so a file that no tear touched
     shows the third sign only after a write out of time order or a compaction of the
     clock file. A whole record can then go, with its log line: one did in 1,000 roots
     that `core/v0.62.0` wrote whole, 247 of them with a compacted clock file. After a
     write out of time order, those unused samples lie elsewhere. So the record also
     goes when the unused stamps right after it lie in the clock file where its samples
     lie in the data file, and unused samples lie where its stamps do. With another
     count it goes, unless it is the last record and no unused bytes lie right before
     it, as when a write made it longer: it then keeps the samples that have stamps.

   Three classes stay. The first is a crossing record with the times of one record and
   the bytes of another, where a stretch with no data, or a second clock file, hides the
   third sign. Every field looks right, so the conversion keeps it, as `core/v0.62.0`
   reads it. The second is a record cut inside its start, from before a delete that took
   its last stamps too: its samples take the stamps before that delete. No test of its
   end is safe. A delete that starts on a stamp ends a record there, not 1 ns after its
   last stamp, and can leave no stamp and no index record at that time. So such a test
   would drop good samples of a database with no tear. The third is a crossing record
   that is the first of its data file: the third sign needs a record before it, so the
   conversion keeps it also when the two other signs meet.

3. Apply the rule of `TruncateToIndex` once, in memory: a data pointer keeps the samples
   that its clock has stamps for. Log each cut. The cut of step 2 runs first, so a
   pointer that covers index bytes past the end of their file never keeps data samples
   with no stamps. Bytes inside a file can still read as zeros after a crash on some
   file systems: each bound stamp that the conversion reads (the first and last stamp of
   each index pointer and of each data piece) is compared with its index pointer's time
   range. A last stamp that does not fit cuts that pointer back, by a binary search, to
   the last good stamp in its range. A search steps over lost stamps to the next good
   one. The check pass (§5.1) later finds the bad stamps inside a pointer, those that
   fall or that repeat right after a bad one, and lists each cut. An index pointer whose
   first stamp does not fit has one of three outcomes, by where that stamp lies, and
   none drops samples with no warning:
   - In the range of the pointer before it, as when a write after a roll repeats the
     last committed stamp: the conversion cuts exactly the repeated samples, of the
     clock and of each key that it times, and keeps the earlier ones. A warning names
     the clock, the keys, the file, and the time range of the samples cut.
   - Below that range, a torn area that reads as zeros: when no later stamp in its range
     is good, the pointer becomes empty, and a warning names the file. Those samples
     were never durable. When a later stamp is good, the pointer starts at the first
     good one. The samples before it go, of the clock and of each key that it times, and
     a warning names the clock, the keys, the file, and the number of samples.
   - At or past the end of its own range: the pointer becomes empty, with the data that
     it times, and `DB.Identity` returns the file and the time range for the Core's
     status. So does a pointer whose own range starts at or below the stamps before it.

   Equal stamps inside an index pointer stay, with every sample of each key that they
   time: `core/v0.62.0` stored them, and only a new write must rise strictly. Two
   pointers of one clock never share a stamp, so the repeats of the last stamp of a full
   clock file at the front of the next one go, by the first case above: `core/v0.62.0`
   starts the time range of the next pointer 1 ns after that stamp, so its first stamp
   lies in the range of the pointer before it. Only a range that starts at or below that
   stamp makes the pointer empty, by the third case. That is at most one commit for each
   full clock file, since `core/v0.62.0` refuses the next commit that ends on that
   stamp. A data file can end inside a group of equal stamps at another place than its
   clock file. When a stamp at the start of the pointer before it, a start of that whole
   pointer at the start of its index pointer, as one write that opened before its first
   stamp leaves it, or a count from an earlier pointer so proven, places that pointer,
   its next data pointer takes the position right after the last sample of the pointer
   before it, not the first stamp of the group. The samples of the next file that lie on
   that stamp go, with a warning, and the rest keep their own stamps. The next pointer
   stays at its start when its count from that position ends before its last stamp, as a
   writer opened at the end of the pointer before it leaves it. When nothing proves the
   place, or for text, which has no count without a walk of every sample, the next file
   takes the stamps from its start on, as `core/v0.62.1` reads it.

   The samples of lost stamps at the end of an index pointer go. When the old file gives
   the number of those stamps, the data after them goes on at its own place. A data
   pointer whose first stamp is lost stays only with a proof of its place. An old delete
   can store a bound one stamp off, but never leaves two pointers that join, so a join
   proves a bound. The proofs, in order: a good stamp 1 ns before its start; the count
   of the pointer that ends at its start, when that one starts where another ends, or
   when its count leads to the first good stamp; and a good stamp 1 ns before its end,
   when the next pointer starts there. No count crosses a gap between index records.
   Otherwise it goes, with a log line.

4. Build the state. The pointers of each `N.domain` make sealed version 0 segments of at
   most 4,096 pointers each, in file order, each with a new identity and the old index
   key as its clock key. Each starts at file offset 0 and ends at the end of its last
   pointer (§5.1). Each stretch of an old index takes one alignment number, in key order
   and then in time order. An old data pointer is split at the start of each index
   pointer it crosses, and each piece takes the alignment of its index pointer with no
   read. A piece that starts inside an index pointer costs at most 27 reads of 8 bytes
   of stamps, plus the lost stamps that the search steps over.
5. Write the channel file of each key (§5.0). Sync it, every old data file, and each
   channel directory that the state names, through the sync pool. The old layout never
   synced them, and version 0 reads are not yet checked.
6. Write log 1 as zeros, and sync it. Write no file for log 2, since a later log shows
   that a root was used (§5.5 step 3). `SyncDir` the root. Then the Core writes the
   database identity to the metadata store and syncs it (§9.0).
7. Write the body of head 1 with every converted segment, and sync. Then write its
   header sector, and sync. That last sync is the commit point. The conversion writes no
   part: the first open asks one switch (§5.5 step 11), which moves the sealed segments
   into one part (§5.3 step 3).
8. The first open after that removes the `-DELETE-<n>` directories and each
   `<start>-<end>.truncated.tmp` of an old truncate, whose bytes the data file still
   holds (`cesium/internal/unary/truncate.go:172-174`). It keeps `<N>.domain_temp` and
   `<N>.domain_gc` and logs each: the old compaction renames with no sync
   (`cesium/internal/domain/delete.go:493-520`), so after a power loss either can hold
   the only copy of file N. Where `N.domain` is missing, the conversion reads
   `N.domain_temp` as file N, an open or unlink of a version 0 file tries `N.domain`,
   then `N.domain_temp`, then `N.domain` again, and that first open renames
   `N.domain_temp` into place.

No old file in a channel directory is written, renamed, or removed before step 8. The
only new file there is `<key>/channel`, written and synced with step 5, which the old
binary does not read (it opens only numbered `.domain` names) and a new conversion
writes again. Until step 7 is durable, the new binary starts at step 1. `core/v0.62.0`
opens the old layout at every step, since it reads only channel directories. From 0.63,
the old layout refuses a root that holds a head or a log (`cesium/open.go:58-67`), and
the undo of each release from 0.63 on renames them first (§9.0).

### 9.0 Undo: the exception to RFC 0102 §3.1

RFC 0102 §3.1 says that telemetry written to known channels after the backup stays.
After this conversion it does not. Either binary can run the undo: the new Core when the
update fails at start (`core/pkg/storage/update.go:55`), or `synnax update undo` of the
old binary. The undo restores the metadata store and each `meta.json`, and moves each
channel directory that the backup does not hold to `cesium/orphaned-<t>`, or to
`backups/orphaned-<t>` before 0.63 (`RestoreMeta` in `cesium/backup.go`, `restoreTS` in
`core/pkg/storage/restore.go`), so a channel made after the conversion leaves with its
segments. From 0.63, `RestoreMeta` first renames the files of the new layout to
`.undone` names, as `--convert` does below, so the guard of the old layout passes
(`cesium/open.go:58-67`), and the next start of the new binary finds no head and
converts again from step 1 of §9. The guard and the rename ship in the same release
(§12). An undo to 0.63 can meet the files of any later release. So 0.63 renames by the
name rule of §5.0, not by a list of kinds, which includes the parts, and it passes over
a head of a format that it does not know and takes the identity from a log, or uses 0.
The guard looks for a head or a log only: a part that no head names holds nothing that
the old layout could hide. The undo of `core/v0.62.0` has neither and touches no other
file. 0.63 then refuses the root, and it renames nothing by itself: it cannot tell this
root from one that no undo touched, where a rename would hide acked samples. Its error
says that a newer version wrote the data, and to start that version. The check runs
before 0.63 backs up or marks an update, so the refusal changes no file. The other way
on is to run `synnax repair --convert` of the newer version and then start 0.63. Neither
loses a file. Because of that undo, the new layout is also tied to a mark that every
undo rolls back: the Core keeps the database identity in the metadata store, writes it
in each conversion, before head 1 (step 6 of §9), and passes it to `Open`. A root that
holds a head refuses the open when the caller holds no identity (`WithIdentity(0)`) or
another one, so a lost record or a restored metadata backup never hides acked samples.
The error names two ways on, each run with the Core stopped: `synnax repair --convert`
after a real undo, and `synnax repair --adopt` after a lost or restored record. A
converting update is one whose From version is older than the first release that writes
segments. While one has not committed, the Core runs `--convert` itself and raises a
warning status, since it served nothing from the new layout, so `--convert` loses
nothing. A crash before the update commits needs no `--convert`: the next start undoes
the update, and the start after `synnax update retry` converts again
(`core/pkg/storage/update.go:126-150`). Each way on says what the other would keep and
asks, and `--yes` skips the question. `--adopt` writes the newest head's identity to the
metadata store. `--convert` renames the files of the new layout in each channel
directory, then those of the root, then the head or log it read the identity from, to
`<name>.<id>.undone` inside its directory. The id is the identity of the undone
database, or the next id up while a file that is still to rename would take a name in
use (`freeID`, `cesium/backup.go:210`). So a second undo never replaces the files of the
first. A file that the undo renamed before a crash does not count, so a rerun reads the
same identity and goes on with the same id. It syncs each directory, and the next start
converts from the old files as they are now. A refused start of an update has already
undone the update (RFC 0102), and neither way on is part of an update, so
`synnax update retry` then goes on. A drop removes every file of its key's directory but
the `.undone` files, so a channel that reuses an undone channel's key never deletes that
telemetry. Telemetry that the new binary wrote is lost, so the new binary's
`synnax update undo` across the conversion warns and asks before it runs; `--yes` skips
the question, and with no answer or no terminal the undo refuses. It asks nothing when
the update marker of RFC 0102 names the backup that it puts back, since that update did
not commit. The old binary's undo cannot ask: `Open` reports that it converted
(`DB.Identity`), and once its status service opens the Core raises a warning status that
names the cost of an undo. The release notes say it too. An update that keeps the Cesium
formats backs up and restores no Cesium file: from Phase 8, a restore accepts a backup
with no Cesium files and runs no `RestoreMeta` for it, and it still runs `RestoreMeta`
for a backup from a release older than the first that writes segments. Its undo leaves
the live state, and the start check of §4.1 handles the keys that the restored channel
table does not hold. No background work rewrites or unlinks a version 0 file while a
backup from a release older than the first that writes segments exists (§5.1), so an
undo finds every old file that the user did not delete. A user delete may unlink one.
The old binary then fails a read over that range, and the next conversion drops the
samples of each pointer whose file is gone, with a warning that names it. An index
pointer stays as a mark with no stamps, so the data of another key in its range is cut
too, and no sample takes the stamps of a later pointer. No delete and no start removes
`.undone` files: a person deletes them by hand once their telemetry is not needed. A
first start that fails or is stopped again and again would leave up to 1.5 GB of
`.undone` files each time, from a conversion that no client used. So the undo of the new
binary removes the new files in place of the rename, in the same order, when two things
hold. First, the update marker of RFC 0102 is still there, and it names the backup that
the undo puts back. The commit removes the marker and syncs before the Core serves a
client, so no client wrote to these files. Only the Core's own metrics did. The undo
reads the marker, not who started it: a `synnax update undo` by hand that finishes an
undo cut short by a crash ends in the same state. Second, one of these cases holds:

- The conversion did not write its identity. The root holds no head, no log but log 1,
  with no frame, and no channel directory holds a segment file. Steps 5 and 6 of §9
  leave exactly that, and it holds no acked byte.
- The conversion wrote its identity. The metadata backup holds no identity, the live
  metadata store holds one, and the newest head that passes its checks carries that
  identity, or no head passes. The conversion writes the identity only after it removed
  each head and log of the root that could not open, so every new file is from this
  update, which served nothing.

A backup that does not open proves nothing, so that undo renames, and so does a rerun
that finds `.undone` files of the same identity. Each other undo renames too, since a
root with acked samples under a restored metadata store can look the same, and so does
every undo of 0.63.

### 9.1 What is owed

Owed: the files of `core/v0.62.0`, the newest stable release, which are those of
`core/v0.61.4` unchanged (`meta.json` at `Version3`, 26-byte pointers, `counter.domain`,
raw data files). Once 0.63 ships, its files are owed too: those of `core/v0.62.0` and
the root file `delete-intents` (`cesium/intent.go:27`), which the conversion carries
(§4.1). An undo to 0.63 renames the files of the new layout first (§9.0). An undo to
`core/v0.62.0` leaves them, and the next start of the new binary runs `--convert`
itself. No client of `core/v0.62.0` is owed. The old binary opens only numbered
`.domain` names (`cesium/internal/domain/file_controller.go:124-142`) and skips a
directory name that is not a key (`cesium/open.go:142-151`).

## 10 The three hazards of a clock per segment

1. **`TruncateToIndex` at open deletes data that a new clock does not cover**: The rule
   runs once, in the conversion (§9, step 3). After that, a clock and its channels
   become durable in one entry.
2. **The old index loses its delete protection** (`cesium/delete_log.go:164-174` reads
   channel records): `Delete` and `DeleteTimeRange` keep the stamps of a clock that a
   segment of another key names (§4.1), from segment records.
3. **A backfill lands under the wrong index** (one index is bound per channel at open,
   `cesium/open.go:283-290`): Cesium picks the clock of each group at open (§5.8), and
   each segment records its own clock key and type.

## 11 What this RFC does not cover

- The wire, `Series.Clock`, the type code list, the reader rules, and the reserved
  `"time"` key (RFC 0120). Channel names, records, and references (RFC 0119).
- Compression of sample bytes, clock correction, T-zero, replication of segments between
  Cores, and a build of struct storage (§5.9).
- The undo of a later update that changes a Cesium format. That update states it.

## 12 Implementation phases

Phases 1 to 4 build the test base: `SyncDir`, the fault file system with the faults of
§6, the crash harness with its durable-ack oracle (run first on today's Cesium), Pebble
on the same event counter, decoder fuzz tests, and an invariants build. Phase 5 moves
`cesium/internal/control` into the framer writer in one step (#8879, now
`core/pkg/distribution/framer/writer/controller`), on `channel.Key` with no type
parameter. `Gate` loses `PeekResource`, `Subject`, and `Authority`, and callers read the
resource through `Controller.ResourceAt`. On the old layout, Cesium then holds each
channel's claims and the join in `cesium/internal/claim`, with no authority. It builds
§4 on the old layout, except that `CreateChannel` stays, `OpenWriter` keeps the key set
of today, and a writer that opens inside a live claim joins it, as today, with no
authority in Cesium: the framer gates each session per channel. `Write` and `Commit`
take a predicate over the keys that the session lacks (nil skips nothing; one method
each), which Cesium calls under each channel's claim lock, with the lock order claim,
then the framer's gate, so a write never lands after a new holder's. A group whose index
the session lacks is skipped whole, as today (`cesium/writer_group.go:178-182`), so no
write lands at another session's stamps, and a narrowed `EndDomain` still reports that
the session is not authorized. Data that the session wrote before it lost the index
stays pending, as on `main` since #5906: it commits alone once another holder's commit
covers its last stamp, as a write against stored stamps (§5.8) with that path's checks,
or with the index once the session holds the index again, and it drops at `Close`
otherwise; and the framer names to `EndDomain` only the indexes whose groups it fully
controls, so a write or a commit never reaches a channel that another session controls.
From Phase 6, on the pointer log only, the framer opens one Cesium writer per live
clock, for the session that holds the clock, over that session's keys on it. A handoff
of the clock moves its keys to the new holder's writer through `DB.Handoff` (§4.2), as
one event, until RFC 0120 Phase 50 gives each command channel a clock of its own. The
old layout keeps each session's own Cesium writer and old Cesium's claim join until
Phase 8. The framer reads the layout from one storage config field, which goes when
Phase 8 makes the new layout the only one. The predicate stays for data channels that
the holder lacks until RFC 0120 Phase 50. One clock per writer and the refusal of an
overlapping writer (§5.8) arrive with Phase 6, on the pointer log. Phase 6 builds the
log, heads, `Sync` and the framer's call to it, recovery, the state owner, the handle
budget, version 1 segments, and replay from a run key, behind a Cesium open option that
keeps the old layout the default. Phase 6 also put a guard in the old layout that
refuses a root of the pointer log (`cesium/open.go:58-67`). The rename of §9.0 is in
`RestoreMeta` on `main` (`cesium/backup.go:69`, PR #10274), so each release with the
guard has it, and the guard refuses only the root that the undo of `core/v0.62.0` leaves
(§9.0). Three pieces of §9.0 must land before 0.63 ships, since no later release can
change the undo of 0.63: the rename by the name rule, the head of an unknown format, and
the check of the guard before the update starts (SY-7744, SY-7748). The removal in the
undo of an uncommitted update lands in Phase 8, before the new layout becomes the
default. The specs of Phases 6 and 8, and of RFC 0120 Phases 2 to 4 and 24 to 27, test
each invariant of §5.4 with crash cases and interleavings on the tools of Phases 2 and
3, which are on `main` (#7754, #7755): `crash.Run`
(`x/go/io/fs/testutil/crash/run.go:74`) under each of its profiles, and the fault file
system (`x/go/io/fs/testutil/fault/fs.go:31`). Its `SyncErrorAt` (`:55`) fails a chosen
sync, its `Crash` (`fault/crash.go:58`) takes the disk at a chosen point, and it gives a
failed sync to each open handle once (`fault/fs.go:44-48`). The injected executor of §7
sets the order of owner steps and syncs from the run key, so each interleaving case
replays. Phase 6 extends `crash.Run`, and adds no other test framework: a stream per
record with R3 per stream, a fault gate on R0 and R3 for Visible acks, which a failed
`Sync` takes back by design, a delete whose records never come back, a handoff event
that moves records between streams with R3 per clock as well as per stream, and a
`FullDisk` case at the commit limit, with EIO and read-only cases. W1-N2's order is its
own case: the loser's sync of a shared handle fails first, and the gainer's sync of it
then returns that error. RFC 0120 Phases 2 to 4 then build takeover at open, one number
per clock per session with continued stretches, and the commit-first handoff (§5.7,
§5.8) on the pointer log. Phase 7 builds the read fixes of the storage branch: with
checks off, a search step reads only the 8 bytes it needs, not the whole block; the
block cache splits its lock; and the cause of the `ReadSamples` gap is found and fixed.
Phase 8 merges only after a box run shows every read within 15% of `main` in time,
bytes, and allocations, at 1 and 8 readers. Phase 8 builds parts, versions 0 and 2,
tombstones, compaction, the conversion with a crash test at each of its steps, the
backup change, `synnax repair` with its two ways on (§6.0, §9.0), the Core's repair at
start, the end of the limit of 16 logs that Phase 6 set (SY-7730), and makes the new
layout the only one that opens. It moves the create checks into the channel service,
then removes `CreateChannel`, the channel list, and the channel file (§4.0, §5.0). RFC
0120 Phase 24 leases clock keys, Phase 25 opens each writer on groups (§4.2, §5.8),
Phase 26 moves often paused keys, Phase 27 ends a clock with its last user (§4.1), and
Phase 53 deletes the old code, except the old-layout reader of the conversion. Phases 5,
6, and 8 are the exceptions to one PR per phase. Phase 5 lands as the pieces of SY-6397.
Phases 6 and 8 each land as their reviewed pieces, one PR of about 2,000 hand-written
lines each, behind the open option until the last piece of Phase 8 switches the layout,
so each piece merges alone and leaves `main` green. Every other phase is one PR.

Dependencies on other RFCs: the phase table names only phases of this RFC, so the issues
of these phases take their blockers from this table too.

| Phase | Waits for                                                                                                                                                                                                                                                                                                                       |
| ----- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 5     | RFC 0120 Phase 1, which carries code moves that it needs                                                                                                                                                                                                                                                                        |
| 8     | RFC 0120 Phases 2 to 4, the shared storage fixes, and RFC 0120 Phases 8, 9, 14, and 19, since a backfill takes a higher number than later data (§5.7), and no reader may then compare numbers across stretches (RFC 0120 §4.4 Order). Also RFC 0120 Phases 24 and 25, whose reads the gate of Phase 8 measures (RFC 0120 §4.13) |

Other RFCs wait on this one: RFC 0120 Phases 2 to 4 and 18 on Phase 6; RFC 0120 Phases
26 to 54 on Phases 7 and 8 (RFC 0120 §5); RFC 0119 Phases 34 to 38, the measured reads
and rewires, on Phase 8, the one alignment counter per database. RFC 0113 Phase 7 waited
on Phase 6, whose commit persists.

Landed on `main`: Phase 1 (PR #7753), Phase 2 (PR #7754), Phase 3 (PR #7755), Phase 4
(the invariants build in PR #7914, `x/go/kv/pebblekv/crash_test.go`, and the fuzz specs
of `cesium/internal/log` and `cesium/internal/checkpoint`), Phase 5 as the pieces of
SY-6397 (last PR #9188), and Phase 6 as the pieces of SY-6398 (last PR #9421). Phase 7
has its first piece (PR #9423). A landed phase gets no new issue.

| Phase | Scope                                                      | Touches                                                                                                                                                                                                                                                                    | Depends on |
| ----- | ---------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add a directory sync to the file system interface          | `x/go/io/fs`                                                                                                                                                                                                                                                               | -          |
| 2     | Add a fault file system for storage tests                  | `x/go/io/fs/testutil/fault`                                                                                                                                                                                                                                                | 1          |
| 3     | Add a crash harness with a durable-ack oracle              | `cesium`, `x/go/io/fs/testutil/fault`                                                                                                                                                                                                                                      | 2          |
| 4     | Add Pebble crash tests, decoder fuzzing, and invariants    | `cesium`, `x/go/kv/pebblekv`, `x/go/io/fs/testutil/fault`                                                                                                                                                                                                                  | 3          |
| 5     | Move Cesium sessions to the framer and fix channel deletes | `cesium`, `cesium/internal/control`, `x/go/telem`, `core/pkg/distribution/framer`, `core/pkg/distribution/control`, `core/pkg/service/channel`, `gorp`, `core/cmd/purge`                                                                                                   | 1          |
| 6     | Commit Cesium writes through one pointer log               | `cesium/internal`, `cesium`, `core/pkg/distribution/framer`, `core/pkg/storage`, `x/go/io/fs/testutil/crash`                                                                                                                                                               | 3, 4, 5    |
| 7     | Fix the storage branch's read costs                        | `cesium/internal/segment`, `cesium`                                                                                                                                                                                                                                        | 6          |
| 8     | Convert Cesium to its new segment format                   | `cesium/internal`, `cesium`, `core/pkg/service/channel`, `core/pkg/storage`, `core/cmd/start`, `core/cmd/repair`, `core/pkg/distribution/framer`, `core/cmd/update`, `core/pkg/distribution/testutil`, `core/pkg/api`, `core/pkg/distribution/channel`, `core/pkg/service` | 6, 7       |

## 13 Resolved decisions

1. **Checksums in block trailers**: Rejected: groups of 1,008 raw 16 KiB blocks behind a
   table block, which rewrite a page that vouches for 15.75 MiB each time a block fills.
   The trade is real: those bytes stay contiguous, and a point read checks 16 KiB. Also
   rejected: all CRCs in the log (64 KiB per GiB in every checkpoint), a side file per
   segment (two syncs per dirty segment), and a header copy of the Create.
2. **64 KiB blocks, no preallocation**: Rejected: 16 KiB blocks (a scan pays 15 to 25%
   in calls), an allocate call (the first sync into unwritten space still commits
   metadata), and zero fill (each byte is written twice). The trade is real: a point
   read checks 64 KiB, and a segment sync pays for the size change.
3. **One frame per batch, and no log block written twice**: Rejected: frame headers with
   a synced offset field and a 2 MiB scan, which misses a longer area of bad bytes;
   frames and marks packed back to back, where one stale block loses every acked frame
   in it with no crash; and an ack only after a second sync, which removes fault 5d at
   two log syncs per commit. The trade is real: an isolated commit uses 4 KiB of log.
4. **A head with a header sector, and parts cut by time**: Rejected: files named by a
   rename, parts merged in four tiers, and hold files for backups. A rename commit rests
   on `SyncDir`, which is nil on Windows, and a hold stops every unlink below it. The
   trade is real: 29 part files in 10 years, not about 1,600. Also rejected: one full
   checkpoint per switch, which reaches gigabytes.
5. **One alignment number per stretch**: Rejected: one per clock segment, shared by its
   stretches. It uses 1% of the space in 10 years, but two stretches then touch by
   alignment, and the codec merges them across the gap.
6. **The clock key on the segment, one clock per group**: Rejected: the clock key on the
   pointer. It gives fewer files for control handoffs, but a segment then has no single
   clock to seal on, to encode as progressions, or to share as a struct.
7. **A bad data block fails its read**: Rejected: stop the engine. One bad block in old
   data must not stop a Core that runs live hardware.
8. **Old files stay version 0, old metadata stays in place**: Rejected: a rewrite or a
   checksum pass in the conversion (hours with the Core down), background rewrites of
   old files while an undo can restore them (it would find pointers to files that are
   gone), and a delete of old metadata after the commit point (a second step to make
   crash safe).
9. **`Delete` of whole keys, no merge of sealed segments**: Rejected: a registry in
   Cesium (two writes per create), dropping stamps when their last data pointer dies (an
   index over all history), and a merge by size class (segments of two clocks cannot
   merge). The trade is real: about 3 million files in 10 years (§5.7).
10. **No Cesium file in the backup of a later update**: Rejected: a backup of the newest
    head and its logs, with calls that pin the parts it names. Its undo would lose the
    telemetry that RFC 0102 keeps.
11. **`Delete` and `Keys`, with the policy in the Core**: Rejected: `Intend`, `Drop`,
    and `Sweep` in Cesium, which split one delete policy across Cesium and the Core. The
    Core already holds the records, the producers, and the notes in one transaction.
12. **Cesium picks each clock at open**: Continuation (§5.8) keeps one clock for a task
    restart, a changed config, and a script loop. Rejected: a clock key that the caller
    names, which every task config must then store, and a `Line` flag in the channel
    file, which Phase 8 removes.
13. **The old holder commits first at a handoff**: Rejected: a `Pending` that waits for
    the new clock's stamps, with `adopt` across handoffs, which parks samples across a
    move and drops them at `Close`.
14. **Continued stretches in memory only**: Rejected: a durable clean flag, a new record
    for one number per clock per restart.
15. **The Core ends a clock**: Rejected: a `Delete` that ends each clock with no user on
    its own. Before RFC 0120 Phase 50 a clock can be an index channel with a record,
    which Cesium cannot see.
16. **No segment file on the frame path in steady state**: A spare for each held segment
    past three quarters of a limit costs one empty file, and an open takes over the
    unheld segment of a key that another writer holds, so a handoff opens no file. A
    pause move makes its files in the `Write` that moves, as every new segment does, at
    most once for each P pauses of a key. A stall check of 24 moves (plain build, load 9
    to 12 on 12 cores) measured the `Write` that moves at a median of 45.7 µs and a
    maximum of 154 µs, against 18.4 µs and 104 µs for a session's first `Write`: 27 µs
    more at the median for each move, 2.5 times at the median and 1.5 times at the
    maximum (1.47 times at the median on a build with invariants). Every overlapping
    `Handoff` and `SyncClock` finished, and their longest took 372 µs, under the 649 µs
    maximum of the same calls while no move ran. Keys that pause together move together,
    and a move reuses a clock that one of their segments names. Rejected: a clock per
    moved key, which stores the stamps of 20 keys that pause together 20 times.
    Rejected: a background step that makes the files at three quarters of P. It costs a
    second path and a pause file (with a claim held for a move that may never come, and
    its removal at close) to save tens of microseconds once per move.

17. **The Core starts past a clock with a record and an uncommitted conversion**: Each
    takes the most robust option, which keeps the Core operational. A clock with a
    record raises an error status, and no write reaches it (principle 5). An uncommitted
    conversion runs `--convert` with no step by hand beyond RFC 0102's
    `synnax update retry`. The identity refusal (§9.0) stays the one refusal, since its
    two ways on keep different data. Rejected: a refused start for each, which stops the
    Core for a fault that loses no data once the framer refuses that channel.

## 14 Open questions

Each is a parameter with a default, checked against the measured floors: the width of
the sync pool (32); the log file size and the switch trigger (64 MiB, three quarters);
the handle budget of readers and background passes (1,024); the pointers before an open
segment seals (4,096); the part threshold (8 MiB) and the part cache budget (64 MiB);
the Reserve blocks (max(16, keys + 1) at a writer open, at most 1,024, then 1,024); the
dead share that starts a compaction (20%, as today); the rate limits; the pauses before
a move (64, with its files made at three quarters) and the bound on the gap of a
continued stretch (1.5 steps), both RFC 0120 §8's.
