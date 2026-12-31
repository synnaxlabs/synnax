# 145 Cesium - Packed segments

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-28
- **Related**: [RFC 0121 - Cesium](0121-cesium-segments-and-pointer-log.md),
  [RFC 0098 - Video](0098-video.md)

## 0 Summary

Cesium stores each sample at its full size. After a segment closes, the background job
of RFC 0121 §5.6 now also packs it: each block of 64 KiB is stored with the smallest of
three simple methods, or as it is. A noisy sensor takes about a third of the space, a
valve that seldom moves almost none. A live write never waits for it, nothing about the
stored pointers changes, and a long read at a client on the same machine takes about as
long as today.

## 1 Motivation

- **Telemetry repeats itself**: A sensor behind a converter gives a fixed set of values,
  a valve holds one value for hours, and a clock ticks at almost the same step. Cesium
  spends 4 or 8 bytes on each of them.
- **Only steady clocks are small today**: Format version 2 stores a clock as
  progressions when that halves it (RFC 0121 §5.1). A clock with jitter stays at 8 bytes
  a stamp, and no data channel is ever smaller.
- **A full disk ends a recording**: Up to three times the history on the same disk is
  worth more to a user than any delete tool.

## 2 Principles

It relies on principles 1, 2, 4, 6, and 10 of `docs/agents`, and adds four rules:

1. **No live write waits**: Packing reads only sealed segments, in the background.
2. **A read pays at most 15 %**: The limit holds for the whole read at a client on the
   same machine, with the data in memory, with 1 reader and with 8. It holds for each
   kind of read of RFC 0121 §8: full, long streamed, and point reads, and time lookups.
   For a packed segment it replaces the time limit of that section, which holds inside
   Cesium. There, a packed read takes up to 65 % longer (§4). The limits of that section
   on bytes and allocations stay.
3. **Exact**: Each sample comes back bit for bit. No method rounds, and values compare
   by their bits.
4. **Small or not at all**: A block that does not shrink by a fifth is stored raw, and a
   segment that does not is not packed, so a read never unpacks for nothing. A segment
   counts its padding. Only a copy of a segment that is packed already can save less
   (§3.4).

## 3 Design

### 3.0 Methods

`cesium/internal/pack` (NEW) packs one block: up to 65,536 bytes of samples of 1, 2, 4,
or 8 bytes. It knows nothing of segments or channels.

| Method | Name  | Stores                                                              | Best for                   |
| ------ | ----- | ------------------------------------------------------------------- | -------------------------- |
| 0      | Raw   | The samples                                                         | Noise                      |
| 1      | Runs  | Each value, then the `uint16` position of its last sample           | Valves, setpoints, states  |
| 2      | List  | The distinct values, at most 2^13, then an index of `width` bits    | Sensors, fast on/off       |
| 3      | Steps | For each 1,024 samples: the first, the smallest step, then the rest | Clocks with jitter, counts |

- The packer works out the exact size of each method and takes the smallest. Runs need
  32 samples a run on average, and steps must beat the others by a fifth, since both
  read slower than a list below that. No list of more than 2^13 values saves a fifth.
- Steps are differences of the samples as integers, for types of 4 and 8 bytes. They
  wrap at the size of the sample, so each one is exact, also between two floats. Each
  group of 1,024 stands alone, so one stamp costs at most one group to read.
- Steps hold at most 56 bits a sample, so one load of 8 bytes always covers one. A block
  with a group that needs more, as `float64` noise around zero does, cannot use steps.
- A list with one-bit indexes of one-byte samples has its own loop, which reads 8
  samples at a time. It is the format for a fast on/off signal, so booleans need no
  method of their own.
- zstd stays out. It reads slower on the signals that matter, and it packs a noisy
  sensor 1.2 times where a list packs it 2.9 times.

### 3.1 Format version 5

A packed segment is a block stream of version 1 (RFC 0121 §5.1), so its trailers, its
checks, and its padding stay as they are. The stream holds the packed blocks back to
back, zeros, and a table that ends the last block:

