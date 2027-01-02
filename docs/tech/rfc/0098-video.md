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
Cesium stores the frames as the camera sent them. A reader starts at the last keyframe
at or before a time, so it shows a picture without a read of the frames before it.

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
   codec stays in the ingest package and in the viewer. No command or method of a
   generic API, such as the frame iterator, is for video only.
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

The codec is in the header, not in the data type, because it is a setting that can
change on the camera while its channel stays the same. A new codec is then a new number
in the header, not a new type in each language.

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

A `video` channel stores its samples or is virtual, as any other channel. The Core
refuses a stored one until Phase 12, when Cesium writes video in its own segment
version, finds a keyframe in it, and keeps one through a delete (§4.2). A camera takes a
virtual channel until Phase 13, and a stored one from then on (§4.0).

### 3.1 Cameras

A camera is a typed device, as an MQTT broker is (`schemas/synnax/mqtt_broker.oracle`).
What changes with the unit is on the device, and what the rig chooses is in the task:

- **`Camera`** (`schemas/synnax/rtsp_camera.oracle`): `rack`, `name`, `address`,
  `transport` (`tls.Transport`), `auth` (a union of `none` and a user name with an
  optional `secret.Key`), `status`, `group`, and `reads`, which binds each stream path
  to its channel. The auth is that of a broker, and so are the links and their delete
  rules, except that the Core refuses to delete a channel that a stream writes to.
- **`ReadConfig`** (`schemas/synnax/rtsp.oracle`): `device` and the `path` of one
  stream, with its query. It extends `task.PersistConfig`, as the other read tasks do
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
(`core/pkg/distribution/framer/relay/buffer.go:56`), and sends a missed marker with the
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

The channel of a camera is a stored channel from the start, and the task sets whether it
saves. `ReadConfig` extends `task.PersistConfig` (`schemas/synnax/task.oracle:223`), so
Data saving is in the task footer and on by default, as on every read task. With it on,
the task writes with `WriterModePersistStream`. With it off, the task writes with
`WriterModeStreamOnly`, as the MQTT read task does
(`core/pkg/service/mqtt/factory.go:506`). Nothing turns a virtual channel into a stored
one.

- **Stored channels only**: The Core refuses a virtual channel for a camera. With one,
  Data saving would be on and save nothing.
- **Disk**: While Data saving is on, the form says that 10 Mbit/s fills about 108 GB a
  day. When the disk reaches its reserve, the Core stops saving every channel, and the
  video stays live.
- **Clock**: The channel is alone in its time group, so it gets a clock of its own (RFC
  0120).
- **Dropout**: When the connection to a camera ends, the task ends the domain (RFC 0095
  §4.2), so the time until the camera is back does not count as stored.
- **Live frames carry times**: This holds with Data saving on or off. When the last
  stage of the streamer (§3.3) drops video, it also drops the times of that video,
  unless the reader asked for them. Else the times fill the queue of a slow reader, and
  it loses its other channels.

The time of a frame follows these rules:

- **Arrival**: A frame has the time at which the Core received its last packet. The
  connection stamps it, so a busy task does not make it later.
- **Order**: A time always increases, and the task drops no frame for its time, since
  each frame up to the next keyframe needs it. While the clock of the Core is not past
  the last frame, the next frame is 1 ns after it. The task warns while the clock is
  more than 1 s behind. After a restart, the times go on from the last stored one.
- **Smoothing** (Phase 15): The arrival is smoothed by the spacing that the camera
  gives, minus a `delay` set on the task. Smoothing removes jitter, not the fixed delay
  of the camera. A person measures that delay with a light that a sensor also records.
  After a reconnect the smoothing starts again.
- **Camera time** (Phase 15): `time_source: "camera"` uses the RTCP sender reports
  instead, for a camera that NTP or PTP keeps in step. The task drops frames until the
  first report.

### 4.1 Reads of variable-density channels

Two fixes come first, for strings and JSON as much as video:

- **Find a sample by its trailers**: A read walks every length from the start of the
  stored stretch (`cesium/internal/unary/resolver.go:153`), up to 1 GB. The trailers
  already hold `first_pos`, and `Committed.SeekFrom`
  (`cesium/internal/segment/seek.go:31`) searches them. Only deletes and repair call it.
  Reads will too.
- **Bound a chunk by bytes**: A chunk counts samples (`cesium/options.go:36`), so a
  chunk of video can be gigabytes.

### 4.2 Keyframes in the segments

Playback needs the last keyframe at or before a time (§4.3). The recording itself says
where that is. A segment of `video` has format version 4 (RFC 0121 §5.1): the trailer of
each block also holds `last_key`, the place of the last keyframe that starts in or
before the block. The cost is 64 KB per GB.

- **One fact in Cesium**: A data type can have keyframes, and a sample of it is one or
  is not (`telem.DataType.HasKeyframes` and `telem.IsKeyframe`). Nothing in Cesium names
  video.
