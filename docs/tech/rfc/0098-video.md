# 98 Video

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-21
- **Related**: [RFC 0083 - Telemetry layers](0083-telemetry-layers.md),
  [RFC 0120 - Channel storage and time](0120-channel-storage-and-time.md),
  [RFC 0121 - Cesium segments and pointer log](0121-cesium-segments-and-pointer-log.md)

## 0 Summary

Synnax streams and stores video as channels. A new `video` data type holds one encoded
frame per sample. A camera is a device, and a read task in the Core reads it over RTSP
into a video channel. The Console shows the channel in a video view of its own.

Live video ships first and changes nothing in Cesium. Recording and playback follow.
Cesium stores the frames as the camera sent them, and the block trailers of a video
segment also hold the position of the last keyframe, so a reader finds a picture without
a read of the frames before it.

## 1 Vocabulary

- **Frame**: One encoded picture, stored as one `video` sample.
- **Keyframe**: A frame that decodes with no earlier frame. It carries its own decoder
  settings (the parameter sets of H.264 and H.265).
- **GOP**: A keyframe and the frames after it, up to the next keyframe.
- **Viewer**: One streamer that a client opens on a video channel.

## 2 Principles

1. **Video is a channel**: Permissions, ranges, streams, and deletes work on video
   because they work on channels. There is no second store.
2. **Writers never wait for viewers**: A slow viewer loses its own frames and learns of
   the loss. It never delays a writer or another viewer (RFC 0012 §2.3).
3. **The Core never decodes**: The Core moves encoded frames. Only the viewer decodes.
4. **Generic layers know one fact about video**: Whether a frame is a keyframe. The
   codec stays in the ingest package and in the viewer.
5. **An old picture never looks current**: The view marks a picture that is not of the
   time it shows.

## 3 Live video

### 3.0 The `video` data type

`video` is a variable-density type with its own code in `DataTypeCode`
(`schemas/x/telem.oracle`) and a place in `IsVariable`
(`x/go/telem/versions/v0/data_type.go:34`). A code is permanent once a stable release
ships it. Each sample is a 2-byte header and one frame:

| Byte | Field | Values                                        |
| ---- | ----- | --------------------------------------------- |
| 0    | Flags | Bit 0 is set on a keyframe. Bits 1 to 7 are 0 |
| 1    | Codec | 1 is H.264, 2 is H.265                        |
| 2-   | Frame | One access unit in Annex B form               |

One sample decodes to one picture, and decode order is display order, so a stream has no
B-frames. This is the chunk that WebCodecs takes with no extra description. Go,
TypeScript, and Python each get a constructor and an accessor for a frame. Arc already
refuses a channel of a type it does not know, with an error that names the channel
(`arc/go/analyzer/types/channel.go`).

From Phase 2, which adds the first reader of the header, the framer writer refuses a
sample shorter than its header, with an unknown codec, or with a flag bit it does not
know. The check sits beside that of the data type
(`core/pkg/service/framer/writer/validator.go:139`), and its error names the channel. So
each later reader trusts the header.

A `video` channel is virtual only until Phase 15: the Core refuses a stored one, both on
a create and on the type change that Phase 52 of RFC 0120 adds. A segment written before
then would have the plain variable trailer, which Phase 15 can change for the type
(§4.2).

### 3.1 Cameras

A camera is a typed device, as an MQTT broker is (`schemas/synnax/mqtt_broker.oracle`).
What changes with the unit is on the device, and what the rig chooses is in the task:

- **`Camera`** (`schemas/synnax/rtsp_camera.oracle`): `rack`, `name`, `address`,
  `transport` (`tls.Transport`), `auth` (a union of `none` and a user name with an
  optional `secret.Key`), `status`, `group`, and `reads`, which binds each stream path
  to its channel. The auth, the links, and their delete rules are those of a broker.
- **`ReadConfig`** (`schemas/synnax/rtsp.oracle`): `device` and the `path` of one
  stream, with its query. It extends `task.StartConfig`, not `task.PersistConfig`
  (§4.0).

Other read tasks hold a list of entries. This one holds one stream, so each stream has
its own status and its own start, and a lost stream never stops another. A second stream
of a camera is a second task.

A person types the address. ONVIF discovery uses multicast, which stays on the local
network, so it cannot find every camera the Core can reach.

### 3.2 The RTSP read task

The task runs in the Core on `driver.ReadTask`
(`core/pkg/service/driver/read_task.go:155`), as the MQTT read task does
(`core/pkg/service/mqtt/factory.go:513`). `core/pkg/service/rtsp` holds the adapter, on
`bluenviron/gortsplib`, and the code that turns packets into whole frames. That code
moves to a package of its own when a second source needs it.

