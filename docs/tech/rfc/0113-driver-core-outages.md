# 113 Driver - Core outages

- **Author**: Patrick Dotson
- **Date**: 2026-11-16
- **Related**: [RFC 0032 - Telemetry bypass](0032-telemetry-bypass.md),
  [RFC 0095 - Cesium](0095-cesium-historical-writes.md),
  [RFC 0102 - Deployment updates](0102-deployment-updates.md)

## 0 Summary

A Driver that loses its Core keeps every task and Arc running over its local bus, with
no time limit. It buffers acquired data on disk and queues the statuses and ranges its
Arcs set, then sends both to the Core after the outage with their original times. Its
Arcs read local copies of calculated channels. After a Core moves to a new minor, the
Driver keeps running as if the Core were down and reports "Driver needs an update". A
Driver that restarts while the Core is down still starts with no tasks.

## 1 Motivation

- **A Core upgrade stopped a cooldown**: An unattended package upgrade restarted a
  customer's Core. One fridge's Arc stopped mid-sequence, and nobody saw it for about 30
  hours. SY-6065 keeps task instances alive through an outage, but they do no work.
- **Every path waits on the Core**: Pipelines open their Core writer or streamer before
  they read hardware or take commands (`driver/pipeline/acquisition.cpp:111-125`,
  `driver/pipeline/control.cpp:56-65`). The bypass bus between tasks (RFC 0032 §2.5)
  opens only after its Core halves (`driver/bypass/pipeline/writer.h:96-108`,
  `driver/bypass/pipeline/streamer.h:145-147`). An Arc then gets no input, fills its
  output queue, and fails (`arc/cpp/runtime/runtime.h:190-199`).
- **Arc side effects are lost**: `status.set` and `range.create` block on the Core and
  drop their work on failure (`driver/arc/status/status.h:48-66`,
  `driver/arc/ranges/ranges.h:60-100`). Acquired data is never read, and the Driver has
  no storage.
- **The Driver gives up**: After about 2.8 hours it stops every task and exits
  (`driver/rack/rack.h:340-346`, `driver/rack/rack.cpp:72`). A Core on a new minor makes
  it restart and refuse every integration (`driver/rack/remote.cpp:197-220`).

## 2 Principles

1. **The offline path is the online path**: A task writes to the local bus and never
   waits on the Core. Delivery to the Core runs beside the task.
2. **Data outlives the process, configuration does not**: Buffered data and queued calls
   are on disk, so they survive the restart an update needs. Task configs, channels,
   devices, and Arc programs are not, because a stored copy could run a task the Core
   has since changed.
3. **Nothing is lost silently**: Data, statuses, and ranges reach the Core with their
   original times, or the task's status reports their loss, with a count where the
   Driver knows it.
4. **Only a transient Core error is an outage**: The Driver waits out an error that §3.8
   classifies as transient, such as an unreachable Core or a missing license, and an
   interrupted one for a call that is safe to send twice. Every other Core error reaches
   the task's status as today.

## 3 Design

### 3.0 Writers deliver to the Core in the background

`bypass::pipeline::Writer::write` (`driver/bypass/pipeline/writer.h:43-61`) publishes to
the bus and hands the frame to a `bypass::pipeline::Forwarder` (NEW), which opens,
writes, and reopens the task's Core writer on its own thread. `open_writer` returns at
once. The handoff queue holds 64 MB.

After a transient or interrupted Core error (§3.8), the forwarder closes the live
writer, spools the queued frames in order, and reopens the live writer only after the
queue is empty. Every spooled frame therefore comes before the next live session, as RFC
0095 §4.4 requires.

gRPC finds a silent network loss only when a keepalive ping goes unanswered, so the
Driver pings the Core every 10 s and closes a connection whose ping goes 20 s without an
answer. That fails every call on the connection, the forwarder's included, in about 30
s. The Core accepts pings as often as every 5 s. The 64 MB queue covers that time at up
to about 2 MB/s. A reachable Core too slow for the task fills it, and `write` then drops
the frame and counts it.

Any other Core error, such as a deleted channel, closes the forwarder; the next `write`
returns it and the task stops as today (`acquisition.cpp:162-167`).

### 3.1 Authority

Today the local mirror applies only increases (`driver/control/state.h:79-92`). While
the Core is down, `control::States` tracks each local writer's authority per channel and
applies decreases and closes too, so two tasks on one Driver can hand off a channel. The
forwarder opens each Core writer with the authorities in effect. On reconnect, the
forwarders open before the task manager retrieves control states
(`driver/task/manager.cpp:260-271`).

