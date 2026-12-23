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
  it restart and refuse every integration (`driver/rack/remote.cpp:231-249`).

## 2 Principles

1. **The offline path is the online path**: A task writes to the local bus and never
   waits on the Core. Delivery to the Core runs beside the task.
2. **Data outlives the process, configuration does not**: Buffered data and queued calls
   are on disk, so they survive the restart an update needs. Task configs, channels,
   devices, and Arc programs are not, because a stored copy could run a task the Core
   has since changed.
3. **Nothing is lost silently**: Data, Arc statuses, and ranges reach the Core with
   their original times, or the task's status reports their loss, with a count where the
   Driver knows it. Of the statuses of a task itself, only the latest reaches the Core
   after an outage (§3.10).
4. **Only a transient Core error is an outage**: The Driver waits out an error that §3.8
   classifies as transient, such as an unreachable Core or a missing license, and an
   interrupted one for a call that is safe to send twice. Every other Core error reaches
   the task's status as today.

## 3 Design

### 3.0 Writers deliver to the Core in the background

`bypass::pipeline::Writer::write` (`driver/bypass/pipeline/writer.h:43-61`) publishes to
the bus and hands the frame to a `bypass::pipeline::Forwarder` (NEW), which opens,
writes, and reopens the task's Core writer on its own thread. `open_writer` waits for
the first open, and returns once it succeeds, fails for good, or fails with a transient
error, such as an unreachable Core or a missing license. All forwarders share one queue
budget, the Driver setting `outage.queue_size`, 256 MB by default. The forwarder sends
each frame at once. Frames that come during a send go together in the next one. A stop
sends what the queue holds for at most `outage.drain_timeout`, 5 s by default, then
cancels the Core stream, and drops and counts the rest. A stop during a backoff drops
and counts the queue at once, because the Core is down and the forwarder does not try it
again. A stop cancels a Core open in progress at the drain deadline.

The forwarder retrieves the channels of a writer before its first Core open. The bus
keeps the clock of each channel that a retrieve gives in the file `data/channel_clocks`,
with the key of the cluster. When a retrieve fails, the bus gives each channel of the
writer the clock that the file kept. A channel that the Driver never saw, or a file that
is missing, damaged, or from another cluster, gives clock 0 until a retrieve succeeds.
For the outage, Arc pairs those series with synthetic timestamps, and the clocks change
when the Core returns. Only local pairing is affected: the Core sets the clocks of
stored data.

After a transient or interrupted Core error (§3.8), the forwarder closes the live writer
and stores its queue in held spool segments, which the drainer does not take. A task
authority change during the outage closes the open segment and goes after it. The
forwarder does not send these changes to the Core. It keeps them only to order the
segments and to set the authority of the next open.

When the Core returns, the forwarder sends the outage through two writers on its own
thread. The live writer streams new frames at once, so they never wait behind the
outage. A `PersistOnly` backlog writer sends the held segments, oldest first, in slices
of `backlog_slice` (50 ms by default) between sends of the live writer. Replayed frames
do not reach Core streamers. A Core error on either writer closes both.

- **Writer start and authority**: The backlog writer opens at the oldest outage frame,
  so its claim covers the replay. The live writer opens with no start, so it claims no
  time until its first frame, and its claim then starts at that frame (RFC 0095 §4.2).
  The outage of this task, of other tasks on the same channels, and of the drainer stays
  free for their writers, whatever the clocks of the Driver and the Core read. Frames
  that the task read just before the open, or queued during a backoff, reach the live
  writer. For each channel, the live writer opens at the lower of the authority last
  sent and the newest authority of the outage, so a reconnect never takes back a channel
  that the task let go.
- **Held range**: When the claim of another writer holds the range of the outage, the
  Core refuses the backlog writer with `sy.control.unauthorized.held` at an open, or
  `sy.validation.held` at a commit. The backlog waits for at most `held_wait`, 5 min by
  default, with the task status "Waiting for another writer", then drops and counts its
  frames.
- **Order across tasks**: When another task, running or stopped, spooled earlier frames
  of a channel, the backlog writer commits, closes, and waits for them, with the task
  status "Waiting for frames from another task". It then opens again at its next frame,
  so its claim and the stored data leave the gap free for those frames. When the drainer
  keeps its earliest mark on the channels for `held_wait`, as when it cannot send a
  segment, the backlog stops waiting for the drainer and sends past its marks until the
  backlog ends. The Core can then refuse the frames of the drainer, which it counts. The
  live writer never waits.
