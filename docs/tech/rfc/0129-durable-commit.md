# 129 Cesium - Durable before readable

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**:
  [RFC 0113 - Driver behavior across Core outages](0113-driver-core-outages.md),
  [PR #7739 - SY-5739: Write the RFC for the Cesium redesign](https://github.com/synnaxlabs/synnax/pull/7739),
  [PR #10517 - SY-7436: Send a written frame to streamers before its sync](https://github.com/synnaxlabs/synnax/pull/10517)

## 0 Summary

A write goes to Cesium and to the relay at once, so streamers, Arc, and control see it
with no delay. Reads do not see it yet. A background round makes the write durable, then
readable, in that order, so a read never returns data that a power loss can remove.
`Commit` waits until every earlier write is durable and readable. `Writer.Sync`,
`EnableAutoCommit`, and `auto_index_persist_interval` go. The wire keeps the two fields
as deprecated, and the Core ignores them.

## 1 Motivation

On `main`, a commit is readable at once and durable only after a sync. The Core syncs an
auto-commit writer once per `auto_index_persist_interval`, 1 s by default
(`core/pkg/distribution/framer/writer/session.go:306-320`). A kill or a power loss loses
up to 1 s of data that a reader may already have seen and that the writer got no error
for (SY-7436, found by the SY-7339 outage tests). The sync also ran before the relay, so
it delayed streamers once per interval. PR #10517 moves the relay first.

Databases order these steps the other way. A PostgreSQL commit with `synchronous_commit`
on returns after its WAL flush, and many commits share one flush
(`runtime-config-wal.html`, `commit_delay`). An SQLite WAL commit with `synchronous`
FULL syncs the WAL before it returns (`wal.html`). Cesium follows them: no reader sees
what is not durable.

## 2 Vocabulary

- **Streamed**: The relay sent the sample to streamers.
- **Durable**: The sample is still there after a kill or a power loss.
- **Readable**: An iterator or a read returns the sample.
- **Round**: One background pass over the pending writes of the DB: sync each dirty
  segment, append the entries to the log and sync it, then make the entries readable.

## 3 Principles

1. **The live path never waits for a sync**: `Write` returns, and the relay sends, with
   no I/O wait.
2. **Durable before readable**: A read never returns a sample that a power loss can
   remove (§4.3 gives the one exception, the old layout).
3. **One place makes data durable**: Cesium runs the rounds. The Core and the clients
   only wait for them.
4. **No timer**: A round starts when the last one ends and a write is pending, as the
   log owner batches today (`cesium/internal/log/owner.go:428-437`).
5. **The simple call is the short form** (principle 9): `write` is enough to stream and
   store. `commit` is for a caller that reads its own data back or acts on durability,
   such as the Driver's spool drainer (RFC 0113 §3.3). That drainer plans auto commit
   off and an overlap error at commit. It gets the error at `write` now, and its commit
   still waits for durability.

## 4 Design

### 4.0 The Cesium writer

| Call               | On `main`                        | New                                                     |
| ------------------ | -------------------------------- | ------------------------------------------------------- |
| `Write`            | Appends. Readable after a commit | Appends, checks claims, and queues. Not yet readable    |
| `Commit`           | Readable, not durable            | Waits until every earlier write is durable and readable |
| `Sync`             | Durable                          | Removed                                                 |
| `EnableAutoCommit` | Option                           | Removed                                                 |
| `EndDomain`        | Commits and ends the domain      | Queues and ends the stretch                             |
| `Close`            | Syncs and releases               | Queues the rest and releases                            |

`Write` checks the time range of its samples against stored data, the claims of other
writers, and the writes that are queued but not yet readable. It then reserves the
range, so two writers cannot both take a range before a round. A refusal returns at
`Write`, as a refused commit does today. Each write takes the next sequence number of
the DB. Under the writer's short lock (RFC 0121 §4.2), `Write` moves its records to the
writer's pending list and wakes the round. It never syncs, and never waits: a segment at
the size cap seals in the round. The round cuts a pending list into entries of at most
the entry limit (`cesium/writer_log.go:28-30, 562-565`), at clock write bounds, so a
stalled round grows the list, never an entry past what a log frame holds.

**The round**: One round loop per DB runs on its own goroutine, as `Log.Run` does, and
sends only its steps to the sync executor (`cesium/options.go:163-168`), so no executor
job waits on another. A round takes, under each writer's short lock, the pending list of
every writer, the open segments it names, and the seals that are ready. Only the round
reads or resets them, so a `Write` that runs during the round adds to a new list. It
syncs the segments through the pool, then queues the entries to the log owner, which
writes them in frames of at most 16 MiB with one sync each, and one more at a switch
(`cesium/internal/log/owner.go:453-513`). When the log acks an entry, the state owner
applies it (`cesium/engine.go:251`) and publishes the new pointer sets. A clock write
and its channels become readable together, since they share one entry.

**Commit**: `Commit` waits until the writer's last write is readable. It is the only
writer call that waits. `EndDomain` and `Close` queue their records and return, and the
round still makes them durable.

**Wait by sequence**: `Write`, `EndDomain`, and `Close` each return the DB sequence of
the records they queued, and take an owner key. A writer gets a default owner at open,
and a call may name another, such as a Core session on a shared writer.
`DB.Wait(seq, owner)` returns when no record at or below `seq` is still pending or in a
round, and needs no writer handle. The mark is the lowest sequence not yet done, not the
highest that a round covered, so a record that took its sequence but is not yet in a
list holds the mark back. A round that takes back records keeps their owner. The wait
returns that owner's take-back error once, and other owners' waits go on. Since the key
is the owner, not the writer, the error reaches the right caller after a handoff or a
close. After a failed log sync, every wait returns the error. `Commit` takes an owner
too, the writer's default if none, and is `DB.Wait` on the last sequence that owner
queued through the writer.

**Failure**: A failed segment sync takes back the writes of that clock write (RFC 0121
§5.4 step 4). A failed log sync fails the log for every writer until a restart
(`owner.go:566-568, 601-612`), and takes back every write that no durable record covers,
the writes that landed during the round included. Readers never saw them, but streamers
did, so a frame that a streamer got can vanish from storage. Cesium reports each range
to history and raises one status through the error handler. Until a restart, every
`Write` and `Commit` returns the error, since no write can become durable. The Core
session still relays each frame and keeps the session open, and raises the status once,
so streams, Arc, and control go on (the product rule that a storage fault does not stop
writes). History gets a hole from the failure to the restart. Today, commits stay
readable in memory after the log fails and vanish at the restart, so the hole is the
same and readers no longer see data that will vanish.

**Loss at a kill**: A writer that never commits loses the round in progress and every
write since that round started. No reader saw them. On Linux that is 5.5 to 14 ms P50
and up to 131 ms P100 (§5.1), against up to 1 s of readable data today.

**Handoff**: A same-clock handoff (`cesium/writer_handoff.go`) moves the loser's pending
list to the gainer ahead of its own writes (RFC 0121 §4.2), with no wait. A write is
queued once it returns, so the loser holds no uncommitted samples, and the
dropped-sample refusal of the Core
(`core/pkg/distribution/framer/writer/clock.go:33-35, 140-144`) goes.

### 4.1 The Core session

`session.write` calls Cesium `Write`, then the relay, and no longer calls `Commit` per
write on a shared clock (`session.go:214-220`). Phase 6 drops that call with the Cesium
change, so no build of `main` makes a live write wait for a round. Each Cesium call
passes the session as owner. `CommandCommit` and `CommandEndDomain` read the member's
state and last sequence under the clock entry's lock (`clock.go:324-348`), and the
second takes the sequence that `EndDomain` returns there. They call `DB.Wait` after the
lock is released, and answer with its error. A transfer that hands off or closes the
shared writer during the wait does not fail the command. That holds the session's next
request, which the caller asked for. Session close, after `unlock` (`session.go:128`),
closes its own writers (`closeOwn`), then calls `DB.Wait` on the highest sequence of its
writes and closes, in place of the sync in `leave` (`clock.go:178`). That covers a
shared clock writer that `followAll` handed to another session or closed under the lock
(`clock.go:94-98, 115-117`). So a closed session's writes are durable and readable when
the close returns, or the close returns the error. Every wait runs after the session
releases the clock entry's lock (`clock.go:324-331, 403-430`). Under the lock, the clock
calls only `Write`, `EndDomain`, `Handoff`, and `Close`, which never wait, so a transfer
of control on that clock never waits for a round. `maybeSync`, `persistInterval`, and
`AutoIndexPersistInterval` go. The `Sync` field of `writer.Config` (ack every write)
stays: it is not about durability.

### 4.2 Wire and clients

`WriterConfig.enable_auto_commit` and `auto_index_persist_interval` stay in the proto,
marked deprecated. The Core accepts and ignores both, so old clients keep working. The
TypeScript, Python, and C++ clients mark the options deprecated and send nothing.
`commit` stays. Its doc says it returns when the data is durable and readable.
`AlwaysIndexPersistOnAutoCommit` and `ALWAYS_INDEX_PERSIST_ON_AUTO_COMMIT` go with the
next client minor.

**Read your writes**: A client must `commit` (or close) before it reads its own data.
TypeScript `client.write` and the Python `write` helper already close before they return
(`client/ts/src/framer/client.ts:168-177`, `client/py/synnax/framer/client.py:259-274`),
and a client's close waits for the session close of §4.1. A writer that never commits
sees its data readable after the next round.

### 4.3 Old layout

The old layout has no log, and its `Sync` syncs no file (`cesium/writer.go:73-74`). Its
round writes the index pointers of the pending writes to the index file, then adds them
to the in-memory index that reads use, at about 15 µs (§5.1). So a readable sample
survives a kill now, and a power loss once
[SY-6579](https://linear.app/synnax/issue/SY-6579/open-only-the-new-cesium-layout) makes
the pointer log the only layout. A round that synced the data and index files would cost
3.5-3.7 ms on Linux and 9.3-9.7 ms on macOS per writer (§5.3), with no shared log, on a
layout that is being removed. The Core opens the old layout by default
(`core/pkg/storage/layer.go:186`).

### 4.4 One full flush per round on macOS

On macOS, Go's `File.Sync` is `F_FULLFSYNC` (`internal/poll/fd_fsync_darwin.go`), which
also flushes the drive cache. A round that syncs n segments pays n full flushes, so a
round at 100 writers takes about 1 s (§5.1). On macOS a round syncs each segment with
plain `fsync`, which moves its bytes to the drive. The log owner makes one `F_FULLFSYNC`
barrier before it writes each frame, then syncs the frame with `F_FULLFSYNC`: two full
flushes per log frame, at any count of writers. Other systems keep `File.Sync`.

This rests on one claim: that `F_FULLFSYNC` on one file flushes the bytes that `fsync`
moved to the drive for other files. Apple's page says it asks the drive to "flush all
buffered data", but does not name other files. Phase 3 proves it before any round relies
on it: a fault file system spec checks the order (no log record is durable before the
barrier returns), and a power-cut test on a Mac with an internal drive and APFS checks
the drive. If the power-cut test fails, macOS keeps one `F_FULLFSYNC` per segment and
the cost of §5.1.

### 4.5 Readers that join the stream to history

A reader that opens a stream and then reads history can miss a sample that was streamed
before its stream opened and is not readable yet.

- **The TypeScript cache**: Plain fills trust a read only up to `now - COMMIT_MARGIN`, 1
  s (`client/ts/src/framer/cache/reader/reader.ts:39-43, 258`). The catch-up read that
  joins a block to the stream trusts all it returns, up to its newest sample
  (`reader.ts:162-181, 342-347`), so a sample in the round in progress falls in a silent
  gap for the index channel (`join.ts:549-569`). The catch-up trusts its read only up to
  `now - COMMIT_MARGIN` too, and the stream fills the rest. `Latest` after a drop and
  the log's newer pages read the same way (`latest.ts:204-212`,
  `pluto/src/log/aether/telem/sources.ts:295-301`) and get the same bound. A round must
  stay well under 1 s at P100 (§5.2), so macOS needs §4.4.
- **Sift ingest**: It catches up from storage to the end, then reads `[sent, gap)` when
  the stream skips (`core/pkg/service/sift/ingest/ingest.go:364-385, 914-955`). That
  read can end short by one round, so it reads again until it reaches `gap`, as the
  cache's margin does.
- **Restart reads**: Kafka and MQTT read the last stored stamp at a restart
  (`core/pkg/service/driver/stored.go:24-49`). A restart closes the old writer first,
  and session close commits (§4.1), so the read sees every write.

## 5 Measurements

Benches: `cesium/sync_bench_test.go` and `cesium/sync_tail_bench_test.go` (NEW), and
`BenchmarkRelayDelay` (#10517). 100 samples of an index and a float32 channel per write,
OS file system. §5.0 ran on an M3 Max and one `ubuntu-build-bot`. §5.1 to §5.3 ran five
times each on the CI build bots, which run one job at a time: `macos-build-bot` (M2 Max,
APFS) and `ubuntu-build-bot` (AMD EPYC, 8 cores, ext4 on a network disk). A cell gives
the range over the five runs.

### 5.0 Write cost

`BenchmarkVisibleWrite` times `main`'s write and commit, which today makes data
readable, with a commit per write or per 10 writes:

| Layout      | OS    | Commit each  | Commit per 10 | Disk per write, 1 / 10  |
| ----------- | ----- | ------------ | ------------- | ----------------------- |
| Old         | Linux | 5.0-5.1 µs   | 4.6 µs        | 1,200 B / 1,200 B       |
| Old         | macOS | 6.8-8.3 µs   | 5.9-7.4 µs    | 1,200 B / 1,200 B       |
| Pointer log | Linux | 12.0-12.4 µs | 6.5 µs        | 1,870-1,893 B / 1,563 B |
| Pointer log | macOS | 10.8-11.9 µs | 6.9-7.0 µs    | 1,861-1,880 B / 1,640 B |

The new `Write` checks and reserves its range each time, as a commit per write does
today. It publishes no pointer set: a round publishes the writes it covers at once, so a
writer at a high rate pays one publish per round, not per write. Each clock write still
adds a Commit record to the log, 230 to 330 B at 100 samples, as today's auto commit
does. The old index does not grow: a write that continues a domain extends its pointer.

### 5.1 Round time

The time from `Write` to readable is one round. `BenchmarkConcurrentSync` times `main`'s
commit and sync, which is one round per writer today, with the log sync shared. Each
writer commits in a closed loop, 2,000 commits per run. P50 / P99 / P100:

| Layout      | Writers | Linux                           | macOS                            |
| ----------- | ------- | ------------------------------- | -------------------------------- |
| Pointer log | 1       | 5.5 / 7.6 / 9.0-12.5 ms         | 15.7 / 16.8-17.7 / 21.7-22.6 ms  |
| Pointer log | 10      | 6.9-7.1 / 12.8-13.5 / 15-17 ms  | 40-42 / 72-76 / 88-110 ms        |
| Pointer log | 100     | 12.5-13.9 / 83-101 / 103-131 ms | 336-366 / 755-910 / 892-1,084 ms |
| Old         | 1       | 15 / 25 / 42-85 µs              | 8-13 / 12-29 / 42-146 µs         |
| Old         | 10      | 18 µs / 0.1-0.2 / 2.0-2.5 ms    | 72-83 µs / 0.6-1.4 / 3.3-7.0 ms  |
| Old         | 100     | 18 µs / 0.1-2.8 / 6.5-6.9 ms    | 36-42 µs / 0.9-94 / 14-147 ms    |

The old layout syncs no file (§4.3), so its rows are not durable and do not compare with
the pointer log rows. The pointer log commits 183-186, 1,330-1,410, and 3,300-3,600
times per second on Linux at 1, 10, and 100 writers, and 65, 166-173, and 193-200 on
macOS.

**The macOS tail**: Go's `File.Sync` on macOS is `F_FULLFSYNC`, and the drive runs those
flushes one at a time. `BenchmarkParallelFsync` writes 4 KiB to each of n files and
syncs them all at once:

| Files | Full flush, macOS (P50 / P100) | Plain `fsync`, macOS    | `File.Sync`, Linux |
| ----- | ------------------------------ | ----------------------- | ------------------ |
| 1     | 4.0 / 5-10 ms                  | 0.03-0.06 / 0.04-0.2 ms | 2.8 / 3-3.6 ms     |
| 10    | 21-24 / 29-37 ms               | 0.24 / 1.4-6.5 ms       | 5.3-7.3 / 9-24 ms  |
| 100   | 214-233 / 253-306 ms           | 3.1-6.9 / 9-31 ms       | 34-62 / 41-78 ms   |

A round syncs up to 32 segments at once (`cesium/engine.go:37-38`). At 100 writers
`BenchmarkSyncTail` saw 33 syncs in flight, and the log sync queued behind the segment
flushes: its P50 rose from 4 ms at 1 writer to 41-50 ms, and its P100 to 168-234 ms. A
segment sync rose from 8 ms to 27-37 ms P50 and 230-301 ms P100. The drive then gives
about 197 durable commits per second, about 5 ms of drive time each, so each of 100
writers waits about 0.5 s, and the queue order stretches the P100 to about 1 s. §4.4
replaces the segment flushes with plain `fsync`, which the table puts at 3-7 ms P50 and
9-31 ms P100 for 100 files. That is a lower bound: the round adds the barrier, which
flushes the data of every segment from the drive cache, and the log frame's full flush.
No bench here measures that barrier at 100 segments. Phase 3 measures the round, and
§5.2 holds until it does.

On Linux at 100 writers, the 32-wide pool on the network disk sets the P100 of 103-131
ms. Each Linux run also had one log sync of 489 ms that no commit waited on.

### 5.2 What a reader waits for

A read lags the stream by one round: on the pointer log on Linux, 5.5 to 14 ms P50 and
up to 131 ms P100. Today it lags the stream by nothing, and durability lags by up to 1
s. The TypeScript cache's 1 s margin (§4.5) covers Linux. On macOS the P100 at 100
writers is 0.9 to 1.1 s, past the margin, so macOS needs §4.4 before rounds make data
readable, and Phase 3 must show that a §4.4 round at 100 writers stays well under 1 s at
P100.

### 5.3 Relay delay and old layout sync

- **Relay**: `BenchmarkRelayDelay`, writes 25 ms apart, a sync on every write, before
  and after #10517, P50 / P99 / P100: on macOS 8.8-11.8 / 12.9-13.7 / 17-21 ms to
  0.17-0.18 / 0.37-0.47 / 8.5-9.5 ms, and on Linux 5.5 / 5.7-30 / 5.8-124 ms to 0.06 /
  0.14-0.15 / 1.0-2.3 ms. With rounds off the session, a closed loop drops to the write
  cost too.
- **Old layout sync**: `BenchmarkFsync` (write and sync a data file and an index file):
  3.5-3.7 ms on Linux and 9.3-9.7 ms on macOS.

## 6 What is lost

- **A hidden batch**: With auto commit off, a batch stays unreadable until its commit,
  all or nothing. Now a round can make part of a batch readable before the commit. No
  production caller in the repo relies on this: every client, Core service, the Driver,
  Pluto, and Arc keep auto commit on. Tests (`session_test.go:119-129`,
  `refused_index_check_test.go:80-81`, the `commit_result` specs of the three clients)
  and the write guide (`site/docs/src/docs/reference/client/write-data.mdx:262-310`) use
  it. The JSON API maps a missing `enable_auto_commit` to off
  (`core/pkg/api/framer/framer.go:1052`), so a raw HTTP client gets a hidden batch
  today. Nothing replaces it.
- **Read at once after a write**: A read right after a write without `commit` can miss
  the last round. The integration tests that read right after a task writes
  (`integration/tests/driver/task.py:766-781`,
  `integration/tests/console/channel/calc_channel_stress.py:163`) must wait for their
  counts. Phase 8 checks them.

## 7 Upgrade

- **Stored data**: No format changes. Both layouts write the same records.
- **Old clients**: The Core ignores both fields. A client that sends auto commit off
  gets its writes readable round by round. A client that calls `commit` gets readable
  data as before, and the call now also waits for durability.
- **Kafka**: It moves offsets after `Write`, with the interval set to always
  (`core/pkg/service/kafka/read_task.go:449-451`). It moves them after `Commit`, in the
  same phase that stops the session sync, so no build of `main` moves an offset past
  data that is not durable.

## 8 Implementation phases

| Phase | Scope                                                | Touches                                                                                            | Depends on |
| ----- | ---------------------------------------------------- | -------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Send a written frame to streamers before its sync    | `core/pkg/distribution/framer/writer`                                                              | -          |
| 2     | Bound the catch-up read of the TypeScript cache      | `client/ts/src/framer/cache`, `pluto/src/log`                                                      | -          |
| 3     | Sync a Cesium round with one full flush on macOS     | `cesium/internal/segment`, `cesium/internal/log`, `x/go/io/fs`                                     | -          |
| 4     | Make Cesium sync safe beside writes                  | `cesium`                                                                                           | -          |
| 5     | Check and reserve a write's range at Cesium write    | `cesium`, `cesium/internal/state`, `cesium/internal/domain`                                        | 4          |
| 6     | Make Cesium writes readable only after a round       | `cesium`, `cesium/internal/state`, `cesium/internal/domain`, `core/pkg/distribution/framer/writer` | 3, 5       |
| 7     | Stop the Core session waiting on a sync              | `core/pkg/distribution/framer/writer`, `core/pkg/service/sift`, `core/pkg/service/kafka`           | 2, 6       |
| 8     | Test that a commit survives a killed Core            | `core/pkg/distribution/framer/writer`                                                              | 7          |
| 9     | Ignore the writer persist interval and auto commit   | `core/pkg/distribution/framer`, `core/pkg/api`, `core/pkg/service`                                 | 7          |
| 10    | Deprecate the writer persist and auto commit options | `client/ts`, `client/py`, `client/cpp`, `client/clib`, `site/docs`                                 | 9          |