| Structure | Offset | Size | Type     | Meaning                                                                   |
| --------- | ------ | ---- | -------- | ------------------------------------------------------------------------- |
| Entry     | 0      | 4    | `uint32` | Stream offset of the packed block. The last entry holds only the end      |
| Entry     | 4      | 1    | `uint8`  | Method                                                                    |
| Entry     | 5      | 1    | `uint8`  | Width of an index in bits: 1 to 13 for a list, also of one value, else 0  |
| Entry     | 6      | 2    | `uint16` | Runs, or values in the list                                               |
| Footer    | 0      | 8    | `uint64` | Raw length `n` in bytes. The `ceil(n / 65,536) + 1` entries end before it |

- **Pointers do not change**: A pointer into a packed segment keeps the offsets of the
  raw samples, as with version 2. So a rewrite changes no pointer, and block `k` of the
  table holds the raw bytes from `65,536 k`.
- **Inside a block**: Bits fill each byte from the lowest. Runs hold all values, then
  all positions. A list holds its values, then the indexes. Steps start with 24 bytes
  for each group: the first sample and the smallest step (8 bytes each), the offset of
  the bits of the group in the block (`uint32`), their width (`uint8`, at most 56), and
  3 zero bytes. The bits hold each step less the smallest.
- **One small read finds a block**: The footer and the last 511 entries are in the last
  4 KiB of the stream, which covers a segment of almost 32 MiB. A reader of a longer one
  makes a second read for the entries that it needs. It keeps both until it reads
  another segment, as it keeps the table of version 2.
- **The method is in the table**: So a read takes a raw block straight into the result,
  as on `main`. With `--check-reads` it costs one more copy than on `main`: the block
  crosses a trailer, so the reader checks two stored blocks in its own buffer first.
- Version 3 stays reserved for struct storage (RFC 0121 §5.9).

### 3.2 Which segments

Each sealed segment with 2 live blocks or more whose samples take 1, 2, 4, or 8 bytes. A
clock is first tried as progressions, and packed when that does not halve it. Both are
one try, so a clock gets its Kept record only when both fail. A clock that repeats a
stamp, which only `core/v0.62.0` stored, stays raw (RFC 0121 §5.1), because the search
in a packed clock needs stamps that rise. UUIDs, strings, bytes, and JSON stay raw,
since no method takes them, and so does video, which is compressed already.

Progressions stay because they beat packing for a clock whose stamps are even inside
each write. A 1 kHz clock with 40 stamps a write takes 1.7 MB as progressions and 7 to
11 MB packed, from 33.6 MB raw. Without them, that clock and one noisy `float32` sensor
of §4 would take about 1.7 to 2.2 times the space.

A segment with more pointers than one log entry takes stays raw too, as no Replace can
name it. The limit is about 100,000 pointers, and a segment seals at 4,096.

### 3.3 The background job

- **Sample first**: A try packs 64 blocks spread evenly over the segment, in memory. It
  goes on only when they shrink by a fifth. So noise costs 4 MiB of reads, not a copy of
  1 GiB.
- **One copy**: The job then reads the segment once and writes the packed one, under the
  Create and Replace of RFC 0121 §5.6. A copy that passes four fifths of the raw size
  stops there, and the try has failed: the sample can miss noise. An old file
  (version 0) goes straight to a packed segment, in the pass that copies it anyway.
- **A failed try is marked**: The Kept record means "do not try this segment again", now
  for any sealed segment and not only for a clock. Its bytes do not change.
- **Pace**: The job starts at the 16 MiB/s of reads that all background work shares. A
  Core that stores more than that would fall behind for good. So that limit grows with
  the raw bytes that wait and have room: `16 MiB/s × (1 + waiting / 16 GiB)`, and at
  most 64 MiB/s, which 48 GiB reach. A second limit lets about 4 new files through each
  second, and grows by the same factor, to 16. A copy that frees space does not wait for
  it. A packed copy does, since each one syncs a file beside the live writes. On the Mac
  of §4, a live write beside a pack at 16 or 64 MiB/s is as fast as on `main`. The p99
  of 1 channel is 7 to 8 ms, and 6 to 10 ms alone. That of 32 channels is 11 to 13 ms,
  and 10 to 13 ms alone.