- **Transport**: RTSP over TCP, with one connection per task. Every viewer reads the
  channel, so a camera's limit on streams does not limit viewers.
- **Whole frames only**: A decoder gives no error for a missing piece. After a loss, the
  task drops frames until the next keyframe and counts them in its status.
- **Decoder settings**: WebCodecs needs the parameter sets inside each keyframe. When a
  camera sends them only in the SDP, the task adds them to the keyframe.
- **B-frames**: The task fails, with an error that names the camera setting.
- **No keyframe for 10 s**: The task warns, since no viewer can start.
- **A lost connection**: The read returns `ErrTemporary`, so the task warns and tries
  again. A refused password stops the task, because cameras lock out repeated failures.
- **A redirect**: The task follows it only to the address of the camera, because the
  library sends the login of the camera wherever the redirect points. For another
  address, the task fails with an error that names it.

### 3.3 Slow and new viewers

The relay already drops frames for a slow streamer without a wait
(`core/pkg/distribution/framer/relay/delta.go:186`), and sends a missed marker with the
lost range of each channel (`relay/request.go:52-61`). It knows nothing about keyframes,
and it counts frames, not bytes. A viewer behind 100 relay frames and a 200-response
buffer is about 10 s late at 30 fps before it loses one.

A new last stage of the service streamer (`core/pkg/service/framer/streamer`) handles
the `video` series of a stream. It is in every stream, because a later request can add a
video key, and it finds video by the data type of each series:

- **Queue**: It holds at most 2 s and 16 MB of each video channel. Past either limit it
  drops the frames of that channel up to the newest keyframe in the queue, or up to the
  next live one, and sends a missed marker. It takes the place of the 200-response
  buffer of the API link (`core/pkg/api/framer/framer.go:911`), so the queue is the only
  backlog after the relay.
- **After an upstream marker**: It drops the frames of each lost video channel up to the
  next keyframe. It always asks the relay for markers, and passes them on only to a
  client that asked.
- **Other channels**: Their responses keep their order and today's limit. At 200 queued
  responses the stage stops its reads, so the relay drops as it does today. A response
  that acknowledges a request is never dropped.
- **Key updates**: Responses leave in the order of the requests they apply, so a queued
  frame never follows a response with a later `Applied`
  (`core/pkg/distribution/framer/codec/codec.go:311`). After a request removes a video
  key, its queued frames still leave, with their earlier `Applied`. The limits above
  keep them to 2 s.
- **New viewers**: A viewer waits for the next keyframe. The camera form advises a
  keyframe every 2 s or less.
- **Downsampling**: A stream with a `downsample_factor` above 1 refuses a video key, at
  open and in a later request, since the frames that remain do not decode. A factor of 0
  or 1 keeps every frame. A throttle only merges responses, so it is safe.

### 3.4 The Console feed

`client/ts/src/framer/subscription.ts` has two limits, `points` and `latest`. Neither
gives a reader every sample, and neither reports a loss. A third, `video`, gives the
samples of each channel in order from a keyframe on, and a count that changes when
frames were lost. A reader that falls behind goes on from the newest keyframe, and the
client keeps at most 16 MB unread for a channel. It works for virtual channels, which
`recordMiss` skips today (`client/ts/src/framer/cache/streamer/streamer.ts:466`).

A `video` subscription opens a stream for each channel. The Core drops a whole response
at a time, so a shared stream would let a heavy camera cost a plot its samples.

### 3.5 The video view

A video view is a Core resource like a log (`schemas/synnax/log.oracle`), with a `name`,
a `channel`, a `project`, and a `group`. It opens in its own tab.

The view decodes in the Aether worker with a WebCodecs `VideoDecoder` and draws through
a new image method on `draw2d.Canvas` (`pluto/src/vis/draw2d/canvas.ts:236`). After a
loss it waits for the next keyframe. A person can pause, and a button returns to live.

| State                                   | The view shows                                 |
| --------------------------------------- | ---------------------------------------------- |
| No frame yet                            | That it waits for a keyframe                   |
| No new frame for 2 s                    | The last picture, dimmed, with its age         |
| The codec does not play on this machine | The codec, and that the camera may offer H.264 |
| The page has no secure context          | That video needs HTTPS or the desktop Console  |

WebCodecs exists only in a secure context, so a Console served over plain HTTP from
another host cannot decode video. H.265 plays only where the machine supports it.

## 4 Recording and playback

### 4.0 Recording