### 3.2 Streamers read the bus without the Core

`bypass::pipeline::StreamerFactory::open_streamer` (`streamer.h:128-159`) subscribes to
the bus and returns. Its Core half (`streamer.h:94-115`) reopens on its own thread, and
a transient or interrupted Core error never ends `read`.

### 3.3 The spool

`spool::Spool` (NEW) is one per Driver, in the state directory
(`driver/rack/state.h:17-28`), capped at 10 GB by default in the Driver config. A full
spool refuses new frames and counts them, so each segment stays contiguous. A segment
holds one forwarder's outage: a header with the cluster key, the subject, and the
channels with their data types, then the frames as `driver.spool.pb.Frame` records
without data types, and a close record when its writer closes. A writer starts a new
segment at 1 GiB, so space frees as segments drain. The spool syncs each second or each
64 MB. A reader of a closed segment treats any damage as corrupt. At open, the spool
cuts the damaged tail of a segment without a close record, syncs it, and closes it. The
cap, a 1 GB free-space floor, the segment size, and both sync limits are Driver config
settings. The forwarder spools `states->filter(fr, subject)`, the frame the bus
publishes, and drops virtual calculated channels
(`core/pkg/service/channel/writer.go:407-408`).

The spool and the outbox (§3.4) share one file format, `journal` (NEW). A file starts
with a magic for its kind, a format version, flags, a random salt, the sync size and
largest payload of its writer, and a CRC-32C of the start. A reader refuses a file with
an unknown flag in the high byte. Each record has a length, a CRC-32C seeded with the
salt, a type, and a protobuf payload that the Driver owns. A writer syncs to disk each
second or each sync size (1 MB by default), and refuses a payload over its largest
payload (4 MiB by default); both are settings. After a crash, a record that is cut off
or fails its CRC ends the file when it starts in the last sync size plus one largest
record of the file start, which a crash can leave unsynced, and the writer cuts the rest
and reports how much it cut. Damage before that fails the open as corrupt.

The spool's own drainer thread sends segments whenever the Core is reachable, so a
segment survives its task stopping, a config change, a second outage, and a restart. For
each segment it opens a `PersistOnly` writer at the segment's first timestamp with auto
commit off (`client/cpp/framer/framer.h:282-325`), and moves its read offset only after
a commit succeeds (RFC 0095 §4.0 and §4.4).

- **Open fails with `ErrUnauthorized`**: An old live writer still holds the claim. The
  drainer retries with backoff.
- **Commit reaches stored data**: The drainer drops the overlap and counts it.
- **Segment from another cluster**: The drainer deletes and counts it.
- **Segment fails its checks**: The spool renames it to `<key>.seg.bad`, keeps it, and
  reports it in a rack status. A read error repeats, so the drainer never skips a frame.

Frames the Core had not read when a Core writer fails are lost, because writes are not
acked per frame (`client/cpp/framer/writer.cpp:57-60`). The forwarder reports the loss
with a count of the frames it knows were unsent, a lower bound.

### 3.4 Arc statuses and ranges

`outbox::Outbox` (NEW) is a queue of Core calls on disk next to the spool, stored as
request proto records in the journal format (§3.3) and sent in order by one thread. It
holds 10,000 calls. Unlike `task::StatusCache` (`driver/task/status_cache.cpp:32-69`),
which keeps the latest status per task, it keeps every call, so the Core sees what
happened. It lives in `data/outbox` in the state directory. The Linux unit lists
`synnax-driver/data` in `StateDirectory`, so the service user owns it and root keeps
`/var/lib/synnax-driver`. A Driver run by root gives each file it creates there to the
owner of `data`, so the service can open it. When the outbox fails to open, the Driver
runs without it: the rack status shows the cause and the fix, and Arc tasks that set
statuses or use ranges fail to start. The Driver config sets its limits in `outage`.

- **`status.set`**: The node stamps the time, queues the call, and never blocks. It
  returns the key of the last resolved set of that name, or an empty string before the
  first. The Arc docs and `status_test.cpp` change.
- **`range.create`**: The node makes a UUID key, returns it, and queues the create. The
  Core keeps a client key (`core/pkg/service/ranger/writer.go:45-46`).
- **`range.end`**: Queued after its create.

The outbox retries after a transient or interrupted Core error (§3.8), since each of its
calls is safe to send twice. When a create fails validation, it retrieves the key, and a
range that exists counts as sent. Any other error drops and counts the call. A full
outbox refuses and counts new calls. It still takes the first `range.end` of one of the
last `max_open_ranges` ranges whose create it took, while it holds fewer than
`max_ends_when_full` such ends.