- **A file starts at a keyframe**: Once a commit takes a segment to a size, time, or
  pointer limit, the next one starts at the next keyframe. So the next one decodes with
  no other, and a delete of old video removes whole files. With no keyframe up to twice
  the limit, the segment seals as any other does.
- **A file that starts inside a GOP**: Any other end of a segment, such as an unclean
  stop, a failed sync, or a change of clock, can come at any frame, so the next one can
  start inside a GOP. A lookup stays in one segment. It finds no keyframe there, and the
  picture waits for the next one.
- **Lookup**: A read goes to the block of the time, walks its samples, and takes
  `last_key` of the block before it when it finds no keyframe. A delete uses it.
  Playback does not, so no read has an option for keyframes (principle 4): it reads back
  from the time until it finds one (§4.3).
- **A gap from a full disk**: The writer stops saving inside a segment and can save
  again in the same one, in the middle of a GOP. `last_key` then names a keyframe from
  before the gap. So playback looks for a keyframe only back to the first pointer after
  the gap, where the alignments stop following each other.
- **Delete**: A frame that stays must decode. So the end of a delete moves back to the
  last keyframe at or before it, for each key with keyframes alone. The clock keeps the
  stamps of the frames that stay.

A small channel with the time of each keyframe was the other design. It holds the same
fact a second time, and the two can part after a crash, a delete, or a repair. A video
index in memory was the first design. It needs a rebuild after each start and a mode of
its own in Cesium. Compression of the samples is not used: zstd at level 19 saved 0% of
an H.264 stream and 0.8% of an H.265 stream.

### 4.3 Playback

When the channel holds stored video, a time strip under the picture shows when, with the
ranges of that time over it. The view plays, pauses, steps one frame, changes speed, and
scrubs, and **Live** returns to the camera. The player is the view's own, and nothing of
it is stored. The view also gains a `range`, the key of a saved range, absent for live.
The view opens paused at the start of the range, with the strip over all of it, and play
goes on past its end. The key is a weak link: after a delete the view keeps it and shows
"Deleted range", never live video, until the range is restored.

- **Where the video is**: `/api/v1/frame/times-with-data` gives the time ranges that a
  channel holds samples for, from the domains of Cesium. It serves any stored channel.
- **Seek**: The view decodes from the keyframe before the time. It reads back for it in
  blocks of 1.024 s, over any break in the recording, and gives up after 64 MB. With
  1080p at 10 Mbit/s and a keyframe each 2 s, this takes 3 ms on a local Core, 5 ms at
  p95.
- **Drag**: A drag shows keyframes only, and the release shows the exact frame.
- **Gap**: A time with no frame shows the last picture dimmed with its age, never as
  current. Play goes over a gap.
- **Cache**: Raw blocks of the client cache span 65.5 s, about 80 MB at 10 Mbit/s,
  against a 128 MB budget. So recorded video keeps a cache of its own, with blocks of
  1.024 s and 64 MB.
- **Change**: A delete, a write before the newest samples, or a late commit (RFC 0083
  §3.6) changes stored video under an open view.
  `feed.onHistoryChange(channel, handler)` in the TypeScript client reports it for any
  stored channel, so the view reads again and opens no stream for the changes.

## 5 Targets

| What                                                        | Target                          |
| ----------------------------------------------------------- | ------------------------------- |
| Core commit and stream p99 with four 10 Mbit/s cameras      | Within the noise of `main`      |
| Age of the shown picture past the camera's own delay        | Under 200 ms on a local network |
| Seek to an exact time, 1080p, keyframe each 2 s, local Core | Under 200 ms                    |
| Recorded time against a sensor, once the delay is measured  | Within one frame                |

## 6 What this RFC does not cover

- **Retention and compression**: They apply to every channel and get an RFC of their
  own. Until it lands, a camera that saves all day fills the disk to its reserve, and a
  person deletes old video by hand, also while the camera records. That design has to
  delete the oldest data without a person, and skip sample compression for `video`.
- **Other sources and outputs**: WHIP (OBS), RTMP, SRT, MP4 import and export, raw USB
  and machine-vision cameras, transcoding, and audio.
- **A first picture at once**: The Core could keep the current GOP of each channel for
  new viewers. It costs a standing subscription and up to 32 MB per channel, and can
  land later with no change of shape.
- **Video in other views**: A schematic element, and one playback position for plots and
  video.

## 7 Implementation phases

Phases 1 to 9 ship live video. Phases 10 to 15 ship recording and playback. Phases 10 to
12 change Cesium reads, segments, and deletes, so they start after Phases 52 and 53 of
RFC 0120.

A Core refuses to open a data directory that holds a segment version it does not know.
So Phase 11 ships in the first stable release that writes segments, and each release
that can hold a segment can read a video one.