`ReadConfig` gains `recording`, `false` by default, so a task from the live release
stays live after the upgrade. `task.PersistConfig` saves by default
(`schemas/synnax/task.oracle:217`), which would start to fill the disk of each such
task. `recording` is a toggle in the task footer, in the place of Data saving, and the
form says that 10 Mbit/s fills about 108 GB a day. The stored channel is alone in its
time group, so it gets a clock of its own (RFC 0120).

The first time `recording` turns on, the Core makes the live channel a stored one in
place, under the same key, so each view and link stays. No path changes `virtual` today
(`core/pkg/service/channel/actions.go`), so this is a new method of the channel writer,
beside `ChangeDataType`:

- It clears `virtual`, picks the time group, and creates the storage, as a create does.
- It fails while a writer holds the channel, so the task stops first and then starts
  again.
- It needs a channel that a Core leases, since the storage of a channel is on its
  leaseholder. A camera's channel is leased, never free.
- The channel then counts toward the channel limit, as each stored channel does.
- Its live frames then carry times. When the last stage of the streamer (§3.3) drops
  video, it also drops the times of that video, unless the reader asked for them.
- It goes one way. With `recording` off again, the task writes with
  `WriterModeStreamOnly`, as the MQTT read task does
  (`core/pkg/service/mqtt/factory.go:509`), and the recorded video stays.

The time of a recorded frame follows these rules:

- **Time of a frame**: Its arrival at the Core, smoothed by the spacing that the camera
  gives, minus a `delay` set on the task. Smoothing removes jitter, not the fixed delay
  of the camera. A person measures that delay with a light that a sensor also records.
- **Camera time**: `time_source: "camera"` uses the RTCP sender reports instead, for a
  camera that NTP or PTP keeps in step. The task drops frames until the first report.
- **Order**: A stamp always increases. After a reconnect the smoothing starts again.
  After a restart with a longer `delay`, or a change to a slower camera clock, the first
  stamps can lie at or before the last stored one. The task drops those frames, counts
  them in its status, and starts at the next keyframe, as the MQTT read task drops such
  samples (`core/pkg/service/mqtt/read_task.go:518`).

### 4.1 Reads of variable-density channels

Two fixes come first, for strings and JSON as much as video:

- **Find a sample by its trailers**: A read walks every length from the start of the
  stored stretch (`cesium/internal/unary/resolver.go:153`), up to 1 GB. The trailers
  already hold `first_pos`, and `Committed.SeekFrom`
  (`cesium/internal/segment/seek.go:31`) searches them. Only deletes and repair call it.
  Reads will too.
- **Bound a chunk by bytes**: A chunk counts samples (`cesium/options.go:36`), so a
  chunk of video can be gigabytes.

### 4.2 Keyframe positions in the trailers

A segment of a `video` channel is a version 1 segment (RFC 0121 §5.1) with a 20-byte
trailer. `segment.Config` picks the trailer from a `Variable` flag
(`cesium/internal/segment/segment.go:103`). A trailer kind (fixed, variable, or video)
takes its place, so no other segment changes on disk. Four groups of code take the
16-byte trailer as the longest or the only variable one, and change with it:

- **Buffers and bounds**: `cache.go:68`, `read.go:194`, `read_vec_unix.go:73`,
  `search.go:42`, and `segment.go:223`, `:310`, `:420`, and `:548`.
- **Field offsets**: `trailerAt` (`seek.go:136`), the `tcrc` check of `readTrailer`
  (`seek.go:163`), `crcOffset` (`read.go:317`), the search for a valid trailer
  (`search.go:163` to `:165`), and the place of `tcrc` (`segment.go:469`).
- **Candidate groups**: `passingTail` (`search.go:94`) and `passingAt` (`search.go:130`)
  share one read of a block among the candidates of one flag value, so they group by
  trailer kind.
- **Callers that set the flag**: `cesium/engine.go:1396`, `cesium/writer_log.go:597`,
  and `cesium/repair_place.go:347`.

| Offset | Field       | Meaning                                                                             |
| ------ | ----------- | ----------------------------------------------------------------------------------- |
| 65,536 | `first_pos` | As in the variable trailer                                                          |
| 65,540 | `first_off` | As in the variable trailer                                                          |
| 65,544 | `last_key`  | Position of the last keyframe that starts in or before the block, else `0xFFFFFFFF` |
| 65,548 | `crc`       | `crc` of the block                                                                  |
| 65,552 | `tcrc`      | `tcrc` of the 16 bytes before it                                                    |

The segment writer reads the keyframe flag from each sample's header. A rewrite goes
through the same writer, so it sets the field again. A writer that resumes an open
segment restores `last_key` from the last trailer and the open block, as it restores
`first_pos` today. Repair tries the 20-byte trailer for `video`
(`cesium/repair_place.go:342`). The cost is 64 KB per GB.

