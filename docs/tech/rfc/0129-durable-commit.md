# 129 Cesium - Visible writes and durable commits

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**:
  [RFC 0113 - Driver behavior across Core outages](0113-driver-core-outages.md),
  [PR #7739 - SY-5739: Write the RFC for the Cesium redesign](https://github.com/synnaxlabs/synnax/pull/7739),
  [PR #10517 - SY-7436: Send a written frame to streamers before its sync](https://github.com/synnaxlabs/synnax/pull/10517)

## 0 Summary

A write makes its samples visible. A commit makes them durable and returns only when
they are. Cesium makes every write durable in the background, with no timer, so the live
path never waits for a sync. `Writer.Sync`, `EnableAutoCommit`, and
`auto_index_persist_interval` go away. The wire keeps the two fields as deprecated, and
the Core ignores them. A batch can no longer stay hidden until its commit.

## 1 Motivation

On `main`, a commit is visible at once and durable only after a sync. The Core syncs an
auto-commit writer once per `auto_index_persist_interval`, 1 s by default
(`core/pkg/distribution/framer/writer/session.go:306-320`). A kill or a power loss loses
up to 1 s of data that the writer got no error for (SY-7436, found by the SY-7339 outage
tests). The sync also ran before the relay, so a pointer log sync of about 16 ms on
macOS delayed streamers, Arc, and control once per interval. PR #10517 moves the relay
first. A frame that comes in during the sync still waits for it.

Cesium's own `Commit` never syncs (`cesium/writer_open.go:75-77`). The gate is in the
Core, and only `Writer.Sync` makes data durable (`cesium/writer.go:73-84`).

## 2 Vocabulary

- **Visible**: A read or a streamer can see the sample.
- **Durable**: The sample is still there after a kill or a power loss.
- **Round**: One background pass that makes the pending writes of a writer durable: sync
  each dirty segment, then append the entries to the log and wait for its sync.

## 3 Principles

1. **The live path never waits for a sync**: `Write` returns, and the relay sends, with
   no I/O wait (RFC 0121 §3 principle 5).
2. **One place makes data durable**: Cesium runs the rounds. The Core and the clients
   only wait for them.
3. **No timer**: A round starts when the last one ends and a write is pending, as the
   log owner batches today (`cesium/internal/log/owner.go:428-437`).
4. **The simple call is the short form** (principle 9): `write` is enough for most
   users. `commit` is the call for a caller that acts on durability, such as the
   Driver's spool drainer (RFC 0113 §3.3).

## 4 Design

### 4.0 The Cesium writer

| Call               | On `main`                          | New                                        |
| ------------------ | ---------------------------------- | ------------------------------------------ |
| `Write`            | Appends; visible only after commit | Appends and makes visible (today's commit) |
| `Commit`           | Visible, not durable               | Waits until every earlier write is durable |
| `Sync`             | Durable                            | Removed                                    |
| `EnableAutoCommit` | Option                             | Removed: every write is visible            |
| `EndDomain`        | Commits and ends the domain        | Same, visible                              |
| `Close`            | Syncs and releases                 | Same                                       |

After each `Write`, the writer moves its entry to its pending list and wakes its round
(RFC 0121 §4.2 and §5.4, the pending list). The round runs on the sync executor
(`cesium/options.go:162-166`), not on the caller, so it is safe beside `Write`. `Commit`
takes the end of the pending list and waits for the round that covers it. The log
already batches the entries of all writers into one frame and one sync
(`cesium/internal/log/owner.go:453-480`).

A failed round takes back the samples it covered (RFC 0121 §5.4 step 4), reports their
range to history, and raises one status through the error handler. The next `Write` or
`Commit` of that writer returns the error. A writer that never commits loses at most the
round in progress at a kill.

### 4.1 The Core session

`session.write` calls Cesium `Write`, then the relay. `CommandCommit` calls Cesium
`Commit` and answers after it. It holds that session's next request, which the caller
asked for. `maybeSync`, `persistInterval`, and `AutoIndexPersistInterval` go. The `Sync`
field of `writer.Config` (ack every write) stays: it is not about durability.

### 4.2 Wire and clients

`WriterConfig.enable_auto_commit` and `auto_index_persist_interval` stay in the proto,
marked deprecated. The Core accepts and ignores both, so old clients keep working. The
TypeScript, Python, and C++ clients mark the options deprecated and send nothing.
`commit` stays and now means durable. `AlwaysIndexPersistOnAutoCommit` and
`ALWAYS_INDEX_PERSIST_ON_AUTO_COMMIT` go with the next client minor.

### 4.3 Old layout

The old layout has no log. Its `Sync` writes the index and syncs no file
(`cesium/writer.go:73-74`), so it survives a kill but not a power loss. Its rounds do
the same: a round writes the index of each pending write, at about 9 µs, and syncs no
file. So on the old layout a commit survives a kill now, and a power loss once SY-6579
makes the pointer log the only layout. No work goes into syncing a layout that is being
removed. §9 holds the other choice.

### 4.4 One full flush per round on macOS

On macOS, Go's `File.Sync` is `F_FULLFSYNC` (`internal/poll/fd_fsync_darwin.go`), which
also flushes the drive cache. A round that syncs n segments pays n full flushes, so a
durable commit at 100 writers takes about 1 s (§5.1). On macOS a round syncs each
segment with plain `fsync`, which moves its bytes to the drive, then makes one
`F_FULLFSYNC` barrier, then writes the log and syncs it with `F_FULLFSYNC`. That is two
full flushes per round, at any count of writers. Other systems keep `File.Sync`.

The design rests on one claim: that `F_FULLFSYNC` on one file flushes the bytes that
`fsync` moved to the drive for other files. Apple's page says it asks the drive to
"flush all buffered data", but does not name other files. Phase 3 proves it before any
round relies on it: a fault file system spec checks the order (no log record is durable
before the barrier returns), and a power-cut test on a Mac with an internal drive and
APFS checks the drive. If the power-cut test fails, macOS keeps one `F_FULLFSYNC` per
segment and the cost of §5.1.

## 5 Measurements

Benches: `cesium/sync_bench_test.go` (NEW) and `BenchmarkRelayDelay` (#10517). 100
samples of an index and a float32 channel per write, OS file system. macOS: M3 Max,
APFS. Linux: Docker VM on the same Mac, ext4 volume; it shows the shape, not a dedicated
disk.

### 5.0 Visible on every write

`BenchmarkVisibleWrite`, time per write, with a commit per write (today's auto commit)
or per 10 writes (a batch writer):

| Layout      | OS    | Per write    | Per 10 writes | Disk per write, 1 / 10  |
| ----------- | ----- | ------------ | ------------- | ----------------------- |
| Old         | macOS | 6.8-8.3 µs   | 5.9-7.4 µs    | 1,200 B / 1,200 B       |
| Old         | Linux | 4.5-5.8 µs   | 2.2-2.4 µs    | 1,200 B / 1,200 B       |
| Pointer log | macOS | 10.8-11.9 µs | 6.9-7.0 µs    | 1,861-1,880 B / 1,640 B |
| Pointer log | Linux | 7.4-7.6 µs   | 4.2-4.6 µs    | 1,583-1,613 B / 1,420 B |

- **Auto-commit writers do not change**: Every client and Core service already commits
  each write.
- **A batch writer pays one commit per write**: 2 to 3.5 µs more per write, which holds
  the claim and overlap checks and one state request.
- **The old index does not grow**: A commit that continues a domain extends its pointer.
- **The pointer log grows about 200 B per commit**: One Commit record per clock write,
  about 14% more bytes at 100 samples. Small writes at a high rate fill the log sooner
  and switch it more often.

### 5.1 Durable commit, concurrent writers

`BenchmarkConcurrentSync`, pointer log, each writer on its own channels, write then
commit then sync, today's `Sync`:

| Writers | Linux p50 / p99 | Linux commits/s | macOS p50 / p99  | macOS commits/s |
| ------- | --------------- | --------------- | ---------------- | --------------- |
| 1       | 0.9 / 5.5 ms    | 774             | 16 / 61 ms       | 52              |
| 10      | 3.7 / 12 ms     | 2,360           | 100 / 193 ms     | 95              |
| 100     | 21 / 50 ms      | 4,359           | 1,054 / 3,534 ms | 86              |

The log already shares one sync. On Linux the total scales with writers. On macOS it
does not: Go's `File.Sync` uses `F_FULLFSYNC` (`internal/poll/fd_fsync_darwin.go`),
which flushes the drive cache, so each segment sync costs a full flush. A durable commit
there waits behind every other writer's segment syncs.

### 5.2 Relay delay

`BenchmarkRelayDelay`, sync on every write, writes 25 ms apart: p50 8.7 ms to 0.1 ms on
macOS, 3.0 ms to 0.24 ms on Linux, with #10517. With rounds off the session, the closed
loop drops to the write cost too.

### 5.3 Old layout fsync

`BenchmarkFsync` (a data file and an index file, write and sync both): 9.3-9.7 ms on
macOS, 0.74-0.88 ms on Linux. Today's old layout `Sync` costs 9 µs.

## 6 What is lost

A writer with auto commit off can hide a batch until its commit. No production caller in
the repo uses this: every client, Core service, the Driver, Pluto, and Arc keep auto
commit on. The callers are tests (Core framer specs such as `session_test.go:119-129`
and `refused_index_check_test.go:80-81`, the `commit_result` specs of the three clients)
and the write guide (`site/docs/src/docs/reference/client/write-data.mdx:262-310`). One
edge: the JSON API maps a missing `enable_auto_commit` to off
(`core/pkg/api/framer/framer.go:1052`), so a raw HTTP client gets a hidden batch today.
Nothing replaces it. The guide drops the batch section, and those specs check
durability, not hiding.

## 7 Upgrade

- **Stored data**: No format changes. Both layouts write the same records.
- **Old clients**: The Core ignores both fields. A client that sends auto commit off
  sees each write as soon as it lands. A client that calls `commit` gets visible data as
  before, and the call now also waits for durability.
- **Kafka**: It sets the interval to always (`core/pkg/service/kafka/read_task.go:451`)
  and moves offsets after `Write`. It moves them after `Commit` instead.

## 8 Implementation phases

| Phase | Scope                                                | Touches                                                            | Depends on |
| ----- | ---------------------------------------------------- | ------------------------------------------------------------------ | ---------- |
| 1     | Send a written frame to streamers before its sync    | `core/pkg/distribution/framer/writer`                              | -          |
| 2     | Make Cesium sync safe beside writes                  | `cesium`                                                           | -          |
| 3     | Sync a Cesium round with one full flush on macOS     | `cesium/internal/segment`, `cesium/internal/log`, `x/go/io/fs`     | -          |
| 4     | Make Cesium writes durable in background rounds      | `cesium`                                                           | 2, 3       |
| 5     | Stop the Core session waiting on a sync              | `core/pkg/distribution/framer/writer`                              | 4          |
| 6     | Test that a commit survives a killed Core            | `core/pkg/distribution/framer/writer`                              | 5          |
| 7     | Make every Cesium write visible and commit durable   | `cesium`, `core/pkg/distribution/framer`                           | 5          |
| 8     | Ignore the writer persist interval and auto commit   | `core/pkg/distribution/framer`, `core/pkg/api`, `core/pkg/service` | 7          |
| 9     | Deprecate the writer persist and auto commit options | `client/ts`, `client/py`, `client/cpp`, `client/clib`, `site/docs` | 8          |

## 9 Open questions

- **Old layout**: §4.3 keeps it safe from a kill only. The other choice is a round that
  syncs the data and index files: 0.74-0.88 ms on Linux and 9.3-9.7 ms on macOS per
  writer per round (§5.3), with no shared log, so 100 writers cost 200 syncs per round.
  SY-6579 and the conversion (SY-6573) are in the backlog with no date, and the Core
  opens the old layout by default (`core/pkg/storage/layer.go:186`).