`SetByKeyOrNameRequest` gains `time`
(`core/pkg/transport/grpc/status/status.proto:56-60`). A zero time means now, and a set
older than the stored status does not replace it.

### 3.5 Calculated channels

Calculated channels are virtual and computed on demand, so the Core cannot hand one to a
Driver. Instead, the Arc retrieve with `include_program`
(`core/pkg/api/arc/arc.go:325-340`) returns a compiled module for each calculated
channel the Arc reads, nested ones included (NEW field). The Core already compiles them
to the `arc.Program` the Driver runs
(`core/pkg/service/channel/calculation/compiler/compile.go:106-241`). The Arc task runs
each module on its base inputs and streams those inputs instead. Inputs from another
Driver go stale during an outage. The Core keeps computing the channel for the Console.

The modules run on the control task's streamer thread, before the frame reaches the
runtime, at the C++ Arc runtime's cost of about 0.37 µs per sample per module. A
10,000-sample frame holds the thread for about 3.7 ms per module, which delays commands
to the Arc. SY-6901 cuts that cost. A module whose inputs are not in a frame does not
run.

When a channel a module uses changes, and on each reconnect, the task gets the modules
again and swaps them in without a restart of the Arc. A failed reload keeps the old
ones.

### 3.6 Reconnect and new minors

After its first run, the rack breaker waits out a transient or interrupted Core error
(§3.8) with no limit, since a reopened task manager stream only reads. Before it, an
interrupted enrollment is not sent again, since a rack create is not safe to send twice.
On reconnect the task manager deploys again only tasks whose config changed
(`driver/task/manager.cpp:714-724`).

When `check_core` finds a Core on another minor (`driver/rack/remote.cpp:209-218`), the
Driver does not restart. It keeps its running tasks, starts no new ones, and treats the
Core as unreachable except for one rack status: "Driver needs an update", whose
description says the Console cannot stop its tasks until the Driver restarts, and keeps
the install steps of RFC 0102 §3.5 for a Driver that cannot update itself. This narrows
RFC 0102 decision 12: a Driver that keeps away from a newer Core cannot misread it.
Between sequences, the operator restarts the Driver service or pod, it updates at that
connect (RFC 0102 §3.5), and the new Driver drains the spool and outbox. Both files
start with a magic and a format version, and a Driver reads every version a stable
release wrote. A reader skips an unknown record type only when the type is marked
skippable.

### 3.7 Operators during an outage

The Console reaches tasks only through the Core, so nobody can see or stop an Arc while
the Core is down. The Driver adds no local stop. The docs say so and name the hardware's
own controls as the fallback.

### 3.8 Error classification

`synnax::errors::classify` (`client/cpp/errors`) sorts each Core error into one kind,
from one table. The first matching row wins. Each caller sets how long it waits. A
caller may retry a `REJECTED` error that it knows clears, as the drainer of §3.3 retries
`sy.control.unauthorized`.

| Kind          | Types                                                                                                                                                                  | Caller                                             |
| ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| `TRANSIENT`   | `freighter.unreachable`, `.timeout`, `.transport`, `.cancelled`, `.stream_closed`, `.eof`, `sy.license.missing`, `.expired`, `sy.auth` token and session               | Waits, then retries                                |
| `INTERRUPTED` | `freighter.interrupted`: the Core stopped while it handled the call                                                                                                    | Waits, then resends only a call that is safe twice |
| `REJECTED`    | `freighter.resource_exhausted` (a message over the size limit), other `sy.license` and `sy.auth`, `sy.validation`, `sy.query`, `sy.control`, `sy.not_supported`, `arc` | Reports it, no retry                               |
| `BUG`         | Any other type: `unknown`, `freighter.unknown`, `sy.internal`                                                                                                          | Fails loud, no retry                               |

### 3.9 End-to-end tests

The unit specs prove each part alone, over `CorePipe` and in the rack, task manager,
spool, outbox, and Arc outage specs. `arc/core_restart` proves that an Arc keeps its
stage over a clean Core restart, and `hitl/server2_network` proves only that a read task
streams again after a cut. No test proves that the data, commands, statuses, and ranges
of an outage reach the Core whole. Phase 14 adds these tests.

