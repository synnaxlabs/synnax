// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer, type status } from "@synnaxlabs/client";
import { SyntheticCore } from "@synnaxlabs/client/testutil";
import {
  DataType,
  encodeVideoSample,
  Rate,
  Series,
  TimeSpan,
  TimeStamp,
  VideoCodec,
  type VideoSample,
} from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { StreamVideo, streamVideo, VideoFactory } from "@/video/aether";
import { videoTest } from "@/video/aether/testutil";

const { H264 } = videoTest;
const NOW = TimeStamp.seconds(1_000_000);
const RED = H264.slice(0, 4);
const BLUE = H264.slice(4);

describe("StreamVideo", () => {
  let core: SyntheticCore;
  let client: ReturnType<typeof telemTest.createClient>;
  let source: StreamVideo;
  let key: number;
  let statuses: status.Crude[];
  let changes: number;
  let written: bigint;

  beforeEach(async () => {
    core = new SyntheticCore({
      rate: Rate.hz(10),
      start: NOW,
      now: NOW,
      derived: true,
    });
    key = core.virtual!.key;
    client = telemTest.createClient(core, {
      removalDelay: TimeSpan.ZERO,
      breaker: { baseInterval: TimeSpan.milliseconds(10) },
      retrieveChannels: async (lookups) =>
        (await core.retrieveChannels(lookups)).map((ch) =>
          ch.key === key ? { ...ch, dataType: DataType.VIDEO } : ch,
        ),
    });
    statuses = [];
    changes = 0;
    written = 0n;
    source = create();
  });

  afterEach(async () => {
    source.cleanup();
    await client.feed.close();
  });

  const create = (props = { channel: key }): StreamVideo => {
    const s = new StreamVideo(client, props, {
      onStatusChange: (...added) => statuses.push(...added),
    });
    s.onChange(() => changes++);
    return s;
  };

  const write = (...samples: VideoSample[]): void =>
    writeBytes(...samples.map(encodeVideoSample));

  const writeBytes = (...samples: Uint8Array<ArrayBuffer>[]): void => {
    const series = new Series({
      data: samples,
      dataType: DataType.VIDEO,
      alignment: written,
    });
    written += BigInt(samples.length);
    core.stream(new framer.Frame(key, series));
  };

  // Writes red pictures until one arrives, since the stream opens after the first read.
  const open = async (): Promise<void> => {
    await expect
      .poll(() => {
        if (source.value().data == null) write(...RED);
        return source.value().data;
      })
      .not.toBeNull();
    await settle();
  };

  // Waits until no picture arrives for a while.
  const settle = async (): Promise<void> => {
    let last = -1;
    await expect
      .poll(
        () => {
          const settled = last === changes;
          last = changes;
          return settled;
        },
        { interval: 100 },
      )
      .toBe(true);
  };

  const color = (): string | null => {
    const { data } = source.value();
    return data && videoTest.colorOf(data);
  };

  it("should load until the first picture, then give the newest one", async () => {
    expect(source.value()).toEqual({ data: null, status: telem.LOADING_STATUS });
    await open();
    expect(source.value().status.variant).toEqual("success");
    expect(color()).toEqual("red");
    write(...BLUE);
    await expect.poll(color).toEqual("blue");
    expect(statuses).toEqual([]);
  });

  it("should give each picture the exact time of its sample", async () => {
    await open();
    const start = NOW.add(TimeSpan.HOUR);
    const times = BLUE.map((_, i) => start.add(TimeSpan.milliseconds(33 * i).add(i)));
    const clock = core.index.key;
    const alignment = written;
    const data = BLUE.map(encodeVideoSample);
    const ends: (TimeStamp | undefined)[] = [];
    source.onChange(() => ends.push(source.value().end));
    core.stream(
      new framer.Frame(
        [key, clock],
        [
          new Series({ data, dataType: DataType.VIDEO, alignment, clock }),
          new Series({ data: times, alignment, clock }),
        ],
      ),
    );
    await expect.poll(() => ends).toEqual(times);
  });

  it("should date a picture whose sample has no time from the Core's clock", async () => {
    await open();
    const { end } = source.value();
    expect(Math.abs(end!.span(core.now()).seconds)).toBeLessThan(1);
  });

  it("should close each picture that a newer one replaces", async () => {
    await open();
    const seen = new Set<VideoFrame>();
    source.onChange(() => seen.add(source.value().data!));
    write(...BLUE);
    await expect.poll(() => seen.size).toEqual(BLUE.length);
    const { data } = source.value();
    const unclosed = [...seen].filter((picture) => picture.format != null);
    expect(unclosed).toEqual([data]);
  });

  it("should leave samples unread while its decoder is behind, then skip to the newest keyframe", async () => {
    let behind = false;
    let decoded = 0;
    let output: VideoDecoderInit["output"] | undefined;
    // The pictures that wait in the decoder, or null while it gives each at once.
    let waiting: VideoFrame[] | null = null;
    class Slow extends VideoDecoder {
      constructor(init: VideoDecoderInit) {
        super({
          ...init,
          output: (p) => (waiting == null ? init.output(p) : waiting.push(p)),
        });
        ({ output } = init);
      }

      override get decodeQueueSize(): number {
        return behind ? 100 : super.decodeQueueSize;
      }

      override decode(chunk: EncodedVideoChunk): void {
        super.decode(chunk);
        decoded++;
      }
    }
    vi.stubGlobal("VideoDecoder", Slow);
    await open();
    vi.unstubAllGlobals();
    waiting = [];
    write(...RED);
    await expect.poll(() => waiting?.length).toEqual(RED.length);
    const [next, ...rest] = waiting;
    for (const p of rest) p.close();
    waiting = null;
    behind = true;
    decoded = 0;
    write(...RED);
    await new Promise((resolve) => setTimeout(resolve, 50));
    write(...BLUE);
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(decoded).toEqual(0);
    behind = false;
    // The next picture shows that the decoder has room again.
    output?.(next);
    await expect.poll(color).toEqual("blue");
    expect(decoded).toEqual(BLUE.length);
  });

  it("should hold its picture, and go on from the newest keyframe", async () => {
    await open();
    source.setHeld(true);
    const held = changes;
    write(...BLUE);
    write(...RED.slice(1));
    write(...BLUE);
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(changes).toEqual(held);
    expect(color()).toEqual("red");
    source.setHeld(false);
    await expect.poll(color).toEqual("blue");
    await settle();
    expect(changes - held).toBeLessThanOrEqual(BLUE.length);
  });

  it("should not stream until its first hold ends", async () => {
    const subscribe = vi.spyOn(client.feed, "subscribe");
    source.setHeld(true);
    expect(source.value().data).toBeNull();
    expect(subscribe).not.toHaveBeenCalled();
    source.setHeld(false);
    await open();
    expect(color()).toEqual("red");
  });

  it("should keep its picture when samples still decode as the hold starts", async () => {
    let held = 0;
    let holds = false;
    class Holding extends VideoDecoder {
      override decode(chunk: EncodedVideoChunk): void {
        super.decode(chunk);
        if (!holds) return;
        source.setHeld(true);
        held++;
      }
    }
    vi.stubGlobal("VideoDecoder", Holding);
    await open();
    vi.unstubAllGlobals();
    const { data } = source.value();
    holds = true;
    write(...BLUE);
    await expect.poll(() => held).toEqual(BLUE.length);
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(source.value().data).toBe(data);
    expect(color()).toEqual("red");
  });

  it("should show no picture of the samples between a loss and a keyframe", async () => {
    await open();
    core.restart();
    await new Promise((resolve) => setTimeout(resolve, 100));
    const before = changes;
    write(...BLUE.slice(1));
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(color()).toEqual("red");
    expect(changes).toEqual(before);
    write(...BLUE);
    await expect.poll(color).toEqual("blue");
  });

  it("should post one status while samples do not decode, until one does", async () => {
    await open();
    const broken = { ...BLUE[0], data: new Uint8Array([0, 0, 1, 0x65]) };
    write(broken);
    await expect.poll(() => statuses.length).toEqual(1);
    write(broken);
    write(broken);
    await settle();
    expect(statuses.map((s) => s.message)).toEqual(["Failed to decode video"]);
    expect(source.value().status.variant).toEqual("error");
    write(...BLUE);
    await expect.poll(() => source.value().status.variant).toEqual("success");
  });

  it("should read the samples after one that has no header", async () => {
    await open();
    writeBytes(new Uint8Array([1]), ...BLUE.map(encodeVideoSample));
    await expect.poll(color).toEqual("blue");
    expect(statuses.map((s) => s.message)).toEqual(["Failed to decode video"]);
  });

  it("should drop its picture for a codec that does not play here", async () => {
    await open();
    // Each engine refuses other profiles, so the spec sets the answer. The profile is
    // the byte after the header of the sequence parameter set, and none decodes this.
    const isSupported = vi
      .spyOn(VideoDecoder, "isConfigSupported")
      .mockResolvedValue({ supported: false });
    const data = BLUE[0].data.slice();
    data[data.indexOf(0x67) + 1] = 44;
    write({ ...BLUE[0], data });
    await expect.poll(() => source.unsupported).toBe(VideoCodec.h264);
    isSupported.mockRestore();
    expect(source.value().data).toBeNull();
    expect(statuses).toEqual([]);
    write(...BLUE);
    await expect.poll(color).toEqual("blue");
    expect(source.unsupported).toBeUndefined();
  });

  it("should post a status for a channel that does not hold video", async () => {
    source.cleanup();
    source = create({ channel: core.data[0].key });
    source.value();
    await expect.poll(() => statuses.length).toEqual(1);
    expect(source.value().status.variant).toEqual("error");
    expect(changes).toBeGreaterThan(0);
  });

  it("should report a channel that was deleted before it opened", () => {
    core.delete(key);
    expect(source.value()).toEqual({ data: null, status: telem.DELETED_STATUS });
  });

  it("should close its stream and its decoder, and stop following the channel, on cleanup", async () => {
    const close = vi.spyOn(VideoDecoder.prototype, "close");
    await open();
    expect(close).not.toHaveBeenCalled();
    expect(core.streams(key)).toBe(true);
    source.cleanup();
    expect(close).toHaveBeenCalledOnce();
    close.mockRestore();
    await expect.poll(() => core.streams(key)).toBe(false);
    const before = changes;
    core.delete(key);
    expect(changes).toEqual(before);
  });

  it("should drop its picture when the Core deletes the channel", async () => {
    await open();
    core.delete(key);
    expect(source.value()).toEqual({ data: null, status: telem.DELETED_STATUS });
    expect(statuses).toEqual([]);
  });

  it("should stream again after a cleanup", async () => {
    await open();
    const { data } = source.value();
    source.cleanup();
    expect(data?.format).toBeNull();
    await open();
    expect(color()).toEqual("red");
  });

  it("should stream nothing for channel zero", () => {
    source.cleanup();
    source = create({ channel: 0 });
    expect(source.value()).toEqual(telem.success(null));
  });

  it("should post that the Core is disconnected when it has no client", () => {
    const s = new VideoFactory(null).create(streamVideo({ channel: key }), {
      onStatusChange: (...added) => statuses.push(...added),
    }) as StreamVideo;
    expect(s.value().data).toBeNull();
    s.value();
    expect(statuses).toEqual([telem.DISCONNECTED_STATUS]);
  });
});