- **Restart claim**: Before its first Core open, a forwarder holds the shared segments
  of the same cluster, task, and channels that no reader has open, such as those of a
  run before a Driver restart, and sends them through its backlog writer.
- **Commit bound**: A replay commits at least once each `commit_frames` frames, 65,536
  by default. The live writer commits once `commit_interval` (1 s) passes after a send,
  or once 1,024 frames, or 512 KB in at least 16 frames, wait since its last commit. The
  Driver keeps up to 1 MB of the confirmed frames for the task thread to reuse, which
  holds a commit of frames of up to 64 KB, and frees the rest. Large frames, which a
  commit stops for a round trip, commit at most once per 16 frames. The queue size does
  not count the frames that wait for a commit, so a writer also commits its 512 KB once
  the frames that all tasks hold this way reach a 16th of the queue size.
- **Frames the Core holds**: After a lost commit response or a restart, the Core can
  hold replayed frames, or a frame of the queue that a lost writer sent. The live writer
  has no start, so the Core reports such a frame at a write, not at the open. The client
  reports the error only at a later write or at the next commit, and the Core takes no
  write after it. After a live overlap, the forwarder stores the frames sent since the
  last commit in the spool before its queue, and the backlog writer sends them. When the
  spool is full, those frames go back to the front of the queue. Without a spool, the
  forwarder drops and counts them, and goes on with its queue. While overlaps repeat
  within a minute, as after the host clock steps back, the forwarder waits
  `reopen_interval`, 1 s by default, before each new open, and shows them on the task
  status. The wait does not grow, because each open succeeds. Overlaps never stop the
  forwarder. An overlap at a commit marks the frames since the last commit, and the next
  writer commits each one alone. It finds the first frame that the Core does not hold
  with a binary search over writer opens at authority 0, which take no channel. A marked
  frame that the Core refuses as an overlap counts as delivered.
- **Hand-off**: The drainer gets the held segments that are left when the task stops or
  the drain deadline passes, and a segment that fails `read_attempts` opens or reads, 3
  by default. No writer of the task claims the time of that segment, so the drainer can
  write it into the gap.

gRPC finds a silent network loss only when a keepalive ping goes unanswered, so the
Driver pings the Core every 10 s and closes a connection whose ping goes 20 s without an
answer. That fails every call on the connection, the forwarder's included, in about 30
s. The Core accepts pings as often as every 5 s. The 256 MB budget covers that time at
up to about 8 MB/s for all tasks together. A reachable Core too slow for a task makes
`write` wait, as a direct Core writer does, so no frame drops. It waits while the Core
has queued frames to send. Frames that queued during an outage do not count, so a task
does not wait for the backlog to drain. Without a spool, it also waits for space when
the budget is full. With one, the frame goes to disk (§3.3). The stall bound is 2 ms, or
8 times the average time the Core takes per frame when that is longer. Until the Core
takes its second frame, it is 50 ms, since a first frame can be slow. A frame that takes
the stall bound or longer stays out of the average, but three such frames in a row show
a slower Core, and the last one sets the average. A Core that takes no frame for the
stall bound counts as stalled, and `write` does not wait on it. One `write` waits at
most the stall bound for the Core, and then the frames it waited behind stop counting. A
stop ends the wait. While the Core is unreachable, a `write` to a full queue without a
spool drops the frame and counts it.

After a short network loss, the Core can still hold the old writer's control subject and
refuse the reopened one with `sy.control.subject_taken`. The forwarder keeps its queue
and reopens for up to 1 min from the first refusal, as the acquisition pipeline does
(`pipeline::SubjectRefusals`), then stops with the refusal. Two Drivers on one rack
therefore still fail.

Any other Core error, such as a deleted channel, closes the forwarder; the next `write`
returns it and the task stops as today (`acquisition.cpp:162-167`).

### 3.1 Authority