- **Two settings**: `--background-disk-rate` sets the most that the limit grows to, in
  megabytes a second, for a spinning disk or a Core that always takes in more. Its
  default of 64 is 5 % under the 64 MiB/s above, and one under 16 MiB/s also lowers the
  start. `--no-compression` is a way out if the format has a fault in the field. New
  segments then stay raw, and wait under the bound below until a start without the flag
  packs them. What a delete leaves of a packed segment is still packed again.
- **Room**: The job packs a segment only when four fifths of its raw size fit in the
  free space above twice the disk reserve. Today only the copy of an old file that frees
  too little space waits for room, by its whole size, and it ends the pass. So the room
  becomes an option of its own. A segment with no room does not end the pass, since a
  later one can be smaller. A disk that stays below that space packs nothing until a
  delete makes room.
- **The wait has a bound**: A segment that waits for its try stays in the head, which a
  switch writes and a start reads. So the records of the segments that wait take at most
  16 MiB, the limit that RFC 0121 §5.3 gives to unheld open segments. Each Seal wakes
  the job. It adds these records up at the start of each pass and again after each
  segment, tried or not, so a disk with no room for any try keeps the bound too. Past
  the limit it logs a Kept for the segment with the most pointers, then for the next,
  until the rest fits. Those segments go to a part and stay raw for good. The Kept is in
  the log, so a replay finds the same candidates. The bound does not reach a key that a
  delete removes while other data uses its clock: the state refuses each Kept and
  Replace of it, and it stops growing.
- **One at a time**: Today the job asks the state for every candidate at once, and
  commits wait for that answer. Now it asks for the segment that waits longest, and the
  state keeps the ones that wait by their number of pointers. With 240,000 of them, the
  next one takes 2.5 µs, and the 1,024 with the most pointers 0.1 ms. No choice depends
  on the order of a map (RFC 0121 §7).
- **What the bound costs**: A recording without a break has one pointer a segment, which
  is 68 bytes of records, so 16 MiB hold about 240,000 segments. Only two stores meet
  the bound: one that takes in more than 64 MiB/s for good, and one whose disk stays too
  full to pack. Segments cut into 4,096 pointers meet it at 113.

### 3.4 Deletes

A delete cuts pointers, as today. The job then unpacks the live samples and packs them
again when one of two tests passes the threshold of RFC 0121 §5.6:

- the dead share of the raw bytes up to the end of the last live sample;
- the share of the file that the live samples would free where packing saves nothing.
  Their raw size alone would name a small packed file for good, since the padding and
  the table of its copy take more.

Only the footer holds the raw length, and the state reads no file, so a cut at the end
alone waits for the second test. The copy stays at version 5, also when it no longer
saves a fifth. A raw copy would take more space than the packed one, and each block
still follows rule 4 of §2. This differs from version 2, which is never compacted: a
packed segment can hold four fifths of its raw size, too much to leave until the whole
segment is dead. Today the state rewrites only segments of the version that new ones
get, so version 5 gets a test of its own there. The preview of a delete uses it too. The
preview and the sizes in the Console take the live share of the raw bytes from the bytes
on disk, so they are estimates. A raw segment that still waits counts at its raw size,
so there the preview shows less than the delete frees in the end.

### 3.5 Checks and repair

The trailers cover the stored bytes, so `--check-reads` checks a block before it is
unpacked. The check pass reads only old files. An unpack checks every offset, count, and
width that it reads, and returns `ErrCorrupt` for a bad one, so a damaged block never
reads past its memory.

