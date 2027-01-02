# 120 Channel storage and time

- **Author**: Emiliano Bonilla
- **Date**: 2026-11-19
- **Related**: [RFC 0081 - Typed devices](0081-typed-devices.md)

## 0 Summary

A channel today has one data type and one index channel for life. This RFC removes the
index channel from the user model and lets a channel change its data type. Storage keeps
time in **clocks**: stamp series that it picks and that no user sees. A writer sends
time under the reserved key `"time"`, and it may declare at open the groups of channels
that share one time. Storage gives each group a clock, continues the clock that the
group's channels used last, and moves a script's channel that often pauses to a clock of
its own. Each series names its clock, and a series whose type differs from the stream's
agreed type carries a 1-byte type code. Every frame the Core sends holds the time of its
data, unless the request marks a key untimed. A reader gets a channel's time with
`frame.time(channel)`, and calculation inputs on two clocks pair by sample time. Each
index channel becomes a clock at the upgrade, and the entry of a task links a port to a
channel. Each code cite is at `main` commit `715fdee9d7f`, unless the text names a tag.

## 1 Motivation

- **The index channel does five jobs**: It is a time column, a shared position space, a
  write group, a time source, and a fixed reference on the channel record. Users must
  create it first and write it with every channel of its group in each frame
  (`cesium/writer_group.go:1091-1157`).
- **A type change breaks every stream**: The frame codec of `core/v0.62.0` fails the
  encode of a series whose type differs from its key's
  (`core/pkg/distribution/framer/codec/codec.go:625-643`), and its TypeScript cache
  drops every block of the channel (`client/ts/src/framer/cache/store.ts:488-507` at
  that tag).
- **No series names its time source**: In `core/v0.62.0`, Pluto swaps a channel for its
  index channel (`pluto/src/telem/aether/remote.ts:247-256`), and calculations pair
  inputs by arrival (`site/docs/src/pages/reference/channels/calculated.mdx:202`).
- **Task configs copy channel facts**: The Console creates channels and their `_time`
  indexes (`console/src/platform/task/channels.ts:38-43`).

## 2 Vocabulary

- **Clock**: The stamps that storage keeps for one time group. It has a `uint32` key
  from the clock counter (§4.0) and no Core record. No user surface shows a clock or its
  key. Key 0 means no clock.
- **Time group**: The stored channels of a writer that share one time (§4.8). A writer
  declares its groups at open, or it has one group of all its stored channels.
- **Time series**: The stamps of a clock, a `timestamp` series under the clock key.
- **Pause**: A frame that holds no sample of a channel of an adaptive group. The
  channel's next sample starts a new pointer on the same clock.
- **Declared type**: The `data_type` on the channel record: the type of new writes.
- **Agreed type**, **agreed clock**: The defaults that both sides of one codec state
  hold for a key. A **steady-state** frame holds only series that match both, and the
  time series of each clock that a timed key of its data names (§4.5). A frame that
  leaves out a key of the state, requested or declared, takes the keyed form, as today.
  `untimed_keys` belong to the request and never to a codec state.

## 3 Principles

1. **Information is stored once**: No channel record, task config, or client holds a
   clock key. Cesium records type and clock per segment. The one exception is the
   retired index table (§4.10): the key and path of each index record that the upgrade
   retires, kept until that key times no data, and shown by no API, search, or ontology.
2. **No new work per sample in the codec**: Every codec cost is per frame or per series,
   and a steady-state frame does not grow by one byte.
3. **One side picks a default, the other reads the wire**: Two reads of a record that
   can change never have to agree.
4. **Fail loud**: An unknown type code, flag bit, or codec version is an error, and so
   is a write whose time does not fit its groups. No reader falls back to alignment
   alone.
5. **Any type change is legal**: Every reader accepts mixed types; the Core never casts
   stored or streamed data. An export to another system converts to that system's
   declared type.
6. **A fast input never waits on a slow one**: The live wait budget is 0.

## 4 Design

### 4.0 Clocks

A clock is a key under which Cesium stores stamps (RFC 0121). Storage picks it when a
writer opens. No channel record, task config, or client library keeps it.

- **One clock per group**: Cesium gives each time group of a writer one clock at open
  (§4.8). The open response lists the clock of each group, in order. The framer and the
  client libraries use the list to place time series on the wire; no user surface shows
  it.
- **Continuation**: For each group, Cesium takes as candidates the clock of the newest
  segment of each key of the group, from memory or from the newest part record (one part
  read per key). When an open session holds that clock, the key's newest open segment on
  a clock that no session holds stands in. It drops a candidate that is a key of the
  group, one that an open session holds, one that another group of the same open took,
  and one whose last stamp is not before the writer's start. The group with the most
  keys on one candidate picks first, and on a tie the earlier group of the open. Each
  takes the candidate that the most of its keys name, then the one with the latest last
  stamp, then the lowest key. With no candidate left, it leases a new key. Each key of
  the group on another clock moves to the chosen clock once, with one new segment. So a
  task restart, a changed config, a task copy, and a `client.write` loop keep one clock.
- **One session per clock**: A clock has at most one live open session that holds its
  claim (RFC 0121 §5.8); until Phase 50 a `Bounded` session of an index shares it. A
  `time_of` session only pins the clock of its source's stamps and holds no claim on it,
  so the source's next open still continues that clock. A second writer of the same
  channels at once gets a new clock. A key moves between sessions only through a handoff
  (§4.8).
- **Takeover**: A session takes over the open segment of a continued clock, and of each
  key on it, once the earlier commits are durable, and appends at the committed length
  (RFC 0121 §5.8). At a handoff on one clock the new holder takes over at once, with the
  old holder's records that are not yet queued ahead of its own, so nothing waits.
- **Stretches**: A session takes one alignment number per clock. A clean next session
  that opens with a start and whose first stamp comes less than 1.5 steps after the
  clock's last stamp continues the stretch of its clock (RFC 0121 §5.7). So a loop of
  `client.write` calls draws one line and takes no new number, and a task stop still
  breaks the line, as it does today (`pluto/src/vis/line/aether/draw.ts:117-123`).
- **Pauses**: A pause costs one pointer on the clock. In an adaptive group, the keys
  that reach P pauses (64) together, with one last present frame, move to one clock in
  the `Write` that holds them, which makes the files of the move, and move back at the
  next open (§4.8). A move reuses a clock that a segment of one of those keys names,
  with the drop rules of continuation, and takes over its open segments. The session
  keeps the segments that the keys leave until it closes (RFC 0121 §5.4).
- **End of a clock**: A clock lives while a kept segment of a key names it. When a
  channel delete removes the last such key and no session holds the clock, the Core adds
  the clock to the storage delete when it has no record, and the same log entry holds
  the clock's Intent (RFC 0121 §4.1). A range delete that leaves no live pointer on a
  clock in its range adds the clock's Tombstone over that range, and a range delete that
  leaves a clock with no user ends it in the same entry, a retired index clock included.
  No rule reads a key range, since channels and clocks share one counter from Phase 50
  (RFC 0121 §4.1). `Keys` marks each clock, and the Core counts a clock as accounted
  for. The Core never deletes a key on the absence of its record; a clock never has one.
- **Key ranges**: A channel's local key stays below 2^20 until Phase 50
  (`core/pkg/distribution/channel/counter.go:57`, checked at `:104-106`), because a v2
  channel record cannot hold a larger one. From Phase 24, clock keys come from their own
  counter below `0xFFF00000`. It starts above the host's lease (`0x00200000` for host
  key 1), or above the largest key below `0xFFF00000` that the table or storage holds
  when that is higher (RFC 0121 §4.1), since a Core from a cluster before 0.61 can have
  another host key and hold keys on other leases. Cesium takes keys in leases of 256
  through an open option (NEW), so no counter write sits on the commit path. The Core
  takes the next lease at half of the current one, so an open seldom waits on the
  metadata store, as the pointer log reserves ahead (RFC 0121 §5.2). An open whose new
  clocks need more keys than the lease has left takes one lease of max(256, demand) at
  once and waits for it, the only case in which an open waits, so a writer with one
  group per tag or message opens at its first start. An open fails with the metadata
  store's error only when the store fails, as on `main`. A restart loses at most the
  unused keys of the current lease and all of the next: 384 keys with leases of 256. The
  free keys of today sit at `0xFFF00000` and up, and their counter still serves virtual
  channels, such as signals and calculation outputs. The v3 record of Phase 50 stores
  `key` whole and drops `leaseholder` and `local_key` (RFC 0119 §4.0); from then one
  counter serves both, above the largest key issued below `0xFFF00000`, and it never
  enters the free range. So no value is both a channel and a clock. The Core raises a
  warning status at half of the clock range, and at its end an open that needs a new
  clock fails with a typed error. Storage makes a clock only when continuation finds
  none, and one new clock per second lasts 136 years.
- **Index keys become clock keys**: The key of each index channel of today becomes the
  key of its clock, so stored data, stored positions, and frames keep their numbers.

### 4.1 The series clock field