Today the local mirror applies only increases (`driver/control/state.h:79-92`). While
the Core is down, `control::States` tracks each local writer's authority per channel and
applies decreases and closes too, so two tasks on one Driver can hand off a channel. The
forwarder opens each Core writer at the lower of the authority it last sent and the
newest authority of the outage, for each channel, so a reconnect never takes back a
channel the task let go. A change that is still in the live queue, and not in the
outage, does not lower the open, so the frames queued before it go to the Core at the
authority they were written with. It sends the frames of the outage through a
`PersistOnly` writer, which takes no control, and does not send the authority changes of
the outage (§3.0). When the claim of another writer holds the range of the outage past
`held_wait`, the forwarder drops those frames and counts them as uncontrolled. The next
gate opens only after the writer sends the last change it queued before the open. While
the Core is connected, its holder of a channel decides for the writers open on the Core.
A writer that has not opened on the Core yet competes with that holder by the Core's
rule, so a reconnect never hands a channel to a writer with less authority. The read of
control state after a reconnect ends the backoff of each forwarder that still waits, one
at a time in the order their gates opened. A forwarder whose own backoff ends first
opens before that read, so the Core can then break a tie in a different order than the
gates.

Authority changes go through the forwarder queue in order with the frames. While the
Core is up, only an increase applies to the local mirror at once. A decrease reaches the
Core and the other writers only after the frames queued before it, which can take
seconds when the Core is slow.

### 3.2 Streamers read the bus without the Core

`bypass::pipeline::StreamerFactory::open_streamer` (`streamer.h:128-159`) subscribes to
the bus and returns. Its Core half (`streamer.h:94-115`) reopens on its own thread, and
a transient or interrupted Core error never ends `read`.

### 3.3 The spool

RFC 0120 §4.9 amends this section: the spool records the keys that the authority filter
dropped, the drainer opens on the present keys of each frame, with auto commit off, and
moves its read offset only after a commit, which then persists, returns, and it retries
each storage error of the Core with backoff, setting aside only a segment that fails its
own checks.

`spool::Spool` (NEW) is one per Driver, in the state directory
(`driver/rack/state.h:17-28`), capped at 10 GB by default in the Driver config. A full
spool refuses new frames, so each segment stays contiguous. A queued frame that the
spool refuses because it is full or its disk fails goes back to the front of the
forwarder queue with the frames after it, and the forwarder tries the spool again at its
next backoff, and the task status shows the refusal with what to do, such as free disk.
A queued frame that neither the spool nor the Core takes is dropped and counted once:
when the task stops, or when a permanent Core error stops the forwarder. While the queue
budget is full, new writes go to a spill, described below. A frame that the spool can
never take, as it is too large, is dropped and counted at once. A segment holds one
forwarder's outage: a header with the cluster key, the subject, and the channels with
their data types, then the frames as `driver.spool.pb.Frame` records without data types,
and a close record when its writer closes. A writer starts a new segment at 1 GiB, so
space frees as segments drain. The spool syncs each second or each 64 MB. A reader of a
closed segment treats any damage as corrupt. At open, the spool cuts the damaged tail of
a segment without a close record, syncs it, and closes it. The cap, a 1 GB free-space
floor, the segment size, and both sync limits are Driver config settings. The forwarder
spools the channels of a frame that the task held at its write, as the route of the
write gives them, so a hand-off after the write does not drop them. It spools virtual
channels too.

A write that finds the queue budget full starts a spill: a thread that writes the new
frames to a held segment, in their place in the queue. At most `outage.spill_size` of
frames, 64 MiB by default, wait in memory for that disk write, and then `write` waits.
When the spool refuses a frame of a spill, the result depends on the Core:

- **Reachable Core**: The spill keeps the refused frame and the frames after it in
  memory and sends them to the Core in order. Later writes to a full queue wait for the
  Core.
- **Unreachable Core**: The refused frames drop and count as `unspooled`, so the data
  has a hole there. One refusal loses at most the frames that wait in the memory of the
  spill: `outage.spill_size`, or one larger frame. Later writes to a full queue drop and
  count until a Core writer opens.

In both cases, a failed disk can also lose the frames that the segment buffers, up to 1
MiB. They count as `unspooled` too.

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