`synnax repair` treats version 5 as it treats version 2, and unpacks the stamps of a
packed clock where it needs them. When a bad frame of the log loses the Create and the
Replace of a packed file, repair sets that file aside and lists it. The raw segment
stays when its file is still there. If not, its samples leave the channel, as those of a
clock do today (RFC 0121 §6.0). Repair also sets aside a packed file whose Create holds
and whose Replace it skips: no head can name a packed segment without samples.

### 3.6 Upgrade and undo

No stable release writes segments yet: v0.63 is the first. A binary refuses a format
version that it does not know, so the version must be readable one release before it is
written. When packing ships in v0.63, that holds by itself. When v0.63 ships first, the
reader (phase 1) goes out one release before the writer (phase 2). No release waits for
either. The undo from v0.63 to v0.62 is that of RFC 0121 §9.0.

The reader must also accept what a writer leaves in the log and in a head. The state
refuses each of these today, so without them a Core does not start after an undo to the
reader's release. Phase 1 pins each with a spec:

- a Replace of version 1 by 5;
- a Kept of any sealed segment, and its flag in a head, which only a clock can have;
- a pointer that ends past the stored length of a version 5 segment, in a Replace and in
  a head. It keeps raw offsets, and only version 2 may do so today.

The sizes in the Console read raw offsets as file bytes for each version but 2, so phase
1 also gives them the live share of §3.4. An older release than the reader's refuses the
version, so it does not start.

A segment whose record a checkpoint part holds is no candidate of a rewrite (RFC 0121
§5.6). So a store that ran v0.63 without packing keeps the segments that its parts hold
raw, and each clock that it marked Kept.

## 4 Results

A prototype of §3.0 to §3.3 in Cesium, 4 million samples a channel, data in memory, on
an M3 Max at a load of 8 to 10 on 16 cores. The sensor is made up: a slow wave with
noise, through a converter.

| Signal                              | Raw   | Packed  |
| ----------------------------------- | ----- | ------- |
| Clock with jitter                   | 32 MB | 9.6 MB  |
| Noisy sensor, `float32`             | 16 MB | 5.8 MB  |
| Valve that moves each 5,000 samples | 4 MB  | 0.07 MB |
| Noise, `float32`                    | 16 MB | 16 MB   |

| Read                                          | Readers | Raw     | Packed  | Change |
| --------------------------------------------- | ------- | ------- | ------- | ------ |
| Python client, sensor and times, 1 M samples  | 1       | 5.6 ms  | 5.6 ms  | -1 %   |
| Python client, sensor and times, 1 M samples  | 8       | 15.0 ms | 15.3 ms | +2 %   |
| Python client, sensor and times, 4 M samples  | 1       | 18.5 ms | 18.6 ms | +1 %   |
| Python client, sensor and times, 4 M samples  | 8       | 68.5 ms | 56.3 ms | -18 %  |
| Python client, sensor and times, 10 k samples | 8       | 1.7 ms  | 1.9 ms  | +10 %  |
| Inside Cesium, sensor and clock, 4 M samples  | 1       | 4.4 ms  | 5.4 ms  | +24 %  |
| Inside Cesium, sensor only, 4 M samples       | 1       | 1.9 ms  | 2.6 ms  | +38 %  |
| Inside Cesium, sensor and clock, 4 M samples  | 8       | 1.9 ms  | 1.8 ms  | -6 %   |

The noise channel, whose samples are not packed, moved by -9 % to +8 % at the client, so
the client numbers hold no cost that this test can see.

The clock above has jitter. A steady clock is progressions on both sides, which leaves
the sensor as the whole difference. There, a read of the sensor inside Cesium took 65 %
longer with 1 reader, the worst case. At the client, reads took -1 % to +6 % longer,
except 1 M samples with 8 readers: +18 % in the first test, and -0.1 % at the median of
27 more rounds.

Phase 2 at the Python client, on the same Mac and on a 2017 Intel Xeon: a Core that
packed its own files against one with raw files, at the median. The clock is steady or
has jitter, and a clock with jitter is packed too. These reads take the sensor and its
times. A dash is a read that was not measured.

