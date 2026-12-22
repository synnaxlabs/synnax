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
  MultiSeries,
  Rate,
  Series,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { SyntheticCore } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };

// Wires a latest to the Core as a feed does, counting its reads. Each read waits for
// onRead and each lookup for onRetrieve, and readOf replaces what a read returns. A
// false timed leaves the time out of the reads. miss reports frames the Core dropped
// from the open stream.
const createLatest = (
  core: SyntheticCore,
  onRead: (key: channel.Key) => void | Promise<void> = () => {},
  readOf: (key: channel.Key, read: MultiSeries) => MultiSeries = (_, read) => read,
  onRetrieve: () => void | Promise<void> = () => {},
  maxRetries = Infinity,
  timed = true,
) => {
  const store = new cacheStore.Store({ now: core.now });
  const streamer = new cacheStreamer.Multiplexed({
    store,
    joins: new join.Joins(store),
    onWait: () => {},
    openStreamer: async (config, hooks) => {
      onMissed = hooks.onMissed;
      return core.openStreamer(config);
    },
    removalDelay: TimeSpan.ZERO,
  });
  let reads = 0;
  let onMissed: framer.MissedHandler | undefined;
  const props: cacheLatest.Props = {
    store,
    streamer,
    retrieveChannels: async (keys) => {
      await onRetrieve();
      return await core.retrieveChannels(keys);
    },
    now: core.now,
    breaker: { baseInterval: TimeSpan.milliseconds(10), maxRetries },
    readLatest: async (keys, count, tr) => {
      const frame = new framer.Frame();
      for (const key of keys) {
        await onRead(key);
        reads++;
        const timedRead = await core.readLatestTimed([key], count, tr);
        const read = readOf(key, timedRead.get(key));
        frame.push(key, ...read.series);
        // The time of the read's clocks, with none of its series.
        if (timed) frame.push(timedRead.filter(() => false));
      }
      return frame;
    },
  };
  const open = (
    count: number,
    notify: (l: cacheLatest.Latest) => void = () => {},
    key = core.data[0].key,
    window?: Window,
  ): cacheLatest.Latest => {
    const latest: cacheLatest.Latest = new cacheLatest.Latest(
      props,
      key,
      window,
      count,
      () => notify(latest),
    );
    return latest;
  };
  return {
    store,
    streamer,
    open,
    reads: () => reads,
    miss: () => onMissed?.(),
    close: async () => await streamer.close(),
  };
};

const createCore = (derived = false): SyntheticCore =>
  new SyntheticCore({
    rate: Rate.hz(100),
    start: START,
    now: START.add(TimeSpan.minutes(10)),
    derived,
  });

const stampAt = (seconds: number): TimeStamp => START.add(TimeSpan.seconds(seconds));

// Streams a write of values to the virtual channel at alignment, stamped at START plus
// the seconds.
const writeAt = (
  core: SyntheticCore,
  alignment: bigint,
  seconds: number,
  values: number[],
): void =>
  core.stream(
    new framer.Frame(
      core.virtual!.key,
      new Series({
        data: new Float32Array(values),
        dataType: DataType.FLOAT32,
        alignment,
        timeRange: stampAt(seconds).spanRange(TimeSpan.nanoseconds(values.length)),
      }),
    ),
  );

// The Core numbers the writers of unstored data from the same number at each start.
const FIRST = 9n << 32n;
const SECOND = 10n << 32n;

interface Write {
  alignment: bigint;
  seconds: number;
  value: number;
}

const pairs = (writes: Write[]) =>
  writes.map(({ seconds, value }) => [value, stampAt(seconds).valueOf()]);

const write = (alignment: bigint, seconds: number, value: number): Write => ({
  alignment,
  seconds,
  value,
});

const upTo = (n: number, domain: bigint, seconds: number, value: number): Write[] =>
  Array.from({ length: n }, (_, i) =>
    write(domain + BigInt(i), seconds + i, value + i),
  );

describe("Latest over a restart of the Core", () => {
  const cases: [string, number, Write[], Write[]][] = [
    [
      "one writer that starts again with one sample",
      100,
      upTo(5, FIRST, 0, 0),
      upTo(1, FIRST, 100, 50),
    ],
    [
      "one writer that starts again and passes its old samples",
      100,
      upTo(5, FIRST, 0, 0),
      upTo(8, FIRST, 100, 50),
    ],
    [
      "two writers that take each other's numbers",
      100,
      [...upTo(3, FIRST, 0, 0), ...upTo(3, SECOND, 10, 10)],
      [...upTo(2, FIRST, 100, 50), ...upTo(2, SECOND, 110, 60)],
    ],
    [
      "a lower number after a higher one",
      100,
      upTo(3, SECOND, 0, 0),
      upTo(3, FIRST, 100, 50),
    ],
    [
      "a hole in the samples of the new writer",
      100,
      upTo(3, FIRST, 0, 0),
      [write(FIRST + 7n, 100, 50), write(FIRST + 9n, 101, 51)],
    ],
    [
      "the same writer after a lost link, with a hole",
      100,
      upTo(3, FIRST, 0, 0),
      upTo(3, FIRST + 20n, 100, 50),
    ],
    [
      "a new writer that drops part of the old samples",
      4,
      upTo(4, FIRST, 0, 0),
      upTo(3, FIRST, 100, 50),
    ],
  ];
  it.each(cases)("should keep the time of each sample: %s", async (_, n, old, next) => {
    const core = createCore(true);
    const { open, close } = createLatest(core);
    const key = core.virtual!.key;
    const latest = open(n, undefined, key);
    const send = (w: Write) => writeAt(core, w.alignment, w.seconds, [w.value]);
    const shown = () => {
      const { series, time } = latest.value();
      const times = time == null ? null : Array.from(time);
      return Array.from(series).map((v, i) => [v, times?.[i] ?? null]);
    };
    try {
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      old.forEach(send);
      await expect.poll(() => shown(), POLL).toEqual(pairs(old));
      core.restart();
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      next.forEach(send);
      await expect
        .poll(() => Array.from(latest.value().series).at(-1), POLL)
        .toBe(next.at(-1)!.value);
      const got = shown();
      // A reconnect keeps only the newest series of a channel that the Core does not
      // store, and the latest drops whole series.
      expect(got).toEqual(pairs([...old, ...next].slice(-got.length)));
      expect(got.length).toBeGreaterThanOrEqual(next.length);
    } finally {
      latest.close();
      await close();
    }
  });
});