The spool's own drainer thread sends the segments that no forwarder holds whenever the
Core is reachable (§3.0), so a segment survives its task stopping, a config change, a
second outage, and a restart. For each segment it opens a `PersistOnly` writer at the
segment's first timestamp with auto commit off (`client/cpp/framer/framer.h:282-325`),
and moves its read offset only after a commit succeeds (RFC 0095 §4.0 and §4.4). When
segments share a channel, the drainer sends their frames in time order. It reads the
next frame of each segment from disk, and where their times cross, it commits, closes
the writer, and opens the writer of the other segment. A spill segment has a smaller key
than the outage segment of its run but newer frames, so the drainer sends the older
segment first, and a task that claims its run during the drain gets only the newer one.
The drainer also stops before the frames that are later than the earliest mark of a
running forwarder on the same channels, and a backlog writer stops before a frame that
is later than a mark of the drainer. Each one waits only for an earlier mark, and when
two forwarders wait for each other, the one with the earlier frame goes first, so
crossed marks cannot stop them all. At open, the spool gives the drainer a mark on each
segment at its next frame, and a restart claim gives the marks of its segments to the
forwarder.

- **Open fails with `ErrUnauthorized`**: An old live writer still holds the claim, and
  the Core refuses with `sy.control.unauthorized.held`. The drainer retries with
  backoff.
- **Commit reaches stored data**: The drainer drops the overlap and counts it.
- **Segment from another cluster**: The drainer deletes and counts it.
- **Channel deleted during the outage**: The drainer sends the other channels of the
  segment, and drops and counts the samples of the deleted channel once their read
  offset moves. A frame that the Core refuses counts only as a refused frame. The rack
  status shows the count.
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

Each segment starts with a header record that holds the cluster key, as a spool segment
does (§3.3). When the outbox opens, it deletes the segments of another cluster and
counts their unsent calls, and the rack status shows the count. The sets of one status
count once, because the outbox would send only the last. A segment with unsent calls and
no header fails the open as corrupt. Before each send, the outbox checks that the Core
is still the cluster of its calls. While it is another cluster, the outbox holds its
calls, until the Driver restarts for the new cluster (§3.6) and deletes them.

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
RFC 0120 §4.9 amends this section: the Driver pairs inputs through a C++ twin of the
join node, and running operations keep `main`'s behavior.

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
A reconnect changes no running task: it keeps its deployed config, and a saved edit
waits for the next start or deploy. The task manager builds only three kinds of task: a
task with no live instance, such as one created during the outage or one whose configure
failed; a task that failed on its own; and a stopped task whose config changed, which
stays stopped.

When `check_core` finds a Core on another minor (`driver/rack/remote.cpp:235-248`), the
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

Phase 14 tests that the data, commands, statuses, and ranges of an outage reach the
Core. Today only unit specs, `arc/core_restart`, and `hitl/server2_network` test
outages.

Integration tests run their own Core and Driver on Linux and Windows, under a Core
restart, a Core kill, and a proxy stall. Only the outage length is a `hold`.

- **`cores.Process`**: Adds `kill`, `stop`, and `start(binary)`. Tests set
  `persisted=True`, and `stop` and `kill` keep the data directory.
- **`drivers.Process`**: Adds `restart(binary)`, which keeps the state directory and
  returns false if it had to kill the Driver. Takes the `outage` settings.
- **`SeverableProxy`**: Adds a bind address, `stall`, and `resume`. A stall holds old
  and new connections, forwards no byte, and passes no close. `resume` sends held
  chunks. `replace` changes bytes in the replies of the Core, such as its version, until
  `keep`.

Per §3.3, an outage may leave one gap at its start, ending when the Driver finds the
fault (about 30 s for a stall). The reported loss is at most the gap. No other gap or
repeat is allowed.

| Test                       | Fault and setup                                                                                       | Checks                                                                      |
| -------------------------- | ----------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| `driver/outage_data`       | Arc counter at 10 ms, Modbus read at 100 Hz, Arc copy of it from the bus                              | All counts and samples arrive, less the gap                                 |
| `driver/outage_control`    | Two Arcs write one Modbus coil at authority 200 and 100; the first closes                             | The coil follows the second; the Core gets the commands of both in order    |
| `driver/outage_effects`    | Arc reads a calculated channel, sets a status, creates and ends a range                               | The stage moves; the status and range arrive with outage times; no loss     |
| `driver/outage_statuses`   | Two Modbus servers drop and one returns; a read task on each                                          | The statuses of the tasks, servers, and rack are current within 5 s         |
| `driver/outage_spool_full` | Spool 150 kB, its segments 64 kB, sync 16 kB, queue 32 kB; counter at 10 ms; outage 70 s              | Missing samples equal the frames the task status counts as dropped          |
| `driver/outage_restart`    | Driver restart during the outage                                                                      | No task runs until the Core returns; the spool and outbox drain             |
| `driver/outage_new_minor`  | Release-stamped Driver on a Core that a proxy shows as its minor; then its real version, one minor up | "Driver needs an update"; the Arc runs on; then the dev Driver on its state |

