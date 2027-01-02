// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import {
  DataType,
  dynamicWindow,
  id,
  Rate,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";
import { afterAll, describe, expect, it, vi } from "vitest";

import { channel } from "@/channel";
import type { framer } from "@/framer";
import { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { AccessDeniedError, UnexpectedError, UnsupportedError } from "@/index";
import {
  createTestClient,
  ManualClock,
  newCalculatedChannel,
  newStoredChannel,
  SyntheticCore,
} from "@/testutil";

// More points than any window here holds samples, so every sample draws.
const EXACT = 2 ** 20;

const client = createTestClient();
const feed = client.openFeed();
afterAll(async () => await feed.close());

const POLL = { timeout: 10000, interval: 50 };
const START = TimeStamp.seconds(1_000_000);

const OPTIONS: framer.FeedOptions = {
  batchDebounce: TimeSpan.milliseconds(5),
  removalDelay: TimeSpan.ZERO,
  breaker: {
    baseInterval: TimeSpan.milliseconds(10),
    maxInterval: TimeSpan.milliseconds(50),
  },
};

const createCore = (): SyntheticCore =>
  new SyntheticCore({
    rate: Rate.hz(100),
    start: START,
    now: START.add(TimeSpan.minutes(10)),
    channels: 2,
  });

/**
 * Returns a source of strictly increasing timestamps. `TimeStamp.now()` resolves to the
 * millisecond, so a tight write loop repeats one, and an index channel must never
 * repeat a timestamp.
 */
const createClock = (): (() => TimeStamp) => {
  let last = TimeStamp.now();
  return () => {
    const now = TimeStamp.now();
    last = now.after(last) ? now : last.add(TimeSpan.microseconds(1));
    return last;
  };
};

const raw = (keys: channel.Key[], window: Window): framer.PlotRequest => ({
  keys,
  window,
  limit: { variant: "plot", count: EXACT, aggregation: "min_max" },
});

const latest = (keys: channel.Key[], count = 1): framer.LatestRequest => ({
  keys,
  limit: { variant: "latest", count },
});

const valuesOf = (sub: framer.Subscription, key: channel.Key): number[] =>
  Array.from(sub.value(key).series) as number[];

/**
 * Describes a snapshot for an assertion message. A parked channel or a waiting join
 * shows in the status. A series that a waiting join holds has an alignment at or past
 * 2^62, and a stream buffer has a `dynamic-` key.
 */
const describeSnapshot = (snap: framer.Snapshot, iteration: number): string =>
  JSON.stringify({
    iteration,
    now: TimeStamp.now().toString(),
    status: {
      variant: snap.status.variant,
      message: snap.status.message,
      description: snap.status.description,
    },
    end: snap.end?.toString(),
    streaming: snap.streaming,
    series: snap.series.series.map((s) => ({
      key: s.key,
      length: s.length,
      alignment: s.alignment.toString(),
      timeRange: s.timeRange.toString(),
    })),
  });

/** Returns the samples of the channel once the subscription loads them. */
const loaded = async (
  sub: framer.Subscription,
  key: channel.Key,
): Promise<number[]> => {
  await expect.poll(() => sub.value(key).status.variant, POLL).toBe("success");
  return valuesOf(sub, key);
};

/** @returns true when values hold every number below count, each once. */
const holdsWritten = (values: number[], count: number): boolean =>
  values.length === count && [...values].sort((a, b) => a - b).every((v, i) => v === i);

// The time of the first sample of newInput.
const INPUT_START = TimeStamp.seconds(1000);

const newInput = async (): Promise<channel.Channel> => {
  const data = await newStoredChannel(client, DataType.FLOAT32);
  await client.write(INPUT_START, {
    time: [0, 1, 2].map((i) => INPUT_START.add(TimeSpan.seconds(i))),
    [data.key]: [1, 2, 3],
  });
  return data;
};

/** Waits until the feed streams history changes, so a write into the past shows. */
const historyStreamed = async (): Promise<void> => {
  const data = await newInput();
  const sub = feed.subscribe(
    raw([data.key], staticWindow(new TimeRange(TimeStamp.ZERO, INPUT_START))),
  );
  let next = INPUT_START;
  try {
    await loaded(sub, data.key);
    await expect
      .poll(async () => {
        next = next.sub(TimeSpan.SECOND);
        await client.write(next, { time: [next], [data.key]: [0] });
        return valuesOf(sub, data.key).length;
      }, POLL)
      .toBeGreaterThan(0);
  } finally {
    sub.close();
  }
};

describe("Feed", () => {
  it("should serve the written samples of a static window", async () => {
    const data = await newStoredChannel(client, DataType.FLOAT32);
    const start = TimeStamp.now();
    await client.write(start, {
      time: [start, start.add(TimeSpan.milliseconds(1))],
      [data.key]: [1, 2],
    });
    const tr = new TimeRange(start, start.add(TimeSpan.seconds(1)));
    const sub = feed.subscribe(raw([data.key], staticWindow(tr)));
    try {
      expect(await loaded(sub, data.key)).toEqual([1, 2]);
    } finally {
      sub.close();
    }
  });

  it("should serve frames written after it subscribes", async () => {
    const data = await newStoredChannel(client, DataType.FLOAT32);
    const sub = feed.subscribe(latest([data.key], 100));
    // The writer must stream as well as persist: the plain write convenience is
    // persist-only and the relay never broadcasts it.
    const next = createClock();
    const writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: data.key,
    });
    try {
      // The stream converges to the demand in the background, so writes repeat until
      // one lands on the open stream.
      await expect
        .poll(
          async () => {
            await writer.write({ time: [next()], [data.key]: [42] });
            return valuesOf(sub, data.key).includes(42);
          },
          { timeout: 10000, interval: 250 },
        )
        .toBe(true);
    } finally {
      await writer.close();
      sub.close();
    }
  });

  it("should hold each value of a timeOf writer once at its own time", async () => {
    const source = await newStoredChannel(client);
    const data = await newStoredChannel(client);
    const probe = await newStoredChannel(client);
    // A window that has not passed the commit point takes streamed samples.
    const base = TimeStamp.seconds(Math.ceil(TimeStamp.now().seconds) + 60);
    const stamps = Array.from({ length: 5 }, (_, i) => base.add(TimeSpan.seconds(i)));
    const window = staticWindow(new TimeRange(base, base.add(TimeSpan.seconds(5))));
    const sub = feed.subscribe(raw([data.key], window));
    const ready = feed.subscribe(latest([probe.key]));
    const next = createClock();
    const probing = await client.openWriter({ start: next(), channels: [probe.key] });
    try {
      // The stream converges to both demands in the background, so writes repeat until
      // one reaches the open stream.
      await expect
        .poll(async () => {
          await probing.write({ time: [next()], [probe.key]: [1] });
          return valuesOf(ready, probe.key).length > 0;
        }, POLL)
        .toBe(true);
      await client.write(base, { time: stamps, [source.key]: [0, 0, 0, 0, 0] });
      const dataWriter = await client.openWriter({
        start: base,
        channels: [data.key],
        timeOf: source.key,
      });
      await dataWriter.write({
        time: stamps,
        [data.key]: new Float32Array([0, 1, 2, 3, 4]),
      });
      await dataWriter.commit();
      await dataWriter.close();
      await expect
        .poll(() => {
          const snap = sub.value(data.key);
          if (snap.time == null) return null;
          return {
            values: Array.from(snap.series, Number),
            times: Array.from(snap.time.as("bigint")),
          };
        }, POLL)
        .toEqual({
          values: [0, 1, 2, 3, 4],
          times: stamps.map((s) => s.valueOf()),
        });
    } finally {
      await probing.close();
      ready.close();
      sub.close();
    }
  });

  it("should hold each sample once while a writer runs", async () => {
    const data = await newStoredChannel(client, DataType.FLOAT32);
    const start = TimeStamp.now();
    const writer = await client.openWriter({ start, channels: data.key });
    let written = 0;
    let running = true;
    // A 1 kHz writer: sample n is stamped n milliseconds after start and holds n. Each
    // write holds every sample due by now, so a late timer never leaves the samples
    // behind the window.
    const writing = (async () => {
      while (running) {
        const due = Math.floor(TimeStamp.now().span(start).milliseconds) + 1;
        const numbers = Array.from(
          { length: Math.max(due - written, 0) },
          (_, i) => written + i,
        );
        if (numbers.length > 0)
          await writer.write({
            time: new BigInt64Array(
              numbers.map((n) => start.add(TimeSpan.milliseconds(n)).valueOf()),
            ),
            [data.key]: new Float32Array(numbers),
          });
        written += numbers.length;
        await sleep.sleep(TimeSpan.milliseconds(10));
      }
    })();
    const seamFeed = client.openFeed({ removalDelay: TimeSpan.ZERO });
    const span = TimeSpan.seconds(2);
    try {
      for (let i = 0; i < 20; i++) {
        const sub = seamFeed.subscribe(raw([data.key], dynamicWindow(span)));
        try {
          await expect
            .poll(
              () => {
                const snap = sub.value(data.key);
                return snap.status.variant === "success" && snap.series.length > 0;
              },
              { timeout: 5000, interval: 5 },
            )
            .toBe(true);
          await sleep.sleep(TimeSpan.milliseconds(50 + 10 * i));
          const opened = TimeStamp.now().sub(span);
          const snap = sub.value(data.key);
          const numbers = Array.from(snap.series, Number);
          const steps = new Set(numbers.slice(1).map((n, j) => n - numbers[j]));
          expect([...steps], describeSnapshot(snap, i)).toEqual([1]);
          const from = TimeStamp.max(start, opened);
          expect(numbers[0]).toBeLessThanOrEqual(
            Number(from.span(start).milliseconds) + 1,
          );
        } finally {
          sub.close();
        }
      }
    } finally {
      running = false;
      await writing;
      await writer.close();
      await seamFeed.close();
    }
  });

  it("should read samples written while a channel was unstreamed", async () => {
    const data = await newStoredChannel(client, DataType.FLOAT32);
    await using short = client.openFeed({ removalDelay: TimeSpan.milliseconds(100) });
    const start = TimeStamp.now();
    const next = createClock();
    const w = await client.openWriter({ start, channels: data.key });
    let value = 0;
    try {
      const live = short.subscribe(raw([data.key], dynamicWindow(TimeSpan.minutes(1))));
      await expect
        .poll(
          async () => {
            await w.write({ time: [next()], [data.key]: [value++] });
            return valuesOf(live, data.key).length > 0;
          },
          { timeout: 10000, interval: 100 },
        )
        .toBe(true);
      // Ends the channel's streaming demand. The wait outlasts the removal delay and
      // the reconcile that shrinks the stream.
      live.close();
      await sleep.sleep(TimeSpan.milliseconds(500));
      for (let i = 0; i < 10; i++)
        await w.write({ time: [next()], [data.key]: [value++] });
      await w.commit();
    } finally {
      await w.close();
    }
    // The clock stamps writes in one millisecond microseconds apart, past the wall
    // clock, so only the clock gives an end after the last write.
    const tr = new TimeRange(start, next());
    const sub = short.subscribe(raw([data.key], staticWindow(tr)));
    try {
      expect(holdsWritten(await loaded(sub, data.key), value)).toBe(true);
    } finally {
      sub.close();
    }
  });

  it("should keep far-past streamed samples out of a present window", async () => {
    const data = await newStoredChannel(client, DataType.FLOAT32);
    const live = feed.subscribe(latest([data.key]));
    // Epoch-anchored stamps: the incident's Arc defect streamed samples whose index
    // timestamps sat decades in the past while writes marched forward in real time.
    let epoch = TimeStamp.seconds(10);
    const writer = await client.openWriter({
      start: epoch,
      channels: data.key,
    });
    try {
      await expect
        .poll(
          async () => {
            epoch = epoch.add(TimeSpan.milliseconds(1));
            await writer.write({ time: [epoch], [data.key]: [1] });
            return valuesOf(live, data.key).length > 0;
          },
          { timeout: 10000, interval: 100 },
        )
        .toBe(true);
    } finally {
      await writer.close();
    }
    const now = TimeStamp.now();
    const recent = feed.subscribe(
      raw([data.key], staticWindow(new TimeRange(now.sub(TimeSpan.seconds(30)), now))),
    );
    const past = feed.subscribe(
      raw(
        [data.key],
        staticWindow(new TimeRange(TimeStamp.ZERO, TimeStamp.seconds(60))),
      ),
    );
    try {
      // The live buffer holds only epoch-era samples, so a window of the recent past
      // must come back empty instead of serving them.
      expect(await loaded(recent, data.key)).toEqual([]);
      expect((await loaded(past, data.key)).length).toBeGreaterThan(0);
    } finally {
      live.close();
      recent.close();
      past.close();
    }
  });

  it("should read a streamed sample back at its alignment after a delete and a write into the past", async () => {
    const data = await newStoredChannel(client, DataType.FLOAT32);
    // Returns the Core alignment of each value the series hold.
    const alignmentsOf = (sub: framer.Subscription): Map<number, bigint> =>
      new Map(
        sub
          .value(data.key)
          .series.series.flatMap((s) =>
            Array.from(s, (v, i) => [
              Number(v),
              s.alignment + BigInt(i) * s.alignmentMultiple,
            ]),
          ),
      );
    const start = TimeStamp.now();
    const past = start.sub(TimeSpan.seconds(30));
    // Samples before the stream, so the delete has a span to remove.
    await client.write(past, {
      time: [past, past.add(TimeSpan.milliseconds(1))],
      [data.key]: [-1, -2],
    });
    const live = feed.subscribe(latest([data.key], 100));
    const next = createClock();
    const writer = await client.openWriter({ start, channels: data.key });
    let value = 0;
    try {
      await expect
        .poll(
          async () => {
            await writer.write({ time: [next()], [data.key]: [value++] });
            return valuesOf(live, data.key).length > 0;
          },
          { timeout: 10000, interval: 250 },
        )
        .toBe(true);
      for (let i = 0; i < 5; i++)
        await writer.write({ time: [next()], [data.key]: [value++] });
      await writer.commit();
      await expect.poll(() => valuesOf(live, data.key).at(-1), POLL).toBe(value - 1);
    } finally {
      await writer.close();
    }
    const streamed = alignmentsOf(live);
    live.close();
    await client.delete(
      data.key,
      new TimeRange(past, past.add(TimeSpan.milliseconds(2))),
    );
    const earlier = past.sub(TimeSpan.seconds(10));
    await client.write(earlier, {
      time: [earlier, earlier.add(TimeSpan.milliseconds(1))],
      [data.key]: [-3, -4],
    });
    await using fresh = client.openFeed({ removalDelay: TimeSpan.ZERO });
    const sub = fresh.subscribe(
      raw([data.key], staticWindow(new TimeRange(start, next()))),
    );
    try {
      expect(holdsWritten(await loaded(sub, data.key), value)).toBe(true);
      const read = alignmentsOf(sub);
      // The samples before start hold negative values, and the delete removed them.
      const written = [...streamed].filter(([v]) => v >= 0);
      expect(written).toHaveLength(value);
      written.forEach(([v, a]) => expect(read.get(v)).toBe(a));
    } finally {
      sub.close();
    }
  });

  it("should give a calculated channel and its primary one block alignment", async () => {
    const data = await newStoredChannel(client);
    const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
    const start = TimeStamp.now().sub(TimeSpan.seconds(10));
    const stamps = [0, 1, 2].map((i) => start.add(TimeSpan.milliseconds(i)));
    await client.write(start, { time: stamps, [data.key]: [1, 2, 3] });
    const tr = new TimeRange(start, start.add(TimeSpan.seconds(1)));
    const sub = feed.subscribe(raw([calc.key, data.key], staticWindow(tr)));
    try {
      expect(await loaded(sub, calc.key)).toEqual([2, 4, 6]);
      expect(await loaded(sub, data.key)).toEqual([1, 2, 3]);
      const bounds = (key: channel.Key) =>
        sub.value(key).series.series.map((s) => s.alignmentBounds);
      expect(bounds(calc.key)).toEqual(bounds(data.key));
    } finally {
      sub.close();
    }
  });

  it("should give a two-clock calculation's streamed values to history once the stream leaves their block", async () => {
    const a = await newStoredChannel(client, DataType.FLOAT32);
    const b = await newStoredChannel(client, DataType.FLOAT32);
    // Each sample of the primary gives an output, also the first two, at which no input
    // is known to be the faster one yet.
    const { output } = await client.calculations.create({
      name: id.create(),
      expression: `return ${a.name} + ${b.name}`,
      primary: a.key,
    });
    const calc = await client.channels.retrieve(output);
    // The feed takes the outputs before its commit point as final. Its clock stands 1 s
    // past a raw block boundary until every sample is written, so the commit point is
    // before each output. The boundary is one block back, so no stamp is in the future.
    // A window no wider than two raw blocks draws only raw samples.
    const boundary = grid.tileRange({
      level: block.RAW_LEVEL,
      tile: block.rawTile(TimeStamp.now()) - 1,
    }).start;
    const clock = new ManualClock(boundary.add(TimeSpan.SECOND));
    await using fresh = client.openFeed({ now: clock.now });
    const at = (ms: number[]): TimeStamp[] =>
      ms.map((m) => boundary.add(TimeSpan.milliseconds(m)));
    // client.write only persists, so the writes open a writer that also streams.
    const write = async (
      data: channel.Channel,
      ms: number[],
      values: number[],
    ): Promise<void> => {
      const stamps = at(ms);
      const writer = await client.openWriter({
        start: stamps[0],
        channels: data.key,
      });
      try {
        await writer.write({ time: stamps, [data.key]: values });
      } finally {
        await writer.close();
      }
    };
    const primary = [
      -2000, -1900, -1800, -1700, -1600, -1500, -1400, -1300, -1200, -1100,
    ];
    const sub = fresh.subscribe(raw([calc.key], dynamicWindow(TimeSpan.seconds(120))));
    try {
      // The first reads land before the writes, so the outputs come from the stream and
      // from the catch-up read that its first output starts.
      expect(await loaded(sub, calc.key)).toEqual([]);
      await write(
        b,
        [-5000, -4500, -4000, -3500, -3000, -2500, -2000],
        [100, 100, 100, 100, 100, 100, 100],
      );
      await write(a, primary, [1, 2, 3, 4, 5, 6, 7, 8, 9, 10]);
      await expect
        .poll(() => valuesOf(sub, calc.key), POLL)
        .toEqual([101, 102, 103, 104, 105, 106, 107, 108, 109, 110]);
      // The pause lets the catch-up read go first. A read after the write would bring
      // history's values itself, and hide a block that does not yield.
      await sleep.sleep(TimeSpan.milliseconds(300));
      // b's sample at -1500 ms arrives after a passed its stamp, so the live values of
      // the stamps from it on hold b's sample at -2000 ms.
      await write(b, [-1500, -1000, -500, 0, 500], [200, 200, 200, 200, 200]);
      const history = Array.from(
        await client.read(new TimeRange(at([-2000])[0], boundary), calc.key),
      );
      expect(history).toEqual([101, 102, 103, 104, 105, 206, 207, 208, 209, 210]);
      expect(valuesOf(sub, calc.key).slice(0, 5)).toEqual(history.slice(0, 5));
      await write(a, [100, 200], [11, 12]);
      // Longer than a feed waits for a late output of a calculation.
      clock.advance(TimeSpan.seconds(10));
      await expect
        .poll(() => valuesOf(sub, calc.key).slice(0, 10), POLL)
        .toEqual(history);
    } finally {
      sub.close();
    }
  });

  describe("change of a calculation or its input", () => {
    const remote = createTestClient();
    const start = INPUT_START;
    const window = staticWindow(start.spanRange(TimeSpan.seconds(10)));

    const setExpression = async (
      output: channel.Key,
      expression: string,
    ): Promise<void> => {
      const [{ key }] = await remote.calculations.retrieve({ output });
      await remote.calculations.setExpression(key, expression);
    };

    it.each<[string, framer.SubscribeRequest["limit"]]>([
      ["plot", { variant: "plot", count: EXACT, aggregation: "min_max" }],
      ["points", { variant: "points", count: 1000, aggregation: "min_max" }],
      ["latest", { variant: "latest", count: 3 }],
    ])("should give an open %s subscription the new values", async (_, limit) => {
      await historyStreamed();
      const data = await newInput();
      const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
      const sub = feed.subscribe({
        keys: [calc.key],
        window,
        limit,
      } as framer.SubscribeRequest);
      try {
        // A point of min_max gives its one sample twice.
        const distinct = (): number[] => [...new Set(valuesOf(sub, calc.key))];
        await expect.poll(distinct, POLL).toEqual([2, 4, 6]);
        await setExpression(calc.key, `return ${data.name} + 1000`);
        await expect.poll(distinct, POLL).toEqual([1001, 1002, 1003]);
      } finally {
        sub.close();
      }
    });

    it("should give a calculation that reads the changed one its new values, and keep the others", async () => {
      await historyStreamed();
      const data = await newInput();
      const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
      const reader = await newCalculatedChannel(client, `return ${calc.name} + 1`);
      const other = await newCalculatedChannel(client, `return ${data.name} * 5`);
      const sub = feed.subscribe(raw([reader.key, other.key], window));
      try {
        await expect.poll(() => valuesOf(sub, reader.key), POLL).toEqual([3, 5, 7]);
        await expect.poll(() => valuesOf(sub, other.key), POLL).toEqual([5, 10, 15]);
        const { series } = sub.value(other.key).series;
        await setExpression(calc.key, `return ${data.name} * 10`);
        await expect.poll(() => valuesOf(sub, reader.key), POLL).toEqual([11, 21, 31]);
        expect(sub.value(other.key).series.series[0]).toBe(series[0]);
      } finally {
        sub.close();
      }
    });

    it("should report a failed read once a calculation is deleted", async () => {
      await historyStreamed();
      const data = await newInput();
      const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
      const sub = feed.subscribe(raw([calc.key], window));
      try {
        await expect.poll(() => valuesOf(sub, calc.key), POLL).toEqual([2, 4, 6]);
        const [{ key }] = await remote.calculations.retrieve({ output: calc.key });
        await remote.calculations.delete(key);
        await expect.poll(() => sub.value(calc.key).status.variant, POLL).toBe("error");
      } finally {
        sub.close();
      }
    });

    it("should give the readers of a changed input their new values", async () => {
      await historyStreamed();
      const data = await newInput();
      const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
      const reader = await newCalculatedChannel(client, `return ${calc.name} + 1`);
      const early = start.sub(TimeSpan.seconds(5));
      const sub = feed.subscribe(
        raw(
          [calc.key, reader.key],
          staticWindow(early.spanRange(TimeSpan.seconds(15))),
        ),
      );
      try {
        await expect.poll(() => valuesOf(sub, calc.key), POLL).toEqual([2, 4, 6]);
        await expect.poll(() => valuesOf(sub, reader.key), POLL).toEqual([3, 5, 7]);
        await remote.write(early, { time: [early], [data.key]: [10] });
        await expect.poll(() => valuesOf(sub, calc.key), POLL).toEqual([20, 2, 4, 6]);
        await expect.poll(() => valuesOf(sub, reader.key), POLL).toEqual([21, 3, 5, 7]);
        await remote.delete(
          data.key,
          start.add(TimeSpan.SECOND).spanRange(TimeSpan.SECOND),
        );
        await expect.poll(() => valuesOf(sub, calc.key), POLL).toEqual([20, 2, 6]);
        await expect.poll(() => valuesOf(sub, reader.key), POLL).toEqual([21, 3, 7]);
      } finally {
        sub.close();
      }
    });

    it("should give open points the outputs that hold a changed input", async () => {
      await historyStreamed();
      const seconds = (...s: number[]): TimeStamp[] =>
        s.map((v) => start.add(TimeSpan.seconds(v)));
      const primary = await newInput();
      const slow = await newStoredChannel(client, DataType.FLOAT32);
      const write = async (at: TimeStamp[], values: number[]): Promise<void> =>
        await remote.write(at[0], { time: at, [slow.key]: values });
      await write(seconds(-3), [100]);
      await write(seconds(9), [900]);
      const { output } = await client.calculations.create({
        name: id.create(),
        expression: `return ${primary.name} + ${slow.name}`,
        primary: primary.key,
      });
      const sub = feed.subscribe({
        keys: [output],
        window,
        limit: { variant: "points", count: 1000, aggregation: "min_max" },
      });
      // A point of min_max gives its one sample twice.
      const distinct = (): number[] => [...new Set(valuesOf(sub, output))];
      try {
        await expect.poll(distinct, POLL).toEqual([101, 102, 103]);
        await write(seconds(-2, -1), [200, 300]);
        await expect.poll(distinct, POLL).toEqual([301, 302, 303]);
      } finally {
        sub.close();
      }
    });

    it("should give a window that crosses into the next tile its new values", async () => {
      await historyStreamed();
      const edge = grid.tileRange({
        level: block.RAW_LEVEL,
        tile: block.rawTile(start),
      }).end;
      const after = edge.add(TimeSpan.SECOND);
      const before = edge.sub(TimeSpan.SECOND);
      const data = await newStoredChannel(client, DataType.FLOAT32);
      await client.write(after, { time: [after], [data.key]: [1] });
      const { output } = await client.calculations.create({
        name: id.create(),
        expression: `return ${data.name}`,
        operations: [{ type: "max", duration: TimeSpan.HOUR }],
      });
      const sub = feed.subscribe(
        raw(
          [output],
          staticWindow(
            new TimeRange(
              edge.sub(TimeSpan.seconds(10)),
              edge.add(TimeSpan.seconds(10)),
            ),
          ),
        ),
      );
      try {
        await expect.poll(() => valuesOf(sub, output), POLL).toEqual([1]);
        await remote.write(before, { time: [before], [data.key]: [9] });
        await expect.poll(() => valuesOf(sub, output), POLL).toEqual([9, 9]);
      } finally {
        sub.close();
      }
    });

    it("should stream the new values after the old history", async () => {
      await historyStreamed();
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const calc = await newCalculatedChannel(client, `return ${data.name} * 2`);
      const sub = feed.subscribe(raw([calc.key], dynamicWindow(TimeSpan.minutes(1))));
      const next = createClock();
      const writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: data.key,
      });
      const write = async (): Promise<number[]> => {
        await writer.write({ time: [next()], [data.key]: [1] });
        return valuesOf(sub, calc.key);
      };
      try {
        await expect.poll(write, POLL).toContain(2);
        await setExpression(calc.key, `return ${data.name} + 1000`);
        await expect
          .poll(async () => {
            const values = await write();
            return values.length > 0 && values.every((v) => v === 1001);
          }, POLL)
          .toBe(true);
      } finally {
        await writer.close();
        sub.close();
      }
    });
  });

  describe("late commit", () => {
    const COUNT = 5;
    const WINDOWS: [string, (start: TimeStamp) => Window][] = [
      ["live", () => dynamicWindow(TimeSpan.minutes(1))],
      [
        "fixed",
        (start) => staticWindow(new TimeRange(start, start.add(TimeSpan.seconds(8)))),
      ],
    ];

    // Opens a writer without auto commit, and returns it with a write of COUNT samples
    // that end 5 s ago.
    const openManual = async () => {
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now().sub(TimeSpan.seconds(10));
      const writer = await client.openWriter({
        start,
        channels: [data.key],
        enableAutoCommit: false,
      });
      const write = async (): Promise<void> => {
        await writer.write({
          time: Array.from({ length: COUNT }, (_, i) =>
            start.add(TimeSpan.seconds(i + 1)),
          ),
          [data.key]: Array.from({ length: COUNT }, (_, i) => i),
        });
        // The acknowledged command orders the write before the next step.
        await writer.setAuthority(255);
      };
      return { key: data.key, start, writer, write };
    };

    it.each(WINDOWS)(
      "should draw the samples in a %s plot that opened before the write",
      async (_, windowAt) => {
        await historyStreamed();
        const { key, start, writer, write } = await openManual();
        await using _writer = writer;
        const sub = feed.subscribe(raw([key], windowAt(start)));
        try {
          expect(await loaded(sub, key)).toEqual([]);
          await write();
          await writer.commit();
          await expect
            .poll(() => holdsWritten(valuesOf(sub, key), COUNT), POLL)
            .toBe(true);
        } finally {
          sub.close();
        }
      },
    );

    it.each(WINDOWS)(
      "should draw the samples in a %s plot that opened between the write and the commit",
      async (_, windowAt) => {
        await historyStreamed();
        const { key, start, writer, write } = await openManual();
        await using _writer = writer;
        await write();
        const sub = feed.subscribe(raw([key], windowAt(start)));
        try {
          expect(await loaded(sub, key)).toEqual([]);
          await writer.commit();
          await expect
            .poll(() => holdsWritten(valuesOf(sub, key), COUNT), POLL)
            .toBe(true);
        } finally {
          sub.close();
        }
      },
    );
  });

  describe("new label of a unit", () => {
    // One bar in the first label of the channel, psi, and in its new one, kPa.
    const PSI = 14.503774;
    const KPA = 100;

    const createPressure = async (): Promise<channel.Channel> =>
      await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        unit: "psi",
      });

    const relabel = async (key: channel.Key): Promise<void> =>
      await client.channels.dispatch(
        key,
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "kPa" }),
      );

    /** The value and unit of the last sample. */
    const last = (sub: framer.Subscription, key: channel.Key): [number?, string?] => {
      const series = sub.value(key).series.series.at(-1);
      if (series == null) return [];
      return [Number(Number(series.at(-1)).toFixed(6)), series.unit];
    };

    it("should read the history in the new unit", async () => {
      const { key } = await createPressure();
      const start = TimeStamp.seconds(1000);
      await client.write(start, { time: [start], [key]: [1] }, { unit: "bar" });
      const window = staticWindow(start.spanRange(TimeSpan.seconds(10)));
      const sub = feed.subscribe(raw([key], window));
      try {
        await expect.poll(() => last(sub, key), POLL).toEqual([PSI, "psi"]);
        await relabel(key);
        await expect.poll(() => last(sub, key), POLL).toEqual([KPA, "kPa"]);
      } finally {
        sub.close();
      }
    });

    it("should stream in the new unit", async () => {
      const { key } = await createPressure();
      const sub = feed.subscribe(raw([key], dynamicWindow(TimeSpan.minutes(1))));
      const next = createClock();
      const writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: key,
        unit: "bar",
      });
      let written = 0;
      const write = async (): Promise<[number?, string?]> => {
        await writer.write({ time: [next()], [key]: [1] });
        written++;
        return last(sub, key);
      };
      try {
        await expect.poll(write, POLL).toEqual([PSI, "psi"]);
        await relabel(key);
        await expect.poll(write, POLL).toEqual([KPA, "kPa"]);
        // No sample is lost, and none keeps the old unit.
        await expect
          .poll(() => valuesOf(sub, key), POLL)
          .toEqual(Array.from({ length: written }, () => KPA));
      } finally {
        await writer.close();
        sub.close();
      }
    });
  });

  describe("firstTime", () => {
    it("should return the oldest first time of the channels", async () => {
      const [a, b] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
      ]);
      const older = TimeStamp.seconds(100);
      const newer = TimeStamp.seconds(200);
      await client.write(older, a.key, [1, 2], {
        time: [older, older.add(TimeSpan.SECOND)],
      });
      await client.write(newer, b.key, [1], { time: [newer] });
      const first = await feed.firstTime([a.key, b.key]);
      expect(first?.valueOf()).toBe(older.valueOf());
    });

    it("should return the first time of a channel, not of the source of its time", async () => {
      const source = await newStoredChannel(client);
      const data = await newStoredChannel(client);
      const start = TimeStamp.seconds(400);
      const stamps = [0, 1, 2, 3].map((i) => start.add(TimeSpan.seconds(i)));
      await client.write(start, { time: stamps, [source.key]: [1, 2, 3, 4] });
      await using writer = await client.openWriter({
        start: stamps[2],
        channels: data.key,
        timeOf: source.key,
      });
      await writer.write({ time: stamps.slice(2), [data.key]: [1, 2] });
      await writer.commit();
      expect((await feed.firstTime([data.key]))?.valueOf()).toBe(stamps[2].valueOf());
    });

    it("should skip a channel with no samples", async () => {
      const [a, b] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
      ]);
      const start = TimeStamp.seconds(300);
      await client.write(start, a.key, [1], { time: [start] });
      expect((await feed.firstTime([a.key, b.key]))?.valueOf()).toBe(start.valueOf());
    });

    it("should return null when no channel has samples", async () => {
      const data = await newStoredChannel(client);
      expect(await feed.firstTime([data.key])).toBeNull();
    });
  });

  it("should throw when a closed feed subscribes", async () => {
    const closed = client.openFeed();
    await closed.close();
    expect(() => closed.subscribe(latest([1]))).toThrow(
      new UnexpectedError("telemetry feed is closed"),
    );
  });

  it("should close its streamer once when it closes", async () => {
    const core = createCore();
    const open = vi.spyOn(core, "openStreamer");
    const direct = core.openFeed(OPTIONS);
    const key = core.index.key;
    await loaded(direct.subscribe(latest([key])), key);
    await expect.poll(() => open.mock.results, POLL).toHaveLength(1);
    const close = vi.spyOn(open.mock.results[0].value as framer.Streamer, "close");
    await direct.close();
    expect(close).toHaveBeenCalledOnce();
  });

  describe("dispose", () => {
    it("should close the feed at the end of an await using block", async () => {
      const core = createCore();
      const disposed = core.openFeed(OPTIONS);
      {
        await using _ = disposed;
      }
      expect(() => disposed.subscribe(latest([core.index.key]))).toThrow(
        new UnexpectedError("telemetry feed is closed"),
      );
    });

    it("should dispose a feed that was closed explicitly", async () => {
      const core = createCore();
      const disposed = core.openFeed(OPTIONS);
      const close = vi.spyOn(disposed, "close");
      {
        await using f = disposed;
        await f.close();
      }
      expect(close).toHaveBeenCalledTimes(2);
    });
  });

  it("should forward fetchTimeout to the reader", async () => {
    const core = createCore();
    await using direct = core.openFeed({
      ...OPTIONS,
      fetchTimeout: TimeSpan.milliseconds(20),
      readRemote: async () => await new Promise<framer.Frame>(() => {}),
    });
    const key = core.index.key;
    const tr = new TimeRange(START, START.add(TimeSpan.seconds(1)));
    const sub = direct.subscribe(raw([key], staticWindow(tr)));
    await expect.poll(() => sub.value(key).status.variant, POLL).toBe("error");
    expect(sub.value(key).status).toMatchObject({
      message: "Failed to read channel data",
      description: expect.stringContaining("timed out after 20ms"),
    });
  });

  it("should close while a stream open is still retrying", async () => {
    let opens = 0;
    const core = createCore();
    const direct = core.openFeed({
      ...OPTIONS,
      openStreamer: async () => {
        opens++;
        throw new Unreachable();
      },
      onRetry: () => {},
    });
    direct.subscribe(latest([core.index.key]));
    await expect.poll(() => opens).toBeGreaterThan(0);
    const closed = direct.close().then(() => true);
    const timedOut = sleep.sleep(TimeSpan.seconds(1)).then(() => false);
    expect(await Promise.race([closed, timedOut])).toBe(true);
  });

  describe("latest reads", () => {
    it("should batch the reads of subscriptions that load together", async () => {
      const core = createCore();
      const calls: channel.Key[][] = [];
      await using direct = core.openFeed({
        ...OPTIONS,
        readLatest: async (keys, count, tr) => {
          calls.push(keys);
          return core.readLatest(keys, count, tr);
        },
      });
      const [a, b] = core.data.map((ch) => ch.key);
      const subs = [a, b, a].map((key) => ({
        key,
        sub: direct.subscribe(latest([key])),
      }));
      await expect
        .poll(
          () =>
            subs.every(({ key, sub }) => sub.value(key).status.variant === "success"),
          POLL,
        )
        .toBe(true);
      expect(calls).toEqual([[a, b]]);
      const later = direct.subscribe(latest([b]));
      subs.push({ key: b, sub: later });
      await loaded(later, b);
      expect(calls).toEqual([[a, b], [b]]);
    });

    it("should not batch reads whose ranges differ below a millisecond", async () => {
      const core = createCore();
      await using direct = core.openFeed(OPTIONS);
      const [a] = core.data.map((ch) => ch.key);
      const end = START.add(TimeSpan.seconds(1));
      const wide = new TimeRange(START, end);
      const narrow = new TimeRange(START.add(TimeSpan.microseconds(1)), end);
      const subs = [wide, narrow].map((tr) =>
        direct.subscribe({ ...latest([a], 1000), window: staticWindow(tr) }),
      );
      const [all, after] = await Promise.all(subs.map((sub) => loaded(sub, a)));
      expect(after).toHaveLength(all.length - 1);
    });

    it("should read a stored channel's latest samples again on a miss", async () => {
      const core = createCore();
      let onMissed: (() => void) | undefined;
      let reads = 0;
      await using direct = core.openFeed({
        ...OPTIONS,
        openStreamer: async (config) => {
          if (typeof config === "object" && "onMissed" in config)
            onMissed = config.onMissed;
          return core.openStreamer(config);
        },
        readLatest: async (keys, count, tr) => {
          reads++;
          return core.readLatest(keys, count, tr);
        },
      });
      const [a] = core.data.map((ch) => ch.key);
      const sub = direct.subscribe(latest([a]));
      await loaded(sub, a);
      const before = reads;
      onMissed?.();
      await expect.poll(() => reads, POLL).toBeGreaterThan(before);
      await loaded(sub, a);
    });

    it("should load a subscription without times when the index read fails", async () => {
      const core = createCore();
      await using direct = core.openFeed({
        ...OPTIONS,
        readLatest: async (keys, count, tr) => {
          if (keys.includes(core.index.key)) throw new UnsupportedError("no access");
          return core.readLatest(keys, count, tr);
        },
      });
      const [a] = core.data.map((ch) => ch.key);
      const timed = direct.subscribe(latest([a]));
      timed.timeAt(a, 0n);
      const plain = direct.subscribe(latest([a]));
      await loaded(plain, a);
      await loaded(timed, a);
      expect(plain.value(a).series.length).toBeGreaterThan(0);
      expect(timed.value(a).series.length).toBeGreaterThan(0);
    });

    it("should fail every subscription of a failed batch", async () => {
      const core = createCore();
      await using direct = core.openFeed({
        ...OPTIONS,
        readLatest: async () => {
          throw new Error("iterator exploded");
        },
      });
      const keys = core.data.map((ch) => ch.key);
      const subs = keys.map((key) => direct.subscribe(latest([key])));
      await expect
        .poll(() => subs.map((sub, i) => sub.value(keys[i]).status.variant), POLL)
        .toEqual(["error", "error"]);
      subs.forEach((sub, i) =>
        expect(sub.value(keys[i]).status).toMatchObject({
          message: "Failed to read channel data",
          description: "Iterator exploded",
        }),
      );
    });
  });

  describe("onHistoryChange", () => {
    const streaming = async (core: SyntheticCore): Promise<void> =>
      await expect.poll(() => core.streams(core.historyChange.key), POLL).toBe(true);

    it("should call the handler when a user deletes samples", async () => {
      const data = await newStoredChannel(client);
      await using direct = client.openFeed();
      const handler = vi.fn();
      direct.onHistoryChange(data.key, handler);
      let second = 0;
      // The stream of the changes can open after a delete, so each try deletes anew.
      await expect
        .poll(async () => {
          const start = TimeStamp.seconds(++second);
          await client.write(start, { time: start, [data.key]: 1 });
          await client.delete(data.key, TimeRange.MAX);
          return handler.mock.calls.length;
        }, POLL)
        .toBeGreaterThan(0);
    });

    it("should call only the handlers of the channel that changed", async () => {
      const core = createCore();
      await using direct = core.openFeed(OPTIONS);
      const [a, b] = core.data.map((ch) => ch.key);
      const [onA, onB] = [vi.fn(), vi.fn()];
      const stop = direct.onHistoryChange(a, onA);
      direct.onHistoryChange(b, onB);
      const change = new TimeRange(START, START.add(TimeSpan.SECOND));
      await streaming(core);
      core.rewrite(a, change, 1);
      await expect.poll(() => onA.mock.calls.length, POLL).toBe(1);
      expect(onB).not.toHaveBeenCalled();
      stop();
      core.rewrite(a, change, 1);
      core.rewrite(b, change, 1);
      await expect.poll(() => onB.mock.calls.length, POLL).toBe(1);
      expect(onA).toHaveBeenCalledOnce();
    });

    it("should not read a channel again when only its samples changed", async () => {
      const core = createCore();
      const lookup = vi.fn(core.retrieveChannels);
      await using direct = core.openFeed({ ...OPTIONS, retrieveChannels: lookup });
      const { key } = core.data[0];
      const sub = direct.subscribe(raw([key], dynamicWindow(TimeSpan.minutes(1))));
      const handler = vi.fn();
      direct.onHistoryChange(key, handler);
      try {
        await streaming(core);
        // An edited calculation changes its whole history, and keeps its unit.
        core.rewrite(key, TimeRange.MAX, 1);
        await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
        expect(lookup.mock.calls.some(([, options]) => options?.refresh === true)).toBe(
          false,
        );
      } finally {
        sub.close();
      }
    });

    it("should read a channel again when its unit changed", async () => {
      const core = createCore();
      const lookup = vi.fn(core.retrieveChannels);
      await using direct = core.openFeed({ ...OPTIONS, retrieveChannels: lookup });
      const { key } = core.data[0];
      const sub = direct.subscribe(raw([key], dynamicWindow(TimeSpan.minutes(1))));
      const handler = vi.fn();
      direct.onHistoryChange(key, handler);
      try {
        await streaming(core);
        core.changeUnit(key);
        await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
        expect(lookup).toHaveBeenCalledWith(
          [key],
          expect.objectContaining({
            refresh: true,
          }),
        );
      } finally {
        sub.close();
      }
    });

    it("should call the handler after a reconnect", async () => {
      const core = createCore();
      await using direct = core.openFeed(OPTIONS);
      const handler = vi.fn();
      direct.onHistoryChange(core.data[0].key, handler);
      await streaming(core);
      expect(handler).not.toHaveBeenCalled();
      core.restart();
      await expect.poll(() => handler.mock.calls.length, POLL).toBeGreaterThan(0);
    });

    it("should read its channels again before it streams them after a reconnect", async () => {
      const core = createCore();
      const lookup = vi.fn(core.retrieveChannels);
      await using direct = core.openFeed({ ...OPTIONS, retrieveChannels: lookup });
      const { key } = core.data[0];
      const sub = direct.subscribe(raw([key], dynamicWindow(TimeSpan.minutes(1))));
      try {
        await streaming(core);
        const refreshed = (): boolean =>
          lookup.mock.calls.some(
            ([keys, options]) => keys.includes(key) && options?.refresh === true,
          );
        expect(refreshed()).toBe(false);
        core.restart();
        await expect.poll(refreshed, POLL).toBe(true);
      } finally {
        sub.close();
      }
    });

    it("should report changes once a failed lookup of their channel lands", async () => {
      const core = createCore();
      let reachable = false;
      await using direct = core.openFeed({
        ...OPTIONS,
        retrieveChannels: async (lookups) => {
          if (!reachable) throw new Unreachable();
          return await core.retrieveChannels(lookups);
        },
      });
      const handler = vi.fn();
      const { key } = core.data[0];
      const change = new TimeRange(START, START.add(TimeSpan.SECOND));
      direct.onHistoryChange(key, handler);
      core.rewrite(key, change, 1);
      reachable = true;
      // The stream opens late, so it reports the change that it missed.
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      core.rewrite(key, change, 1);
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(2);
    });

    it("should report the changes missed while the Core refused access", async () => {
      const core = createCore();
      const lookup = vi
        .fn(core.retrieveChannels)
        .mockRejectedValueOnce(new AccessDeniedError("no access"));
      await using direct = core.openFeed({ ...OPTIONS, retrieveChannels: lookup });
      const handler = vi.fn();
      const { key } = core.data[0];
      direct.onHistoryChange(key, handler);
      await sleep.sleep(TimeSpan.milliseconds(5));
      core.rewrite(key, new TimeRange(START, START.add(TimeSpan.SECOND)), 1);
      direct.onHistoryChange(key, vi.fn());
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
    });

    it("should report missed changes once to a handler that throws", async () => {
      const core = createCore();
      const lookup = vi
        .fn(core.retrieveChannels)
        .mockRejectedValueOnce(new Unreachable());
      await using direct = core.openFeed({ ...OPTIONS, retrieveChannels: lookup });
      const handler = vi.fn(() => {
        throw new Error("handler failed");
      });
      direct.onHistoryChange(core.data[0].key, handler);
      await expect.poll(() => handler.mock.calls.length, POLL).toBe(1);
      // Outlasts the wait before a retry.
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(handler).toHaveBeenCalledOnce();
      expect(lookup).toHaveBeenCalledTimes(2);
    });

    it("should wait for the next handler after the Core refuses access", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const lookup = vi.fn(async () => {
        throw new AccessDeniedError("no access");
      });
      const sleepFn = vi.fn(async () => await new Promise<void>(() => {}));
      await using direct = core.openFeed({
        ...OPTIONS,
        breaker: { sleepFn },
        retrieveChannels: lookup,
      });
      // The refusal settles within a task, and the handler after it looks up again.
      await expect
        .poll(() => {
          direct.onHistoryChange(key, vi.fn());
          return lookup.mock.calls.length;
        }, POLL)
        .toBeGreaterThan(1);
      expect(sleepFn).not.toHaveBeenCalled();
    });

    it("should not look their channel up again once the feed closes", async () => {
      const core = createCore();
      const lookup = vi.fn(async () => {
        throw new Unreachable();
      });
      const { promise, resolve } = Promise.withResolvers<void>();
      const sleepFn = vi.fn(async () => await promise);
      const direct = core.openFeed({
        ...OPTIONS,
        breaker: { sleepFn },
        retrieveChannels: lookup,
      });
      direct.onHistoryChange(core.data[0].key, vi.fn());
      await expect.poll(() => sleepFn.mock.calls.length, POLL).toBe(1);
      await direct.close();
      resolve();
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(lookup).toHaveBeenCalledOnce();
    });

    it("should refuse a handler once the feed closes", async () => {
      const core = createCore();
      const direct = core.openFeed(OPTIONS);
      await direct.close();
      expect(() => direct.onHistoryChange(core.data[0].key, vi.fn())).toThrow(
        UnexpectedError,
      );
    });
  });
});