Each integration test runs its own Core and standalone Driver, as `arc/core_restart`
does, so it never stops the shared Core. The tests run from `driver_tests.json` on the
Linux and Windows runners, which also covers the spool and outbox files on Windows. A
parameter selects the fault: a Core restart, a Core kill (SIGKILL or `TerminateProcess`,
with no clean close), or a silent network loss through `SeverableProxy`
(`integration/framework/proxy.py`). The outage length is the stimulus, so it is a `hold`
with a reason. Each wait for an effect polls a rack status, a task status, or a sample
count after a timestamp. The framework changes:

- **`cores.Process`**: Gets `kill`, `stop`, and `start`, because `restart` cannot keep
  the Core down while the test acts. The tests construct it with `persisted=True`.
  `stop` and `kill` keep the log and the data directory, and `start` takes an optional
  binary for a swap onto another Core.
- **`drivers.Process`**: Gets a `restart` that keeps the state directory, which holds
  the spool, the outbox, and the rack key, and takes an optional binary. It takes the
  `outage` settings of the Driver config.
- **`SeverableProxy`**: Gets `stall` and `resume`, and a bind address. From `stall` to
  `resume`, it accepts new connections and forwards no byte on any connection, old or
  new. It does not pass a close from either side through, so a Core that drops the dead
  connection does not tell the Driver. It sets the flag under its lock, as `sever` does,
  and on `resume` a pump sends the chunk it holds, so a connection that outlives a short
  stall keeps its HTTP/2 framing. A Driver reconnect therefore cannot end the outage,
  and only the keepalive of §3.0 finds the loss.

Every data check asserts the guarantee of §3.3, not more. Frames the Core had not read
when its writer failed are lost, so each outage may leave one gap, at its start: after
the last sample the Core held before the fault, and before the time the Driver found the
fault, which is at once for a kill and about 30 s later (§3.0) for a silent loss. The
task status reports a loss count that is at most the samples missing from the gap. The
spooled span and the live span after reconnect have no gap, and no sample repeats.

- **`driver/outage_data`** (phases 5 and 7): An Arc counts on a 10 ms interval into a
  persisted channel, and a Modbus read task reads the simulator at 100 Hz. A second Arc
  copies the Modbus channel from the bus into its own channel. After the drain, the
  counts and indexes increase and hold no gap but the one above. Each of the Modbus and
  copy channels holds rate × span samples within one period, less that gap.
- **`driver/outage_control`** (phases 3 and 4): Two Arc tasks write one Modbus coil, at
  authority 200 and 100. During the outage the first closes and the second takes the
  coil. The test reads the coil from the simulator, not through the Core. After the
  drain, the Core holds the commands of both writers in order, less the gap above.
- **`driver/outage_effects`** (phases 9 and 11): During the outage an Arc moves a stage
  on a calculated channel of two inputs, sets a status, and creates and ends a range.
  After reconnect, the Core holds the status and the range with times in the outage, and
  the range has the key that the Arc returned. The outbox keeps every call on disk, so
  this check allows no loss.
- **`driver/outage_spool_full`** (phase 7): The test sets the byte settings of
  `spool::Config` in the Driver config: `cap` to 256 kB, `segment_bytes` to 64 kB, and
  `sync_bytes` to 16 kB. `sync_interval` stays at 1 s. The counting Arc runs on a 1 ms
  interval, so the spool fills in about 15 s. An outage long enough to fill the default
  cap takes hours, and the rack spec `WaitsForAnUnreachableCorePastTheRetryLimit` covers
  the wait with no limit. The drained span has no gap but the one at its start. The
  samples missing between its end and the first live sample equal the refused count in
  the task status.
- **`driver/outage_restart`** (principle 2): The test restarts the Driver during the
  outage. The Driver runs no task until the Core returns, then drains the spool and
  outbox from before the restart.
- **`driver/outage_new_minor`** (phase 12): A dev build (0.0) pairs with every version,
  and a Core refuses data that a newer release opened, so the test uses versions that
  avoid both. CI builds a Driver stamped with a release minor through the
  `SYNNAX_DRIVER_VERSION` define, and a Core stamped one minor up through `-ldflags -X`.
  The test starts on the dev Core, which pairs with the stamped Driver, then starts the
  stamped Core on the same data directory. The rack shows "Driver needs an update", the
  Driver takes no start command, and the counting Arc keeps running. The test then
  replaces the stamped Driver with the dev Driver on the same state directory, as an
  operator updates one. The new Driver starts with no tasks (principle 2), so the
  counting Arc starts again at 1 once the Core deploys it. The test checks two spans
  apart. The span of the old Driver drains into the newer Core with no gap after the
  minor change and ends at the last count before the swap. The span of the new Driver
  starts at 1 with no gap. The time between them is at most the time from the stop of
  the old Driver to the next running status of the Arc task. The test never goes back to
  an older Core. It proves that tasks run on past a new minor and that the updated
  Driver drains what the old one kept.