`outage_new_minor` never starts an older Core, which refuses newer data. The swap
restarts the counter at 1: the old span drains with no gap, and the gap before the new
span is at most the time from the old Driver's stop to the next running status. A rack
spec covers an outage of hours.

HITL tests cut the network to a remote Driver:

- **`hitl/server2_outage`**: Replaces `hitl/server2_network`. `iptables` reset and
  `DROP` cuts. Arduino counts measure each gap, the LabJack T7 count is rate × span less
  the gap, and an Arc's LabJack commands arrive.
- **`hitl/crio_outage`**: An NI analog read. The cRIO dials through a `SeverableProxy`
  on the runner's rig address, with the port open in its firewall.

The rig runs Windows only as the Core, so Windows Driver outages run only in the Windows
job of `test.integration.yaml`, not in HITL.

### 3.10 Metadata reconciles after an outage

The Driver sends two kinds of metadata to the Core:

- **Events**: Arc status sets, range creates, and range ends. Each one happened at a
  time, so the outbox keeps it on disk and sends it with that time (§3.4).
- **State**: Task, device, and rack statuses, device identity, the EtherCAT bus order,
  and OPC UA certificate records and pins. It says what is true now, so it has no queue.
  After the Core returns, each path sends the current state again. A path whose write
  depends on Core records reads them again first.

Most state already works this way. A scan reads its devices from the Core before it
writes, so it stops at that read during an outage, and the next scan computes each write
again. The rack status goes out each second. When a rack goes silent, the Core marks its
devices "Driver not running", its running tasks "Task stopped responding", and its
starting tasks "Failed to start task". The state that the Driver sends after the outage
replaces these marks.

`task::DeviceStatusCache`, which holds the TCP, WebSocket, serial port, and CAN bus
statuses, also keeps up to 8 replaced statuses of each device in memory. It sends them
before the latest one. This does not change.

**Task statuses never wait on the Core.** Today `task::StatusCache::set` writes on the
thread of its caller, so a task waits for the reply, up to the unary timeout of 60 s.
Instead, `set` keeps the status and returns, and a thread of the cache writes it at
once. `set` takes no lock that is held during a write. While the Core is reachable, a
newer status does not replace a waiting answer to a command. After an outage, only the
latest status of each task goes out, stamped at the send and with no command key.

- **Drop**: `drop` waits for the write of the task in progress. For a task that moved to
  another rack, it then tries once to send each waiting status that had no attempt yet,
  and discards the rest. For a deleted task, or when the manager cannot tell a move from
  a delete, it tries once to send each waiting answer to a command that had no attempt
  yet, and discards the rest, since a write can bring back the status of a deleted task.
  A status whose write failed is not tried again, so it cannot replace a status from the
  new rack. After `drop` returns, the cache writes nothing for the task until `claim`.
  `drop` can hold a thread of the task manager for the time of a write, as today, but
  never the thread of a task.
- **Stop**: A write that the stop cancels stays waiting. Once the tasks stopped, the
  cache tries once to send the waiting command answers and the latest status of each
  task that the Core has not taken. It uses the client that a stop does not cancel at
  once, as `send_cut` does today. The first error that is not `REJECTED` (§3.8) ends the
  round, so an unreachable Core does not cost one wait per task. The closing deadline of
  the Driver bounds the whole round: 3 s after the stop began, or 1 s after the tasks
  stopped, whichever is later. There is no retry, so `outage.drain_timeout` does not
  apply, and a value of 0 still sends the last statuses.

