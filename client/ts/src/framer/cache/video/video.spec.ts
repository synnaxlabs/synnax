// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DataType,
  encodeVideoSample,
  id,
  Series,
  Size,
  TimeRange,
  TimeSpan,
  TimeStamp,
  VideoCodec,
} from "@synnaxlabs/x";
import { afterEach, describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { addTime } from "@/framer/testutil";
import { LicenseError, NotFoundError } from "@/index";
import { createTestClient, PushStreamer } from "@/testutil";

const KEY = 1;
const INDEX = 2;
const POLL = { timeout: 5000, interval: 5 };

// A frame of one numbered byte, or of size bytes.
const sample = (n: number, keyframe: boolean, size = 1): Uint8Array<ArrayBuffer> =>
  encodeVideoSample({
    data: new Uint8Array(size).fill(n),
    codec: VideoCodec.h264,
    keyframe,
  });

const key = (n: number, size?: number): Uint8Array<ArrayBuffer> =>
  sample(n, true, size);
const delta = (n: number, size?: number): Uint8Array<ArrayBuffer> =>
  sample(n, false, size);

const videoFrame = (...samples: Uint8Array<ArrayBuffer>[]): framer.Frame =>
  new framer.Frame(
    [KEY],
    [new Series({ data: samples, dataType: DataType.VIDEO, alignment: 0n })],
  );

// Returns the number of each frame of the snapshot.
const numbers = ({ series }: framer.Snapshot): number[] =>
  Array.from(series, (s) => (s as Uint8Array)[2]);

// Collects the number and the time of each frame, from each snapshot of the channel.
const collect = (
  sub: framer.Subscription,
  channel = KEY,
): { got: number[]; times: bigint[] } => {
  const got: number[] = [];
  const times: bigint[] = [];
  let last: framer.Snapshot | null = null;
  sub.onChange(() => {
    const snap = sub.value(channel);
    if (snap === last) return;
    last = snap;
    got.push(...numbers(snap));
    times.push(...(Array.from(snap.time ?? []) as bigint[]));
  });
  return { got, times };
};

// Counts the changes of the subscription, and takes no samples.
const countChanges = (sub: framer.Subscription): (() => number) => {
  let changes = 0;
  sub.onChange(() => changes++);
  return () => changes;
};

const OPTIONS: framer.FeedOptions = {
  removalDelay: TimeSpan.ZERO,
  breaker: {
    baseInterval: TimeSpan.milliseconds(10),
    maxInterval: TimeSpan.milliseconds(50),
  },
};

interface Opened {
  config: Extract<framer.StreamerConfig, { onMissed?: unknown }>;
  stream: PushStreamer;
  closed: () => boolean;
}

// A feed over streams that a spec feeds by hand.
class Harness {
  readonly opened: Opened[] = [];
  // Rejects the next open.
  refusal: Error | null = null;
  // The type of every channel.
  dataType = DataType.VIDEO;
  readonly feed: framer.Feed;

  constructor() {
    const none = async (): Promise<framer.Frame> => await Promise.resolve(videoFrame());
    this.feed = new framer.Feed({
      ...OPTIONS,
      openStreamer: async (config) => {
        if (this.refusal != null) throw this.refusal;
        const stream = new PushStreamer();
        let closed = false;
        const close = stream.close.bind(stream);
        stream.close = () => {
          closed = true;
          close();
        };
        this.opened.push({
          config: config as Opened["config"],
          stream,
          closed: () => closed,
        });
        return await Promise.resolve(stream);
      },
      readRemote: none,
      readLatest: none,
      readEarliest: none,
      // The feed finds no channel of history changes, so it opens only video streams.
      retrieveChannels: async (lookups) => {
        if (lookups.some((l) => typeof l === "string"))
          throw new NotFoundError("no channels");
        return await Promise.resolve(
          lookups.map((key) =>
            channel.payloadZ.parse({
              key,
              name: `camera_${key}`,
              dataType: this.dataType,
              virtual: true,
            }),
          ),
        );
      },
    });
  }

  async subscribe(keys = [KEY]): Promise<framer.Subscription> {
    const before = this.opened.length;
    const sub = this.feed.subscribe({ keys, limit: { variant: "video" } });
    await expect.poll(() => this.opened.length, POLL).toBe(before + keys.length);
    await expect.poll(() => sub.value(keys[0]).status.variant, POLL).toBe("success");
    return sub;
  }

  // Waits for two reconnects of a new subscription, which outlast the first retry wait
  // of any other.
  async outlastRetry(): Promise<void> {
    const before = this.opened.length;
    await this.subscribe([INDEX]);
    for (const opened of [before + 2, before + 3]) {
      this.opened.at(-1)?.stream.drop();
      await expect.poll(() => this.opened.length, POLL).toBe(opened);
    }
  }

  // Returns how many streams of the channel opened.
  opens(channel: number): number {
    return this.opened.filter(({ config }) =>
      [config.channels].flat().some((c) => c === channel),
    ).length;
  }
}

describe("video subscriptions", () => {
  let harness: Harness | null = null;
  const create = (): Harness => (harness = new Harness());
  afterEach(async () => {
    await harness?.feed.close();
    harness = null;
  });

  // Returns the numbers of the frames of the next snapshot that holds one.
  const next = async (sub: framer.Subscription): Promise<number[]> => {
    let got: number[] = [];
    await expect
      .poll(() => (got = numbers(sub.value(KEY))).length, POLL)
      .toBeGreaterThan(0);
    return got;
  };

  it("should give each sample once, in order", async () => {
    const h = create();
    const sub = await h.subscribe();
    const [{ stream }] = h.opened;
    stream.push(videoFrame(key(1), delta(2)));
    expect(await next(sub)).toEqual([1, 2]);
    expect(numbers(sub.value(KEY))).toEqual([1, 2]);
    stream.push(videoFrame(delta(3)));
    await expect.poll(() => numbers(sub.value(KEY)), POLL).toEqual([3]);
    stream.push(videoFrame(key(4)));
    await expect.poll(() => numbers(sub.value(KEY)), POLL).toEqual([4]);
    expect(sub.value(KEY).missed).toBe(0);
  });

  it("should notify the reader of each frame before the next arrives", async () => {
    const h = create();
    const sub = await h.subscribe();
    const { got } = collect(sub);
    const sent = Array.from({ length: 50 }, (_, i) => i + 1);
    sent.forEach((n) => h.opened[0].stream.push(videoFrame(sample(n, n % 10 === 1))));
    await expect.poll(() => got.length, POLL).toBe(50);
    expect(got).toEqual(sent);
  });

  it("should start at the first keyframe", async () => {
    const h = create();
    const sub = await h.subscribe();
    const { got } = collect(sub);
    const [{ stream }] = h.opened;
    stream.push(videoFrame(delta(1)));
    stream.push(videoFrame(delta(2), key(3), delta(4)));
    await expect.poll(() => got, POLL).toEqual([3, 4]);
    expect(sub.value(KEY).missed).toBe(0);
  });

  it("should move a reader that is behind to the newest keyframe", async () => {
    const h = create();
    const sub = await h.subscribe();
    const [{ stream }] = h.opened;
    const changes = countChanges(sub);
    stream.push(videoFrame(key(1), delta(2)));
    stream.push(videoFrame(key(3)));
    stream.push(videoFrame(delta(4), key(5), delta(6)));
    stream.push(videoFrame(delta(7)));
    await expect.poll(changes, POLL).toBe(4);
    expect(numbers(sub.value(KEY))).toEqual([5, 6, 7]);
    expect(sub.value(KEY).missed).toBe(0);
  });

  it("should count a miss, and go on from the next keyframe", async () => {
    const h = create();
    const sub = await h.subscribe();
    const [{ stream, config }] = h.opened;
    stream.push(videoFrame(key(1)));
    expect(await next(sub)).toEqual([1]);
    config.onMissed?.(new Map([[KEY, TimeRange.ZERO]]));
    expect(sub.value(KEY).missed).toBe(1);
    const { got } = collect(sub);
    stream.push(videoFrame(delta(2)));
    stream.push(videoFrame(key(3)));
    await expect.poll(() => got, POLL).toEqual([3]);
    expect(sub.value(KEY).missed).toBe(1);
  });

  it("should reconnect, and count the drop as a miss", async () => {
    const h = create();
    const sub = await h.subscribe();
    h.opened[0].stream.push(videoFrame(key(1)));
    expect(await next(sub)).toEqual([1]);
    const variants: string[] = [];
    sub.onChange(() => variants.push(sub.value(KEY).status.variant));
    h.opened[0].stream.drop();
    await expect.poll(() => h.opened.length, POLL).toBe(2);
    await expect.poll(() => variants, POLL).toContain("warning");
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("success");
    expect(sub.value(KEY).missed).toBe(1);
    h.opened[1].stream.push(videoFrame(delta(2), key(3)));
    expect(await next(sub)).toEqual([3]);
  });

  it("should drop samples past 16 MB that no reader takes", async () => {
    const h = create();
    const sub = await h.subscribe();
    const [{ stream }] = h.opened;
    const changes = countChanges(sub);
    const size = Size.megabytes(6).valueOf();
    stream.push(videoFrame(key(1, size)));
    stream.push(videoFrame(delta(2, size)));
    stream.push(videoFrame(delta(3, size)));
    await expect.poll(changes, POLL).toBe(3);
    const snap = sub.value(KEY);
    expect(numbers(snap)).toEqual([]);
    expect(snap.missed).toBe(1);
    const { got } = collect(sub);
    stream.push(videoFrame(delta(4)));
    stream.push(videoFrame(key(5)));
    await expect.poll(() => got, POLL).toEqual([5]);
  });

  it("should open one stream for each channel", async () => {
    const h = create();
    await h.subscribe([KEY, INDEX]);
    expect(h.opened.map(({ config }) => config.channels)).toEqual([[KEY], [INDEX]]);
  });

  it("should keep the stream of a channel that an update keeps", async () => {
    const h = create();
    const sub = await h.subscribe();
    sub.update({ keys: [KEY, INDEX], limit: { variant: "video" } });
    await expect.poll(() => h.opened.length, POLL).toBe(2);
    expect(h.opened[0].closed()).toBe(false);
    sub.update({ keys: [INDEX], limit: { variant: "video" } });
    expect(h.opened[0].closed()).toBe(true);
    expect(h.opened[1].closed()).toBe(false);
  });

  it("should close its stream", async () => {
    const h = create();
    const sub = await h.subscribe();
    sub.close();
    expect(h.opened[0].closed()).toBe(true);
  });

  it("should report a channel that the Core refuses", async () => {
    const h = create();
    h.refusal = new NotFoundError("channel 1 not found");
    const sub = h.feed.subscribe({ keys: [KEY], limit: { variant: "video" } });
    expect(sub.value(KEY).status.variant).toBe("loading");
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("error");
    expect(sub.value(KEY).status).toMatchObject({
      message: "Failed to stream channel",
      description: "channel 1 not found",
    });
  });

  it("should open no stream for a channel that is not video", async () => {
    const h = create();
    h.dataType = DataType.FLOAT32;
    const sub = h.feed.subscribe({ keys: [KEY], limit: { variant: "video" } });
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("error");
    expect(sub.value(KEY).status.description).toBe(
      "channel 1 holds float32, not video",
    );
    h.dataType = DataType.VIDEO;
    await h.outlastRetry();
    expect(h.opens(KEY)).toBe(0);
  });

  it("should end the stream of a channel that stops being video", async () => {
    const h = create();
    const sub = await h.subscribe();
    h.opened[0].stream.push(
      new framer.Frame([KEY], [new Series(new Float32Array([1, 2]))]),
    );
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("error");
    expect(sub.value(KEY).status.description).toBe(
      "channel 1 holds float32, not video",
    );
    expect(h.opened[0].closed()).toBe(true);
    await h.outlastRetry();
    expect(h.opens(KEY)).toBe(1);
  });

  it("should stream again once the Core no longer refuses it", async () => {
    const h = create();
    const sub = await h.subscribe();
    h.opened[0].stream.push(videoFrame(key(1)));
    expect(await next(sub)).toEqual([1]);
    h.refusal = new LicenseError("no license is active");
    h.opened[0].stream.drop();
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("error");
    h.refusal = null;
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("success");
    expect(sub.value(KEY).missed).toBe(1);
    h.opened[1].stream.push(videoFrame(delta(2), key(3)));
    expect(await next(sub)).toEqual([3]);
  });

  it("should keep its stream when a sample has an unknown codec", async () => {
    const h = create();
    const sub = await h.subscribe();
    const [{ stream, closed }] = h.opened;
    stream.push(videoFrame(new Uint8Array([1, 250, 7])));
    expect(await next(sub)).toEqual([7]);
    stream.push(videoFrame(new Uint8Array([]), delta(8)));
    await expect.poll(() => numbers(sub.value(KEY)), POLL).toEqual([undefined, 8]);
    expect(closed()).toBe(false);
    expect(sub.value(KEY)).toMatchObject({ missed: 0, status: { variant: "success" } });
  });

  it("should open no stream after it closes while the Core refuses it", async () => {
    const h = create();
    h.refusal = new LicenseError("no license is active");
    const sub = h.feed.subscribe({ keys: [KEY], limit: { variant: "video" } });
    await expect.poll(() => sub.value(KEY).status.variant, POLL).toBe("error");
    sub.close();
    h.refusal = null;
    await h.outlastRetry();
    expect(h.opens(KEY)).toBe(0);
  });

  it("should time each sample by the clock of the channel", async () => {
    const h = create();
    const sub = await h.subscribe();
    const at = [10, 20, 30].map((s) => TimeStamp.seconds(s).valueOf());
    const frame = new framer.Frame(
      [KEY],
      [
        new Series({
          data: [delta(1), key(2), delta(3)],
          dataType: DataType.VIDEO,
          alignment: 5n,
          clock: INDEX,
        }),
      ],
    );
    addTime(
      frame,
      new Series({
        data: BigInt64Array.from(at),
        dataType: DataType.TIMESTAMP,
        alignment: 5n,
        clock: INDEX,
      }),
    );
    h.opened[0].stream.push(frame);
    expect(await next(sub)).toEqual([2, 3]);
    expect(Array.from(sub.value(KEY).time!)).toEqual(at.slice(1));
  });

  it("should time each sample by its write when the channel has no clock", async () => {
    const h = create();
    const sub = await h.subscribe();
    const start = TimeStamp.seconds(10);
    h.opened[0].stream.push(
      new framer.Frame(
        [KEY],
        [
          new Series({
            data: [delta(1), key(2), delta(3)],
            dataType: DataType.VIDEO,
            timeRange: new TimeRange(start, start.add(3)),
          }),
        ],
      ),
    );
    expect(await next(sub)).toEqual([2, 3]);
    expect(Array.from(sub.value(KEY).time!)).toEqual([
      start.add(1).valueOf(),
      start.add(2).valueOf(),
    ]);
    expect(sub.timeAt(KEY, 1n)).toBeNull();
  });
});

describe("video subscriptions of a live Core", () => {
  const client = createTestClient();

  it("should give each written frame and its time", async () => {
    const video = await client.channels.create({
      name: id.create(),
      dataType: DataType.VIDEO,
      virtual: true,
    });
    await using feed = client.openFeed();
    const sub = feed.subscribe({ keys: [video.key], limit: { variant: "video" } });
    const { got, times } = collect(sub, video.key);
    await expect.poll(() => sub.value(video.key).status.variant, POLL).toBe("success");
    const before = TimeStamp.now().sub(TimeSpan.seconds(1)).valueOf();
    await using writer = await client.openWriter({ channels: [video.key] });
    const sent = Array.from({ length: 20 }, (_, i) => i + 1);
    for (const n of sent) await writer.write(video.key, sample(n, n % 10 === 1));
    await expect.poll(() => got.length, POLL).toBe(20);
    expect(got).toEqual(sent);
    const after = TimeStamp.now().add(TimeSpan.seconds(1)).valueOf();
    expect(times).toHaveLength(20);
    expect([before, ...times, after]).toEqual(
      [before, ...times, after].toSorted((a, b) => (a < b ? -1 : 1)),
    );
    expect(sub.value(video.key).missed).toBe(0);
  });
});