| Read                  | Clock  | Mac, 1 reader | Mac, 8 | Intel, 1 | Intel, 8 |
| --------------------- | ------ | ------------- | ------ | -------- | -------- |
| 1 M samples           | Steady | +2 %          | -1 %   | +4 %     | +4 %     |
| 1 M samples           | Jitter | -5 %          | -2 %   | +2 %     | -1 %     |
| 4 M samples           | Steady | +4 %          | 0 %    | +6 %     | +3 %     |
| 4 M samples           | Jitter | +1 %          | -      | +5 %     | -1 %     |
| 4 M samples, streamed | Steady | +2 %          | -2 %   | +5 %     | -1 %     |
| 4 M samples, streamed | Jitter | +1 %          | -2 %   | +8 %     | -1 %     |
| 10 k samples          | Steady | +3 %          | -1 %   | -        | -        |
| 10 k samples          | Jitter | -             | -      | -1 %     | +1 %     |
| One sample            | Steady | +2 %          | +1 %   | -        | -        |
| One sample            | Jitter | -             | -      | 0 %      | -        |
| Time lookup           | Steady | -5 %          | 0 %    | 0 %      | +2 %     |
| Time lookup           | Jitter | -3 %          | -25 %  | -2 %     | -        |

These take the samples only:

| Read         | Clock  | Mac, 1 reader | Mac, 8 | Intel, 1 | Intel, 8 |
| ------------ | ------ | ------------- | ------ | -------- | -------- |
| 1 M samples  | Steady | +5 %          | -2 %   | +1 %     | +1 %     |
| 1 M samples  | Jitter | -2 %          | -5 %   | +8 %     | +3 %     |
| 4 M samples  | Steady | +8 %          | -1 %   | 0 %      | +4 %     |
| 4 M samples  | Jitter | +8 %          | -10 %  | +1 %     | -2 %     |
| 10 k samples | Steady | -3 %          | -10 %  | +2 %     | +6 %     |
| 10 k samples | Jitter | +2 %          | +1 %   | +2 %     | 0 %      |
| One sample   | Steady | 0 %           | -1 %   | +1 %     | +3 %     |
| One sample   | Jitter | -2 %          | -4 %   | +5 %     | 0 %      |

No read passes its limit. The noise channel, whose samples stay raw, moved by -8 % to +2
% on the Mac and by -1 % to +1 % on the Xeon. In the time lookup by 8 readers with
jitter, it moved by -26 % on the Mac, so the -25 % there is no gain.

Inside Cesium, a read of 1 M samples and their times on the Xeon took 38 % longer with 1
reader and 7 % with 8, about 1 ms.

The speed of packing comes from another `float32` sensor, which packs to about two
thirds of its size and not to one third. One core of the Mac packs 288 MiB of it a
second, and one of the Xeon 182 MiB. A clock with jitter goes at 518 and 301 MiB. So at
the usual 16 MiB/s, packing takes about 6 % of a core on the Mac and 9 % on the Xeon.

Inside Cesium, with 1 reader and with 8, a packed read takes at most 5 % more bytes of
memory than a raw one, and no more allocations. A time lookup takes less than 100 bytes
in both.

## 5 What this RFC does not cover

- Compression between the Core and its clients, which is SY-4790.
- Segments that are still open. The newest samples stay raw until their segment seals.

## 6 Implementation phases

| Phase | Scope                                  | Touches                                                                                                                                                                                                                         | Depends on |
| ----- | -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Read and repair packed segments        | `cesium/internal/pack`, `cesium/internal/segment`, `cesium/internal/read`, `cesium/internal/state`, `cesium/internal/log`, `cesium/internal/recovery`, `cesium/internal/files`                                                  | -          |
| 2     | Pack sealed segments in the background | `cesium/internal/rewrite`, `cesium/internal/state`, `cesium/internal/segment`, `cesium/internal/read`, `cesium/internal/remove`, `cesium/internal/recovery`, `cesium/internal/store`, `cesium`, `core/pkg/storage`, `site/docs` | 1          |