`SeekKeyframe`, a new iterator command beside `SeekLE` (`cesium/iterator.go:256`), moves
to the last keyframe at or before a time, and goes to the segment before when it must.
It returns false when a delete took the keyframe or a frame after it, or when the
segment before holds another type, from before a type change. It fails on a channel that
is not `video`. With `last_key`, it walks the block of that time, then takes `last_key`
of the block before it. With the plain trailer, it steps back a block at a time and
reads the header of each frame.

What each layout reads, at 10 Mbit/s and 30 fps, with a keyframe 10 times the size of
another frame (calculated, not measured):

| Job                                   | Plain variable trailer | With `last_key` |
| ------------------------------------- | ---------------------- | --------------- |
| Show an exact time, keyframe each 2 s | 1.5 MB                 | 1.4 MB          |
| Show one keyframe, each 2 s           | 1.5 MB                 | 0.4 MB          |
| Show one keyframe, each 10 s          | 6.5 MB                 | 0.4 MB          |

Phase 11 ships `SeekKeyframe` on the plain trailer, so the API and playback do not wait
for the layout. The layout is permanent once a stable release stores video, so Phase 15
measures it first, on footage from two real cameras. It ships only if 100 keyframes
across an hour load at least twice as fast as with the plain trailer. If they do not,
video keeps the plain trailer. The Core refuses a stored `video` channel until then.

Generated frames give a first measure, not the verdict: 25 to 30 minutes of 30 fps video
in one segment on an NVMe drive, past the page cache, 100 keyframes found and read.

| Stream                  | Plain variable trailer | With `last_key` | Ratio |
| ----------------------- | ---------------------- | --------------- | ----- |
| 4 Mbit/s, keyframe 1 s  | 299 ms                 | 244 ms          | 1.2   |
| 4 Mbit/s, keyframe 2 s  | 389 ms                 | 258 ms          | 1.5   |
| 10 Mbit/s, keyframe 1 s | 466 ms                 | 303 ms          | 1.5   |
| 10 Mbit/s, keyframe 2 s | 671 ms                 | 323 ms          | 2.1   |
| 4 Mbit/s, keyframe 10 s | 937 ms                 | 252 ms          | 3.7   |

A video index in memory, filled as the writer writes, was the first design. It needs a
rebuild after each start and a mode of its own in Cesium. Compression of the samples is
not used: zstd at level 19 saved 0% of an H.264 stream and 0.8% of an H.265 stream.

### 4.3 Playback

The view gains a `range` (`ranger.Ref`), absent for live. Over a range it plays, pauses,
steps one frame, changes speed, and scrubs. A seek decodes from the keyframe before the
time. A drag shows keyframes only, and the release shows the exact frame. A time with no
frame shows the last picture dimmed with its age, never as current. The player is the
view's own.

Raw blocks of the client cache span 65.5 s, about 80 MB at 10 Mbit/s, against a 128 MB
budget, so a `video` subscription reads by GOP and keeps its own 64 MB.

## 5 Targets

| What                                                        | Target                          |
| ----------------------------------------------------------- | ------------------------------- |
| Core commit and stream p99 with four 10 Mbit/s cameras      | Within the noise of `main`      |
| Age of the shown picture past the camera's own delay        | Under 200 ms on a local network |
| Seek to an exact time, 1080p, keyframe each 2 s, local Core | Under 200 ms                    |
| Recorded time against a sensor, once the delay is measured  | Within one frame                |

## 6 What this RFC does not cover

- **Retention and compression**: They apply to every channel and get an RFC of their
  own. Until it lands, a person deletes old video by hand. A delete inside a recording
  is refused while it runs (RFC 0121 §5.6), so continuous recording is not a supported
  use. That design has to delete the oldest data of a channel that still records, and
  skip sample compression for `video`.
- **Other sources and outputs**: WHIP (OBS), RTMP, SRT, MP4 import and export, raw USB
  and machine-vision cameras, transcoding, and audio.
- **A first picture at once**: The Core could keep the current GOP of each channel for
  new viewers. It costs a standing subscription and up to 32 MB per channel, and can
  land later with no change of shape.
- **Video in other views**: A schematic element, and one playback position for plots and
  video.

## 7 Implementation phases

Phases 1 to 9 ship live video. Phases 10 to 15 ship recording and playback. Phases 10,
11, and 15 change Cesium reads and segments, so they start after Phases 52 and 53 of
RFC 0120. Phase 13 starts after its Phase 54, which creates task channels in the Core.

