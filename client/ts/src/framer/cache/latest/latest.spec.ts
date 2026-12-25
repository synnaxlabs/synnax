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
  dynamicWindow,
  MultiSeries,
  Rate,
  Series,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { block } from "@/framer/cache/block";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { AccessDeniedError, UnsupportedError } from "@/index";
import { SyntheticCore } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };

// Wires a latest to the Core as a feed does, counting its reads. Each read waits for
// onRead and each lookup for onRetrieve, and readOf replaces what a read returns. A
// read holds no time while timed returns false. miss reports frames the Core dropped
// from the open stream.
const createLatest = (
  core: SyntheticCore,
  onRead: (key: channel.Key) => void | Promise<void> = () => {},
  readOf: (key: channel.Key, read: MultiSeries) => MultiSeries = (_, read) => read,
  onRetrieve: () => void | Promise<void> = () => {},
  maxRetries = Infinity,
  timed: () => boolean = () => true,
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
        if (timed()) frame.push(timedRead.filter(() => false));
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

// Returns the timestamps of the snapshot's samples.
const timesOf = (latest: cacheLatest.Latest): bigint[] =>
  Array.from(latest.value().series) as bigint[];

describe("Latest", () => {
  describe("snapshot", () => {
    it("should return the same snapshot while nothing changes", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        expect(latest.value()).toBe(latest.value());
      } finally {
        latest.close();
        await close();
      }
    });

    it("should keep the series and move the end as the stream grows", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(100, undefined, core.index.key);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.length, POLL).toBe(110);
        const before = latest.value();
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.length, POLL).toBe(120);
        const after = latest.value();
        expect(after.series).toBe(before.series);
        expect(after.end?.valueOf()).toBe(
          before.end!.add(TimeSpan.milliseconds(100)).valueOf(),
        );
      } finally {
        latest.close();
        await close();
      }
    });
  });

  it("should keep the newest samples of the old type across a type change", async () => {
    const core = createCore();
    const { open, close } = createLatest(core);
    const key = core.data[0].key;
    const latest = open(100, undefined, key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      await expect.poll(() => latest.value().series.length, POLL).toBe(100);
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      core.retype(key, DataType.FLOAT64);
      core.advance(TimeSpan.milliseconds(100));
      await expect
        .poll(
          () =>
            latest
              .value()
              .series.series.some((s) => s.dataType.equals(DataType.FLOAT64)),
          POLL,
        )
        .toBe(true);
      const types = new Set(
        latest.value().series.series.map((s) => s.dataType.toString()),
      );
      expect([...types]).toEqual([
        DataType.FLOAT32.toString(),
        DataType.FLOAT64.toString(),
      ]);
      expect(latest.value().series.length).toBeGreaterThanOrEqual(100);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep a read that holds two data types whole", async () => {
    const core = createCore();
    const key = core.data[0].key;
    // The newest stored samples change type halfway, as after a type change.
    const { open, close } = createLatest(core, undefined, (_, read) => {
      const all = read.series.flatMap((s) => {
        const half = Math.floor(s.length / 2);
        return [s.slice(0, half), s.slice(half)];
      });
      return new MultiSeries(
        all.map((s, i) => (i < all.length / 2 ? s : s.convert(DataType.FLOAT64))),
      );
    });
    const latest = open(100, undefined, key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(latest.value().series.length).toBe(100);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep its samples on a missed invalidation and read on a history one", async () => {
    const core = createCore();
    const { store, open, reads, close } = createLatest(core);
    const key = core.data[0].key;
    const latest = open(100, () => {}, key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      const before = reads();
      const held = timesOf(latest);
      store.invalidate(key, TimeRange.MAX, true);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(reads()).toBe(before);
      expect(latest.value().status.variant).toBe("success");
      expect(timesOf(latest)).toEqual(held);
      store.invalidate(key, TimeRange.MAX);
      await expect.poll(() => reads(), POLL).toBeGreaterThan(before);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should serve every sample of a frame larger than the count", async () => {
    const core = createCore();
    const { open, close } = createLatest(core);
    const key = core.data[0].key;
    const latest = open(10_000, undefined, key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      const domain = block.domainOf(latest.value().series.series[0].alignment) + 1n;
      const start = core.now();
      const series = [0, 1].map(
        (i) =>
          new Series({
            data: new Float32Array(10_000).fill(i),
            dataType: DataType.FLOAT32,
            timeRange: new TimeRange(
              start.add(TimeSpan.seconds(i)),
              start.add(TimeSpan.seconds(i + 1)),
            ),
            alignment: (domain << 32n) + BigInt(i * 10_000),
          }),
      );
      core.stream(new framer.Frame([key, key], series));
      await expect.poll(() => latest.value().series.length, POLL).toBe(20_000);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should hold about two windows of samples as the stream grows", async () => {
    const core = createCore();
    const { open, close } = createLatest(core);
    const window = dynamicWindow(TimeSpan.seconds(1));
    const latest = open(1000, undefined, core.index.key, window);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      for (let i = 0; i < 30; i++) {
        core.advance(TimeSpan.milliseconds(100));
        const recent = core.now().sub(TimeSpan.milliseconds(10)).valueOf();
        await expect
          .poll(() => latest.value().end?.valueOf() ?? 0n, POLL)
          .toBeGreaterThan(recent);
      }
      expect(latest.value().series.length).toBeLessThanOrEqual(210);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should drop the samples the window leaves with no stream", async () => {
    const core = createCore();
    const { open, close } = createLatest(core);
    const window = dynamicWindow(TimeSpan.seconds(1));
    const latest = open(1000, undefined, core.index.key, window);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(latest.value().series.length).toBe(100);
      core.advance(TimeSpan.seconds(2), false);
      expect(latest.value().series.length).toBe(0);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should drop samples no value served once they pass the cap", async () => {
    const core = createCore();
    const { open, close } = createLatest(core);
    const latest = open(10, undefined, core.index.key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      for (let i = 0; i < 300; i++) core.advance(TimeSpan.seconds(5));
      const recent = core.now().sub(TimeSpan.milliseconds(10)).valueOf();
      await expect
        .poll(() => latest.value().end?.valueOf() ?? 0n, POLL)
        .toBeGreaterThan(recent);
      expect(latest.value().series.length).toBeLessThan(150_000);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should serve streamed samples while the read waits", async () => {
    const core = createCore();
    const { promise: released, resolve: release } = Promise.withResolvers<void>();
    let waiting = false;
    const { open, close } = createLatest(core, async () => {
      waiting = true;
      await released;
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => waiting, POLL).toBe(true);
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => latest.value().series.length, POLL).toBe(10);
      expect(latest.value()).toMatchObject({
        status: { variant: "loading" },
        reading: true,
      });
      release();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(latest.value().reading).toBe(false);
      const times = timesOf(latest);
      expect(times).toHaveLength(1000);
      const steps = new Set(times.slice(1).map((t, i) => t - times[i]));
      expect([...steps]).toEqual([Rate.hz(100).period.valueOf()]);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep samples streamed before a drop after the new read", async () => {
    const core = createCore();
    const { promise: released, resolve: release } = Promise.withResolvers<void>();
    let waiting = 0;
    const { open, close } = createLatest(core, async () => {
      waiting++;
      await released;
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => waiting, POLL).toBe(1);
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => latest.value().series.length, POLL).toBe(10);
      core.restart();
      release();
      // The reconnect replaces the read running at the drop with a read up to the
      // newest sample held, then a read fills the samples after it.
      await expect.poll(() => waiting, POLL).toBe(3);
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      const times = timesOf(latest);
      expect(times).toHaveLength(1000);
      const steps = new Set(times.slice(1).map((t, i) => t - times[i]));
      expect([...steps]).toEqual([Rate.hz(100).period.valueOf()]);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should serve streamed samples while the read fails", async () => {
    const core = createCore();
    const { open, close } = createLatest(core, () => {
      throw new Error("stream closed unexpectedly");
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect
        .poll(() => latest.value().status.description, POLL)
        .toBe("stream closed unexpectedly");
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => latest.value().series.length, POLL).toBe(10);
      expect(latest.value().status).toMatchObject({
        variant: "error",
        message: "Failed to read channel data",
      });
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep reading while a failed read retries", async () => {
    const core = createCore();
    const { open, close } = createLatest(core, () => {
      throw new Error("stream closed unexpectedly");
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("error");
      expect(latest.value().reading).toBe(true);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should end the read once it fails for good", async () => {
    const core = createCore();
    const { open, close } = createLatest(core, () => {
      throw new AccessDeniedError("no access");
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => latest.value().reading, POLL).toBe(false);
      expect(latest.value().status.variant).toBe("error");
    } finally {
      latest.close();
      await close();
    }
  });

  it("should end the read once it runs out of retries", async () => {
    const core = createCore();
    const { open, close } = createLatest(
      core,
      () => {
        throw new Error("stream closed unexpectedly");
      },
      undefined,
      undefined,
      2,
    );
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => latest.value().reading, POLL).toBe(false);
      expect(latest.value().status.variant).toBe("error");
    } finally {
      latest.close();
      await close();
    }
  });

  it("should read again on a miss once its read fails for good", async () => {
    const core = createCore();
    let [failing, tries] = [true, 0];
    const { open, close, miss } = createLatest(core, () => {
      tries++;
      if (failing) throw new AccessDeniedError("no access");
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("error");
      expect(tries).toBe(1);
      failing = false;
      miss();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
    } finally {
      latest.close();
      await close();
    }
  });

  it("should read again on a miss once its read runs out of retries", async () => {
    const core = createCore();
    let [failing, tries] = [true, 0];
    const { open, close, miss } = createLatest(
      core,
      () => {
        tries++;
        if (failing) throw new Error("stream closed unexpectedly");
      },
      undefined,
      undefined,
      2,
    );
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => tries, POLL).toBe(3);
      await expect.poll(() => core.streams(core.index.key), POLL).toBe(true);
      expect(latest.value().status.variant).toBe("error");
      failing = false;
      miss();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep samples it served under an error when a read lands", async () => {
    const core = createCore();
    let failed = false;
    const { promise: released, resolve: release } = Promise.withResolvers<void>();
    const { open, close } = createLatest(core, async () => {
      if (!failed) {
        failed = true;
        throw new Error("stream closed unexpectedly");
      }
      await released;
    });
    const latest = open(1000, undefined, core.index.key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("error");
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => latest.value().series.length, POLL).toBe(10);
      const served = latest.value().series.series;
      release();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(latest.value().series.length).toBe(10);
      const { series } = latest.value().series;
      expect(series).toHaveLength(served.length);
      series.forEach((s, i) => expect(s).toBe(served[i]));
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep its samples for an equal window and count", async () => {
    const core = createCore();
    const { open, reads, close } = createLatest(core);
    const latest = open(100);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      const before = latest.value().series.series;
      latest.update(undefined, 100);
      expect(latest.value().series.series).toEqual(before);
      expect(latest.value().status.variant).toBe("success");
      expect(reads()).toBe(1);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should skip the read of a load an update replaced after the ack", async () => {
    const core = createCore();
    const { open, reads, close } = createLatest(core);
    let updated = false;
    // The stream acks the channel, then its status changes, before the load goes on.
    const latest = open(100, (l) => {
      if (updated || l.value().status.message !== "Loading channel data") return;
      updated = true;
      l.update(undefined, 50);
    });
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(updated).toBe(true);
      expect(reads()).toBe(1);
      expect(latest.value().series.length).toBe(50);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should leave a calculated channel's streamed samples the read holds out by time", async () => {
    const core = createCore(true);
    let written = false;
    // The Core writes, and streams, samples the read then holds.
    const { open, close } = createLatest(core, () => {
      if (written) return;
      written = true;
      core.advance(TimeSpan.milliseconds(100));
    });
    const latest = open(100, undefined, core.calculated!.key);
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(written).toBe(true);
      expect(latest.value().series.length).toBe(100);
    } finally {
      latest.close();
      await close();
    }
  });

  it("should keep serving a buffer it served after the buffer closes", async () => {
    const core = createCore(true);
    const { open, close } = createLatest(core);
    const key = core.virtual!.key;
    // 10,000 text samples make a 400 KB buffer, which a few entries leave nearly empty.
    const latest = open(10_000, undefined, key);
    const entry = (i: number): Series =>
      new Series({
        data: [`entry ${i}`],
        dataType: DataType.STRING,
        alignment: BigInt(i),
        timeRange: new TimeRange(
          START.add(TimeSpan.seconds(i)),
          START.add(TimeSpan.seconds(i + 1)),
        ),
      });
    try {
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      core.stream(new framer.Frame(key, entry(0)));
      core.stream(new framer.Frame(key, entry(1)));
      await expect.poll(() => latest.value().series.length, POLL).toBe(2);
      const served = latest.value().series.series[1];
      // A gap in the alignments closes the buffer.
      core.stream(new framer.Frame(key, entry(5)));
      await expect.poll(() => latest.value().series.length, POLL).toBe(3);
      expect(latest.value().series.series[1]).toBe(served);
    } finally {
      latest.close();
      await close();
    }
  });

  describe("a static window", () => {
    const ENDED = staticWindow(new TimeRange(START, START.add(TimeSpan.seconds(10))));

    it("should read a window that ended before the commit point with no stream", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const key = core.data[0].key;
      const latest = open(17, undefined, key, ENDED);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        expect(latest.value().series.length).toBe(17);
        expect(core.streams(key)).toBe(false);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should read the time of a window that ended with no stream of its index", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(17, undefined, core.data[0].key, ENDED);
      try {
        await expect.poll(() => latest.value().time?.length, POLL).toBe(17);
        expect(core.streams(core.index.key)).toBe(false);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should stream a window that ends inside the commit margin", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const key = core.data[0].key;
      const end = core
        .now()
        .sub(cacheReader.COMMIT_MARGIN)
        .add(TimeSpan.milliseconds(1));
      const latest = open(17, undefined, key, staticWindow(new TimeRange(START, end)));
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should stream once an update moves the window past the commit point", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const key = core.data[0].key;
      const latest = open(17, undefined, key, ENDED);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        latest.update(dynamicWindow(TimeSpan.seconds(10)), 17);
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        latest.update(ENDED, 17);
        await expect.poll(() => core.streams(key), POLL).toBe(false);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time the samples streamed once an update makes a timed window stream", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const { key } = core.data[0];
      const latest = open(17, undefined, key, ENDED);
      try {
        await expect.poll(() => latest.value().time?.length, POLL).toBe(17);
        latest.update(dynamicWindow(TimeSpan.seconds(10)), 17);
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        // The end is just past the newest sample, one period before now.
        const newest = core.now().sub(Rate.hz(100).period);
        await expect
          .poll(() => latest.value().end?.valueOf(), POLL)
          .toBe(newest.valueOf() + 1n);
        expect(latest.value().time?.length).toBe(latest.value().series.length);
        latest.update(ENDED, 17);
        await expect.poll(() => core.streams(key), POLL).toBe(false);
      } finally {
        latest.close();
        await close();
      }
    });
  });

  describe("a channel the Core stores nothing of", () => {
    const write = (alignment: bigint, stamp: TimeStamp): Series =>
      new Series({
        data: new Float32Array([Number(alignment)]),
        dataType: DataType.FLOAT32,
        alignment,
        timeRange: stamp.spanRange(TimeSpan.NANOSECOND),
      });

    it("should start a later request from the newest streamed sample", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const stamp = START.add(TimeSpan.SECOND);
      const first = open(1, undefined, key);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(10n, START)));
        core.stream(new framer.Frame(key, write(11n, stamp)));
        await expect
          .poll(() => first.value().end, POLL)
          .toEqual(stamp.add(TimeSpan.NANOSECOND));
        const second = open(1, undefined, key);
        try {
          await expect.poll(() => second.value().series.length, POLL).toBe(1);
          expect(second.value().series.at(0)).toEqual(11);
          expect(second.value().end).toEqual(stamp.add(TimeSpan.NANOSECOND));
          expect(second.timeAt(11n)).toEqual(stamp);
        } finally {
          second.close();
        }
      } finally {
        first.close();
        await close();
      }
    });

    it("should record a sample that streams while the channel lookup waits", async () => {
      const core = createCore(true);
      let release: () => void = () => {};
      let held: Promise<void> | null = new Promise((resolve) => (release = resolve));
      const { open, close } = createLatest(core, undefined, undefined, async () => {
        if (held != null) await held;
      });
      const key = core.virtual!.key;
      const first = open(1, undefined, key);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(11n, START)));
        await expect.poll(() => first.value().series.length, POLL).toBe(1);
        held = null;
        release();
        await expect.poll(() => first.value().status.variant, POLL).toBe("success");
        const second = open(1, undefined, key);
        try {
          await expect.poll(() => second.value().series.length, POLL).toBe(1);
          expect(second.timeAt(11n)).toEqual(START);
        } finally {
          second.close();
        }
      } finally {
        first.close();
        await close();
      }
    });

    it("should keep the newest sample when a closed request's lookup settles last", async () => {
      const core = createCore(true);
      // Each lookup waits on its own gate until the gates open for good.
      const gates: (() => void)[] = [];
      let gated = true;
      const { open, close } = createLatest(core, undefined, undefined, async () => {
        if (gated) await new Promise<void>((resolve) => gates.push(resolve));
      });
      const key = core.virtual!.key;
      const first = open(1, undefined, key);
      const second = open(1, undefined, key);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(11n, START)));
        await expect.poll(() => first.value().series.length, POLL).toBe(1);
        first.close();
        core.stream(new framer.Frame(key, write(12n, START.add(TimeSpan.SECOND))));
        const newest = (): unknown => {
          const { series } = second.value();
          return series.at(series.length - 1);
        };
        await expect.poll(newest, POLL).toEqual(12);
        await expect.poll(() => gates.length, POLL).toBe(2);
        gates[1]();
        await expect.poll(() => second.value().status.variant, POLL).toBe("success");
        gates[0]();
        await sleep.sleep(TimeSpan.milliseconds(20));
        gated = false;
        const third = open(1, undefined, key);
        try {
          await expect.poll(() => third.value().series.at(0), POLL).toEqual(12);
          expect(third.timeAt(12n)).toEqual(START.add(TimeSpan.SECOND));
        } finally {
          third.close();
        }
      } finally {
        second.close();
        await close();
      }
    });

    it("should start empty when nothing streamed the channel", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const latest = open(1, undefined, core.virtual!.key);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        expect(latest.value().series.length).toBe(0);
        expect(latest.value().end).toBeUndefined();
      } finally {
        latest.close();
        await close();
      }
    });
  });

  describe("time", () => {
    // Returns true when the snapshot times each sample, one period apart, and the
    // newest ends the snapshot.
    const timedInOrder = (snapshot: framer.Snapshot): boolean => {
      const { series, time, end } = snapshot;
      if (time == null) return false;
      const period = Rate.hz(100).period.valueOf();
      const times = Array.from(time) as bigint[];
      return (
        times.length > 0 &&
        time.series.every((t, i) => t.length === series.series[i].length) &&
        times.every((t, i) => i === 0 || t - times[i - 1] === period) &&
        times.at(-1)! + 1n === end?.valueOf()
      );
    };

    it("should time each sample from the time its read and stream carry", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(100);
      try {
        await expect.poll(() => timedInOrder(latest.value()), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.length, POLL).toBe(110);
        await expect.poll(() => timedInOrder(latest.value()), POLL).toBe(true);
        expect(core.streams(core.index.key)).toBe(false);
      } finally {
        latest.close();
        await close();
      }
    });
    it("should time a channel on a clock that is not an index", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        clockOnly: true,
      });
      const { open, close } = createLatest(core);
      const latest = open(100);
      try {
        await expect.poll(() => timedInOrder(latest.value()), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.length, POLL).toBe(110);
        await expect.poll(() => timedInOrder(latest.value()), POLL).toBe(true);
        latest
          .value()
          .series.series.forEach((s) => expect(s.clock).toBe(core.index.key));
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time an index channel by its own samples", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(10, undefined, core.index.key);
      try {
        await expect.poll(() => latest.value().series.length, POLL).toBe(10);
        const { series, time } = latest.value();
        expect(time?.series).toHaveLength(series.series.length);
        time!.series.forEach((t, i) => expect(t).toBe(series.series[i]));
      } finally {
        latest.close();
        await close();
      }
    });

    // Streams a write of one sample of the virtual channel at alignment, stamped at
    // START plus the seconds.
    const writeAt = (core: SyntheticCore, alignment: bigint, seconds: number): void =>
      core.stream(
        new framer.Frame(
          core.virtual!.key,
          new Series({
            data: new Float32Array([1]),
            dataType: DataType.FLOAT32,
            alignment,
            timeRange: stampAt(seconds).spanRange(TimeSpan.NANOSECOND),
          }),
        ),
      );
    const stampAt = (seconds: number): TimeStamp =>
      START.add(TimeSpan.seconds(seconds));

    it("should time a channel with no index by the stamps of its writes", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(2, undefined, key);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        writeAt(core, 10n, 0);
        writeAt(core, 11n, 1);
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        const { time } = latest.value();
        expect(Array.from(time!)).toEqual([stampAt(0).valueOf(), stampAt(1).valueOf()]);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time each held sample after more writes than its count", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(1, undefined, key);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        // The second and third writes grow one held series past the count.
        [0, 1, 2].forEach((i) => writeAt(core, 10n + BigInt(i), i));
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        const { time } = latest.value();
        expect(Array.from(time ?? [])).toEqual([1, 2].map((i) => stampAt(i).valueOf()));
      } finally {
        latest.close();
        await close();
      }
    });

    it.each([
      ["a higher number", 5n << 32n, 9n << 32n],
      ["a lower number", 9n << 32n, 5n << 32n],
    ])("should time the samples of a writer that has %s", async (_, first, second) => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(2, undefined, key);
      const times = () => Array.from(latest.value().time ?? []);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        writeAt(core, first, 0);
        writeAt(core, second, 1);
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        expect(times()).toEqual([0, 1].map((i) => stampAt(i).valueOf()));
        [2, 3].forEach((i) => writeAt(core, second + BigInt(i), i));
        await expect.poll(() => latest.timeAt(first), POLL).toBeNull();
        expect(times()).toEqual([2, 3].map((i) => stampAt(i).valueOf()));
      } finally {
        latest.close();
        await close();
      }
    });

    // The Core numbers its writers from the start again after a restart.
    it("should time a writer that takes the numbers of a dropped one again", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(2, undefined, key);
      const [first, second] = [5n << 32n, 9n << 32n];
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        writeAt(core, first + 10n, 0);
        writeAt(core, second, 1);
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        writeAt(core, first, 2);
        await expect.poll(() => latest.timeAt(first), POLL).toEqual(stampAt(2));
        const { series, time } = latest.value();
        expect(series.series.map((s) => s.alignment)).toEqual([second, first]);
        expect(Array.from(time ?? [])).toEqual([1, 2].map((i) => stampAt(i).valueOf()));
      } finally {
        latest.close();
        await close();
      }
    });

    const [first, second] = [9n << 32n, 10n << 32n];
    const writes = (domain: bigint, count: number): bigint[] =>
      Array.from({ length: count }, (_, i) => domain + BigInt(i));
    it.each([
      ["that starts again", 100, writes(first, 5), writes(first, 1)],
      ["that passes its old samples", 100, writes(first, 5), writes(first, 8)],
      [
        "beside another one",
        100,
        [...writes(first, 3), ...writes(second, 3)],
        [...writes(first, 2), ...writes(second, 2)],
      ],
      [
        "beside another one that passes its old samples",
        100,
        [...writes(first, 3), ...writes(second, 3)],
        [...writes(first, 2), ...writes(second, 4)],
      ],
      ["that drops part of the old samples", 4, writes(first, 4), writes(first, 3)],
    ])(
      "should keep the time of each sample over a Core restart: a writer %s",
      async (_, count, before, after) => {
        const core = createCore(true);
        const { open, close } = createLatest(core);
        const key = core.virtual!.key;
        const latest = open(count, undefined, key);
        const times = () => Array.from(latest.value().time ?? []);
        const all = [...before, ...after].map((_, i) => stampAt(i).valueOf());
        try {
          await expect.poll(() => core.streams(key), POLL).toBe(true);
          before.forEach((a, i) => writeAt(core, a, i));
          await expect
            .poll(times, POLL)
            .toEqual(all.slice(0, before.length).slice(-count));
          core.restart();
          await expect.poll(() => core.streams(key), POLL).toBe(true);
          // A reconnect keeps the newest series of a channel that the Core does not
          // store.
          await expect.poll(times, POLL).toEqual([all[before.length - 1]]);
          const kept = before.at(-1)!;
          expect(latest.timeAt(kept)).toEqual(stampAt(before.length - 1));
          after.forEach((a, i) => writeAt(core, a, before.length + i));
          await expect
            .poll(times, POLL)
            .toEqual(all.slice(-after.length - 1).slice(-count));
          // A new sample can have the number of the one it kept, which comes first, so
          // that the search starts at the kept one.
          const newest = [...before, ...after].lastIndexOf(kept);
          expect(latest.timeAt(kept)).toEqual(stampAt(newest));
          expect(after.map((a) => latest.timeAt(a))).toEqual(
            after.map((_, i) => stampAt(before.length + i)),
          );
        } finally {
          latest.close();
          await close();
        }
      },
    );

    it("should keep the time of a snapshot the same object", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(2, undefined, key);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        writeAt(core, 10n, 0);
        writeAt(core, 11n, 1);
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        const snapshot = latest.value();
        const { time } = snapshot;
        expect(time).toBeDefined();
        expect(snapshot.time).toBe(time);
        expect(latest.value().time).toBe(time);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should forget the stamps of the writes it no longer holds", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(1, undefined, key);
      const alignments = () => latest.value().series.series.map((s) => s.alignment);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        writeAt(core, 10n, 0);
        await expect.poll(alignments, POLL).toEqual([10n]);
        writeAt(core, 20n, 1);
        writeAt(core, 30n, 2);
        await expect.poll(alignments, POLL).toEqual([30n]);
        expect(latest.timeAt(10n)).toBeNull();
        expect(latest.timeAt(30n)).toEqual(stampAt(2));
      } finally {
        latest.close();
        await close();
      }
    });
  });

  describe("timeAt", () => {
    // Returns the alignment of every sample the latest holds.
    const alignmentsOf = (latest: cacheLatest.Latest): bigint[] =>
      latest
        .value()
        .series.series.flatMap((s) =>
          Array.from({ length: s.length }, (_, i) => s.alignment + BigInt(i)),
        );

    // Returns the time of each held sample, or null for a sample timeAt misses.
    const timedOf = (latest: cacheLatest.Latest): (bigint | null)[] =>
      alignmentsOf(latest).map((a) => latest.timeAt(a)?.valueOf() ?? null);

    // Returns true when every held sample is timed, one period apart, and the newest
    // ends the snapshot.
    const timedInOrder = (latest: cacheLatest.Latest): boolean => {
      const period = Rate.hz(100).period.valueOf();
      const times = timedOf(latest);
      const end = latest.value().end?.valueOf();
      return (
        times.length > 0 &&
        times.every((t, i) => t != null && (i === 0 || t - times[i - 1]! === period)) &&
        times.at(-1)! + 1n === end
      );
    };

    // A write the Core stamps 1ns per sample, at alignments Cesium gives in a row.
    const write = (alignment: bigint, length: number, stamp: TimeStamp): Series =>
      new Series({
        data: new Float32Array(length),
        dataType: DataType.FLOAT32,
        alignment,
        timeRange: stamp.spanRange(TimeSpan.nanoseconds(length)),
      });

    it("should time a stored channel's read and streamed samples from its index", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(100);
      try {
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.series.length, POLL).toBe(2);
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time a channel's samples while another writer writes its index", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const { key: index } = core.index;
      const { key } = core.data[0];
      const latest = open(10, undefined, key);
      const start = core.now().add(TimeSpan.hours(1));
      const own = 7n << 32n;
      const other = 8n << 32n;
      // Returns n index samples from start, one millisecond apart.
      const times = (alignment: bigint, from: TimeStamp, n: number): Series =>
        new Series({
          data: BigInt64Array.from({ length: n }, (_, i) =>
            from.add(TimeSpan.milliseconds(i)).valueOf(),
          ),
          dataType: DataType.TIMESTAMP,
          alignment,
          timeRange: from.range(from.add(TimeSpan.milliseconds(n))),
          clock: index,
        });
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        const written = times(own, start, 2);
        const data = new Series({
          data: new Float32Array(2),
          dataType: DataType.FLOAT32,
          alignment: own,
          timeRange: written.timeRange,
          clock: index,
        });
        core.stream(new framer.Frame([index, key], [written, data]));
        core.stream(
          new framer.Frame(index, times(other, start.add(TimeSpan.seconds(1)), 1_000)),
        );
        await expect.poll(() => latest.timeAt(own), POLL).toEqual(start);
        expect(latest.timeAt(own + 1n)).toEqual(start.add(TimeSpan.milliseconds(1)));
      } finally {
        latest.close();
        await close();
      }
    });
    it("should forget the stamps of the samples it drops", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(10);
      try {
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
        const [{ alignment }] = latest.value().series.series;
        core.advance(TimeSpan.seconds(1));
        await expect
          .poll(() => latest.value().series.series[0].alignment, POLL)
          .not.toBe(alignment);
        expect(latest.timeAt(alignment)).toBeNull();
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time an index channel's samples from their own values", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(100, undefined, core.index.key);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        expect(timedOf(latest)).toEqual(timesOf(latest));
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time the samples of each write to a channel with no index 1ns apart", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(100, undefined, key);
      const stamps = [0, 1, 2].map((i) => START.add(TimeSpan.seconds(i)));
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(10n, 2, stamps[0])));
        core.stream(new framer.Frame(key, write(12n, 1, stamps[1])));
        core.stream(new framer.Frame(key, write(13n, 2, stamps[2])));
        await expect.poll(() => latest.value().series.length, POLL).toBe(5);
        // The second and third writes share one buffer, and keep their own stamps.
        expect(latest.value().series.series).toHaveLength(2);
        const [t0, t1, t2] = stamps.map((t) => t.valueOf());
        expect(timedOf(latest)).toEqual([t0, t0 + 1n, t1, t2, t2 + 1n]);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time the read's samples with no second read", async () => {
      const core = createCore();
      const { open, close, reads } = createLatest(core);
      const latest = open(100);
      latest.timeAt(0n);
      try {
        await expect.poll(() => latest.value().series.length, POLL).toBe(100);
        expect(timedOf(latest)).not.toContain(null);
        expect(reads()).toBe(1);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time the samples an update adds", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(10);
      // Returns true once the latest holds at least count samples, each one timed.
      const timed = (count: number): boolean => {
        const times = timedOf(latest);
        return times.length >= count && times.every((t) => t != null);
      };
      try {
        await expect.poll(() => timed(10), POLL).toBe(true);
        latest.update(undefined, 200);
        await expect.poll(() => timed(200), POLL).toBe(true);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should time every write of a count past the buffer size", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const count = 70_000;
      const latest = open(count, undefined, key);
      const stampOf = (i: number): TimeStamp => START.add(TimeSpan.milliseconds(i));
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        const writes = Array.from({ length: count }, (_, i) =>
          write(BigInt(i), 1, stampOf(i)),
        );
        core.stream(new framer.Frame(new Array(count).fill(key), writes));
        await expect.poll(() => latest.value().series.length, POLL).toBe(count);
        expect(latest.timeAt(0n)).toEqual(stampOf(0));
        expect(latest.timeAt(BigInt(count - 1))).toEqual(stampOf(count - 1));
      } finally {
        latest.close();
        await close();
      }
    });

    it("should keep each write's stamp when the load lands after it", async () => {
      const core = createCore(true);
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      const { open, close } = createLatest(core, undefined, undefined, async () => {
        await released;
      });
      const key = core.virtual!.key;
      const latest = open(100, undefined, key);
      const stamps = [0, 1, 2].map((i) => START.add(TimeSpan.seconds(i)));
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        stamps.forEach((t, i) =>
          core.stream(new framer.Frame(key, write(10n + 2n * BigInt(i), 2, t))),
        );
        await expect.poll(() => latest.value().series.length, POLL).toBe(6);
        // The last two writes share one buffer, which the load closes as it lands.
        expect(latest.value().series.series).toHaveLength(2);
        release();
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const [t0, t1, t2] = stamps.map((t) => t.valueOf());
        expect(timedOf(latest)).toEqual([t0, t0 + 1n, t1, t1 + 1n, t2, t2 + 1n]);
      } finally {
        latest.close();
        await close();
      }
    });

    // Returns a gate that holds the reads while closed, and counts them.
    const createGate = () => {
      let release: () => void = () => {};
      let held: Promise<void> | null = null;
      const gate = {
        calls: 0,
        close: () => {
          held = new Promise((resolve) => (release = resolve));
        },
        open: () => release(),
        onRead: async () => {
          gate.calls++;
          if (held != null) await held;
        },
      };
      return gate;
    };

    it("should time a live buffer as it grows", async () => {
      const core = createCore();
      const { open, close } = createLatest(core);
      const latest = open(1_000);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
        const leading = latest.value().series.series.at(-1)!;
        const { length } = leading;
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => leading.length, POLL).toBeGreaterThan(length);
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
      } finally {
        latest.close();
        await close();
      }
    });
    it("should time samples with no time range from the stamps of their clock", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        dataUntimed: true,
      });
      const gate = createGate();
      const { open, close } = createLatest(core, gate.onRead);
      const latest = open(1_000);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const { calls } = gate;
        core.advance(TimeSpan.milliseconds(100));
        await expect
          .poll(() => latest.value().series.length, POLL)
          .toBeGreaterThan(1_000);
        const untimed = latest.value().series.series.at(-1)!;
        expect(untimed.timeRange.isZero).toBe(true);
        expect(latest.timeAt(untimed.alignment)).not.toBeNull();
        expect(gate.calls).toBe(calls);
      } finally {
        latest.close();
        await close();
      }
    });
    // Returns a Core that streams the data samples in a frame after the frame of their
    // clock's samples, so the data's frame carries no time.
    const createApartCore = (dataUntimed = false): SyntheticCore =>
      new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        dataFramedApart: true,
        dataUntimed,
      });

    it("should read the times of samples whose stamps streamed before them", async () => {
      const core = createApartCore();
      const { open, close, reads } = createLatest(core);
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        expect(core.streams(core.index.key)).toBe(false);
        const before = reads();
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.length, POLL).toBe(110);
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
        expect(reads()).toBe(before + 1);
      } finally {
        latest.close();
        await close();
      }
    });

    describe("stamps that stream after their samples", () => {
      const LATE = 7n << 32n;
      const FIRST = START.add(TimeSpan.hours(1));

      // Returns a Core whose clock has no channel, so no request can name it.
      const createClockCore = (): SyntheticCore =>
        new SyntheticCore({
          rate: Rate.hz(100),
          start: START,
          now: START.add(TimeSpan.minutes(10)),
          clockOnly: true,
        });

      // Returns the four samples from the given one on of a writer ahead of its stamps,
      // with no time range.
      const samples = (core: SyntheticCore, from: number = 0): Series =>
        new Series({
          data: new Float32Array(4),
          dataType: DataType.FLOAT32,
          alignment: LATE + BigInt(from),
          timeRange: TimeRange.ZERO,
          clock: core.index.key,
        });

      // Returns the stamps of the samples [from, to), one millisecond apart.
      const stamps = (core: SyntheticCore, from: number, to: number): Series => {
        const start = FIRST.add(TimeSpan.milliseconds(from));
        return new Series({
          data: BigInt64Array.from({ length: to - from }, (_, i) =>
            start.add(TimeSpan.milliseconds(i)).valueOf(),
          ),
          dataType: DataType.TIMESTAMP,
          alignment: LATE + BigInt(from),
          timeRange: start.spanRange(TimeSpan.milliseconds(to - from)),
          clock: core.index.key,
        });
      };

      const EXPECTED = [0, 1, 2, 3].map((i) =>
        FIRST.add(TimeSpan.milliseconds(i)).valueOf(),
      );

      // Each case lists its frames, and each frame the spans of stamps it holds.
      const CASES: Array<[string, Array<Array<[number, number]>>]> = [
        ["in one frame", [[[0, 4]]]],
        ["in two parts", [[[0, 2]], [[2, 4]]]],
        [
          "twice in one frame",
          [
            [
              [0, 4],
              [0, 4],
            ],
          ],
        ],
        ["twice in two frames", [[[0, 2]], [[0, 2]], [[2, 4]]]],
        ["with an older one last", [[[0, 2]], [[2, 4]], [[0, 2]]]],
      ];

      it.each(CASES)(
        "should time each sample once with stamps %s",
        async (_, frames) => {
          const core = createClockCore();
          let notified = 0;
          const { open, close, reads } = createLatest(core);
          const latest = open(10, () => notified++);
          try {
            await expect
              .poll(() => latest.value().status.variant, POLL)
              .toBe("success");
            await expect.poll(() => core.streams(core.data[0].key), POLL).toBe(true);
            core.stream(new framer.Frame(core.data[0].key, samples(core)));
            await expect.poll(() => latest.value().series.length, POLL).toBe(14);
            expect(timedOf(latest).slice(-4)).toEqual([null, null, null, null]);
            const before = { notified, reads: reads() };
            frames.forEach((spans) =>
              core.stream(
                new framer.Frame(
                  spans.map(() => core.index.key),
                  spans.map(([from, to]) => stamps(core, from, to)),
                ),
              ),
            );
            await expect.poll(() => timedOf(latest).slice(-4), POLL).toEqual(EXPECTED);
            expect(latest.value().series.length).toBe(14);
            expect(notified).toBeGreaterThan(before.notified);
            expect(reads()).toBe(before.reads);
            expect(core.streams(core.index.key)).toBe(false);
          } finally {
            latest.close();
            await close();
          }
        },
      );

      it("should time samples whose stamps come with the next samples", async () => {
        const core = createClockCore();
        const { key } = core.data[0];
        const { open, close, reads } = createLatest(core);
        const latest = open(10);
        try {
          await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
          await expect.poll(() => core.streams(key), POLL).toBe(true);
          const before = reads();
          core.stream(new framer.Frame(key, samples(core)));
          core.stream(
            new framer.Frame(
              [key, core.index.key],
              [samples(core, 4), stamps(core, 0, 4)],
            ),
          );
          await expect
            .poll(() => timedOf(latest).slice(-8), POLL)
            .toEqual([...EXPECTED, null, null, null, null]);
          core.stream(new framer.Frame(core.index.key, stamps(core, 4, 8)));
          await expect
            .poll(() => timedOf(latest).slice(-8), POLL)
            .toEqual(Array.from(stamps(core, 0, 8)));
          expect(reads()).toBe(before);
        } finally {
          latest.close();
          await close();
        }
      });
    });

    it("should wait to read the time again after a read that does not stamp", async () => {
      const core = createCore();
      let timed = false;
      const { open, close, reads } = createLatest(
        core,
        undefined,
        undefined,
        undefined,
        Infinity,
        () => timed,
      );
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const [{ alignment }] = latest.value().series.series;
        const before = reads();
        expect(latest.timeAt(alignment)).toBeNull();
        await expect.poll(reads, POLL).toBe(before + 1);
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(latest.timeAt(alignment)).toBeNull();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(reads()).toBe(before + 1);
        timed = true;
        core.advance(TimeSpan.seconds(4), false);
        expect(latest.timeAt(alignment)).toBeNull();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(reads()).toBe(before + 1);
        core.advance(TimeSpan.seconds(1), false);
        await expect.poll(() => latest.timeAt(alignment), POLL).not.toBeNull();
        expect(reads()).toBe(before + 2);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should read the time of a series at most three times", async () => {
      const core = createCore();
      const { open, close, reads } = createLatest(
        core,
        undefined,
        undefined,
        undefined,
        Infinity,
        () => false,
      );
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const [{ alignment }] = latest.value().series.series;
        const before = reads();
        for (let i = 0; i < 4; i++) {
          expect(latest.timeAt(alignment)).toBeNull();
          await sleep.sleep(TimeSpan.milliseconds(20));
          core.advance(TimeSpan.seconds(5), false);
        }
        expect(reads()).toBe(before + 3);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should stop reading the time once the Core refuses it", async () => {
      const core = createCore();
      let refused = false;
      const { open, close, reads } = createLatest(
        core,
        undefined,
        (_, read) => {
          if (refused) throw new UnsupportedError("time read refused");
          return read;
        },
        undefined,
        Infinity,
        () => false,
      );
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const [{ alignment }] = latest.value().series.series;
        const before = reads();
        refused = true;
        expect(latest.timeAt(alignment)).toBeNull();
        await expect.poll(reads, POLL).toBe(before + 1);
        await sleep.sleep(TimeSpan.milliseconds(20));
        core.advance(TimeSpan.seconds(5), false);
        expect(latest.timeAt(alignment)).toBeNull();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(reads()).toBe(before + 1);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should read the time again after a read fails", async () => {
      const core = createCore();
      let failing = false;
      let timed = false;
      const { open, close, reads } = createLatest(
        core,
        undefined,
        (_, read) => {
          if (failing) throw new Error("connection lost");
          return read;
        },
        undefined,
        Infinity,
        () => timed,
      );
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const [{ alignment }] = latest.value().series.series;
        const before = reads();
        [failing, timed] = [true, true];
        expect(latest.timeAt(alignment)).toBeNull();
        await expect.poll(reads, POLL).toBe(before + 1);
        await sleep.sleep(TimeSpan.milliseconds(20));
        failing = false;
        core.advance(TimeSpan.seconds(5), false);
        await expect.poll(() => latest.timeAt(alignment), POLL).not.toBeNull();
        expect(reads()).toBe(before + 2);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should read the time once while a read of it runs", async () => {
      const core = createCore();
      let timed = false;
      const gate = createGate();
      const { open, close } = createLatest(
        core,
        gate.onRead,
        undefined,
        undefined,
        Infinity,
        () => timed,
      );
      const latest = open(100);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const { calls } = gate;
        const [{ alignment }] = latest.value().series.series;
        gate.close();
        timed = true;
        expect(latest.timeAt(alignment)).toBeNull();
        expect(latest.timeAt(alignment + 1n)).toBeNull();
        expect(latest.timeAt(alignment)).toBeNull();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(gate.calls).toBe(calls + 1);
        gate.open();
        await expect.poll(() => latest.timeAt(alignment), POLL).not.toBeNull();
        expect(gate.calls).toBe(calls + 1);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should ignore a time read that lands after close", async () => {
      const core = createCore();
      let timed = false;
      const gate = createGate();
      const { open, close } = createLatest(
        core,
        gate.onRead,
        undefined,
        undefined,
        Infinity,
        () => timed,
      );
      let notified = 0;
      const latest = open(100, () => notified++);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const { calls } = gate;
        const [{ alignment }] = latest.value().series.series;
        gate.close();
        timed = true;
        latest.timeAt(alignment);
        await expect.poll(() => gate.calls, POLL).toBe(calls + 1);
        latest.close();
        const before = notified;
        gate.open();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(notified).toBe(before);
        expect(latest.timeAt(alignment)).toBeNull();
      } finally {
        await close();
      }
    });

    it("should not read the time for samples with no time range", async () => {
      const core = createApartCore(true);
      const gate = createGate();
      const { open, close } = createLatest(core, gate.onRead);
      const latest = open(1_000);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const { calls } = gate;
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.series.length, POLL).toBe(2);
        const untimed = latest.value().series.series[1];
        expect(untimed.timeRange.isZero).toBe(true);
        expect(latest.timeAt(untimed.alignment)).toBeNull();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(gate.calls).toBe(calls);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should stamp a live buffer that grows while its time read runs", async () => {
      const core = createApartCore();
      const gate = createGate();
      const { open, close } = createLatest(core, gate.onRead);
      const latest = open(1_000);
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        const { calls } = gate;
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => latest.value().series.length, POLL).toBe(1_010);
        const leading = latest.value().series.series.at(-1)!;
        const { alignment, length } = leading;
        gate.close();
        expect(latest.timeAt(alignment)).toBeNull();
        await expect.poll(() => gate.calls, POLL).toBe(calls + 1);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => leading.length, POLL).toBeGreaterThan(length);
        gate.open();
        await expect.poll(() => latest.timeAt(alignment), POLL).not.toBeNull();
        await expect.poll(() => timedInOrder(latest), POLL).toBe(true);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should keep its write stamps while a static window rejects later writes", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const end = core.now().add(TimeSpan.seconds(10));
      const latest = open(2, undefined, key, staticWindow(new TimeRange(START, end)));
      const [t0, t1] = [1, 2].map((i) => START.add(TimeSpan.seconds(i)));
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(10n, 1, t0)));
        core.stream(new framer.Frame(key, write(11n, 1, t1)));
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        for (let i = 0; i < 5; i++)
          core.stream(
            new framer.Frame(
              key,
              write(12n + BigInt(i), 1, end.add(TimeSpan.seconds(i))),
            ),
          );
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(latest.value().series.length).toBe(2);
        expect(timedOf(latest)).toEqual([t0.valueOf(), t1.valueOf()]);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should stamp the writes on both sides of a data type change", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const key = core.virtual!.key;
      const latest = open(100, undefined, key);
      const [t0, t1] = [0, 1].map((i) => START.add(TimeSpan.seconds(i)));
      try {
        await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(10n, 2, t0)));
        await expect.poll(() => latest.value().series.length, POLL).toBe(2);
        const retyped = new Series({
          data: new Float64Array(2),
          dataType: DataType.FLOAT64,
          alignment: 12n,
          timeRange: t1.spanRange(TimeSpan.nanoseconds(2)),
        });
        core.stream(new framer.Frame(key, retyped));
        await expect.poll(() => latest.value().series.length, POLL).toBe(4);
        expect(latest.value().series.series.map((s) => s.dataType.toString())).toEqual([
          DataType.FLOAT32.toString(),
          DataType.FLOAT64.toString(),
        ]);
        expect(timedOf(latest)).toEqual([
          t0.valueOf(),
          t0.valueOf() + 1n,
          t1.valueOf(),
          t1.valueOf() + 1n,
        ]);
      } finally {
        latest.close();
        await close();
      }
    });

    it("should return null for an alignment it does not hold", async () => {
      const core = createCore(true);
      const { open, close } = createLatest(core);
      const stored = open(100);
      const key = core.virtual!.key;
      const unindexed = open(100, undefined, key);
      try {
        await expect
          .poll(() => {
            const times = timedOf(stored);
            return times.length > 0 && times.every((t) => t != null);
          }, POLL)
          .toBe(true);
        expect(stored.timeAt(0n)).toBeNull();
        await expect.poll(() => unindexed.value().status.variant, POLL).toBe("success");
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.stream(new framer.Frame(key, write(10n, 2, START)));
        await expect.poll(() => unindexed.timeAt(10n), POLL).toEqual(START);
        expect(unindexed.timeAt(11n)).toEqual(START.add(TimeSpan.NANOSECOND));
        expect(unindexed.timeAt(9n)).toBeNull();
        expect(unindexed.timeAt(12n)).toBeNull();
      } finally {
        stored.close();
        unindexed.close();
        await close();
      }
    });
  });

  it("should end the load's wait for the stream's ack on close", async () => {
    const core = createCore();
    const { streamer, open, close } = createLatest(core);
    const waitAcked = vi.spyOn(streamer, "waitAcked");
    const latest = open(100);
    try {
      await expect.poll(() => waitAcked.mock.calls.length, POLL).toBe(1);
      const signal = waitAcked.mock.calls[0][1];
      expect(signal?.aborted).toBe(false);
      latest.close();
      expect(signal?.aborted).toBe(true);
    } finally {
      await close();
    }
  });
});