Phase 6 landed this field (PR #7936): `Series.Clock` is on `main` in Go
(`x/go/telem/series.go:52`), TypeScript (`x/ts/src/telem/series.ts:171`), Python
(`x/py/x/telem/series.py:299`), C++ (`x/cpp/telem/series.h:151`), and the proto
(`x/go/telem/pb/frame.proto:28`). The cites in the table are at `core/v0.62.0`.

Each `Series` gains one field: the key of the clock that timed it. 0 means no clock. The
data type stays the `DataType` string in memory.

| Language   | Field   | Type            | Notes                                                                                                                               |
| ---------- | ------- | --------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| Go         | `Clock` | `uint32`        | Fills the 4 bytes of tail padding: fields sum to 68 bytes, the struct stays 72 (`x/go/telem/series.go:33-47`). A spec pins the size |
| TypeScript | `clock` | `number`        | `x/ts/src/telem/series.ts:82-90`, `:174-186`                                                                                        |
| Python     | `clock` | `int`           | On `Series` and its payload                                                                                                         |
| C++        | `clock` | `std::uint32_t` | `x/cpp/telem/series.h:83-144`; every copy, move, and protobuf path carries it                                                       |

The framer sets the field: the writer from the clock of each key, the iterator from the
segment's clock. Clock keys stay off documented surfaces only: the JSON and msgpack
forms carry `clock`, and the Python `Series` leaves it out of its repr. While a channel
has an index channel, its clock is that index key. A client never sets it: a data series
names no clock on the write wire (§4.8).

### 4.2 The frame codec

Phases 5, 8, and 10 landed this codec (PRs #7906, #7949, and #7956): `DataTypeCode` is
on `main` (`schemas/x/telem.oracle:168`), with the extension flags and override kinds
(`core/pkg/distribution/framer/codec/agreement.go:25-31`) and the encoder
(`codec.go:665-702` on `main`). In this section "today" is the codec of `core/v0.62.0`,
and each other `codec.go` cite is at that tag.

Today both sides of a stream build a codec state from channel records: a sorted key list
and one data type per key (`codec.go:35-42`, `:227-236`). A 4-byte sequence number in
each frame names the state. Bit 7 of the flags byte is reserved, and every decoder of
`core/v0.62.0` rejects it (`codec.go:854-859`, and the same in the three clients).

**The layout**: Byte order is little endian. K is the count of unique keys the request
named.

| Order | Bytes  | Field                                                               | Present when                                        |
| ----- | ------ | ------------------------------------------------------------------- | --------------------------------------------------- |
| 1     | 1      | flags                                                               | always                                              |
| 2     | 4      | sequence number                                                     | always                                              |
| 3     | 1      | extension flags                                                     | flags bit 7                                         |
| 4     | K      | agreed type codes, one per requested key, in key order              | `typesDeclared`                                     |
| 5     | 4 + 4N | count N, then the N declared clock keys, ascending                  | `clocksDeclared`                                    |
| 6     | 4      | shared length, a sample count                                       | `equalLens`                                         |
| 7     | 16     | shared time range                                                   | `equalTimeRanges` and not `timeRangesZero`          |
| 8     | 8      | shared alignment                                                    | `equalAlignments` and not `zeroAlignments`          |
| 9     | 4      | ordinal of the first series that has an override                    | `overridesPresent`                                  |
| 10    | 4      | series: key                                                         | not `allChannelsPresent`                            |
| 11    | 1      | series: override kinds                                              | the series ordinal equals the next override ordinal |
| 12    | 1      | series: type code                                                   | kinds bit 0                                         |
| 13    | 4      | series: clock key                                                   | kinds bit 1                                         |
| 14    | 4      | series: ordinal of the next override, `0xFFFFFFFF` for none         | with field 11                                       |
| 15    | 4      | series: length (a sample count, or a byte size for a variable type) | not `equalLens`                                     |
| 16    | n      | series: data                                                        | always                                              |
| 17    | 16     | series: time range                                                  | not `equalTimeRanges`                               |
| 18    | 8      | series: alignment                                                   | not `equalAlignments`                               |
| 19    | 4      | series: alignment multiple                                          | `multiplesPresent`                                  |

Fields 10 to 19 repeat for each series. The ordinal of a series is its position in the
frame, from 0. Fields 1, 2, 6 to 8, 10, and 15 to 19 are the layout of today
(`codec.go:576-610`, `:750-776`), and a frame with bit 7 clear is the frame of today. An
override sits before the length, so a decoder knows the type before it reads data.

| Byte      | Bit       | Name               | Meaning                                                     |
| --------- | --------- | ------------------ | ----------------------------------------------------------- |
| flags     | 0 to 6    | as today           | unchanged (`codec.go:349-357`)                              |
| flags     | 7         | `extended`         | the extension flags follow the sequence number              |
| extension | 0         | `typesDeclared`    | field 4 is present                                          |
| extension | 1         | `overridesPresent` | field 9 is present                                          |
| extension | 3         | `clocksDeclared`   | field 5 is present                                          |
| extension | 2, 4 to 6 | reserved           | none                                                        |
| extension | 7         | reserved           | one more extension byte                                     |
| kinds     | 0         | `type`             | a type code follows. It covers this series only             |
| kinds     | 1         | `clock`            | a clock key follows. It becomes the agreed clock of the key |
| kinds     | 2         | reserved           | the constant-step form of a time series (PR #6147)          |
| kinds     | 3 to 7    | reserved           | none                                                        |

**Agreement:**

- **Agreed type**: The encoder reads the declared type of each key once per state, as
  today (`codec.go:262`, `core/pkg/api/channel/channel.go:151-157`). It sends one type
  code per key in its first frame under each sequence number. The decoder stores them
  and reads no channel record. The agreed type never changes inside a state.
- **Agreed clock**: None at the start of a state. The encoder writes a clock override
  when a series' clock differs from the agreed clock of its key. The override sets the
  agreed clock at once: it reaches its own series and every later series of that key in
  the frame. A golden frame pins the reach in all four languages.
- **Declared clocks**: A time series travels under its clock key, which a request need
  not name (§4.5, §4.8). The codec takes no untimed set: the relay, the iterator, and
  the record filter drop a time series that only untimed keys name, and the encoder
  keeps each time series that a series in the frame names. The list that a frame needs
  then holds the key of each time series in the frame that the request did not name, and
  a key stays in it only while the frames that hold a series on its clock hold its time
  series. A change to a request's keys swaps the encoder's state when the relay applies
  it, not when the transport decodes it, and a change of its `untimed_keys` swaps no
  codec state. So a stream that carries no time series declares nothing, and its frames
  stay the frames of today. The encoder sends the whole list in field 5 when it differs
  from the list of the state, and it becomes the list of the state; N can be 0. A list
  applies to the frame that holds it. A state's key list is the sorted, unique union of
  the requested and the declared keys in all four codecs, and `allChannelsPresent`
  compares with it. A declared key has the agreed type `timestamp` and is its own agreed
  clock. It takes no type and no clock override; the override chain can sit on it for
  another kind.
- **Sequence numbers**: Only a client request that lists keys makes a state and a
  sequence number (`core/pkg/transport/grpc/framer/handler.go:148-151`,
  `core/pkg/transport/http/framer/codec.go:269`). The Core never adds a key to a
  request, so a client key change cannot race a clock change: a list or an override
  changes only the state that its frame names.
- **Type override**: A series whose type differs from the agreed type carries its type
  code. The agreed type does not change: one read frame can hold both types of a key.
- **`int64` and `timestamp`**: The two count as equal in all four encoders, and the
  decoder labels the series with the agreed type. Go and C++ do so today
  (`codec.go:633-635`, `codec.cpp:143-147`); TypeScript and Python change.
- **In step**: Each agreed value was sent in an earlier frame of the same sequence
  number, and every transport delivers frames in order. The encoder commits its agreed
  values and its list only when the whole frame is valid; on an encode error it commits
  nothing. A decoder that fails drops the state.

**Rules:**

- `equalLens` is set only when no series in the frame has a variable type, by the type
  each series has.
- An alignment is an identity for pairing, never an order in time: the alignment counter
  of RFC 0121 covers the whole database, so a backfill takes a higher number than data
  that follows it in time. The encoder sorts by key and keeps the producer's order
  within a key. It no longer sorts by alignment (`codec.go:119-127`).
- Two adjacent series of one key merge only when their alignments are contiguous, as
  today (`codec.go:425-432`), and their clocks and types are equal.
- The codec is stateful per stream, so nothing stores its frames. A stored frame uses a
  form with no stream state, such as the Driver spool, whose segment header holds the
  types (RFC 0113 §3.3).
- A decoder rejects: a set reserved bit, extension flags of 0, kinds of 0, a next
  ordinal not above the current one, an override still pending at the end of the frame,
  a second type declaration for a state, a frame for a state that has no declaration,
  type code 0 or an unknown code, a variable type under `equalLens`, a clock list that
  is not ascending or holds a requested key, and bytes after the last series.
- Every decoder checks that N is at most the bytes left divided by 4, computed with no
  overflow, before it allocates for the clock list. The decode limit runs after the type
  is known (`codec.go:895-906`), and each declared clock counts `SeriesOverhead` against
  it.
- The writer service, not the codec, judges a write: it rejects a type that differs from
  the session's type of the key (`core/pkg/service/framer/writer/validator.go:139-152`)
  and a time series under a key that is not one of the session's clocks. A calculation
  session is exempt from the clock check (§4.5).

**Worked example**: A request names keys 6 (`float32`) and 8 (`uint8`, no clock). Clock
5 times key 6. The first frame of state 1 holds 2 samples per series, and the series of
key 6 is `float64`. Time ranges and alignments are zero. The frame is 68 bytes:

```
BF                       flags: bits 0 to 5, and bit 7
01 00 00 00              sequence number 1
0B                       extension: typesDeclared, overridesPresent, clocksDeclared
09 01                    agreed types of keys 6 and 8: float32, uint8
01 00 00 00 05 00 00 00  declared clocks: 1 key, clock 5
02 00 00 00              shared length: 2 samples
01 00 00 00              first override: series 1
E8 03 00 00 00 00 00 00  series 0, key 5, data: 1000
D0 07 00 00 00 00 00 00                         2000
03                       series 1, key 6, kinds: type and clock
0A                         type code 10, float64
05 00 00 00                clock 5
FF FF FF FF                next override: none
00 00 00 00 00 00 F0 3F  series 1 data: 1.0
00 00 00 00 00 00 00 40                 2.0
01 00                    series 2, key 8, data: 1, 0
```

The next frame, with `float32` on key 6, is `3F 01 00 00 00 02 00 00 00` and 26 data
bytes: the layout of today for keys 5, 6, and 8.

**Type codes**: One Oracle enum, `DataTypeCode` in `schemas/x/telem.oracle`, with
integer values in the form of `Concurrency` (`schemas/x/control.oracle:23-30`). The wire
and Cesium segments use the same list. A code never changes once a stable release ships
it.

| Code | Type                             | Code | Type        | Code | Type                   |
| ---- | -------------------------------- | ---- | ----------- | ---- | ---------------------- |
| 0    | unknown, never valid on the wire | 6    | `int16`     | 12   | `uuid`                 |
| 1    | `uint8`                          | 7    | `int32`     | 13   | `string`               |
| 2    | `uint16`                         | 8    | `int64`     | 14   | `bytes`                |
| 3    | `uint32`                         | 9    | `float32`   | 15   | `json`                 |
| 4    | `uint64`                         | 10   | `float64`   | 16   | `boolean`              |
| 5    | `int8`                           | 11   | `timestamp` | 255  | reserved: a wider code |

Codes 17 to 254 are free. The list holds data types only; an encoding takes a flag.

**Cost:**

| Frame                                                        | Extra bytes                                               | Extra work                                                                                                  |
| ------------------------------------------------------------ | --------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Steady state                                                 | 0                                                         | Encoder: a few predictable tests per frame, 1 XOR and 1 OR per series. Decoder: one 4-byte store per series |
| First frame of a state                                       | 1 + K, 4 + 4N, and 4 + 9 per data series that has a clock | once per state                                                                                              |
| One type override                                            | 5 + 6 = 11                                                | on each frame that holds the series, until the next state                                                   |
| One clock move                                               | 5 + 9 + 8 = 22 for one channel on one clock               | once; the next frame is steady                                                                              |
| One key on two clocks in one frame                           | 5 + 9 + 12 = 26, then 9 for the shorter list              | a read across a clock move                                                                                  |
| A clock whose timed and untimed keys come in separate frames | 9 for field 5 on each such frame                          | the declared list leaves and enters again, since the codec keeps no untimed set                             |
| Worst case per series                                        | 10 (46 against 36 today)                                  |                                                                                                             |

**Versions**: The first frame of every state is the handshake, on every transport.

A pair of mixed codecs fails at that first frame: the older side refuses bit 7, and the
newer side names the older codec. A writer closes in the same way.

Nothing is decoded in a mixed pair, and no fallback exists. The media type does not
change. The WebSocket server reports a closed stream in place of the decode error text
(`freighter/go/http/stream.go:151-174`); gRPC carries the text.

### 4.3 Protobuf, JSON, and msgpack

These forms hold no state, so each series describes itself. `data_type` is already a
string per series (`x/go/telem/pb/frame.proto:22-29`). `Series` gains
`uint32 clock = 6`. JSON and msgpack carry `clock` and leave it out when 0 (in Go,
`omitzero`, since `encoding/json/v2` keeps a 0 under `omitempty`). The Go
`Frame.EncodeMsgpack` writes each series by hand, because the library's zero test boxes
the value, an allocation per series; a bare `Series` uses the library. The gRPC `buffer`
fields carry the layout of §4.2 (`core/pkg/transport/grpc/framer/framer.proto:44`,
`:70`).

### 4.4 Readers

- **Pairing**: A reader pairs a data series with the time series whose key equals its
  clock, then by alignment, never by alignment alone. Exports (CSV, TDMS, Sift), the
  TypeScript cache, line plots, Python frames, and the Arc C++ `on` node change. Plot
  pairing (`pluto/src/vis/line/aether/pair/pair.ts:57-69`) adds a check that x and y
  name one clock; an XY plot across clocks pairs by time (§4.7).
- **Order**: A reader orders the stretches of a channel by time and uses alignment only
  inside one, since from RFC 0121 Phase 8 a backfill takes a higher number than later
  data, and a stream-only session or a clock move can step a stream's number down. Five
  readers compared numbers across stretches. On `main` each now compares them only
  inside one: the floor of the TypeScript cache goes by tile and time (Phase 14;
  `client/ts/src/framer/cache/store/store.ts:748-764`); the cache's join decides that a
  series comes first only inside its stretch (PR #10866, a defect fix that no phase
  holds; `client/ts/src/framer/cache/join/join.ts:141-149`); the Python frame, which
  sorted the shared alignments of a channel that skipped a session, pairs each data
  series with its own clock's time series in the data's order (Phase 9;
  `client/py/synnax/framer/frame.py:511-519`); the CSV and TDMS walks compare numbers
  only inside one stretch (Phase 19; `core/pkg/transport/http/framer/csv.go:140`,
  `tdms.go:669`); and the Arc `on` nodes, Go and C++ (Phase 9;
  `arc/go/stl/channels/channels.go:273-278`, `arc/cpp/stl/channels/channels.h:127-132`),
  compare their mark only inside one stretch, by the high 32 bits of the alignment, as
  Sift does, and mark, as a cursor, the ingest number that the program state gives each
  series of a key, taking only a series after the last one it took, so neither a re-pass
  in one cycle nor a series already taken fires again, and inside one stretch they also
  keep the alignment compare; a Reset and a rebind move the cursor to the newest
  buffered series, while the entry stamp still drops samples from before a stage's entry
  (`channels.go:372-380`). Phase 41 keeps that rule per clock. Each of those phases has
  a spec that reads across a backfill with a higher number and a channel that skipped a
  session; the `on` node specs stream an `Unstored` session, then a stored one, and fire
  on each later sample, and read a buffer of two stretches on two passes of one cycle,
  and across a Reset, and fire on each series once. RFC 0121 Phase 8 waits for all five,
  which are on `main`.
- **Reader API**: `frame.time(channel)` gives one time series per data series of the
  channel, with the same lengths, and `frame.time(series)` the times of one series: the
  time series under `series.clock` whose alignments hold the data's. Each fails when the
  frame holds no time for it, as for an untimed key. A reduced read reduces the clock
  over the same groups as the data (`x/go/telem/reduce.go:62-66`): `frame.time` of a
  `min_max` series gives the first and last stamp of each group, of an `average` series
  the mean stamp, and of a `decimate` series the first stamp. Until Phase 50 a read can
  name an index channel that is the clock of another requested key; the frame then holds
  that series once, as the time series, and the reader also shows it under the channel,
  except in a streamed frame that holds a calculated data series on that clock and no
  data series whose record names that index, so a calculation's frame adds no entry to
  it while a stream of the index alone still gets its own samples. A history read holds
  each key once per chunk, so it always shows a requested index, as `main` returns it
  beside a calculation (`core/pkg/service/framer/iterator/pacer.go:447-453`). A C++
  streamer reads no channel records, so from Phase 44 it leaves the index out of a
  streamed frame when it already gave those stamps, by their alignments. The Python and
  TypeScript readers build the rule at Phase 13 and the C++ time store at Phase 31, with
  a spec of a calculation's streamed frame built by hand, one of `["time"]` alone, and
  one of a history read of an index and a calculation on its clock. A reader keeps one
  copy of a clock's stamps per alignment range, which the cache builds at Phase 14 with
  a spec of two frames that carry one clock's stamps. Phase 44 runs those specs live. A
  channel that times itself, such as a kept timestamp channel, comes once too, and
  `frame.time` of it returns that series. Time series sit in a store of the frame of
  their own, keyed by clock, and never appear among its channels, keys, or columns. In
  C++, `x::telem::Frame` gains that store at Phase 31; until then the C++ decoder puts
  each time series among the channels under its clock key, an index key until Phase 44,
  which every Driver sink skips as a key that it does not command
  (`driver/common/write_task.h:131-133`). `frame["time"]` fails and names `frame.time`.
  `to_df()` has a `DatetimeIndex` named `time`: an outer join on time across clocks,
  with blanks, as today. A range channel has `time` (Python `ScopedChannel.time`). A
  TypeScript cache `Snapshot` has `time`, one time series per series, and the end of the
  newest sample is `end`, which `core/v0.62.0` called `time`
  (`client/ts/src/framer/subscription.ts:85`, `:99`; Phase 16).
- **Mixed types**: Series lists and frames hold more than one type in TypeScript,
  Python, and C++. A read of one series keeps its exact type. A read of a whole channel
  as one array widens by the NumPy rule (`int64` with `float64` gives `float64`), which
  loses integers above 2^53; text against numbers is an error.
- **Changes**: The TypeScript cache keeps one block per channel and tile, the one unit
  of coverage and eviction. A block holds the series of every type and of every clock,
  each clock in an alignment space of its own, and a repeated number of a clock starts a
  new space, so a type or clock change keeps history and no read loses part of a tile.
  One stamp block per clock and tile serves every channel on the clock, and floors are
  kept per clock (Phase 14). From Phase 16 the points, latest, and store caches find
  each series' stamps by its clock in place of the channel's index. The points stream,
  its pinned blocks, and its floor, and the time source of the latest cache, still
  follow the index channel until Phase 44 joins by clock, where today a channel with no
  index has nothing to draw on, takes arrival stamps, or follows no floor
  (`client/ts/src/framer/cache/points/points.ts:524-526`, `latest/latest.ts:439-442`,
  `store/store.ts:363-369`). Until then every clock is an index channel (§4.8), and the
  join refuses a series on another clock with an error status that names the channel and
  its index (`cache/join/join.ts`). From Phase 16 the cache also keeps each series'
  stretch, the high 32 bits of its Core alignment, beside its block alignment and gives
  it in the snapshot, since the block alignment counts across stretches
  (`cache/block/block.ts:60-70`). From Phase 44, which makes the first clock with no
  index channel, a block keeps the Core alignment of each sample for every clock, index
  clocks included, in place of the block alignment, which counts the stamps of an index
  that a read brings whole: one space per clock and number, ordered by time across
  numbers, as Order above says, and a repeated number with other stamps starts a new
  space keyed by its first stamp. A stream and every later read give a sample one
  alignment, since each pointer stores the alignment of its first sample and data
  follows its clock (RFC 0121 §5.7). So a channel that paused and its neighbor on the
  same clock never count different offsets, and the join's mapping from Core to block
  alignment goes (`cache/join/join.ts:45`, `:552`, `:610`). Phase 44's specs stream a
  sample and read it back with one alignment across a delete and a write into the past,
  read a paused channel and then its neighbor on the same clock and keep the first one's
  alignments, read a repeated number, and name the alignment space of reduced tiles. A
  pause leaves a gap in a key's alignments. A gap in a stream is a pause unless the
  stream reports `missed` (`core/pkg/transport/grpc/framer/framer.proto:64`, `:72`). Of
  the gaps, only a drop starts a catch-up read (Phase 15). A new member still waits for
  its first one (`cache/join/join.ts:187-188`). The cache keeps a sealed block on the
  word of the history signals only when the channel's `leaseholder` is the Core that it
  is connected to (`cache/store/store.ts:328-337`). When `leaseholder` goes (§4.0), that
  Core holds every channel, so the test goes with it. A line plot draws one line through
  a change and through a pause: from Phase 17, Pluto joins two draw operations of one
  key on one clock in one stretch, and, as before, two whose time spans touch
  (`pluto/src/vis/line/aether/draw.ts:118-123`). So an on-change channel in an adaptive
  group draws one line, with a spec, and a task stop still breaks the line. A pause move
  breaks the line once per session, between the last sample on the old clock and the
  first on the new one, and a range delete inside a stretch leaves a straight line
  across the deleted span. A TDMS export writes one column per type, and an Arc node
  converts an input per series with no recompile.
- **Pluto**: A line plot with no x channel draws y against `telem.timeOf(y)`, the time
  series of y's own series, in place of y's index channel
  (`pluto/src/lineplot/LinePlot.tsx:299-303`). `useIndexOfChannel` is gone.
- **Variable samples**: A sample, or a variable series in field 15, of 2^32 bytes or
  more fails loud instead of wrapping its `uint32` length
  (`x/go/telem/series_factory.go:141-149`, `codec.go:769-778`).

### 4.5 Time in reads and streams

A read or a stream brings the time series of every data series it returns, unless the
request marks that channel as needing no time. The reader sends no second request and
names no clock key.

- **Closed frames**: Every frame the Core sends holds, for each data series of a timed
  key, the time series of its clock for the same alignments, under the clock key, on
  every transport and encoding. A frame holds one time series for each clock and each
  contiguous range of alignments, so it can hold several. Until Phase 50, a read that
  names an index gets each stamp of it once, in the steps of the index, so the time of a
  series can lie in another frame of the read.
- **Contiguous numbers**: A read or iterator request may set `contiguous`, false by
  default. The samples of a calculation on a clock of its own then come with numbers
  that rise by one, in few series. The numbers pair the series of one frame with their
  times, and are not those of a live stream or of another read. A client sends it for a
  read whose numbers it does not keep. A cache that joins blocks by number does not. The
  cache of the newest samples sends it until a value has served samples, and then reads
  exact numbers.
- **Untimed keys**: A streamer or iterator request may list `untimed_keys`, a subset of
  its keys whose values a reader needs with no time: readouts, gauges, lights, and the
  other value displays. Staleness ages a sample from its series' time range
  (`pluto/src/vis/staleness/aether/staleness.ts:87-91`), which every series carries, so
  they need no stamps. The Core sends a clock's time series when at least one requested
  key on that clock is not untimed, and the storage iterator reads stamps only for those
  clocks. It computes that set of clocks when the key list or a key's clock changes,
  never per frame. A request that lists in `untimed_keys` a key it does not request
  fails. The API `ReadRequest` (`core/pkg/api/framer/framer.go:243-261`) takes the same
  field. The TypeScript client shares one stream across every display
  (`client/ts/src/framer/cache/streamer`), so it marks a key untimed only while every
  display that holds the key marks it. A change of `untimed_keys` takes effect at one
  point: the relay applies the new set when it applies the request, not when the
  transport decodes it, and the codec keeps its state. The response to the request is
  the ack. A demand that needs time waits for that ack, and until then a display ignores
  a series of the key that comes with no time. A read of one channel that returns a bare
  series, such as Python `client.read(tr, "temperature")`, marks its key untimed.
- **Sources**: A writer's relay frame holds the time series of each present group under
  the group's clock, and a copy under each clock that a pause move put channels on,
  which Cesium's write adds (§4.8). A `time_of` writer's relay frame holds the times of
  its samples, which are stored stamps of the source, under the clock that holds each of
  them (§4.8). The storage iterator adds, per chunk and clock, the stamps of the
  alignment ranges of its data series, within the chunk size. A reduced read reduces
  them as it does the data. The sources and the filters use one test: a time series is
  in a frame only beside a data series of the same frame that names its clock, or while
  the reader is owed the clock. An earlier frame owes a reader a clock when a data
  series that the reader keeps goes past the stamps of the clock in that frame. Only a
  writer that sets the clock and alignment of its own series, as a calculation session
  does, can send such a frame: a `time_of` writer sends each value in one frame with its
  time. The relay and each streamer keep the time series of an owed clock until they
  reach the end of that data series. A reader stops being owed the clock at that end,
  when the time series of the clock start a later domain, or when the channel of that
  data series leaves the keys of the reader or becomes untimed. The writer of a source
  streams the stamps that a `time_of` writer sends too. A streamer drops the copy that
  the `time_of` writer sends, unless it keeps a data series that names the clock. A
  client pairs a stamp with a sample by alignment, so a stamp that comes twice changes
  nothing. The encoder keeps each time series that reaches it.
- **Storage reads**: A key's clock can change between segments, so the iterator takes
  the clock per segment. Keys whose newest segment names one clock share a view. Each
  view loads its keys and every clock that their segments name in one state step: the
  clocks of segments in memory, and of segments that only a part holds, through a cache
  per immutable `Parts` (NEW). A load guesses the clocks of the last load and loads
  again only when a part names a new one. `unary.Iterator` takes its index per domain
  from the segment's clock (NEW `IteratorConfig.Index`), the freeze test runs `cut` over
  every clock slot, not slot 0 only, and the group size and the chunk probe run per
  clock. The stamps of a chunk come per clock and contiguous alignment range, by offset,
  with no search.
- **Calculations**: A calculation session stores nothing, names no clock, and takes no
  claim: its series carry the clocks of its inputs. Its relay frame holds the outputs,
  with `Clock` set to its `<name>_time` key until Phase 44 and to its clock key from
  Phase 44, the clock of its one input or named primary, or its own (§4.7), at the same
  alignments live and in history, and the time series for the same alignments. The
  calculator reads a relay stream and writes through a writer
  (`core/pkg/service/framer/calculation/transform.go:45-63`), so its outputs cannot ride
  in the input's frame. From Phase 21 that writer keeps the clock and alignment of each
  series that the calculator sets, in a calculation session only, and the free writer
  numbers and stamps every other series and clears the clock of each data series that a
  client sends (`core/pkg/distribution/framer/writer/free.go:209-228`). A spec streams a
  calculation of one input and that input, reads both in history, and finds one
  alignment space for the clock. A subscriber of both gets those stamps twice: 8 bytes
  per output sample.
- **Filters**: A filter keeps a data series whose key was asked for, and a time series
  only beside a kept data series of the same frame that names its clock, at one compare
  per series. From Phase 44 until Phase 50 a time series from a calculation session is a
  time series only, not a series of the stored index that is the clock of the
  calculation, even when the request names that index, so a streamer of
  `["time", "temperature"]` or of `temperature` alone gets no frame from a live
  calculation on `temperature`, and a spec holds both. From Phase 44 until Phase 50 a
  calculation's frame keeps the time series of its output, so Arc and every reader that
  pairs by clock find it beside the output, and the readers keep it out of the index
  channel's entry in a calculation's frame (§4.4), so a calculation's frame adds no
  entry to `frame["time"]`. A spec streams `["time", "temperature", "temp_f"]` beside a
  live calculation and gets equal time and temperature lengths, and an Arc `on temp_f`
  that also reads `temperature` fires on each output. Before Phase 44 a calculation's
  clock is its `<name>_time` key, and a read or stream that names it gets its series as
  on `main`, which a spec at Phase 21 holds: a read and a stream of
  `["temp_f", "temp_f_time"]`, and an Arc `on temp_f`. A filter takes the clocks of a
  frame's kept timed data series as it walks them, then keeps each time series that one
  of them names, with no set kept across frames, so the first stamps of a new clock and
  a clock move need no update: 0 allocations and about 2 ns a frame over `KeepKeys`
  today. The relay (`core/pkg/distribution/framer/relay/relay.go:220`), its streamers
  (`relay/streamer.go:283`), the calculation transform, and the iterator's calculation
  step take the rule. A spec streams only a data key and gets its time after a handoff
  and after a pause move.
- **Requests**: A request names channel keys only. Clients stop sending
  `TimestampsIncluded` and adding index keys at Phases 46 and 49
  (`client/ts/src/framer/reader.ts:177-188`,
  `client/ts/src/framer/cache/reader/reader.ts:271-277`,
  `client/py/synnax/framer/adapter.py:54-82`), and Phase 50 removes `TimestampsIncluded`
  and `ReadResponse.Indexes` from the Core (`core/pkg/api/framer/framer.go:259-261`,
  `:295-298`). Until Phase 50 a read or a stream that names an index channel works.
  After it, a list that names `"time"` fails with an error that names
  `frame.time(channel)`. A retired index name fails as any unknown name does: not found.
- **Access**: A time series leaves the Core only beside data that the subject may read.
  No check runs on a hidden clock. Until Phase 50 a timed key whose index the subject
  may not read comes untimed, on reads, iterators, and streams, and `frame.time` fails
  for it. The Core checks that index in all three
  (`core/pkg/api/framer/framer.go:471-495`), and the latest cache already reads a key
  alone when the index is refused
  (`client/ts/src/framer/cache/latest/latest.ts:547-557`).
- **Cost**: A reader that marks its keys untimed pays nothing for time. A reader that
  draws a timed key with no time pays 8 bytes of time per sample.
- **Phases**: Phase 8 landed the codec field, and Phase 12 turned the rule on, with
  untimed keys in the same PR. Phase 18 builds the storage reads.

### 4.6 Type and clock changes

A channel's declared type can change to any type, from Phase 52. Open writers keep the
type they opened with. The next segment starts the new type (RFC 0121), and a read
returns each segment in its stored type. A task save that changes an output's type
changes the channel's declared type. A type change on an index channel fails. A Sift
flow declares each channel's type at configure
(`core/pkg/service/sift/ingest/flow.go:65-77`), so from Phase 52 a type change starts a
new flow config, whose type widens the types of the segments in the task's range, from
`DB.Types` (RFC 0121 §4.2), by the rule of §4.4, since no record keeps the old type. A
channel whose types cannot widen, such as a number and text, drops from its flow's
config, with a status that names it, and the flow's other channels go on, since a flow
holds many channels and maps values by position (`sift/ingest/flow.go:48-54`). The
encoder casts each value to the flow's type, where it takes the series' type today
(`encode.go:129-160`). Every ICD write (Kafka, MQTT, HTTP, UDP, TCP, and serial) fixes a
field's type at configure. Before Phase 11 it read each command sample by that type, so
after a type change a command of 1.0 could reach a `uint8` field as 0, or a read could
run past the sample. From Phase 11 each encoder takes a command sample by its series'
type and converts it to the field's type with a range check
(`core/pkg/service/icd/write/payloads.go:214-235`, `driver/icd/writer.cpp:170-182`),
through a checked convert: `telem.Convert` in `x/go/telem` (`convert.go:95`, PR #8010),
and one that Phase 11 adds to `x::telem`, since `x::telem::cast` is a plain
`static_cast` today (`x/cpp/telem/sample_value.h:114-123`); the NI, LabJack, Modbus, and
EtherCAT sinks take it too. A value that the field's type cannot hold is not sent, and
the task raises a warning status that names the channel and the value and keeps running
(`driver/http/write_task.cpp:339-343`). The Go ICD writes convert each command once,
before the codec, to the type that the binding took at configure, since the codec fixes
its scale and type checks from that type
(`core/pkg/service/icd/codec/encode.go:370-383`). That conversion refuses a value that
it would change, such as 1.5 for an integer binding, so a value reaches the codec
unchanged or not at all. The one exception is a float on a narrower float binding: it
rounds to the nearest `float32`, since a float is not exact at either end. No Go write
task watches its channels today, so from Phase 52 the config hash of each Kafka and MQTT
task holds the types of the channels it binds: a type change rehashes the task, a deploy
rebuilds its bindings, and no status is raised, as for an ICD edit. A rename leaves the
hash as it is. An Arc automation follows the same rule for each channel that it reads or
writes. A type change marks it out of date, as an edit of its text does. Until its next
start or deploy, or until the Driver or Core that runs it restarts, it keeps the types
it was compiled for, and it warns once per channel when floats arrive for a channel that
it reads as an integer. If its text no longer compiles, a running automation goes on,
and a start is refused until the text is fixed. A rename also marks it, since its
program holds the names. The old Cesium layout opens each key with the type in its
metadata file (`cesium/open.go:386`), so Phase 53 drops that read when the old layout
goes; the v0.62 conversion keeps its own. A Sparkplug edge tag converts to its birth
type (`core/pkg/service/mqtt/edge_task.go:75-80`). A spec sends a command of the old
type and one of the new type after a type change, and each encodes the right value. A
clock move is not a channel edit: storage moves a key at continuation, at a handoff, and
at a pause move (§4.0, §4.8), from Phase 25.

### 4.7 Calculations and XY plots across clocks

Inputs whose series have equal clock key, alignment, and length pair by position, as
today. Every other case goes through a join node, which pairs inputs of one clock by
alignment and inputs of two clocks by sample time:

| Choice                        | Rule                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Output stamps                 | With one input, or a named primary, that input's stamps, clock key, and alignment. Every other calculation has a clock of its own. Its key is the low 20 bits of the output's key, with no node, so nothing stores it, and storage never holds it. The number of an output is a hash of the clock and the stretch of each sample that counted, plus the sum of their sample numbers. Of the samples that inputs hold on one clock at one stamp, the lowest number counts. When more than one sample counts, the hash also takes the clock that each input is on. So live, history, and each partial read give the same number, a number names one stamp, and the numbers of a stretch rise, by any step. A series spans its own samples, from the first stamp to 1 ns after the last.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| Primary input                 | Only what a person names. The record stores no other pick, and a save removes a primary that the text no longer reads. A named primary leads alone, and each of its samples makes an output                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| Which samples make an output  | With no named primary, an input is fast when the median of its last 16 gaps, at least 2, is at most 0.75 s. It runs at a stamp that is one of its samples, or that lies between two of them at most 1.5 s apart. Of the inputs that are fast and run, the first in the text that no other one beats by more than 1.4 times leads, and only its samples make outputs. While none leads, or when the newest samples of all inputs are on one clock, each sample of every input makes one. Equal stamps make one output, with the last sample of each input. A store begun on v0.61.4 or older can hold a clock that falls. Each input of a calculation of two or more channels leaves out a sample whose stamp is below its newest one, until the check of old data removes it. A calculation of one channel has no join and gives an output for each sample that a read gives. A read that starts inside a fall gives its samples. Of equal stamps the last sample counts, also after a fall. A named primary gives an output for each sample that does not fall, repeats included. Each repeat is 1 ns after the output before it, but a read that also asks for the clock gives the stored stamps                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| Other inputs                  | The last value at or before each stamp, with no limit on its age. No interpolation. At a stamp that a named primary repeats, which only data converted from v0.62 or older holds, an input with the primary's alignments and stamps gives the sample at the same position, and each other input gives its last sample at that stamp                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Reset channel                 | No join input. A `true` reset sample applies at the first output stamp at or after its own stamp, live and in history. A reset channel with no samples never resets, and it raises no status                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| No value yet                  | No output for a stamp before an input's first value, and a status on the calculation: message `Input has no value`, and a description of one sentence per missing input: "<input> has no value yet, so <output> has no output." Live, it comes after 4 steps of the calculation that each find such an input, with no output between them, and the first output clears it                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| Live wait budget              | 0 while an input leads and its frames arrive. A live join decides that the lead stopped 1.5 s after its last frame, or after 3 of its usual frame gaps if that is more, on a timer of the calculation group and of the Driver. A sample that arrives after its stamp was decided: see "Live with no named primary" below                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| Windows (`avg`, `min`, `max`) | Multiples of the window length in absolute time                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| History                       | One pass over the stored inputs. State carries across the chunks of one read. Each read starts new calculators. The read paces its inputs: one storage iterator per clock of the inputs, and each step moves the clock whose newest stamp is earliest, by a chunk of at most 32,768 samples, half the buffer cap. The unit is a view of §4.5, so a key whose clock changes in the range steps on each clock in turn. The read ends when the primary ends, and an input that ends stops stepping and holds its last sample. With no named primary, a run of equal stamps gives one output with its last value. A chunked read of a clock that falls gives each sample once, or fails with the error of storage. An input's held sample is its last one at or before the next primary stamp, and its samples before the held one drop, also across a gap of the primary. So no input runs ahead of the join by more than one chunk, and a gap of the primary shows at its next chunk. A spec reads 10 chunks of the slower input with a 10-minute gap of the primary inside them, and a second case takes the slow input as the primary. A backward or `Latest` read, as the Core drains with `SeekLast` and `Prev` (`core/pkg/transport/http/framer/read.go:210-212`), finds its start on the primary alone, takes each input's look back from that start, and runs the forward pass up to where the step before began, so each later `Prev` covers the chunk before. A nested input paces through the stored inputs at the end of its chain. A spec reads the latest value when the slow input wrote last. With no named primary, each stored input times the read: it ends when the last of them ends, and a backward read finds its start on the input that starts last, so an input that did not change for a day does not make a latest read cover the day                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| Live open                     | Each input opens its stream first. At the first stamp of the primary, each other input reads its newest stored sample at or before that stamp and each later one, up to the input's first streamed sample (the Driver reads off its control thread; while its read is pending, a stamp waits only when it lacks an input of that read that has had no live sample, so its output comes late, at its own stamp, and a failed read ends the wait with no output; with a named primary, a stamp before the first live sample of an input gets no live output when that sample comes before the read lands, and history has it), one read per input of at most 65,536 samples or 64 MiB. So the samples that the stream brings do not count toward the limit, however far the writer is ahead. When the primary is further behind an input than that, its stamps before the oldest loaded sample get no live output, and history has them. A read of the newest sample alone could return the frame that the step computes, and leave its earlier stamps with no output. A read that fails because the Core is away starts again, at most 5 s later, until it works or the input has a live sample, and the warning of the missing input gives the cause. The held sample holds until the input's next one, whatever its age. With no named primary, the read starts 17 samples at or before the first stamp of any input. The join then passes no loaded sample that the input's first streamed frame can still bring, until 1.5 s after the open. The first stamp that the join passes is the exception: it waits only for an input that can lead. The join cannot tell a sample from before the open from one that the stream still brings, and a wait would hold the first output of every calculation of slow inputs for 1.5 s. A first frame that comes later gives no live output for the samples that the read held, and history has them. A calculated input stores nothing, so the read computes it from its stored inputs, as a history read does, with the same limits. An input whose values depend on where they start, a min, max, or average with no window or a stateful variable, at any level of its chain, holds no value until its first output after the open, as on `main`. The boolean `cumulative` on `arc.Calculation` tells the Driver so |
| Buffers                       | A live input keeps at most 65,536 samples past its held one, except a named primary, and drops the oldest at the cap. A history read has no cap: the pace of its steps bounds its samples (History)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| History look back             | 17 samples per input, which are 16 gaps, or one sample with a named primary, whatever their age. For an input that is a calculation with a clock of its own, from the latest of the 17th last stamps of its inputs. One window for a window; to the read start for a running operation, as on `main`. A read also steps its inputs 1.5 s past its end, and gives no output there                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |

- **History is the canonical value**: Live output is the value at arrival: with a wait
  budget of 0 it differs from history only in three cases: where an input was late; in a
  running operation, which starts at the read start in history and at the open live
  (below); and after a live open with an input that is a running operation, which gives
  no output until that input's first output. The TypeScript cache replaces the alignment
  range that a historical read of a calculation output covered, and keeps the live
  samples past it, so one plot can show a running operation from more than one start,
  which decision 13 accepts. A block that a stream still fills keeps its live samples.
  Once the stream has left the block and the commit point has passed it, the cache
  expires its streamed samples (`client/ts/src/framer/cache/store/store.ts:646-673`), so
  the next read of the block fetches history, and the old samples stay drawn until that
  read lands. The commit point of a calculation is 5.5 s before now, not 1 s, since a
  late input can change an output for 1.5 s in each of up to three levels of
  calculations. Specs of Phase 21 hold this.
- **Inputs with no clock**: A live-only input pairs by arrival with hold. Such a
  calculation has no historical values, and its live blocks are not replaced. A constant
  also has no clock. A history read holds its value at each stamp of the other inputs.
- **Live with no named primary**: Live gives the outputs that the rule gives when it
  decides each stamp once, in the order of the stamps, on the samples that have arrived.
  It decides a stamp once no input that is already fast on those samples, and that has
  not stopped, could change the lead there by sending again. An input stops 1.5 s after
  its last frame, or after 3 of its usual frame gaps if that is longer. Before its first
  frame, the 1.5 s count from the open, and again from the first frame of the first fast
  input to send, so a calculation that opens on a quiet rig waits for each input once
  the rig starts. The first time after its last frame in which every fast input was
  quiet past its own limit does not count. Two frames of an input that arrive at one
  time leave no gap, and the series of one frame are one arrival: live takes all of them
  before it decides a stamp. Before the first frame of an input, a stamp also waits for
  a loaded sample that this frame can still bring; the first stamp does not wait so. A
  stamp before the first sample of an input is decided at once, with no output.

  A sample whose stamp was decided before it arrived counts 1 ns after the last decided
  stamp. It makes an output there while no input leads. While one leads, its value holds
  until the next output, or until a newer sample of its own input replaces it. A sample
  older than the newest one of its own input counts nowhere.

  So live has the outputs of history when each sample arrives before its stamp is
  decided, and no input sends again after it was taken as stopped. Else the outputs of
  that stretch can be missing or have other stamps than history, and history has the
  true ones.

  Two slow inputs, each with a usual gap of more than 750 ms, never wait for each other,
  at an open or later. Live first pairs the new samples of one with the old sample of
  the other. When the other frame comes, it gives the right last value, 1 ns after the
  last stamp. `main` waits for its primary, so live differs from it in three cases:

  1. Blocks of several samples with equal stamps: the values before the last come only
     in history. `main` gives all of them when its primary comes second. When its
     primary comes first, it gives false ones, and the right ones never come live.
  2. One sample in each frame, with equal stamps: live gives a mixed value, then the
     right one. `main` gives only the right one when its primary comes second, and only
     the mixed one when it comes first.
  3. One sample in each frame, sent against the order of the stamps: live gives a mixed
     value that history does not have, then the right one. `main` never gives the sum of
     the two newest samples.

- **Limit of windows**: `avg`, `min`, and `max` over a window give one value for each
  batch of samples and window, so their history depends on the pages of the read and can
  differ from live, as in v0.62.
- **Running operations**: An operation that keeps state across samples with no window,
  such as `max` with no window or a stateful variable, keeps `main`'s behavior: a
  history read starts it at the read start, and live starts it at its open.
- **The node**: A Go package in `arc/go/stl`. The calculation service inserts it at
  compile; Arc flows keep arrival semantics. In the calculation path, gone are the sum
  of input alignments (`arc/go/stl/wasm/node.go:299-314`), the `<name>_time` index
  channels at Phase 44 (`core/pkg/service/channel/writer.go:741`), the history rounds,
  in whose place the read steps one stored iterator per clock
  (`core/pkg/service/framer/iterator/pacer.go:203-256`), and the window reset at the
  first stamp (`arc/go/stl/math/math.go:582-586`). The calculator sets the joined bounds
  and the windows of absolute time for its nodes, through the hosts that it builds; Arc
  flows keep both as today, in the Go and C++ runtimes. A live Arc gives all series of a
  channel in one frame in one cycle, each sample with its own time, so it gets each
  output of a calculation of slow inputs.
- **Time as a value**: `time.of(channel)` (NEW, in `arc/go/stl/time`) gives a channel's
  stamps as `i64 ns`, on that channel's clock: a source in a flow, and an expression in
  a function body or a calculation. The migration rewrites a read of a retired index
  channel to `time.of` of a data channel that the index timed, by the rule of §4.10. The
  text pass rewrites a token only where its position and the compiler's finished scope
  agree, and it takes path and quoted tokens too (decision 45). Its candidates are the
  channel tokens of the release's grammar: bare, path, and quoted. It resolves each from
  the program's parse, so a local, input, parameter, stage, or module member of that
  name keeps its token, and it binds each channel token by the live resolver, by key,
  before the retire. It rewrites only a token that binds to a retired key, so a live
  channel never loses its reads, and it writes the new token in the form of RFC 0119
  §4.5 "Form". When RFC 0119's flip runs at the same start, this pass runs after it. It
  leaves unchanged, and reports, a reference where the new text would be captured, such
  as by a local named `time`, and text that does not parse. The step's own spec holds
  bare, path, and quoted text; the golden corpus in `core/pkg/service/arc/versions/v4`
  records RFC 0119's rename pass, not this step. No builtin gives a sample's stamp today
  (`arc/go/stl/time/time.go:36-40`).
- **Stored `<name>_time` records**: From Phase 21 to Phase 44 a calculation keeps its
  `<name>_time` index as its clock, and the calculator writes the stamps of its output
  under that key, so every reader that keys on a calculation's index works as today.
  Phase 44 clears the index of each calculation record and deletes each `<name>_time`
  index channel that nothing uses. First it moves each view onto the index of the input
  that times the calculation best, through the references of RFC 0119. It picks that
  input once from the stored samples, as the fastest one, and follows it down when it is
  another calculation. Nothing stores this pick. With no stored input at the end of the
  chain, the views stay. An index that an Arc, a calculation, a schematic control, or a
  task uses keeps its key and name, and becomes the output of a new calculation,
  `return time.of(<name>)`, so no stored text changes. An index that also times a
  channel that no calculation writes stays an index. One that times two calculations is
  deleted, or stays when a task refuses the delete, and a status names each use. A Sift
  stream drops the key from its list.

An XY plot whose x and y are on two clocks pairs them by time in Pluto with the same
hold rule (`pluto/src/vis/line/aether/pair/pair.ts`). The y channel gives the stamps and
x holds, so each y sample stays one point. An x that is a time, an index or the time of
y, does not hold: its value at a stamp is that stamp, so each y sample draws at its own
stamp.

### 4.8 Writing time

```python
writer.write({"time": sy.TimeStamp.now(), "temperature": 20.0})
```

- **The key**: `"time"` is a reserved key in a write. Its value is the time of each
  group that has a channel in the write, and it never looks up a channel. From Phase 50
  a new channel whose path is `time` fails at create. A stored one keeps its name, and a
  write reaches it by key.
- **Groups**: An open may name `time_groups`, a partition of its stored channels. Each
  stored channel is in exactly one group, a virtual channel in none, and no group is
  empty, or the open fails and names the channel. Until Phase 50 an index channel in the
  key list is the clock of its group, in no group. With no groups, the writer has one
  **adaptive** group of all its stored channels.
- **Rules per frame**: A declared group is whole: a frame holds all of its channels or
  none, and a partial group fails with an error that stays, as a missing channel does
  today. An adaptive group takes any subset, and an absent channel pauses. A frame holds
  the time of each present group, with the length of its channels' series. A series with
  no samples makes nothing present. A channel keeps its group for the life of the
  session. The authority filter runs after the group check: a channel that the writer
  does not control pauses, and the rest of its group writes. The cost is one presence
  count per declared group per frame, as `main` counts per index group
  (`cesium/writer_group.go:1091-1134`).
- **Kinds**: A writer picks one at open. **Supplied**, the default: each present group
  has its time in the frame, and a write of stored channels with no `"time"` fails
  (until Phase 50, an open that declares no groups keeps today's rule for the channels
  that have an index channel; see "Index channels"). **`arrival_timed`**: the framer
  stamps each present group on arrival, and a write that holds `"time"` fails.
  **`time_of`**: the channels go on the stored samples of another channel, the source,
  from `start`, in one group. Each write brings the time of its samples under `"time"`,
  as the script read it from the source, and Cesium puts each value on the source sample
  with exactly that time. One time with no stored sample of the source refuses the whole
  write, before anything is stored or streamed. The times rise from one write to the
  next. A script can leave source samples out. Nothing waits: a value for a sample that
  the source has not committed is refused. A match by count, with no time in the write,
  stored values at wrong times with no error when the script and the Core did not see
  the same samples, so the time comes with the value. The writer follows its source key:
  the samples take the clock and alignment of the source pointer that holds their
  stamps, as data follows its clock (RFC 0121 §5.7), and a write that crosses a move of
  the source splits there. So a handoff or a pause move of the source starts a new
  segment of the written channels on the new clock. A write with no `"time"` fails, and
  so does an open whose `start` is not a stored sample of the source, or whose source
  times itself (hard rule 4). Until Phase 50, an open that mixes channels with and
  without an index channel fails too: storage names each group of a writer by its clock,
  and both groups would take the source's clock.
- **Pause moves**: Only an adaptive group moves a channel. The channels that reach P
  pauses (64) together, with one last present frame, move to one clock (RFC 0121 §5.8).
  Cesium then stores the group's stamps on that clock for each frame that holds one of
  them. The frame that Cesium's write returns holds a copy of the time series under that
  clock and names that clock on each series of the moved channels, so the framer relays
  it as it is and never learns of the move. That is the one place where stamps are
  stored twice: at most once per cohort of channels that moved together per frame, until
  the channels move back at the next open. A clock stores no stamps for a frame in which
  no channel on it holds a sample after the authority filter. Tasks, Arc, Pluto, and the
  `Controller` declare their groups and never pay for it.
- **Handoff**: At the new holder's first write of a channel, the old holder commits its
  samples of the channel first, and then the claim moves (RFC 0121 §5.8). A move of
  control with no write moves no claim. On the new holder's clock the channel continues
  the open segment that the new holder's open took over for it, or else starts a segment
  in a file that the open made. The old holder keeps its segment of the channel until it
  closes, so a move back opens no file either (RFC 0121 §5.8).
- **Control writers**: The Python `Controller` and Pluto control declare one group per
  command channel, and Arc does so by default, so each command channel has its own
  clock. Pluto and the `Controller` stamp on arrival. A Pluto acquire of a channel that
  Arc holds reuses the clock of the key's newest open segment that no writer holds, and
  takes over that segment at open, off the frame path (RFC 0121 §5.8). A spec acquires a
  channel twice and leases no clock and makes no file the second time. Authority covers
  channels only. Until Phase 50 an index channel stays under write control, so two
  command channels that share one still share its authority; after it they do not. A
  write after a handoff whose stamps go back past the old holder's fails, as on `main`,
  where `checkOrder` runs in `write` against the mark of any holder
  (`cesium/internal/unary/writer.go:152-155`, `:862-865`, `:1574-1587`), so clock skew
  between two hosts that write one command channel can fail a commit.
- **Arc**: The compiler fills the groups of a program (`time_groups` in
  `schemas/arc/ir.oracle`, NEW). Each output channel has a group of its own, so from
  Phase 50, and before it for outputs with their own index, a cycle that writes part of
  its outputs stays legal: an early `return`, a trap, a `=>` edge, and a channel that
  two stages write. Until Phase 50 a runtime declares only its groups with no index
  channel. Outputs on an index channel keep the path of `main`: their time goes under
  the index key, in no declared group, because the Core refuses a write that holds part
  of the declared groups that share an index. The cost is 8 bytes of stamps per command
  sample, and per data output sample that the compiler cannot merge. The compiler merges
  channels into one group only when it proves that every write site of each writes all
  of them, one value each, with no `return`, no expression that can trap, and no `=>`
  edge between the first write and the last. One output port whose edges are all `->`
  sinks counts as one write site, for each channel with no other write site. A new
  analyzer pass makes that proof; today the analyzer records a body write per function,
  whatever the branch (`arc/go/analyzer/statement/statement.go:1171`). The runtimes
  group a cycle's writes by group, not by index
  (`arc/go/stl/channels/state.go:214-239`), and stop adding index keys to a program's
  writes (`core/pkg/service/arc/runtime/dependencies.go:125-127`). The runtimes tell a
  virtual output by its record's virtual flag, not by its index
  (`arc/go/stl/channels/state.go:141-145`, `arc/cpp/runtime/runtime.h:367-368` today).
  Each read pairs with the time series of its own clock, in Go and C++, and the Core
  runtime skips key 0, where it now retrieves the index of every stored read
  (`core/pkg/service/arc/runtime/dependencies.go:59-70`). Phase 41 holds the runtime
  parts, before Phase 44 makes a channel with no index. The writer of a program still
  names the index of each output until Phase 50, so its authority stays as on `main`.
- **Late stamps in Arc**: A stamp can reach a program after its sample, as from an
  aligned writer ahead of its times. The sample waits for its stamp, in both runtimes,
  and a program that clears its state keeps the last time of each clock. At most 1,024
  series of a channel and 16 MiB of a program wait. Past that, or when the clock passes
  the sample with no stamp for it, the program skips the sample, and a warning names the
  channel. The stored data stays complete. A calculation follows the same rule.
- **Types**: A writer may name the type of each key at open, in a map from key to type
  (`data_types`); a key with no entry takes the declared type, and an index key takes
  only its own. The validator checks each series against the session's type, so a Driver
  spool that holds an old type drains after a type change.
- **One channel writes**: `client.write`, `Channel.write`, and `Range.write` take the
  time series beside the data from Phase 29, or write with `arrival_timed`.
- **DataFrames**: A `time` column is the time; with none, a `DatetimeIndex` is. A
  DataFrame write with a blank cell fails: a read on two clocks leaves blanks, and they
  are not samples.
- **On the wire**: The open names the groups, and the response gives the clock of each
  group. Until Phase 50, for a group over several index channels, it gives the first,
  and the Core copies the time to the others. A frame holds, for each present group, its
  time series under the group's clock, declared in field 5 of the codec (§4.2). A data
  series names no clock: the Core knows each channel's group from the open and sets
  `Series.clock` on relayed series. For a channel that a pause move put on its own
  clock, Cesium's write sets it. Live-only channels have no clock.
- **Index channels** (until Phase 50): The channels of each index channel form one whole
  group on that index's clock, as on `main`, whatever groups the writer declares, and
  the index's stamps are its time. A declared group whose channels span several index
  channels writes its time to each of them, one copy per index, as the Driver does today
  (`driver/common/sample_clock.h:236-241`). Declared groups that hold channels of one
  index channel merge into that index's group. A channel with no index channel keeps its
  declared group, on a clock that storage picks. The framer names each index to Cesium
  in `Group.Index` (NEW), which skips continuation (RFC 0121 §4.2). From Phase 13 the
  Core's writer open adds each group's index channel that the open does not name, and
  that holds no data at or after the writer's start (one seek per index), to the session
  at authority 0 and names it in the open response (`clocks`); a write of a data channel
  onto stored stamps then takes the stored kind, as today, and a `"time"` write for that
  group fails with an error that names it, and a client maps `"time"` to that key, so an
  open on `["temperature"]` alone takes `"time"` and no client looks up an index. At the
  session's first write that holds an added index, the Core raises it to the session's
  own authority through `SetAuthority`, then writes the frame; a denied index skips its
  group whole, as today. So a session that never writes `"time"` never contends for an
  index, as on `main`. One case differs from `main`: a session at authority 0 that never
  writes `"time"` still holds an added index against another session at authority 0, and
  until Phase 50 an open that declares no groups and no kind takes the stored kind for
  each channel whose index channel it leaves out, as today. A stored channel that has no
  index channel, which exists from Phase 44, has no stored stamps to take, so a write of
  it with no `"time"` fails in every open of the supplied kind. From Phase 28 an open
  that declares groups or a kind follows its kind. From Phase 44 the Core makes a stored
  channel with no index channel (§5). `is_index=`, `index=`, and index keys in a write
  work on the Core until Phase 50, and in each client until its removal phase (46 to
  49).
- **Other producers**: The metrics service and scripts give no groups. Driver common
  code builds one time series per group, where `generate_index_data` copies one per
  index channel today (`driver/common/sample_clock.h:220-242`). Phase 31 adds the group
  forms beside the helpers by index set, each integration leaves those helpers at its
  own phase (32 to 36), and Phase 48 removes them.

**Python:**

```python
# Before
idx = client.channels.create(name="time", is_index=True)
client.channels.create(name="temperature", data_type=sy.DataType.FLOAT32, index=idx.key)
with client.open_writer(start, ["time", "temperature"]) as w:
    w.write({"time": sy.TimeStamp.now(), "temperature": 20.0})
t = client.read(tr, ["time", "temperature"])["time"]
client.open_writer(start, ["temperature"], auto_index=True)

# After
client.channels.create(name="temperature", data_type=sy.DataType.FLOAT32)
with client.open_writer(start, ["temperature"]) as w:
    w.write({"time": sy.TimeStamp.now(), "temperature": 20.0})
t = client.read(tr, ["temperature"]).time("temperature")
client.open_writer(start, ["temperature"], arrival_timed=True)
with client.open_writer(t0, ["derived"], time_of="temperature") as w:
    w.write({"time": t, "derived": derive(temperature)})
with client.open_writer(start, ["a1", "b1"], time_groups=[["a1"], ["b1"]]) as w:
    w.write({"time": msg.time, msg.channel: msg.value})
```

**TypeScript:**

```typescript
// Before
const w = await client.openWriter({ start, channels: ["time", "temperature"] });
const t = (await client.read(tr, ["time", "temperature"])).get("time");

// After
await client.channels.create({ name: "temperature", dataType: "float32" });
const w = await client.openWriter({ start, channels: ["temperature"] });
await w.write({ time: TimeStamp.now(), temperature: 20 });
const t = (await client.read(tr, ["temperature"])).time("temperature");
await client.openWriter({
  start,
  channels: ["a1", "b1"],
  timeGroups: [["a1"], ["b1"]],
});
await client.openWriter({ start, channels: ["cmd"], arrivalTimed: true });
```

**C++:**

```cpp
// Before
synnax::framer::WriterConfig cfg{.channels = {ai_time, ai_0, ai_1}, .start = start};
x::telem::Frame fr(3);
fr.emplace(ai_time, x::telem::Series(stamps));
fr.emplace(ai_0, std::move(s0));
fr.emplace(ai_1, std::move(s1));

// After
synnax::framer::WriterConfig cfg{
    .channels = {ai_0, ai_1, state_0},
    .start = start,
    .time_groups = {{ai_0, ai_1}, {state_0}},
};
x::telem::Frame fr(2);
fr.emplace_time(0, x::telem::Series(stamps));
fr.emplace(ai_0, std::move(s0));
fr.emplace(ai_1, std::move(s1));
```

C++ names a group by its position, through `x::telem::Frame::emplace_time` (NEW), which
keeps group time series in a list apart from the channel series, so a position never
sits in a clock field. The writer maps each position to its group's clock. So no clock
key reaches a documented surface, and a Driver source builds frames before the open
returns. `WriterConfig` gains `time_groups`, `time_of`, and `arrival_timed`, and
`auto_index` goes (`client/cpp/framer/framer.h:411`). The C calls drop `index_channel`
from both writes, `is_index` and `index` from create, and `out_index_keys` from key
retrieves, and `auto_index` becomes `arrival_timed`
(`client/clib/framer/framer.h:64-82`). The LabVIEW VIs ship with the library, and
`client/lv` checks `synnax_client_version` at open.

**Wire:**

```proto
message TimeGroup { repeated uint32 keys = 1; }
message WriterConfig {
  // fields 1 to 8 as today
  reserved 9; // auto_index
  bool arrival_timed = 10;
  uint32 time_of = 11;
  repeated TimeGroup time_groups = 12;
}
message WriterResponse { repeated uint32 clocks = 7; }    // fields 1 to 6 as today
```

Phase 13 adds `WriterResponse.clocks` with the Core's writer open of §4.8, and Phase 28
adds `TimeGroup` and the `WriterConfig` fields. `StreamerRequest.untimed_keys = 8` is on
`main` since Phase 12 (`core/pkg/transport/grpc/framer/framer.proto:65`). The iterator
has no proto message: it runs only over Freighter, and its open request carries
`untimed_keys` in the Go type `framer.IteratorRequest`
(`core/pkg/distribution/framer/iterator/request.go:64-67`), as the read request does
(`core/pkg/api/framer/framer.go:245-249`). Both also carry the boolean `contiguous`,
false by default (§4.5).

**Errors:** Each message names channels and "time", never a clock.

| Case                                   | Error                                                                                                                                                                           |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A partial declared group               | The write holds temperature but not pressure. A write holds all or none of the channels of a time group                                                                         |
| No time                                | The write has no time for temperature. Add "time", or open the writer with arrival_timed                                                                                        |
| No time in a `time_of` writer          | derived has no time in the write. Add the "time" of each sample, as you read it from the time_of channel                                                                        |
| A `time_of` time with no sample        | temperature has no stored sample at that time                                                                                                                                   |
| Lengths differ                         | pressure has 2 samples, and its time has 3                                                                                                                                      |
| Time goes back                         | Time out of order at sample 4. When channels have their own times, open the writer with time_groups                                                                             |
| Time and no channel                    | The write holds "time" and no channels. An empty series, time or data, makes nothing present                                                                                    |
| Time in a writer that takes none       | The writer takes its time on arrival, so a write cannot hold "time"                                                                                                             |
| A `time_of` start that is not a sample | temperature has no stored sample at the start. A writer with time_of starts at a stored sample of that channel                                                                  |
| `"time"` in an open or read list       | "time" is not a channel. Writes take time under "time", and frame.time(channel) gives a channel's time                                                                          |
| `frame.time` with no time              | The frame holds no time for temperature. The read marked it untimed, or its stamps are in another frame of the read. To get them in this frame, leave its index out of the read |
| A new channel named `time`             | time is a reserved name                                                                                                                                                         |

### 4.9 Tasks and devices

**The rule**: A hardware task config holds ports, hardware facts, and scales. It holds
no channel name, no channel data type, no index key, and no clock key. From Phase 54,
its entries hold the link from a hardware address to a channel key, which the typed
device holds until then. Each task writer derives its groups from its config at open and
stores none, and it finds its clock again through continuation. A partial group from a
task fails loud, as a partial index group does on `main`. Every Driver integration and
both ICD readers change in a phase of their own (§5), and the Driver updates with the
Core.

| Producer                                                   | Groups                                                                                                                                                                                                                        |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Driver read task: NI, LabJack, Modbus, EtherCAT, OPC UA    | One group of every enabled stored channel                                                                                                                                                                                     |
| Driver state writer (`driver/common/write_task.h:258-269`) | One group of every state channel                                                                                                                                                                                              |
| HTTP read, Kafka read, MQTT plain topics, both ICD readers | One group per message read, and one for each multiplexor selection of a binary message                                                                                                                                        |
| MQTT Sparkplug                                             | One group per tag. A history fill writes the tag's group on its index clock until Phase 50 (`Group.Index`), as on `main`, and from Phase 50 on a new clock, since it writes before the live stamps: two files per tag and gap |
| Sparkplug edge commands                                    | One writer per command, as today, with one group                                                                                                                                                                              |
| Arc, Pluto control, the Python `Controller`                | §4.8                                                                                                                                                                                                                          |
| The metrics service                                        | One adaptive group, `arrival_timed`, and no index channel from Phase 44. The metrics channels of an older release keep their index until Phase 50                                                                             |
| Scripts                                                    | None: one adaptive group                                                                                                                                                                                                      |
| Calculations, signals, statuses, task commands             | None: free or virtual channels                                                                                                                                                                                                |

- **Time fields**: A message read takes its time from its time field, else the record
  time (Kafka) or arrival (MQTT, HTTP). Its stored channels with no index channel take
  the time field even when that field also writes an index channel. Until Phase 50, a
  group on another index channel takes the field that writes that index, else the time
  field when it writes no index channel, else the arrival time. The values of one read
  share one time: the time of the read, unless the read names one of its own values. The
  ICD field `ReadMessage.index` becomes `time` in a new schema version at Phase 37
  (`schemas/synnax/icd.oracle:713-718`), for every schema that embeds it, and the checks
  that the index field writes an index channel go
  (`core/pkg/service/icd/read/read.go:703-714`). An OPC UA read task has one task-level
  `time` node (NEW `ReadConfig.time`), in place of `is_index` on a read channel
  (`schemas/synnax/opcua.oracle:53-55`); with none, the Driver stamps the samples. A
  time field may also bind a timestamp data channel.
- **Failed fields**: A message reader that fails a field drops its group's sample and
  never writes part of a group.
- **Replay floors**: A Kafka or MQTT replay drops what is at or before the latest last
  stamp of its group's channels, in place of the last stamp of its index channel
  (`core/pkg/service/kafka/read_task.go:360-374`,
  `core/pkg/service/mqtt/read_task.go:242-251`). With whole groups the two are equal.
- **The bypass bus**: From Phase 31 a Driver frame on the local bus carries the identity
  of its writer (NEW, `uint64`), and each series the position of its group (NEW,
  `uint32`), both in `x::telem::Frame`. Since the clock pairing of Phase 9 (PR #7954)
  the bus sets each series' clock to its channel's index key, since bus series pass no
  framer (`register_channels`, `driver/bypass/bypass.h:210-217`). Until Phase 50 a group
  whose clock is an index channel names its time by that index key, as today, groups on
  one index merge into one time series, as the Core merges them (§4.8), and a group over
  several index channels names its time under each, so the Arc runtime finds it until
  Phase 41 moves Arc. Any other group names its time by position, never by a clock key,
  so it works before an open returns and while the Core is down (RFC 0113). The bus
  filter keeps the time series of each kept series' group (`filter_and_push`,
  `bypass.h:119-156`, keeps keys only today). Each writer that opens takes a stretch of
  alignments of its own, a new value of their high 32 bits, from 2^31 + 2^30 up, above
  every stretch of the Core. One counter in that stretch sets the alignment of each
  series of a frame and of its time series, and steps by the longest of them. So two
  writers that publish one key at once never take overlapping alignments, and the bus
  keeps no mark per key. A frame of no open writer takes a stretch for itself. A publish
  takes the shared hold of the bus's `stamps_mu`, and an open, a close, and a new clock
  of a channel take the exclusive one. The bypass streamer leaves out an index channel
  of a Core frame when the bus gave it each of its stamps, so a reader gets each stamp
  once. It knows at least the newest 16,384 stamps of an index, and counts every stamp
  between the first and the last of the older ones as given. The forwarder maps
  positions to clock keys only where it writes to the Core. A local reader, such as Arc
  from Phase 41, pairs a series with its group's time in the same frame, never by bus
  alignment across groups.
- **Console forms**: From Phase 47, task forms make data channels only, with no `_time`
  channels (`console/src/feature/ni/task/configureRead.ts:58-67` and its siblings).
  Until then they make index channels as today, which form whole groups (§4.8), and the
  shared helper `console/src/platform/task/channels.ts` keeps its index form. Today a
  form finds its shared index through the device
  (`console/src/feature/ni/task/configureRead.ts:52-55`). From the phase that drops a
  device's index fields, it finds the index by the path at which it makes it, with the
  `retrieveIfNameExists` option of a create of that path
  (`client/ts/src/channel/client.ts:93`), which looks up that exact path from RFC 0119's
  flip, so an index in a device's folder is found. OPC UA's "Use as index" becomes "Use
  as time" at Phase 36.
- **Index reads that Phase 50 removes from the UI**: Phase 47 makes no index channel but
  still reads those of older releases. Phase 50 removes the reads of `isIndex` and
  `index` in `console/src/feature/ethercat/task/configure.ts`,
  `console/src/feature/lineplot/toolbar/Lines.tsx`,
  `console/src/feature/modbus/task/Read.tsx`, `console/src/feature/opcua/task/Read.tsx`,
  `console/src/platform/channel/useEditModal.tsx`,
  `console/src/platform/icd/configure.ts`, `console/src/platform/icd/Details.tsx`,
  `console/src/platform/icd/stored`, `pluto/src/channel/queries.ts`,
  `pluto/src/schematic/drop/drop.ts`, `pluto/src/schematic/tooltip/tooltip.tsx`,
  `pluto/src/telem/aether/remote.ts`, and
  `pluto/src/telem/control/aether/controller.ts`.
- **Writes out**: From Phases 39 and 40, the Kafka write task and the MQTT edge writer
  take each sample's stamp from `frame.time`, in place of the index series of the frame
  (`core/pkg/service/kafka/write_sink.go:98-113`,
  `core/pkg/service/mqtt/edge_task.go:688-698`), so a channel with no index keeps its
  own time and never takes the arrival time.

**Port maps**: Phase 54 takes the port maps off the typed devices, and the entry of a
task then holds the only link between a port and a channel (item 3 of the amendments to
RFC 0081 below). Until then, the phases below keep the link rule that `main` gives each
channel field, which item 6 of those amendments changes. In these phases, most typed
devices declare `@ref kind use` with `@ref on_delete restrict`, map values included
(`schemas/synnax/ni_device.oracle:187-207`). The read channels of the serial port, the
TCP and WebSocket servers, the UDP socket, and the CAN bus detach
(`tcp_server.oracle:28-41`). The MQTT broker's bindings are `restrict` too
(`mqtt_broker.oracle:100-113`, `:137-143`). A channel appears once across the port maps
of a device, which the save checks. For a channel on two ports, the migration keeps the
first in the order of the port maps in the schema, then of port numbers, drops the
others, and writes a warning status. The phase of each integration drops every index
field of its typed device in a new schema version:

- **Phase 32**: The five of the NI device (`ni_device.oracle:188`, `:214`, `:238`,
  `:256`, `:274`).
- **Phase 33**: `read_index` and `write_state_index` of the LabJack device
  (`labjack_device.oracle:410`, `:419`).
- **Phase 34**: `index` of a Modbus read binding (`modbus_server.oracle:325`).
- **Phase 35**: `read_index` and `write_state_index` of the EtherCAT slave
  (`ethercat_slave.oracle:598`, `:605`). A CoE `index` or `pdo_index` is a hardware
  address and stays (`ethercat_slave.oracle:114`, `:133`).
- **Phase 36**: `index` of an OPC UA read binding (`opcua_server.oracle:198`).
- **Phase 37**: `index` of the read channels of the TCP server (`tcp_server.oracle:29`),
  the serial port (`serial_port.oracle:100`), the UDP socket (`udp_socket.oracle:29`),
  the CAN bus (`can_bus.oracle:45`), and the WebSocket server
  (`websocket_server.oracle:32`). `bus.ReadChannels` stays only as the frozen shape that
  the CAN cutover reads (`core/pkg/service/can/cutover.go:46`). The ICD reads of Phase
  37 plan and store each one through the shared read channels
  (`console/src/platform/icd/configure.ts:223`, `:300`,
  `console/src/platform/task/channels.ts:48`).
- **Phase 38**: `index` of an HTTP read binding (`http_server.oracle:142`).
- **Phase 39**: `index` of a Kafka read binding (`kafka_cluster.oracle:97`).
- **Phase 40**: `index` of an MQTT read binding and of a Sparkplug tag
  (`mqtt_broker.oracle:100`, `:137`).

**Amendments to RFC 0081:**

1. **§4.1**: No typed device stores an index key or, from Phase 54 of this RFC, a
   channel.
2. **Task configs** (RFC 0081 Phase 22): A config holds the typed device key, ports,
   hardware facts, and scales, and no clock. Until Phase 54 of this RFC the Console
   still makes data channels.
3. **Provisioning** (Phase 54 of this RFC): A deploy makes the channels that the task
   lacks, in the Core and in one transaction, for every integration whose tasks make
   channels: NI, LabJack, OPC UA, EtherCAT, Modbus, Logix, HTTP, Kafka, MQTT, RTSP, CAN,
   serial, TCP, UDP, and WebSocket. No client builds channel names after that. Each
   integration names the places in its config that hold a channel, and the Core decides
   the rest:
   - The entry of the task is the only link between a port and a channel, so the port
     maps leave the typed devices. A channel stays the same channel, with its name and
     its history, when its port or its device changes. The upgrade writes the channel of
     each port into the entries that name none.
   - A new entry gets a new channel. A port never brings an old channel back.
   - A blank name becomes the device name and the port, such as `daq_left_ai_0`. A taken
     name gets a number, such as `daq_left_ai_0_2`.
   - The name of a new channel holds its folder, such as `engine.fuel.level`. A deploy
     makes the folders that do not exist, in the project of the task. A name with no
     folder goes to the top level. There is no automatic folder for a device.
4. **Names and paths**: A device name follows the channel name rule of RFC 0119 and is
   unique across device types within a project's path space: the project's own devices
   and the Core-wide ones. Two projects may each hold a device named `mod1`, and a
   Core-wide device's name is taken in every project: the Core refuses a Core-wide
   `mod1` while a project holds `mod1`, and the reverse. Today every device is
   Core-wide, so the shared unique space of RFC 0119 §4.1 over the typed device tables
   enforces the rule. A unique space gives each entry one value, so it cannot make a
   Core-wide name clash with every project while two projects do not clash
   (`gorp/unique.go`). The design that gives devices a project owner adds a NEW scoped
   unique check in Gorp for that, for every record type it owns, never as a check in a
   service. Rejected: names unique across the Core, which refuse a fleet of identical
   stands on one Core that each want `mod1`. A search and a picker in the Console also
   find a channel by its points: the name of a device and the address where a task uses
   the channel there, such as `daq left ain2`. Points are computed from the task
   configs, never stored, and each integration gives the other names of an address, such
   as `EIO0` for `DIO8`. The term must match a word of the device and a word of the
   address, so a device name alone finds no channel by its points. A subject who may not
   read the device or the task finds nothing by them. An exact lookup, a client search,
   and Arc take channel paths only (Resolved decisions, item 15).
5. **Devices with no typed home** (RFC 0081 decision 9): The upgrade moves each device
   that the Console or a public Python class of 0.62.1 could store, unless its address
   is not valid, even when a typed table has no field for a part of it. A missing NI
   resource name becomes the device key. A port or a PDO entry that the device cannot
   have, or a Kafka broker that is not valid, is left out alone, and the device moves.
   An EtherCAT slave with no usable network goes under a master named `No network`, on
   the interface `none`, which no scan finds. An MQTT broker moves without a client
   certificate that the Core cannot read, and keeps its server trust. One parameter in
   the query of an HTTP host becomes the API key of a server with no auth. Any other
   query moves to each request of its tasks and to its health check, and a request keeps
   its own value of a parameter. The login of an HTTP host becomes basic auth. It is
   left out beside an API key, or when each request and the health check set their own
   `Authorization` header. A login that basic auth does not take, such as one with no
   user name, becomes an API key in that header. A parameter that is not UTF-8 is left
   out, as no record can hold it. An IPv4 address loses its leading zeros, and a device
   is dropped when they can mean two addresses, as another address can be other
   hardware. A limit out of its range takes the nearest value. Every other device is
   dropped, as decision 9 says, and there is still no quarantine. A value of a device
   never stops the upgrade. Each of these changes but the NI name, the zeros, and the
   certificates that a Kafka CA text leaves out, and each drop, also raises a warning
   status with no owner, so the log is not the only record. No status of the upgrade
   holds a property that can be a password. Rejected: a copy of each dropped record in
   the store, which no code reads and which can hold a password.
6. **Channel bindings** (§3): The binding of a channel in an NI device, a LabJack
   device, a Modbus server, an OPC UA server, an EtherCAT slave, an HTTP server, an MQTT
   broker, or a Kafka cluster is `detach`, not `restrict`, as decision 15 has it for a
   bus. A deleted channel leaves its device, and the next deploy makes a new one. The
   config of a task still refuses the delete of a channel that it names. With
   `restrict`, no one could delete a channel whose task is gone, as no form edits the
   bindings. An RTSP camera keeps `restrict`: its read task names a path, not a channel,
   so nothing else would refuse the delete of a channel in use. These bindings go in
   Phase 54 (item 3), and the camera's channel moves into the config of its read task.

**Amendments to RFC 0113** (the first spool format is #6165's, which proto3 extends with
new fields and no break):

1. **Groups in the spool**: The spool `Header` gains its writer's time groups, and each
   spooled `driver.spool.pb.Frame` gains the frame's group time list by position and the
   keys that the authority filter dropped (item 2). Until Phase 50 the header keeps the
   index key of each channel, as #6165's `indexes` does. A segment that a Driver spooled
   with index keys drains on a Core past Phase 50: the drainer groups each frame by
   index key, writes each index series as the `"time"` of its group, and opens with
   `time_groups`. The drainer retries each storage error, such as `ErrDiskFull`, EIO, or
   a read-only file system (RFC 0121 §5.4), with backoff and a status, and sets aside,
   with a status that names it, only a segment that fails its own checks. An open
   refused for stored data, after a retry, skips, per key, the samples up to the end of
   the stored domain that holds the open's start, never up to the key's newest sample,
   counts in its status each frame that loses a sample, once, as RFC 0113 drops an
   overlap, and opens again at the next sample, so the frames of the outage that the
   Core never stored still write. It writes the rest of the frame's groups, so a full
   Core disk never loses a spooled segment and a bad one never blocks the spool.
2. **Authority in the spool**: The forwarder spools the frame after the local authority
   filter, as RFC 0113 §3.3 does, and records with it the keys that the filter dropped.
   When the dropped set of a frame changes, the drainer closes its writer and opens one
   on the present keys, so the Core's group check sees whole groups. From Phase 50 the
   new writer continues its clock only when no live writer holds it, else it leases a
   new clock for the rest of the segment. Until then its group names its index, so it
   writes on the index clock beside the live writer, with segments of its own, as the
   Sparkplug history fill does (RFC 0121 §5.8). A change of the dropped set is rare. The
   drainer opens with auto commit off, as RFC 0113 §3.3 has it, so each of its commits
   persists, as on `main`, and from RFC 0121 Phase 6 a persist on the pointer log is a
   `Sync` that the commit waits for (RFC 0121 §4.2); it moves its read offset only after
   a commit returns, so a full disk never drops a spooled frame (RFC 0121 §5.4), and a
   spec fills the disk during a drain. So each dropped key pauses, the rest of its group
   writes, and the authority of the outage holds. Until Phase 50 an index key is the
   time of its group: when the dropped set of a frame holds one, the drainer drops every
   channel of that index from the frame and counts their samples in its status, so it
   never opens a data channel without its index. From Phase 50 authority is per channel,
   and the rule holds only for a segment spooled with index keys, so such a segment
   still drains its good frames.
3. **Phases**: RFC 0113 Phase 7 built #6165's index-keyed records in `driver/spool`, and
   item 2 except its part from Phase 50, which Phase 50 builds. The integration test
   `driver/outage_disk_full` fills the disk during a drain. Item 1 waits for the time
   groups of Phase 30 and the group positions of Phase 31. Phase 31 here follows RFC
   0113 Phase 7: it adds the fields of item 1 to #6165's records, fills them in the
   forwarder, and drains them and an index-keyed segment, with a spec that spools a
   group with no index and drains it, and one that spools on one release and drains on
   the next with no loss.
4. **Calculations on a rack** (RFC 0113 §3.5): The Driver runs a calculation through a
   C++ twin of the join node, with the live rules of §4.7, built at Phase 55 in
   `arc/cpp/stl`, so a rack never pairs inputs of two clocks by position (hard rule 2).
   On the bus the join takes a series' clock from its writer identity and group
   position, as Arc does from Phase 41. RFC 0113 Phases 10 and 11 are built; Phase 55
   makes them pair inputs by sample time. RFC 0113 §3.3, §3.5, and §6 name these
   amendments.

### 4.10 Migration

Stored data and imports always migrate, and only what `core/v0.62.0` shipped is owed.
The migration runs at the first start, before any writer opens. It changes metadata
only, except for the copy of extra times in step 3.

1. **Cesium**: The conversion of RFC 0121 §9 makes each old domain a sealed version 0
   segment with the old index key as its clock key. No byte format changes, since a
   clock is a `uint32` key in every record of RFC 0121.
2. **Channel records**: The chain mints channel v3, which drops `is_index`,
   `local_index`, and `concurrency`, keeps `data_type` as the declared type, and stores
   `key` whole (RFC 0119 §4.0). The index of each channel stays as a fact for the holder
   steps until the upgrade ends. The retire is no step of that chain. It is the last
   composition migration, `v63_retire_indexes`, and it commits in one transaction with
   the holder steps, so a crash leaves the store of v0.62 whole.

   An index with samples goes when a channel that it times has samples, else it stays.
   An index with no samples goes when it times a channel and is not virtual. Any other
   index with no samples is deleted when no record holds it. An index that a record
   refuses to give up, such as the only channel of an enabled task, stays as a timestamp
   channel. It keeps its name, unless a program must stop on it: then it takes the next
   free name (`daq_time_2`), so the program never binds it. The channels that an index
   timed come from the v0.62 records, never from the keys in storage, which also name a
   channel that moved to another index later.

   For each index that timed a channel, also one that stays or that the upgrade deletes,
   the step writes an entry to the retired index table (NEW, `RetiredClock` in
   `core/pkg/service/channel`): its key, its path, the channels that it timed, and the
   channel of its extra times. The entry keeps that channel, and `copied` says whether
   the copy to it is done. Imports read the entries later. A start deletes an entry once
   storage does not name its key, no copy is owed, and none of its channels has a
   record. No API shows the table. The records go through `channel.Writer.RetireIndexes`
   with no storage delete: Cesium keeps the stamps, and the key stays a clock until its
   last user ends it (RFC 0121 §4.1).

3. **Extra times**: An index can hold stamps that time no sample: event marks, or the
   times of a deleted channel. When it holds any, the upgrade makes a channel
   `<name>_extra`, and a warning says why. The stamps copy there after the commit and
   before a writer opens. The entry holds that the copy is owed, so a start after a
   crash ends it, with no stamp twice. A copy that fails raises a warning status, and
   the next start tries again. Until it succeeds, the Core refuses writes to, deletes
   of, and time range deletes of `<name>_extra`.
4. **Recorded clocks**: After the migrations and before any writer opens, the Core names
   to Cesium each stored timestamp channel, and each kept channel that timed others,
   also after a change of its data type (`DB.SetRecordedClocks`, RFC 0121 §5.8). It
   names the whole set again after a create or a delete of such a channel. Continuation
   and pause moves never pick one of these keys as a clock, and no delete of other
   channels takes its stamps. So no stamps of other data reach a user's channel. A kept
   channel still takes writes, as data on the clock of the write.
5. **Holders**: Every holder of an index key migrates in its own chain or composition
   step, at its own phase or at the upgrade that retires the records:

| Holder                                                                                                                                                                         | Rule                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| NI, LabJack, OPC UA server, Modbus server, EtherCAT slave, HTTP server, Kafka cluster, MQTT broker, TCP server, WebSocket server, serial port, UDP socket, and CAN bus devices | A new schema version drops the index fields, each in its integration's phase (§4.9, Port maps)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| HTTP, Kafka, MQTT, and ICD messages                                                                                                                                            | Phase 37 renames the index field to the time field in a new ICD schema version, with each schema and service that embeds `icd.ReadMessage` (HTTP, Kafka, MQTT, UDP, TCP, WebSocket, CAN, and serial), and that step registers at once, since its readers move with it. An HTTP endpoint with several time fields splits into one task for each time. Phase 50 makes no further version, since no stable release shipped the one of Phase 37. The step to that version drops the binding of the field that was the index, and keeps it where no other field has a binding, so an imported `core/v0.62.0` HTTP, Kafka, or MQTT task migrates too                                                                                                                                                                                                                                                                                                                                                                                    |
| OPC UA read                                                                                                                                                                    | A read channel with `is_index` becomes the task's time node, and its binding drops. The step needs no retired index table, and it registers at Phase 36 with the Driver that reads the time node, so no stored task loses its server stamps. At Phase 50 a composition step gives one time to each task that had several: each other time node, with the channels that it timed, goes to a new task with the same settings, and a warning names the new task. Channels that the Driver stamped share one time. A channel CSV import maps a line of its `index` column to the time node (`console/src/feature/opcua/task/csv/csv.ts:17`)                                                                                                                                                                                                                                                                                                                                                                                           |
| Sift                                                                                                                                                                           | One flow for each clock group holds the channels whose samples share their times, and has the name of its first channel (RFC 0104 §4.1). Each channel has a stored position under its own key, in one list. `core/v0.62.0` kept a position for each index, and in `behind` an earlier one for a channel whose values lagged its index. At Phase 50 a composition step gives each channel its own position, from `behind`, else from its index, and drops the index keys from the channels of each upload. An upload that then has no channel ends with a status that says so. The step reads the index of each channel, so it goes before the step that drops retired keys from the `channels` of a stream, since that list is `restrict`, and before the records go                                                                                                                                                                                                                                                              |
| Line plot, log                                                                                                                                                                 | At Phase 50 a composition step clears a line plot axis that names an index that timed a channel, so the plot shows time (`schemas/synnax/lineplot.oracle:230`). A y line or a log channel that names a retired key moves to a new calculated channel `time.of(<data channel>)` at the path of the index, and a warning names it when the index timed several channels                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| Arc and calculation text and graph nodes                                                                                                                                       | A read of a retired key becomes `time.of` of one data channel that the index timed: the lowest key of those that the same program reads, else the one with the latest sample. An Arc that so follows one of several channels has a status that says it. A function input that got the index gets that data channel, and the function reads `time.of` of its input. A write to an index with no data beside it goes to `<name>_extra`. A text that sets its own times beside data stops, and its status names the line and what to do. An `authority` or a `control.set_authority` of an index moves to its data channels: after a moment with a call for the index the level is the lower of the two, and after any other moment with a call it is that of the data. The forms with no exact text stop with an error that names the line, and an Arc that names no index goes on with a warning (decision 46). A calculation's `primary` or `reset` moves to the data channel of its rewrite. An index that stays keeps its reads |
| Schematic symbol, table cell                                                                                                                                                   | A value or a cell that reads a retired key moves to the calculated channel at the path of the index, as a line of a plot does. A symbol that writes one keeps a weak link, the Console shows a deleted channel, and a warning names the symbol                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| Task that sends an index                                                                                                                                                       | The binding moves to the calculated channel at the path of the index                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Access policy                                                                                                                                                                  | A policy that names an index names the calculated channel and the channel of extra times that take its place, if any. Who may read a channel may read its times                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |

- **Order**: The OPC UA read step and the ICD rename register in their own phases (36
  and 37), since their readers move with them. Every other holder step registers at
  Phase 50 as a composition migration, and `v63_retire_indexes` runs last but for the
  graph step, so no `restrict` link blocks it. They commit together. After the commit
  come the copy of extra times, then `Task.SyncConfigs`, so task configs see the edits.
  The step that converts graph Arcs to text goes right after the retire, so the text
  names the final channels. No writer opens during the upgrade.
- **Imports**: A file of v0.62 imports as the upgrade would have changed the same
  record. The version in the file tells it: each type holds its last v0.62 version as a
  fixed number, so a file that v0.63 wrote never converts. A key moves on the decoded
  record, before the drop of links with no target. A read task takes the time of each
  channel from the entry that lists the channel, keeps the fields of one time, and a
  warning names the others. A bare name in text binds over live channels and entries:
  with one match it converts, with several it stays, and a warning names it.
  `<name>_time` of a calculation `<name>` becomes `time.of(<name>)`. A name that no
  channel and no entry has stays, and a warning gives its line and
  `time.of(<data channel>)`. A graph Arc becomes text as at the upgrade, but stays a
  graph when the importer may not retrieve a channel of it or a folder above one, and
  the warning then names no channel. A conversion that fails refuses neither the file
  nor the bundle. When an index timed several channels, an import takes the one with the
  newest sample at the import, the upgrade the one at the upgrade.
- **Specs**: Each step copies the Kafka three-layer specs
  (`core/pkg/service/kafka/versions/v1/migrate_test.go`,
  `core/pkg/service/kafka/migrate_test.go`), one per holder.
- **Cost**: The first start takes longer than one of v0.62, in step with the count of
  channels, and logs what it does.

### 4.11 Hard rules

Each rule closes a way to pair data with the wrong stamps and give no error.

1. **The Arc grouping rule**: The compiler merges outputs only by the proof of §4.8, and
   every other output has a group of its own. No runtime check stands in for it.
2. **The join before any clock move**: Phases 20 to 23 land before Phase 25, the first
   in which a channel can change clocks. Without the join, a calculation pairs inputs on
   two clocks by position, as an Arc node still does
   (`arc/go/stl/wasm/node.go:391-407`).
3. **One alignment space per clock**: The TypeScript cache and Pluto keep one alignment
   space per clock in each block and check the clock of each pair (Phases 14, 15,
   and 17) before Phase 25.
4. **A user's channel is never a group's clock**: Continuation and the pause move drop a
   candidate that is a key of the group or writer (§4.0), and a `time_of` open whose
   source times itself fails at open and names the source. An index channel kept as a
   timestamp channel names itself as its clock, and no other key names it, so the rule
   keeps every group's stamps out of it. It needs no stored flag, which has no home once
   RFC 0121 Phase 8 removes Cesium's channel file.

### 4.12 Package boundaries

| Concern                                                       | Owner                                                                                                | May import                                         | Must not                                                    |
| ------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- | -------------------------------------------------- | ----------------------------------------------------------- |
| `Series.Clock`, `DataTypeCode`                                | `x/go/telem`, `x/ts`, `x/py`, `x/cpp`, from `schemas/x/telem.oracle`                                 | nothing of Synnax                                  | name a channel or a clock record                            |
| Frame codec                                                   | the framer codec package and the three client codecs                                                 | `x/telem`, the key types of `distribution/channel` | read a channel record on decode; resolve anything per frame |
| Declared type                                                 | the channel service                                                                                  | Gorp                                               | Cesium                                                      |
| Key types and the key allocator (the counters and `Allocate`) | `core/pkg/distribution/channel`                                                                      | Gorp KV                                            | hold a service; make a record for a clock                   |
| Clock choice: continuation, leases, pause moves               | Cesium (RFC 0121)                                                                                    | an injected lease of clock keys                    | Gorp, the framer                                            |
| Time groups                                                   | each producer, at writer open                                                                        | its own config or compiled program                 | a stored config                                             |
| The Arc grouping rule                                         | `arc/go/analyzer`                                                                                    | the Arc IR                                         | the runtimes                                                |
| Setting `Clock` on a series                                   | the framer writer and iterator                                                                       | Cesium's public API                                | client readers                                              |
| Type and clock per segment                                    | Cesium (RFC 0121)                                                                                    | `x/telem`                                          | channel names, Gorp                                         |
| The `"time"` key                                              | client write APIs                                                                                    | the writer open response                           | the Core's channel lookup                                   |
| Arrival stamps                                                | the framer writer                                                                                    | `x/telem`                                          | Cesium                                                      |
| Join node                                                     | `arc/go/stl`                                                                                         | Arc runtime types                                  | the Core, channel records                                   |
| Join policy and the primary                                   | the calculation service                                                                              | `arc/go`                                           | Arc flows                                                   |
| Widening of mixed types                                       | client series libraries                                                                              | -                                                  | the Core                                                    |
| Name proposers                                                | each integration, injected into the task service                                                     | channel and group services                         | load-time registration                                      |
| Port to channel link                                          | the config entry of the task (§4.9)                                                                  | the channel key type                               | the typed device                                            |
| Points of a channel, and their other names                    | the task service and each integration, injected into the channel service                             | its device package, task configs                   | exact lookups, Arc                                          |
| Device name uniqueness                                        | a Gorp unique space over the typed device tables (RFC 0119 §4.1), then a scoped unique check in Gorp | Gorp                                               | a check across tables in a service                          |
| The retired index table (Phase 50)                            | `core/pkg/service/channel`, written by the last composition migration                                | Gorp, Cesium's `Keys`                              | show in an API or search                                    |

One shallow package changes. `core/pkg/storage/ts`, which held only Cesium aliases, is
gone, and callers import Cesium (`core/pkg/storage/layer.go:283`). Only the three calls
of `core/pkg/distribution/channel` that forward to Cesium fold into
`core/pkg/service/channel`. The key types and the key allocator stay, below storage,
which leases clock keys from it through an injected open option.

### 4.13 Performance gate

No speed gate runs on `main` or in CI. The box runs the benchmarks of each branch
against `main` and reports the results to the maintainers.

- **R1, the live path pays nothing new**: Per frame, one presence count per declared
  group, one store per series, and one compare per series in each filter. Only an
  adaptive group pays, per pause and per moved channel.
- **R2, reads**: Every read is within 15% of `main` in time, bytes, and allocations,
  with read checks off, at 1 and 8 readers (RFC 0121 §8). The storage branch misses it
  today on point and full reads: the 64 KiB block read per search step, the block cache
  mutex, and `ReadSamples`. Hidden clocks neither cause nor fix those misses and add
  clock finding on top, so Phases 26 to 54 wait on RFC 0121 Phase 7's read fixes, and
  Phase 25 holds its own bound (the read prototype, below). A timed read or stream
  compares with `main`'s read or stream of the same keys and their index channels, and
  an untimed one with `main`'s of the keys alone. The 8-reader reads run on the OS file
  system at the read shapes of RFC 0121 §8.
- **The read prototype** (Phase 18): The storage reads of §4.5 on the pointer log, with
  today's index keys as clocks and no format change. It ships with one-clock specs; the
  multi-clock specs land with the first phase that moves a key, and the reads with two
  clocks or 64 pauses are measured on a commit of the bench branch that is never merged.
  Phases 26 to 54 merge only when the one-clock reads are within 15% of `main`, the
  prototype is within 3% of the storage branch on them, and the reads with two clocks or
  64 pauses are within 2 times their one-clock reads. Phases 24 and 25 merge before RFC
  0121 Phase 8, behind its open option, so no production read changes. Phase 24 changes
  no read. Phase 25 keeps its one-clock reads within 3% of the same reads on the pointer
  log of `main` at its merge base, with no new allocation, and measures a moved key with
  two clocks and with 64 clock changes, each within 2 times its one-clock read. RFC 0121
  Phase 8's read gate then measures every read with Phase 25 in it. A failed gate stops
  the line for a new plan, with no waiver.
- **The compare script**: Before the prototype is measured, the box's
  `scripts/compare_benchmarks.py` gets `layout=log` cases for `ReadDomains`,
  `ReadSamples`, and `StreamFixedSpan`, puts `ReadOneClock` and `SeekPointerLog` in its
  read group, fixes its `ts/codec` path, and reads its table against 15%, not its 5%
  exit code. New cases: `keys=108`, `clocks=2`, `clocks=64`, `jumps=64`, `parts=true`,
  and `channels=108`.
- **New benchmarks**: The box adds these and runs each on `main` first for a base:
  `RunParallel` forms of the read benchmarks at 8 readers; a point read and `SeekGE` on
  both layouts; a relay benchmark from writer to streamer at 1 and 100 subscribers, with
  timed and untimed keys; a calculation at a 10:1 rate ratio over 10 chunks of the
  slower input; a persist-only auto commit case in `BenchmarkWrite`; and bytes for the
  TypeScript cache and codec benchmarks.
- **P**: `BenchmarkReadDomains` with `jumps` of 16, 32, 64, and 128 measures one key
  against the same key on a clock of its own. P is the largest count whose read costs at
  most 2 times the own clock.
- **Method**: Each benchmark runs 10 rounds, base and head interleaved on one quiet
  host, after one run of `main` against `main` that measures the noise.
- **Bar**: Outside reads, a time rise over 5% at p < 0.05 in `benchstat`, or any rise in
  allocations per operation. TypeScript and Python measure time, and TypeScript bytes
  are held to the read bar. New work that the base never did is held to its bound in RFC
  0119 §4.8 instead.
- **Floors**: A target is a ratio to a floor measured in the same run by a Go benchmark
  of the standard library: `BenchmarkFloorCopy`, the time of `copy` over n bytes. A
  floor never gates. Each ratio is on a shape that the box records on `main`, as
  channels × samples of `float32` (4 kB of payload). A codec ratio is the bench host's
  base ratio plus the 5% of the bar.

| Path                        | Benchmarks                                                                                              | Target                                                                                                                                                                                         | Napkin sketch                                                                                                                                                                            |
| --------------------------- | ------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Encode                      | `BenchmarkEncode`, `codec.bench.ts`, the single-channel benchmarks of the box                           | Steady state: 0 extra bytes, 0 extra allocations, time within noise of the baseline at every recorded shape. 100 × 10: at most 300 times the copy floor of 4 kB. 1000 × 1: at most 3,650 times | On the bench host a 4 kB copy takes 28 ns, in cache. 100 × 10: 100 series at about 77 ns (7.7 µs). 1000 × 1: 1000 series at about 96 ns (96 µs). One XOR and OR per series adds under 1% |
| Decode                      | `BenchmarkDecode` and its client twins                                                                  | Steady state: 0 extra allocations, time within noise of the baseline at every recorded shape. 100 × 10: at most 450 times the copy floor of 4 kB. 1000 × 1: at most 3,650 times                | One allocation and one copy per series: 100 × 10 is about 116 ns per series (11.6 µs), 1000 × 1 about 96 ns (96 µs). A 4-byte store per series hides in both                             |
| Write                       | framer `BenchmarkWrite`, `BenchmarkOpen`                                                                | Within noise. One store per series, no new map lookup                                                                                                                                          | The validator already looks up each series (`validator.go:104`); the clock sits in the same value                                                                                        |
| Stream                      | `BenchmarkStreamKeyChange`, TypeScript cache and line plot benchmarks                                   | Within noise. One compare per series in each filter and per series pair in a reader                                                                                                            | A relay filter over 501 series is 501 lookups (10 µs) today; 501 compares add about 0.25 µs                                                                                              |
| Live calculator             | Box benchmarks: 1 kHz on one clock, 1 kHz with 1 Hz, 10 kHz                                             | One clock: within noise. Two clocks: no worse than arrival pairing on the baseline. No allocation and no scheduler cycle per sample                                                            | The join steps one cursor per input per output sample, about 5 ns, and each input keeps its last 16 intervals sorted, about 20 ns per sample. At 10 kHz, 250 µs of CPU per second        |
| Historical calculation read | `BenchmarkIteratorHistorical`, `BenchmarkIteratorCalc_TwoClocks`                                        | One clock: within noise. Two clocks: at most 2 times the one-clock time per output sample                                                                                                      | Open costs about 1.9 ms, mostly compile. A merge of 1 M samples at 5 ns is 5 ms                                                                                                          |
| Driver frame build          | the Driver frame build benchmark, `write_task_bench.cpp`, with the bus publish under its exclusive hold | 8n bytes of stamps written per clock, once. Time within noise for one clock, lower for a task that had several index keys                                                                      | 1000 stamps are 8 kB. A task with k index keys writes them k times today (`driver/common/sample_clock.h:236-241`)                                                                        |

## 5 Implementation phases

Before Phase 2, the box fixes its compare script. Before the first phase that changes
the path of a §4.13 benchmark merges, the box adds that benchmark and records its
baseline at a fixed `main` commit; none of it merges. Each later run shows current
`main` and that baseline. The phases then follow one order: the shared storage fixes
(Phases 2 to 4), the additive parts while index channels exist (Phases 5 to 17), the
read prototype (Phase 18), the export (Phase 19), the join (Phases 20 to 23), hidden
clocks (Phases 24 to 28), the producers and readers (Phases 29 to 45), and the removals
(Phases 46 to 50). Phases 51 to 54 follow, and Phase 55, the C++ join of rack
calculations, may land any time after Phase 41. Each phase is one PR of up to about
2,000 hand-written lines, specs and generated code not counted. Phase 8 is an exception:
its codec piece is about 3,390 lines and ships alone. Phase 41 is one PR, past the
target if it must be, since a split would leave a release between the parts. Phase 50 is
two PRs with no release between them: the first ends every runtime use of an index, and
the second changes the records. At the upgrade the second runs the channel step, then
the holder steps, then the retire (§4.10). Phases 46 to 49 remove every client use of
`is_index` and `index`, and Phase 50 removes the fields from the generated payloads with
`schemas/synnax/channel.oracle`, so its regeneration breaks no user outside its touches.
A phase that grows past the limit splits along its touches before it opens, each part
green alone.

- **Shared storage fixes**: Today on the pointer log, every writer open seals its
  segments, a `client.write` loop steps the alignment counter at each call, and a
  handoff drops uncommitted samples. Phases 2 to 4 fix all three for index channels too,
  before RFC 0121 Phase 8 makes the pointer log the only layout.
- **Additive parts**: From Phase 13 a script writes `"time"` and reads `frame.time`
  while index channels exist, and from Phase 44 it makes stored channels with no index
  channel. So users move writes, reads, and creates before Phases 46 to 50 remove the
  index API. Until Phase 44, readers may take a channel's clock from its index channel,
  since a channel of an index channel stays on that index's clock (§4.8). An export or
  the cache join that does so fails on a series whose clock differs, with an error that
  names the channel and its index channel, and never drops it. A calculated channel's
  series carries its stamps under its `<name>_time` key from Phase 21, and under its
  clock (§4.7) from Phase 44, which deletes the `<name>_time` records that nothing uses.
- **Releases**: Each phase is safe to release alone, except the first PR of Phase 50:
  that phase is two PRs, and `main` is not releasable between them. Until Phase 50 the
  channels of each index channel form one whole group on that index's clock (§4.8), and
  the storage branch's shared clock writer keeps index channels under write control. So
  tasks, Arc programs, and scripts that use index channels keep working at every phase.
  The release notes name the six script breaks: a read of a stored `<name>_time` record
  that nothing else uses, which Phase 44 deletes; `is_index=` and `index=`, which Phases
  46 to 49 remove from each client; the CSV header, which has one `time` column from
  Phase 19 in place of one column per index; the TDMS layout, which from Phase 19 has
  one `time` group that holds the float channels, while each channel of another type
  keeps a group of its own with a `time` channel, and in both formats a data channel
  named `time` becomes `time (<key>)`; the OPC UA read channel's `is_index` and the ICD
  read message's `index`, which Phases 36 and 37 rename to the time node and `time`, and
  which the regenerated client models then drop with no error; and from Phase 50 a read
  that names a retired index by name or key, such as
  `client.read(tr, ["time", "temperature"])`, which fails with an error that names
  `frame.time`. No old field stays as an input, since no `core/v0.62.0` script is owed.
  Phases 36 and 37 move the repository's own integration tests and examples that set the
  old fields.
- **No channel before its readers**: No stored channel and no calculation exists with no
  index channel before Phase 44, and Phase 44 follows every reader that keys on an
  index: the export (19), Pluto (17), the cache (16, and its join by clock in Phase 44
  itself), `frame.time` (13), the client writers and the `Controller` (29, 30), the
  hardware read tasks (32 to 36, 38), the Kafka and MQTT writes (39, 40), and Arc (41).
  Sift (42) lands after Phase 44, in its stack, and refuses such a channel until then.
  Phase 44 moves the Pluto log itself, which takes a channel with no index as unstored
  today (`pluto/src/log/aether/telem/sources.ts:930`), the channel form, which refuses a
  data channel with no index (`pluto/src/channel/queries.ts:52-55`), and the create
  modal's spec of that refusal
  (`console/src/platform/channel/useCreateModal.browser.spec.ts:530-544`). RFC 0121
  Phase 8 moves Cesium's create checks into the channel service (RFC 0121 §4.0). Phase
  44 drops the check that a data channel names an index, and Phase 50 drops the index
  checks. Task forms make index channels until Phase 47. The Driver already reports an
  error when the Core runs another minor (`driver/rack/factories.cpp:100-108`), so it
  updates with the Core.

Dependencies on other RFCs, on a later phase, and on the read gate: the phase table
names only earlier phases of this RFC, so the issues of these phases take their blockers
from this table too.

| Phase      | Waits for                                                                                                                                                                                                     |
| ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 2 to 4, 18 | RFC 0121 Phase 6, the pointer log                                                                                                                                                                             |
| 21, 24     | RFC 0119 Phase 3, the calculation record, which also stops the Core from reading node bits, so Phase 24 can give clock keys their range                                                                       |
| 42         | Phase 44, which makes the stored channels with no index that it sends                                                                                                                                         |
| 26, 27     | Phase 25, and for Phase 27 also the reads of users in parts. Neither waits for RFC 0121 Phases 7 and 8: no production channel moves between clocks, and no clock without a record exists, before Phase 44     |
| 28 to 54   | RFC 0121 Phases 7 and 8, since from Phase 44 production channels move between clocks, which only the new layout holds and only Phase 7's read fixes keep within the read bound, and the read gate of Phase 18 |
| 31         | RFC 0113 Phase 7, which spools in the form of §4.9                                                                                                                                                            |
| 44         | RFC 0119 Phase 14, which builds the retargets                                                                                                                                                                 |
| 50         | RFC 0119 Phases 1 and 31, and RFC 0081 Phases 21 to 23 for every integration                                                                                                                                  |
| 54         | RFC 0081 Phases 21 to 23                                                                                                                                                                                      |

Other RFCs wait on this one: RFC 0119 Phases 3 and 25 and RFC 0121 Phase 5 on Phase 1,
which carries code moves that they need; RFC 0121 Phase 8 on Phases 2 to 4, 8, 9, 14,
19, 24, and 25 (RFC 0121 §12). RFC 0113 Phases 10 and 11 are built, and Phase 55 makes
them pair inputs by sample time (§4.9).

Compatibility: Phase 8 changes the wire once, with the handshake of §4.2. Phase 13 adds
`WriterResponse.clocks`. Phase 28 adds the writer config fields and keeps field 9
(`auto_index`) with its meaning on `main` until Phase 50: a write that holds the index
uses its stamps, where an `arrival_timed` write fails. Phase 44 deletes the stored
`<name>_time` records that nothing uses, after it moves the views off them. Phases 32 to
40 mint one schema version each, with migrations, for each schema that the Port maps of
§4.9 name: the NI device (from v2); the LabJack device, the OPC UA, Modbus, TCP,
WebSocket, and HTTP servers, the EtherCAT slave, the Kafka cluster, the MQTT broker, the
serial port, the UDP socket, and the CAN bus (each from v0); and OPC UA, HTTP, Kafka,
MQTT, and ICD (from what `core/v0.62.0` shipped). Phase 37 mints one more for each
schema that embeds the ICD message. Line plot v11 and log v6 take no new shape. Phase 50
mints channel v3 from v2, and a frozen copy of the Sift progress that `core/v0.62.0`
stored in statuses. Keys of `core/v0.62.0` keep their numbers.

| Pieces in flight                                              | Fate                                                                  | Phases                  |
| ------------------------------------------------------------- | --------------------------------------------------------------------- | ----------------------- |
| SY-6394: the type code enum, 16a to 16e                       | Landed                                                                | 5 to 10                 |
| SY-6395: mixed types                                          | Landed                                                                | 11                      |
| SY-6396 (15a to 15d) and SY-6926: the join                    | Stay, as the precondition of hard rule 2                              | 20 to 22                |
| SY-6400: each writer its own clock                            | Goes: storage picks each clock                                        | 24 to 28                |
| SY-6401: type and clock changes                               | Changes: type changes only                                            | 52                      |
| SY-6404: task channels in the Core and retired index channels | Changes: splits in two                                                | 50, 54                  |
| SY-6397, 17a to 17c, 18a to 18l, SY-6763                      | Stay                                                                  | RFC 0121 Phases 5, 6, 8 |
| Storage read fixes                                            | New                                                                   | RFC 0121 Phase 7        |
| 17d: one clock per writer, and SY-6863: shared clock writers  | Change: commit first replaces `Pending`, and groups replace one clock | 4, 25, 50               |
| 18m: the switch, and 18n: no channel file                     | Stay, after Phases 2 to 4                                             | RFC 0121 Phase 8        |
| SY-6402: the old format's delete                              | Stays                                                                 | 53                      |

Landed on `main`: Phase 1 (PR #7836), Phases 2 to 4 (PRs #10322, #10521, and #10679),
Phases 5 to 8 (PRs #7906, #7936, #7948, and #7949), Phase 9 (PRs #7954, #10328, and
#10467), Phase 10 (PR #7956), Phase 11 (PRs #8010, #10320, and #10502), Phase 12 (PRs
#8155 and #9004), the reads of Phase 13 (PR #8362), Phases 14 to 17 (PRs #10212, #10221,
#10259, and #10271), Phase 18 (PRs #10864 and #10881), Phases 19 and 20 (PRs #10261 and
#10558), Phase 21 (PRs #10878, #11275, and #11367), Phase 22 (PRs #8063 and #11292), and
Phases 23 and 24 (PRs #10626 and #11145). In the table, Phases 9, 11, and 13 leave out
what had landed when they were written. A landed phase gets no new issue.

| Phase | Scope                                                        | Touches                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | Depends on                                     |
| ----- | ------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------- |
| 1     | Move and rename code ahead of the channel work               | `core/pkg/storage/ts`, `core/pkg/distribution/channel`, `core/pkg/service/channel`, `core/pkg/service/arc`, `arc/go/analyzer`, `client/ts/src/framer/cache`, `core/pkg/service/calculation`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | -                                              |
| 2     | Take over open segments at writer open                       | `cesium`, `cesium/internal/segment`, `cesium/internal/state`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | -                                              |
| 3     | Number each clock once per session and continue stretches    | `cesium`, `cesium/internal/state`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | 2                                              |
| 4     | Commit the old holder first at a control handoff             | `cesium`, `cesium/internal/state`, `core/pkg/distribution/framer/writer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 2                                              |
| 5     | Add the data type code enum to the telem schema              | `schemas/x/telem.oracle`, `x/go/telem`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | -                                              |
| 6     | Name the clock of each series in every language              | `x/go/telem`, `x/ts/src/telem`, `x/py/x/telem`, `x/cpp/telem`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | 5                                              |
| 7     | Stamp the clock of each series in the Core                   | `cesium/internal/unary`, `core/pkg/service/framer`, `core/pkg/api/framer`, `core/pkg/transport/http/framer`, `arc/go/stl/channels`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | 6                                              |
| 8     | Declare each series' type and clock in the frame codecs      | `core/pkg/distribution/framer/codec`, `client/ts/src/framer`, `client/py/synnax/framer`, `client/cpp/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 7                                              |
| 9     | Order Python frames and Arc `on` nodes by stretch            | `client/py/synnax/framer`, `arc/go/stl/channels`, `arc/cpp/stl/channels`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 8                                              |
| 10    | Swap the codec state when the relay applies new keys         | `core/pkg/distribution/framer/relay`, `core/pkg/service/framer/streamer`, `core/pkg/transport/grpc/framer`, `core/pkg/transport/http/framer`, `client/ts/src/framer/codec`, `client/py/synnax/framer`, `client/cpp/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 8                                              |
| 11    | Accept mixed data types in C++ readers and writes out        | `x/cpp/telem`, `arc/cpp/stl/channels`, `core/pkg/service/icd`, `x/go/json`, `core/pkg/service/kafka`, `core/pkg/service/mqtt`, `driver/icd`, `driver/http`, `driver/codec`, `driver/ni`, `driver/labjack`, `driver/modbus`, `driver/ethercat`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | 1                                              |
| 12    | Send the time of its data with every read and stream         | `core/pkg/distribution/framer/relay`, `core/pkg/service/framer/iterator`, `core/pkg/service/framer/calculation`, `core/pkg/api/framer`, `core/pkg/transport/grpc/framer`, `client/ts/src/framer`, `client/py/synnax/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 10                                             |
| 13    | Write time by channel in Python and TypeScript               | `core/pkg/service/framer/writer`, `core/pkg/api/framer`, `core/pkg/transport/grpc/framer`, `core/pkg/transport/http/framer`, `client/py/synnax/framer`, `client/py/synnax/ranger`, `client/ts/src/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 12                                             |
| 14    | Keep one alignment space and floor per clock in cache blocks | `client/ts/src/framer/cache`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 12                                             |
| 15    | Tell a pause from a dropped frame in the cache join          | `client/ts/src/framer/cache`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 14                                             |
| 16    | Bring time through the TypeScript cache to subscribers       | `client/ts/src/framer/cache`, `client/ts/src/framer`, `pluto/src/telem/aether`, `pluto/src/vis`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | 15                                             |
| 17    | Draw lines against each series' own time in Pluto            | `pluto/src/telem/aether`, `pluto/src/vis/line`, `pluto/src/lineplot`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 16                                             |
| 18    | Find each segment's clock in one storage read step           | `cesium`, `cesium/internal/unary`, `cesium/internal/domain`, `core/pkg/service/framer/iterator`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | 2, 12                                          |
| 19    | Export one time column in CSV and TDMS                       | `core/pkg/transport/http/framer`, `core/pkg/api/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 12                                             |
| 20    | Pair calculation inputs by sample time in a join node        | `arc/go/stl`, `core/pkg/service/calculation`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 11                                             |
| 21    | Join calculations live and in history from a primary         | `core/pkg/service/calculation`, `core/pkg/service/framer/iterator`, `core/pkg/service/framer/calculation`, `core/pkg/distribution/framer/writer`, `client/ts/src/framer/cache`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 13, 17, 19, 20                                 |
| 22    | Join string inputs of calculations                           | `arc/go/stl`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 21                                             |
| 23    | Pair XY plots across clocks by time                          | `pluto/src/vis/line`, `pluto/src/lineplot`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 17, 20                                         |
| 24    | Lease clock keys from a counter of their own                 | `core/pkg/distribution/channel`, `core/pkg/service/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 3                                              |
| 25    | Open each Cesium writer on time groups                       | `cesium`, `cesium/internal/state`, `core/pkg/distribution/framer/writer`, `core/pkg/storage`, `core/pkg/service`, `core/pkg/service/fault`, `core/cmd/start`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 4, 18, 22, 23, 24                              |
| 26    | Move often paused script channels to clocks of their own     | `cesium`, `cesium/internal/state`, `core/pkg/distribution/framer/writer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 25                                             |
| 27    | End each clock with its last user                            | `cesium`, `cesium/internal/state`, `core/pkg/service/channel`, `core/cmd/purge`, `core/pkg/distribution/framer/deleter`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 25                                             |
| 28    | Take time groups at writer open in the Core API              | `core/pkg/api/framer`, `core/pkg/transport/grpc/framer`, `core/pkg/transport/http/framer`, `core/pkg/service/framer/writer`, `core/pkg/distribution/framer/writer`, `core/pkg/service/channel`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 26, 27                                         |
| 29    | Write time groups from Python and TypeScript                 | `client/py/synnax/framer`, `client/py/synnax/control`, `client/py/synnax/channel`, `client/py/synnax/ranger`, `client/ts/src/framer`, `client/ts/src/channel`, `pluto/src/telem/control`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 13, 28                                         |
| 30    | Write time groups from C++, C, and LabVIEW                   | `x/cpp/telem`, `client/cpp/framer`, `client/clib`, `client/lv`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 28                                             |
| 31    | Build Driver frames with one time series per group           | `driver/common`, `driver/bypass`, `driver/pipeline`, `driver/control`, `driver/spool`, `x/cpp/telem`, `client/cpp/framer`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 30                                             |
| 32    | Group NI task channels by task                               | `driver/ni`, `schemas/synnax/ni_device.oracle`, `core/pkg/service/ni`, `console/src/feature/ni`, `schemas/synnax/versions`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 31                                             |
| 33    | Group LabJack task channels by task                          | `driver/labjack`, `schemas/synnax/labjack_device.oracle`, `core/pkg/service/labjack`, `console/src/feature/labjack`, `schemas/synnax/versions`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 31                                             |
| 34    | Group Modbus task channels by task                           | `driver/modbus`, `core/pkg/service/modbus`, `core/pkg/service/layer.go`, `console/src/feature/modbus`, `schemas/synnax/modbus_server.oracle`, `schemas/synnax/versions`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 31                                             |
| 35    | Group EtherCAT task channels by task                         | `driver/ethercat`, `core/pkg/service/ethercat`, `core/pkg/service/layer.go`, `console/src/feature/ethercat`, `schemas/synnax/ethercat_slave.oracle`, `schemas/synnax/versions`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 31                                             |
| 36    | Time OPC UA reads by a task time node                        | `driver/opcua`, `schemas/synnax/opcua.oracle`, `schemas/synnax/opcua_server.oracle`, `core/pkg/service/opcua`, `console/src/feature/opcua`, `schemas/synnax/versions`, `core/pkg/service/task`, `integration/tests/driver`, `client/py/examples`, `site/docs/src/docs/reference/hardware`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 31                                             |
| 37    | Time ICD message reads by their time field                   | `driver/icd`, `schemas/synnax/icd.oracle`, `core/pkg/service/icd`, `console/src/platform/icd`, `schemas/synnax/versions`, `schemas/synnax/http.oracle`, `schemas/synnax/kafka.oracle`, `schemas/synnax/mqtt.oracle`, `schemas/synnax/udp.oracle`, `schemas/synnax/tcp.oracle`, `schemas/synnax/serial.oracle`, `core/pkg/service/http`, `core/pkg/service/kafka`, `core/pkg/service/mqtt`, `core/pkg/service/udp`, `core/pkg/service/tcp`, `core/pkg/service/serial`, `core/pkg/service/task`, `console/src/feature/http`, `console/src/feature/kafka`, `console/src/feature/mqtt`, `driver/http`, `integration/tests/driver`, `client/py/examples`, `site/docs/src/docs/reference/hardware`, `schemas/synnax/tcp_server.oracle`, `schemas/synnax/serial_port.oracle`, `schemas/synnax/udp_socket.oracle`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/websocket_server.oracle`, `schemas/synnax/can.oracle`, `schemas/synnax/websocket.oracle`, `core/pkg/service/can`, `core/pkg/service/websocket`, `console/src/platform/task` | 31                                             |
| 38    | Time HTTP reads by their time field                          | `driver/http`, `schemas/synnax/http.oracle`, `core/pkg/service/http`, `console/src/feature/http`, `schemas/synnax/versions`, `schemas/synnax/http_server.oracle`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | 37                                             |
| 39    | Time Kafka reads by group and writes by frame time           | `core/pkg/service/kafka`, `schemas/synnax/kafka.oracle`, `console/src/feature/kafka`, `schemas/synnax/versions`, `schemas/synnax/kafka_cluster.oracle`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | 37                                             |
| 40    | Time MQTT reads by group and writes by frame time            | `core/pkg/service/mqtt`, `core/pkg/service/driver`, `core/pkg/service/layer.go`, `schemas/synnax/mqtt.oracle`, `console/src/feature/mqtt`, `schemas/synnax/versions`, `schemas/synnax/mqtt_broker.oracle`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 37                                             |
| 41    | Pair Arc reads by clock and group its outputs                | `schemas/arc/ir.oracle`, `arc/go/analyzer`, `arc/go/ir`, `arc/go/stl/channels`, `arc/cpp/runtime`, `arc/cpp/stl/channels`, `core/pkg/service/arc/runtime`, `core/pkg/service/arc/task`, `driver/arc`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 31                                             |
| 42    | Time Sift by clock                                           | `core/pkg/service/sift`, `schemas/synnax/sift.oracle`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | 28                                             |
| 43    | Read a channel's time in Arc                                 | `arc/go/stl/time`, `arc/cpp/stl/time`, `core/pkg/service/arc`, `core/pkg/service/calculation`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | 41                                             |
| 44    | Accept stored channels with no index channel                 | `core/pkg/service/channel`, `core/pkg/api/channel`, `core/pkg/service/metrics`, `pluto/src/log`, `pluto/src/channel`, `core/pkg/service/framer`, `core/pkg/distribution/framer/iterator`, `core/pkg/service/calculation`, `core/pkg/service/kafka`, `core/pkg/service/mqtt`, `core/pkg/service/icd/read`, `console/src/platform/channel`, `client/py/tests`, `client/ts/src/framer/cache`, `docs/agents/domain-model.md`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 19, 29, 30, 32, 33, 34, 35, 36, 38, 39, 40, 41 |
| 45    | Move the examples and integration tests to time              | `client/py/examples`, `client/ts/examples`, `integration`, `scripts/runners`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 32, 33, 34, 35, 36, 37, 38, 39, 40, 43, 44     |
| 46    | Remove index channels from the Python client                 | `client/py/synnax`, `client/py/tests`, `scripts/check_wheels_py.sh`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 45                                             |
| 47    | Remove index channels from the Console                       | `console/src/feature`, `console/src/platform`, `pluto/src/channel`, `integration/console`, `docs/agents/ux`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 45                                             |
| 48    | Remove index channels from the C++ and C clients             | `client/cpp`, `client/clib`, `client/lv`, `driver`, `arc/cpp/runtime`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | 45                                             |
| 49    | Remove index channels from TypeScript and Pluto              | `client/ts/src`, `pluto/src/telem`, `pluto/src/log`, `pluto/src/schematic`, `studio`, `client/ts/smoke`, `pluto/src/lineplot`, `pluto/src/vis/line`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 45, 47                                         |
| 50    | Retire index channel records                                 | `schemas/synnax/channel.oracle`, `core/cmd/start`, `client/ts/src/channel`, `client/py/synnax/channel`, `core/pkg`, `core/testdata`, `schemas/synnax/versions`, `client/cpp/channel`, `client/py/synnax/framer`, `client/py/synnax/control`, `client/ts/src/framer`, `pluto/src/telem`, `driver`, `arc/cpp/runtime`, `arc/go`, `cesium`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 19, 42, 43, 44, 46, 48, 49                     |
| 51    | Document time without index channels                         | `site/docs`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 50                                             |
| 52    | Allow data type changes                                      | `cesium`, `cesium/internal/state`, `cesium/internal/unary`, `cesium/internal/domain`, `cesium/internal/index`, `core/pkg/distribution/framer`, `core/pkg/service/channel`, `core/pkg/service/framer`, `core/pkg/transport/grpc/framer`, `core/pkg/transport/http/framer`, `core/pkg/api/framer`, `core/pkg/service/icd`, `core/pkg/service/arc`, `console/src/feature/channel`, `core/pkg/service/sift`, `core/pkg/service/kafka`, `core/pkg/service/mqtt`, `client/cpp/framer`, `client/cpp/channel`, `driver/bypass`, `x/go/telem`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 11, 14                                         |
| 53    | Delete the old Cesium format                                 | `cesium`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 1                                              |
| 54    | Create task channels in the Core at a deploy                 | `core/pkg/service/task`, `core/pkg/service/ni`, `core/pkg/service/labjack`, `core/pkg/service/opcua`, `core/pkg/service/ethercat`, `core/pkg/service/modbus`, `core/pkg/service/logix`, `core/pkg/service/http`, `core/pkg/service/kafka`, `core/pkg/service/mqtt`, `core/pkg/service/rtsp`, `core/pkg/service/can`, `core/pkg/service/serial`, `core/pkg/service/tcp`, `core/pkg/service/udp`, `core/pkg/service/websocket`, `console/src/platform/task`, `console/src/platform/icd`, `console/src/platform/bus`, `console/src/feature`, `client/py/synnax`                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 50                                             |
| 55    | Pair rack calculation inputs in a C++ join node              | `arc/cpp/stl`, `driver/arc`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 21, 41                                         |

## 6 What this RFC does not cover

- Channel names, folders, references, and the calculation record (RFC 0119).
- Cesium formats, the alignment counter, claims, and the conversion (RFC 0121).
- The constant-step time series and frame compression (PR #6147).
- Units, limits, the link from a channel to an enumeration, T-zero, templates, the
  maximum length of a string sample, state and command pairs, and clock correction.
- Stored calculation outputs and linear interpolation. Calculations on a rack are RFC
  0113's; this RFC adds only their join (§4.9, Amendments to RFC 0113, item 4).

## 7 Resolved decisions

Every open rule of this RFC takes the most robust option, with a stop for a new plan at
a failed gate. Decisions 10, 13, 19, 29, 32, and 35 to 44 settle them.

1. **Sparse overrides over dense fields**: Rejected: a type byte on every series of a
   frame that is not steady, a shared clock per frame, and defaults fixed for the life
   of a state. After a clock move, every stream of the moved channels would leave the
   plain path. The trade is real: that form's first frame for a 500-channel task is 506
   bytes, not 5013.
2. **Defaults in band, not from records on both sides**: Two reads of a record can
   differ once types change, and the decoder would misread bytes with no error.
3. **The agreed type is fixed in a state; the agreed clock moves**: A type code that
   moved the agreed type is a "types changed" message.
4. **A type code, not a type name**: A name costs about 8 bytes per series and a string
   compare.
5. **The first frame is the version guard, with no new media type**: A media type gates
   WebSocket and HTTP (`freighter/go/http/stream_server.go:152-157`), not gRPC.
6. **PR #6147 and this codec share bit 7**: No bit conflict exists: both use bit 7 as
   the shipped extension marker. Its constant-step form is a choice per series, so it
   takes kinds bit 2. The difference is its new media type: this RFC keeps one media
   type with a handshake in band.
7. **A declared clock list, not a derived one**: Rejected: both sides derive the key
   list from the clock overrides, with no new byte. Four codecs must then derive one
   list, and a difference is a silent misread under `allChannelsPresent`. The cost here
   is 4 + 4N bytes per change.
8. **Time travels with data by default; a key can be untimed**: A value display needs no
   stamps, and a stream of hundreds of readouts would pay 8 bytes per sample for time it
   never draws. The option is per key, not per stream, because the Console shares one
   stream across every display. Rejected: time always (it costs every value display),
   and an option per stream (one plot in the shared stream would turn time on for every
   readout). Untimed keys ship in the same PR as closed frames, which would otherwise
   double the stream bytes of a value display. A read that returns a bare series is
   untimed.
9. **Storage picks each clock, and nothing stores it**: Rejected: a clock per producer,
   named in task configs and kept per client ID in the framer, which needs owner
   lookups, pending-drop notes, and a unique space of clock keys; and a clock per
   session, which makes 864,000 clocks per day for a 10 Hz `client.write` loop.
   Continuation keeps one clock where a producer kept one.
10. **Time is a key in the write, and the kind is fixed at open**: One reserved key
    keeps a write one mapping. `arrival_timed` and `time_of` name the other kinds, so a
    write that forgets its time fails. Rejected: a `time=` argument and a constant key,
    which change every write call, and a kind fixed by the first write, which turns a
    forgotten `"time"` into arrival stamps with no error.
11. **No Core cast on read, and NumPy widening in clients**: A cast to the declared type
    would hide stored data. Widening loses integers above 2^53 in a read of a whole
    channel. Rejected: an error on `int64` with `float64`.
12. **Pair by sample time, hold only, budget 0; history is canonical**: Arrival pairing
    gives different numbers live, in history, and per client. A wait budget above 0
    would make live equal history and make a fast input wait.
13. **Running operations keep `main`'s behavior**: A history read counts from the read
    start, and live counts from its open.
14. **Port links in the task config, not on the device**: The entry of a task is the
    only link between a port and a channel, so one record says which channel an entry
    uses. Cost: a port does not bring its old channel back after its task is deleted and
    made again. The new entry gets a new channel, unless the user selects the old one.
    Rejected: port links on the device, which keep the channel of a port across a task
    delete and create, but need two hops from a channel to its task.
15. **Only search and pickers find a channel by its points**: A script and an Arc
    program name a channel by its path, which stays the same when the channel moves to
    another port. Rejected: device paths in an exact lookup. A program that names a port
    reads another channel, or none, after the sensor moves, and a new device named like
    a channel folder breaks a lookup that worked.
16. **`int64` and `timestamp` stay equal**: Arc writes times as either (SY-4150).
17. **Clock keys take their own range until the v3 record**: One counter from Phase 24
    was rejected: a key above 2^20 does not fit a v2 channel record.
18. **A held value has no limit**: a quiet input is normal, as for an offset set once,
    and timing cannot tell it from a dead sensor. A dead sensor therefore keeps its last
    value. An earlier version stopped the output after 3 times the median of the last 16
    intervals, and lost the output after each setpoint that was set twice.
19. **Time groups are declared at open and never stored**: A group is a partition of a
    writer's stored channels. Rejected: one writer per time source (a bridge over 100
    topics would hold 100 writers), groups in task configs, which copy what the config
    already says, and the name `slots`, a second word for one idea.
20. **A channel keeps its group for its session**: It closes the per-frame map of a
    script that sends two time series. Rejected: a map in each frame, which every codec
    must carry.
21. **Pause moves for adaptive groups only, at a commit**: Rejected: moves in declared
    groups, whose layout the producer knows, and a move inside a commit, which splits
    one commit across two clocks.
22. **The old holder commits first at a handoff**: On the pointer log it replaces the
    pending set and adopt of earlier builds; the old layout keeps `main`'s handoff.
    Rejected: samples that wait across the move, which need parked samples, and the drop
    of uncommitted samples that the storage branch does today.
23. **Takeover at open, and a variable type rebuilds its cursor**: A later session takes
    over an open segment and appends to it. Continued stretches at open replace a new
    stretch per takeover, and a handoff still starts a new stretch. Rejected: a seal at
    every open, which makes one file per channel and clock per session, and a seal for
    variable types, which still does so for text channels.
24. **A new alignment number per clock after a restart**: The continuation of a stretch
    lives in memory. Rejected: a durable clean flag. 5,000 clocks and one restart per
    day use 2^31 numbers in 1,176 years.
25. **No stored flag marks a clock**: Continuation drops a key of the group (hard rule
    4). Rejected: a `Line` flag in Cesium's channel file, which RFC 0121 Phase 8
    removes.
26. **A clock ends with its last user's delete**: Rejected: a kept-key warning that only
    `synnax purge` clears, and a delete on absence.
27. **Every stored reference migrates**: Rejected: a hidden alias of each index channel,
    which keeps a record that acts as an index channel and shows it to users.
28. **An index channel that times no stored data stays a timestamp channel**:
    `core/v0.62.0` lets users write and read an index channel alone, so its samples are
    user data. One with no samples goes, since it holds nothing to keep: a task that was
    configured and never started leaves one. The test takes the channels of an index
    from the records and their samples from Cesium. A test of storage alone gives an
    index a channel that moved to another index before the upgrade.
29. **`time.of(channel)` and a text rewrite**: Arc and calculations read a channel's
    stamps with one builtin. Rejected: a hidden alias, and a compile error with no
    rewrite, which breaks stored programs. The upgrade rewrites no text that names the
    `<name>_time` channel of a calculation: it keeps a used one as a visible calculation
    of `time.of` (§4.7).
30. **One group per command channel, stamped on arrival**: Rejected: client stamps in
    the `Controller`, which can fall behind a Pluto stamp on the same channel and fail
    the commit. Arc merges outputs only on proof. Rejected: groups by sink port and by
    function body, which an early `return`, a trap, or a second writer of one channel
    breaks.
31. **`clock` in code and on the wire, "time" for users**: Rejected: `line` in code, a
    rename of the shipped series field for no user gain. So the open response field is
    `clocks`, and the read caches are per clock.
32. **C++ names a group by its position**: Rejected: `Writer::time_key(g)`, a clock key
    on a documented return that a Driver source cannot know before the open.
33. **Task time sources**: OPC UA has one task-level `time` node, the ICD field
    `ReadMessage.index` becomes `time`, and a replay floor is the latest last stamp of a
    group's channels. Rejected: a time flag per OPC UA channel, which allows two.
34. **Continuation picks by most keys**: Then by the latest last stamp, then by the
    lowest key, and on a tie the earlier group of the open. Rejected: the latest stamp
    first, under which one key's new clock pulls a whole group. A clock whose last stamp
    is not before the start is no candidate, so a backfill takes a new clock instead of
    failing on another session's stamps.
35. **A reserved `time`, with stored names kept**: A new channel whose path is `time`
    fails at create. Rejected: a rename of stored ones, against the rule that the
    upgrade renames only what it must, and no rule, which lets a write by name meet a
    channel and the reserved key at once.
36. **`frame.time(channel)` is the only time read**: Rejected: a `"time"` column, which
    holds only while every channel of a frame shares one clock, and time on each
    `Series`, which every slice and cast must carry.
37. **One `time` column in CSV and TDMS exports**: The merge of
    `core/pkg/transport/http/framer/csv.go:153-190` already orders samples by time, and
    `Latest` counts the newest stamps of that one column. TDMS has no blank for a type
    other than floats, so each such channel keeps a group of its own with its stamps,
    named by channel and type, as today. Rejected: a column per clock, which shows
    storage's layout in the header.
38. **The additive parts first, then the removals, each phase safe alone**: Users move
    writes, reads, and creates before the index API goes. Rejected: one break that holds
    every release while Phases 24 to 50 merge, against the rule that each phase is safe
    to release alone. The client cache rewrite and the per-segment read view are charged
    here, since any clock move needs them.
39. **The read prototype decides R2 before hidden clocks**: It changes no format. A
    failed gate stops the line for a new plan. Rejected: a waiver, under which R2 can
    fail after storage has moved, with a new storage change as the only way back. A
    chunk that spans a handoff or a move may cost up to 2 times (a rare-path bar under
    R2), with its own benchmark.
40. **Holder migrations land per integration, before the channel step**: Each holder
    step of an integration merges dark and registers with the channel step at Phase 50,
    so `main` never holds a dangling link. The entries that the steps read stay as the
    retired index table, which imports read. Rejected: entries deleted at the upgrade,
    under which an import of old Arc text that reads an index fails to compile, against
    "imports always migrate". Rejected: one PR with the channel step, over 2,000 lines.
41. **A stretch continues only across a gap of less than 1.5 steps**: A line plot draws
    one line through a stretch. A missed sample makes the gap two steps, so its time
    stays free for a later write. At an uneven pace it can be less, so a session with no
    start, as a Driver opens it, never continues one. Rejected: 3 steps, whose gap held
    the samples that a Driver missed in an outage and sent later; continuation at every
    clean close, which draws a straight line across a task stop of any length, and a new
    number per session, which uses 2^31 numbers in 6.8 years for one 10 Hz
    `client.write` loop.
42. **Line time's clock rules, as one set**: Storage names each clock at open, and no
    producer, config, or record names one. A clock ends with its last user, with no note
    at its making and no sweep. A clock with no record at start is accounted for, never
    warned. The handoff commits first (decision 22). A stretch continues across a gap of
    less than 1.5 steps, in a session with a start. A declared group is whole, and only
    the adaptive group takes any subset. No `Line` flag marks a clock (decision 25). One
    database counter gives the alignment numbers.
43. **Authority per channel from Phase 50**: Rejected: authority per clock, which would
    hang on a key that no user sees.
44. **A clock with a record takes data, never the stamps of other data**: The Core names
    these channels to Cesium before any writer opens, so no open picks one as a clock,
    and a task that writes one goes on. Rejected: a refused start, under which one
    record stops a running system, and a refusal of the writes to that channel, under
    which the task stops.
45. **The `time.of` text pass takes path and quoted tokens**: It takes path and quoted
    tokens, not bare ones only, and binds by the live resolver, since it runs on text
    after RFC 0119's flip. Rejected: bare tokens bound by v0.62's binding, which miss a
    path or a name that the flip changed.
46. **Some Arcs stop at the upgrade, and one can act at another level**: An Arc in text
    that sets its own times beside data stops, and so does one whose control level no
    text gives: the levels of the index and the data cross, a call behind a function
    would have to set several channels, or the level is no plain number and the channel
    has its own limit. Two calls in one cycle can give a higher level than in v0.62,
    with no warning. Rejected: a builtin that sets a time, and a level that the upgrade
    guesses.

## 8 Open questions

Each is a parameter with a default: P, the pauses per open segment before a move (64,
measured by §4.13); the clock keys per lease (256); the rare-path read bar (2 times);
the gap, in steps, below which a stretch continues (1.5); and the step between the
arrival stamps of one frame (the samples of a frame spread evenly from the last frame's
arrival to this one, and 1 ns apart in a first frame).
