// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  caseconv,
  DataType,
  encodeVideoSample,
  Rate,
  Series,
  Size,
  staticWindow,
  TimeRange,
  TimeStamp,
  VideoCodec,
} from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { framer } from "@/framer";
import { AccessDeniedError } from "@/index";
import { SyntheticCamera, SyntheticCore } from "@/testutil";

const NOW = TimeStamp.seconds(100_000);
const POLL = { interval: 5 };

describe("Recording", () => {
  let camera: SyntheticCamera;
  let core: SyntheticCore;
  let feed: framer.Feed;
  let subs: framer.Subscription[];

  beforeEach(() => {
    camera = new SyntheticCamera();
    subs = [];
    core = new SyntheticCore({ rate: Rate.hz(1), start: NOW, now: NOW });
    feed = camera.openFeed(core);
  });

  afterEach(async () => {
    subs.forEach((s) => s.close());
    await feed.close();
  });

  // Creates pictures numbered from first, with a keyframe at every keyframes-th one
  // from the position from.
  const pictures = (
    count: number,
    { keyframes = 10, first = 0, size = 1, from = 0 } = {},
  ): Uint8Array<ArrayBuffer>[] =>
    Array.from({ length: count }, (_, i) =>
      encodeVideoSample({
        data: new Uint8Array(size).fill(first + i),
        codec: VideoCodec.h264,
        keyframe: (i + from) % keyframes === 0,
      }),
    );

  const record = (
    start: number,
    count: number,
    options?: Parameters<typeof pictures>[1],
  ): void => camera.record(TimeStamp.seconds(start), pictures(count, options));

  const windowOf = (start: number, end: number = start) =>
    staticWindow(new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end)));

  const requestOf = (start: number, end?: number): framer.VideoRequest => ({
    keys: [camera.key],
    window: windowOf(start, end),
    limit: { variant: "video" },
  });

  const open = (start: number, end?: number): framer.Subscription => {
    const sub = feed.subscribe(requestOf(start, end));
    subs.push(sub);
    return sub;
  };

  // Waits for the read of the window, then returns the number of each picture.
  const load = async (sub: framer.Subscription): Promise<number[]> => {
    await expect.poll(() => sub.value(camera.key).status.variant, POLL).toBe("success");
    return numbers(sub);
  };

  const numbers = (sub: framer.Subscription): number[] =>
    Array.from(sub.value(camera.key).series, (s) => (s as Uint8Array)[2]);

  // The numbers from first to last.
  const span = (first: number, last: number): number[] =>
    Array.from({ length: last - first + 1 }, (_, i) => first + i);

  // Streams the signal of a change to the camera's history.
  const signal = (start: number, end: number): void => {
    const timeRange = new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end));
    core.stream(
      new framer.Frame(
        core.historyChange.key,
        new Series({
          data: [caseconv.camelToSnake([{ key: camera.key, timeRange }])],
          dataType: DataType.JSON,
        }),
      ),
    );
  };

  it("should give the pictures from the keyframe before a time up to the time", async () => {
    record(100, 100);
    const sub = open(105.35);
    expect(sub.value(camera.key).status.variant).toBe("loading");
    expect(await load(sub)).toEqual(span(50, 53));
    expect(Array.from(sub.value(camera.key).time!).at(-1)).toEqual(
      TimeStamp.seconds(105.3).valueOf(),
    );
  });

  it("should give every picture up to the end of the window, and none at it", async () => {
    record(100, 100);
    expect(await load(open(101, 104))).toEqual(span(10, 39));
  });

  it("should read back past a keyframe that is further away than the first read", async () => {
    record(100, 200, { keyframes: 150 });
    expect(await load(open(114.5))).toEqual(span(0, 145));
  });

  it("should give the last picture before a gap, with few reads", async () => {
    record(100, 25);
    record(50_000, 25, { first: 100 });
    const sub = open(40_000);
    expect(await load(sub)).toEqual(span(20, 24));
    expect(camera.reads.length).toBeLessThan(4);
    expect(camera.lookups).toBe(1);
  });

  it("should give the last picture before a gap, and the pictures of the window", async () => {
    record(100, 25);
    record(200, 25, { first: 100 });
    expect(await load(open(150, 200.35))).toEqual([...span(20, 24), ...span(100, 103)]);
  });

  it("should give no pictures at a time before the recording", async () => {
    record(100, 25);
    expect(await load(open(50))).toEqual([]);
    expect(await load(open(50, 100.25))).toEqual(span(0, 2));
  });

  it("should give no pictures of a channel that holds none", async () => {
    expect(await load(open(50))).toEqual([]);
  });

  it("should leave out the pictures between a break and the next keyframe", async () => {
    record(100, 15);
    record(101.5, 25, { first: 100, from: 5 });
    expect(await load(open(101.7))).toEqual(span(10, 14));
    expect(await load(open(101.2, 102.15))).toEqual([...span(10, 14), 105, 106]);
  });

  it("should stop after 64 MB with no keyframe", async () => {
    const size = Size.megabytes(3).valueOf();
    record(100, 60, { keyframes: 1000, size });
    expect(await load(open(105.9))).toEqual([]);
    const oldest = camera.reads.reduce((a, b) => TimeStamp.min(a, b.start), NOW);
    expect(oldest.after(TimeStamp.seconds(101))).toBe(true);
  });

  it("should not read again what a view already read", async () => {
    record(100, 100);
    await load(open(105, 107));
    const reads = camera.reads.length;
    expect(await load(open(106.55))).toEqual(span(60, 65));
    expect(camera.reads.length).toBe(reads);
  });

  it("should serve the newest of several windows", async () => {
    record(100, 100);
    const sub = open(101);
    [102, 103, 104].forEach((t) => sub.update(requestOf(t + 0.25)));
    expect(sub.value(camera.key).status.variant).toBe("loading");
    expect(await load(sub)).toEqual(span(40, 42));
  });

  it("should keep its snapshot while nothing changes", async () => {
    record(100, 100);
    const sub = open(101);
    await load(sub);
    const snapshot = sub.value(camera.key);
    sub.update(requestOf(101));
    expect(sub.value(camera.key)).toBe(snapshot);
  });

  it("should give the pictures recorded since the last read", async () => {
    const start = NOW.seconds;
    record(start, 5);
    const sub = open(start, start + 10);
    expect(await load(sub)).toEqual(span(0, 4));
    camera.extend(pictures(4, { first: 5, from: 5 }));
    sub.update(requestOf(start, start + 11));
    expect(await load(sub)).toEqual(span(0, 8));
  });

  it("should read again when a change removes a picture before its window", async () => {
    record(100, 40);
    const sub = open(102.55);
    expect(await load(sub)).toEqual(span(20, 25));
    await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);
    const deleted = new TimeRange(TimeStamp.seconds(102), TimeStamp.seconds(102.2));
    camera.delete(deleted);
    signal(102, 102.2);
    await expect.poll(() => numbers(sub), POLL).toEqual(span(10, 19));
  });

  it("should read again after an outage that can hide a change", async () => {
    record(100, 40);
    const sub = open(102.55);
    expect(await load(sub)).toEqual(span(20, 25));
    await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);
    core.disconnect();
    camera.delete(new TimeRange(TimeStamp.seconds(102), TimeStamp.seconds(102.2)));
    core.reconnect();
    await expect.poll(() => numbers(sub), POLL).toEqual(span(10, 19));
  });

  it("should show a failed read, then read again", async () => {
    record(100, 40);
    camera.failure = new Error("the disk is gone");
    const sub = open(102.05);
    await expect.poll(() => sub.value(camera.key).status.variant, POLL).toBe("error");
    expect(sub.value(camera.key).status.description).toContain("the disk is gone");
    camera.failure = null;
    expect(await load(sub)).toEqual([20]);
  });

  it("should not read again after the Core refuses the read", async () => {
    record(100, 40);
    camera.failure = new AccessDeniedError("no access");
    const sub = open(102.05);
    await expect.poll(() => sub.value(camera.key).status.variant, POLL).toBe("error");
    const reads = camera.reads.length;
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(camera.reads.length).toBe(reads);
  });

  it("should refuse a channel that holds no video", async () => {
    record(100, 40);
    camera.dataType = DataType.BYTES;
    const sub = open(102.05);
    await expect.poll(() => sub.value(camera.key).status.variant, POLL).toBe("error");
    expect(sub.value(camera.key).status.description).toContain("not video");
  });

  it("should go between the recording and the live samples", async () => {
    record(100, 40);
    const sub = open(102.05);
    expect(await load(sub)).toEqual([20]);
    sub.update({ keys: [camera.key], limit: { variant: "video" } });
    await expect.poll(() => core.streams(camera.key), POLL).toBe(true);
    expect(numbers(sub)).toEqual([]);
    sub.update(requestOf(103.05));
    expect(await load(sub)).toEqual([30]);
    expect(core.streams(camera.key)).toBe(false);
  });
});