The HITL tests prove the same on real hardware, whose vendor drivers and timing a
simulator does not copy. They never stop the shared Core, so they cut the network
between a remote Driver and the Core. They assert the gap rule above.

- **`hitl/server2_outage`**: Replaces `hitl/server2_network`. It cuts server-2 with the
  existing `iptables` reset rule and with a `DROP` rule, a silent loss. The Arduino
  sends consecutive counts, so the drained count channel measures each gap exactly. The
  LabJack T7 read holds rate × span samples within one period, less the gap. An Arc on
  server-2 sets a LabJack digital output from the Arduino count during the cut, and the
  Core gets those commands after the drain.
- **`hitl/crio_outage`**: An NI analog read on the cRIO across a cut. The cRIO dials the
  Core through a `SeverableProxy` that listens on the runner's address on the rig
  network, and the runner's firewall allows its port. The proxy needs nothing on the
  cRIO, where the `iptables` rule of server-2 may not apply. The drained index has no
  gap at the task's rate but the one above.

On the rig, Windows runs only the Core, whose embedded Driver stops with it, so the
Windows Driver gets its outage tests from the integration suite alone.

## 4 What this RFC does not cover

- **Running tasks after a restart during an outage**: See principle 2.
- **Resuming an Arc at its stage after a restart**: Arc state stays in memory
  (`arc/cpp/runtime/scheduler/scheduler.h:241-255`).
- **Device and task metadata writes** (SY-4281): Task statuses already resend through
  `task::StatusCache`.
- **Alerts during an outage**: Statuses reach alert routing after the Core returns.

## 5 Prior art

AWS IoT Greengrass stream manager, Ignition Edge store and forward, and Sparkplug B
historical data buffer at the edge and forward with original timestamps. We align.
Running control logic offline needs no new model, because Arc already runs in the Driver
(RFC 0032).

## 6 Implementation phases

Phases 1 and 2 help today on their own. After phases 3 and 5, tasks run through an
outage and offline data is dropped with a count; phase 7 keeps it.

| Phase | Scope                                                      | Touches                                                                                                                      | Depends on         |
| ----- | ---------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- | ------------------ |
| 1     | Set the `status.set` time in the Driver                    | `core/pkg/transport/grpc/status`, `core/pkg/api/status`, `core/pkg/service/status`, `client/cpp/status`, `driver/arc/status` | -                  |
| 2     | Wait out a transient Core error with no limit in the rack  | `driver/rack`                                                                                                                | -                  |
| 3     | Deliver bypass writer frames to the Core in the background | `driver/bypass/pipeline`, `freighter/cpp/grpc`, `core/pkg/server`                                                            | -                  |
| 4     | Hand off authority locally while the Core is down          | `driver/control`, `driver/bypass/pipeline`, `driver/task`                                                                    | 3                  |
| 5     | Read the bypass bus while the Core is down                 | `driver/bypass/pipeline`                                                                                                     | -                  |
| 6     | Add the outage spool                                       | `driver/spool`                                                                                                               | -                  |
| 7     | Spool and drain frames the Core could not take             | `driver/spool`, `driver/bypass/pipeline`, `driver/rack`                                                                      | 3, 6               |
| 8     | Queue Arc statuses in an outbox                            | `driver/outbox`, `driver/arc/status`                                                                                         | 1                  |
| 9     | Create and end Arc ranges through the outbox               | `driver/arc/ranges`, `driver/outbox`                                                                                         | 8                  |
| 10    | Return compiled calculated channels with an Arc            | `schemas`, `core/pkg/api/arc`, `client/cpp/arc`                                                                              | -                  |
| 11    | Compute calculated channels in the Arc task                | `driver/arc`                                                                                                                 | 5, 10              |
| 12    | Keep tasks running when the Core is on a new minor         | `driver/rack`, `driver/task`, `driver/bypass/pipeline`, `driver/outbox`                                                      | 4, 5, 7, 9         |
| 13    | Document Driver behavior during a Core outage              | `site/docs`                                                                                                                  | 12                 |
| 14    | Test Driver behavior across Core outages end to end        | `integration/framework`, `integration/tests/driver`, `integration/tests/hitl`, `.github/workflows`                           | 4, 5, 7, 9, 11, 12 |

Compatibility: an older Driver sends no `status.set` time, and the Core uses now. An
older Driver ignores the new Arc response field.