**An OPC UA certificate is stored once.** To pin a server, the scanner creates a stored
certificate in the Core, then sets the pin. The Core refuses to delete a certificate
that a server names, so a pin that the Core took before its reply was lost stays valid.
But after a lost create reply or a failed pin, the next scan creates another
certificate. The scanner tries to delete the certificate of a failed pin, but the Core
always refuses, since the Driver role cannot delete a stored certificate.

Instead, before a create, the scanner reads the stored certificates that have no private
key and pins the one with the same PEM, if there is one. The filter of the retrieve
takes no PEM, so the scanner compares them itself, and it reads them only for a server
that has no pin. A stored certificate has no rack, so the read covers the whole Core. It
leaves out certificates with a private key, because the Core does not let a rack pin
one. The scanner keeps nothing in memory, so this also works after a Driver restart, and
a server that presents a new certificate gets a new record. The delete goes away.

A certificate that nothing uses can still remain, when no pin follows its create: the
Core rejects the pin because a user changed the server, a user deletes the server, or
the server presents another certificate first. A later pin of the same certificate uses
it again. Two Drivers that pin the same certificate at the same time can each create
one. A user can delete an unused certificate.

The idempotency key that the Core takes on a certificate create does not cover this. The
C++ client sends no key on that route. With one, its replay would cover only a short
loss: it stops after 3 retries, less than 1 s of backoff. To send the key again in a
later scan, the Driver would have to keep it, and a restart would lose it.

## 4 What this RFC does not cover

- **Running tasks after a restart during an outage**: See principle 2.
- **Resuming an Arc at its stage after a restart**: Arc state stays in memory
  (`arc/cpp/runtime/scheduler/scheduler.h:241-255`).
- **Alerts during an outage**: Statuses reach alert routing after the Core returns. A
  task status that a newer one replaced during the outage never does (§7).

## 5 Prior art

AWS IoT Greengrass stream manager, Ignition Edge store and forward, and Sparkplug B
historical data buffer at the edge and forward with original timestamps. We align.
Running control logic offline needs no new model, because Arc already runs in the Driver
(RFC 0032).

## 6 Implementation phases

Phases 1 and 2 help today on their own. After phases 3 and 5, tasks run through an
outage and offline data is dropped with a count; phase 7 keeps it.

Dependencies on other RFCs: the phase table names only phases of this RFC, so the issues
of these phases take their blockers from this table too.

| Phase    | Waits for                                                                                                                                                                                                                                                                                                                                                                                 |
| -------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 7        | Nothing: it is built, with item 2 of RFC 0120 §4.9, Amendments to RFC 0113, except the part from RFC 0120 Phase 50 and the spec that fills the disk during a drain, which waits for a Core under test whose disk a spec can fill: the drainer specs run on a Core in memory, and the fault file system of `x/go/io/fs/testutil/fault` reaches only Go specs. RFC 0120 Phase 31 follows it |
| 10 to 11 | Nothing: they are built (SY-6167), and RFC 0120 Phase 55 adds the C++ join that pairs their inputs by sample time                                                                                                                                                                                                                                                                         |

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
| 15    | Reuse a stored certificate for an OPC UA pin               | `driver/opcua`                                                                                                               | -                  |
| 16    | Write task statuses to the Core in the background          | `driver/task`, `driver/rack`                                                                                                 | -                  |
| 17    | Test task and device statuses across a Core outage         | `integration/tests/driver`, `integration/framework`                                                                          | 14, 16             |

Compatibility: an older Driver sends no `status.set` time, and the Core uses now. An
older Driver ignores the new Arc response field.

## 7 Resolved decisions

Both are from 2026-12-22 and cover the state of §3.10.

1. **No queue for state**: After the Core returns, each path sends the current state
   again. Rejected: a queue that replays all metadata writes. A queued write is based on
   the Core before the outage, so a replay can undo a user's edit or bring back a
   deleted device. Also rejected: a queue for task status changes only, for the reasons
   in decision 2.
2. **Only the latest task status after an outage**: It is stamped at the send. Rejected:
   a note on it, such as "Had an error during the Core outage", which can come later if
   users ask for it. Also rejected: each change with its original time. That needs the
   queue that decision 1 rejects. The Core keeps only the latest status of a task, so it
   adds no record, only late live notices and alerts. The accepted cost: an error that
   starts and clears during an outage shows nowhere in the Core and raises no alert.