Phase 5 is done when two cameras from different makers each stream for an hour with no
broken frame.

| Phase | Scope                                                  | Touches                                                                                                                                                                                                                                                                                        | Depends on |
| ----- | ------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add the `video` data type                              | `schemas/x/telem.oracle`, `schemas/x/versions/telem`, `x/go/telem`, `x/ts/src/telem`, `x/py/x/telem`, `x/cpp/telem`, `core/pkg/service/channel`, `client/ts/src/framer`, `client/py/synnax/framer`, `lyra/src/icon`, `pluto/src/telem`, `site/docs`                                            | -          |
| 2     | Drop video to a keyframe for slow viewers              | `x/go/telem`, `core/pkg/service/framer/writer`, `core/pkg/service/framer/streamer`, `core/pkg/api/framer`                                                                                                                                                                                      | 1          |
| 3     | Give the Console every frame and its losses            | `client/ts/src/framer`                                                                                                                                                                                                                                                                         | 1          |
| 4     | Add RTSP cameras as devices                            | `schemas/synnax/rtsp_camera.oracle`, `schemas/synnax/versions/rtsp_camera`, `schemas/synnax/resource.oracle`, `core/pkg/service/rtsp/camera`, `core/pkg/service/access/rbac`, `core/pkg/service/layer.go`, `core/pkg/api`, `core/pkg/transport`, `client/ts/src/rtsp`, `client/py/synnax/rtsp` | 1          |
| 5     | Read an RTSP camera into a video channel               | `schemas/synnax/rtsp.oracle`, `schemas/synnax/versions/rtsp`, `x/go/telem`, `core/pkg/service/rtsp`, `core/pkg/service/layer.go`, `client/ts/src/rtsp`, `client/py/synnax/rtsp`                                                                                                                | 4          |
| 6     | Connect and read cameras in the Console                | `console/src/feature/rtsp`, `console/src/feature/device`, `console/src/feature/task`, `console/src/app`                                                                                                                                                                                        | 5          |
| 7     | Add the video view resource                            | `schemas/synnax/video.oracle`, `schemas/synnax/versions/video`, `schemas/synnax/resource.oracle`, `core/pkg/service/video`, `core/pkg/service/access/rbac`, `core/pkg/service/layer.go`, `core/pkg/api`, `core/pkg/transport`, `client/ts/src/video`, `client/py/synnax/video`                 | -          |
| 8     | Decode and draw video in Pluto                         | `pluto/src/video`, `pluto/src/vis/draw2d`                                                                                                                                                                                                                                                      | 2, 3, 7    |
| 9     | Show live video in a Console tab                       | `console/src/feature/video`, `console/src/platform/video`, `console/src/app`, `pluto/src/project`, `core/pkg/service/panel`, `site/docs`                                                                                                                                                       | 6, 8       |
| 10    | Find variable samples by trailer and bound by bytes    | `cesium/internal/unary`, `cesium`                                                                                                                                                                                                                                                              | -          |
| 11    | Write video in segments that start at keyframes        | `x/go/telem`, `cesium/internal/segment`, `cesium/internal/state`, `cesium`                                                                                                                                                                                                                     | 10         |
| 12    | Find keyframes and store `video` channels              | `cesium/internal/segment`, `cesium/internal/state`, `cesium`, `core/pkg/service/channel`, `core/pkg/distribution/framer/writer`, `core/pkg/service/rtsp`, `console/src/platform/channel`, `client/ts/src/framer`, `client/py/synnax/framer`, `site/docs`                                       | 11         |
| 13    | Save the video of a camera task                        | `schemas/synnax/rtsp.oracle`, `schemas/synnax/versions/rtsp`, `core/pkg/service/rtsp`, `core/pkg/service/framer/streamer`, `client/ts/src/rtsp`, `client/py/synnax/rtsp`, `console/src/feature/rtsp`, `site/docs`                                                                              | 9, 12      |
| 14    | Play back recorded video                               | `cesium`, `core/pkg/service/channel`, `core/pkg/api/framer`, `schemas/synnax/video.oracle`, `schemas/synnax/versions/video`, `core/pkg/service/video`, `client/ts/src/framer`, `client/ts/src/video`, `client/py/synnax/video`, `pluto/src/video`, `console/src/feature/video`, `site/docs`    | 13         |
| 15    | Time frames by the spacing and the clock of the camera | `schemas/synnax/rtsp.oracle`, `schemas/synnax/versions/rtsp`, `core/pkg/service/rtsp`, `client/ts/src/rtsp`, `client/py/synnax/rtsp`, `console/src/feature/rtsp`, `site/docs`                                                                                                                  | 13         |

Nothing in a stable release changes shape before Phase 14: the data type, the camera,
the task config, the view, and the video segment are new. Phase 14 adds fields to the
view, and Phase 15 to the task config. Each mints a version of the record with a
migration, once a stable release holds the version before it.