Phase 5 is done when two cameras from different makers each stream for an hour with no
broken frame.

| Phase | Scope                                               | Touches                                                                                                                                                                                                                                                                                        | Depends on |
| ----- | --------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add the `video` data type                           | `schemas/x/telem.oracle`, `schemas/x/versions/telem`, `x/go/telem`, `x/ts/src/telem`, `x/py/x/telem`, `x/cpp/telem`, `core/pkg/service/channel`, `client/ts/src/framer`, `client/py/synnax/framer`, `lyra/src/icon`, `pluto/src/telem`, `site/docs`                                            | -          |
| 2     | Drop video to a keyframe for slow viewers           | `x/go/telem`, `core/pkg/service/framer/writer`, `core/pkg/service/framer/streamer`, `core/pkg/api/framer`                                                                                                                                                                                      | 1          |
| 3     | Give the Console every frame and its losses         | `client/ts/src/framer`                                                                                                                                                                                                                                                                         | 1          |
| 4     | Add RTSP cameras as devices                         | `schemas/synnax/rtsp_camera.oracle`, `schemas/synnax/versions/rtsp_camera`, `schemas/synnax/resource.oracle`, `core/pkg/service/rtsp/camera`, `core/pkg/service/access/rbac`, `core/pkg/service/layer.go`, `core/pkg/api`, `core/pkg/transport`, `client/ts/src/rtsp`, `client/py/synnax/rtsp` | 1          |
| 5     | Read an RTSP camera into a video channel            | `schemas/synnax/rtsp.oracle`, `schemas/synnax/versions/rtsp`, `x/go/telem`, `core/pkg/service/rtsp`, `core/pkg/service/layer.go`, `client/ts/src/rtsp`, `client/py/synnax/rtsp`                                                                                                                | 4          |
| 6     | Connect and read cameras in the Console             | `console/src/feature/rtsp`, `console/src/feature/device`, `console/src/feature/task`, `console/src/app`                                                                                                                                                                                        | 5          |
| 7     | Add the video view resource                         | `schemas/synnax/video.oracle`, `schemas/synnax/versions/video`, `schemas/synnax/resource.oracle`, `core/pkg/service/video`, `core/pkg/service/access/rbac`, `core/pkg/service/layer.go`, `core/pkg/api`, `core/pkg/transport`, `client/ts/src/video`, `client/py/synnax/video`                 | -          |
| 8     | Decode and draw video in Pluto                      | `pluto/src/video`, `pluto/src/vis/draw2d`                                                                                                                                                                                                                                                      | 2, 3, 7    |
| 9     | Show live video in a Console tab                    | `console/src/feature/video`, `console/src/platform/video`, `console/src/app`, `pluto/src/project`, `core/pkg/service/panel`, `site/docs`                                                                                                                                                       | 6, 8       |
| 10    | Find variable samples by trailer and bound by bytes | `cesium/internal/unary`, `cesium`                                                                                                                                                                                                                                                              | -          |
| 11    | Seek to keyframes in Cesium                         | `x/go/telem`, `cesium/internal/segment`, `cesium/internal/domain`, `cesium/internal/unary`, `cesium`                                                                                                                                                                                           | 1, 10      |
| 12    | Seek to keyframes through the API and clients       | `schemas/synnax/framer.oracle`, `core/pkg/distribution/framer/iterator`, `core/pkg/service/framer/iterator`, `core/pkg/api/framer`, `core/pkg/transport/http/framer`, `client/ts/src/framer`, `client/py/synnax/framer`                                                                        | 11         |
| 13    | Record video from a camera task                     | `schemas/synnax/rtsp.oracle`, `schemas/synnax/versions/rtsp`, `core/pkg/service/channel`, `core/pkg/service/rtsp`, `client/ts/src/rtsp`, `client/py/synnax/rtsp`, `console/src/feature/rtsp`                                                                                                   | 9, 15      |
| 14    | Play back recorded video                            | `schemas/synnax/video.oracle`, `schemas/synnax/versions/video`, `core/pkg/service/video`, `client/ts/src/framer`, `client/ts/src/video`, `client/py/synnax/video`, `pluto/src/video`, `console/src/feature/video`, `site/docs`                                                                 | 12, 13     |
| 15    | Settle the trailers of video segments               | `cesium/internal/segment`, `cesium`, `core/pkg/service/channel`                                                                                                                                                                                                                                | 5, 11      |

Nothing in a stable release changes shape before Phase 13: the data type, the camera,
the task config, the view, and the video segment are new. Phases 13 and 14 add fields to
the task config and the view. Each mints a version of the record with a migration, once
a stable release holds the version before it.
