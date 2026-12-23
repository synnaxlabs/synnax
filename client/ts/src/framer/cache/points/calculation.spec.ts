// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import {
  DataType,
  dynamicWindow,
  Rate,
  Series,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { grid } from "@/framer/cache/grid";
import { addTime } from "@/framer/testutil";
import { SyntheticCore } from "@/testutil";

// The clock of a calculation is the low 20 bits of its key, which no channel has.
const CLOCK = 7;
const CALC = 4095 * 2 ** 20 + CLOCK;
const TILE = 16;
const POLL = { timeout: 5000, interval: 5 };
// The start of a raw block.
const { start: START } = grid.tileRange({ level: TILE, tile: 20_000_000 });

const calc = new channel.Channel({
  key: CALC,
  name: "calc",
  dataType: DataType.FLOAT32,
  virtual: true,
  calculated: true,
});

// A calculation of the first one, on the same clock.
const CALC2 = 4095 * 2 ** 20 + 9;
const calc2 = new channel.Channel({
  key: CALC2,
  name: "calc2",
  dataType: DataType.FLOAT32,
  virtual: true,
  calculated: true,
});

// One output of the calculation: its time in ms from START, the stretch and index of
// its number, and its value.
interface Out {
  ms: number;
  stretch: number;
  index: number;
  value: number;
}

// The stretches of a calculation of two inputs: stretch x (inputs + 1) + place. Input
// b, on its second stretch, gives lower numbers than input a, on its fifth.
const A = 5 * 3;
const B = 2 * 3 + 1;
const NONE = 9 * 3 + 2;

// Returns the outputs in [from, to) ms that one lead makes, one each period ms. The
// index is the lead's own count, so it goes on while another input leads.
const led = (stretch: number, from: number, to: number, period = 10): Out[] => {
  const out: Out[] = [];
  for (let ms = from; ms < to; ms += period)
    out.push({ ms, stretch, index: Math.floor(ms / period), value: Math.round(ms) });
  return out;
};

// The cases of the calculation timing rule, which the join in Go and C++ share. Each
// output is a stamp in ns and an unsigned 64 bit number.
interface Case {
  name: string;
  series: number;
  outputs: Array<{ stamp: string; number: string }>;
}
const CASES: Case[] = JSON.parse(
  readFileSync(
    new URL("../../../../../../x/testdata/hold/lead.json", import.meta.url),
    "utf8",
  ),
).cases;

// Returns the outputs of a case, with the first one at ms.
const outputsOf = ({ outputs }: Case, ms: number): Out[] =>
  outputs.map(({ stamp, number }, i) => ({
    ms: ms + Number(BigInt(stamp) - BigInt(outputs[0].stamp)) / 1e6,
    stretch: Number(BigInt(number) >> 32n),
    index: Number(BigInt(number) & 0xffffffffn),
    value: i,
  }));

const at = (ms: number): TimeStamp =>
  new TimeStamp(START.valueOf() + BigInt(Math.round(ms * 1e6)));

// Returns the outputs split where the number does not go on.
const pieces = (outs: Out[]): Out[][] => {
  const out: Out[][] = [];
  outs.forEach((o) => {
    const last = out.at(-1)?.at(-1);
    if (last != null && last.stretch === o.stretch && last.index + 1 === o.index)
      out.at(-1)!.push(o);
    else out.push([o]);
  });
  return out;
};

// Puts one series of values and one of stamps on the frame for each piece.
const frameOf = (
  outs: Out[],
  keys: channel.Key[] = [CALC],
  clock: number = CLOCK,
): framer.Frame => {
  const frame = new framer.Frame();
  if (outs.length === 0) return frame;
  pieces(outs).forEach((p) => {
    const props = {
      alignment: (BigInt(p[0].stretch) << 32n) | BigInt(p[0].index),
      timeRange: new TimeRange(at(p[0].ms), at(p.at(-1)!.ms).valueOf() + 1n),
      clock,
    };
    const data = new Float32Array(p.map((o) => o.value));
    keys.forEach((key) =>
      frame.push(key, new Series({ ...props, data, dataType: DataType.FLOAT32 })),
    );
    const stamps = new BigInt64Array(p.map((o) => at(o.ms).valueOf()));
    addTime(
      frame,
      new Series({ ...props, data: stamps, dataType: DataType.TIMESTAMP }),
    );
  });
  return frame;
};

interface Read {
  tr: TimeRange;
  reduced: boolean;
}

// A Core that serves the calculation from the outputs in history, and streams the
// outputs a spec gives it.
class CalcCore {
  readonly core: SyntheticCore;
  readonly reads: Read[] = [];
  gate: Promise<void> | null = null;

  constructor(
    public history: Out[],
    nowMs: number,
    // The clock of the calculation.
    private readonly clock: number = CLOCK,
  ) {
    this.core = new SyntheticCore({ rate: Rate.hz(1), start: START, now: at(nowMs) });
  }

  private frame(outs: Out[], keys: Iterable<channel.Key>): framer.Frame {
    return frameOf(outs, [...keys], this.clock);
  }

  private within(tr: TimeRange): Out[] {
    return this.history.filter((o) => tr.contains(at(o.ms)));
  }

  open(): framer.Feed {
    return this.core.openFeed({
      batchDebounce: TimeSpan.milliseconds(1),
      removalDelay: TimeSpan.ZERO,
      retrieveChannels: async (keys) =>
        await Promise.all(
          keys.map(async (k) =>
            k === CALC
              ? calc.payload
              : k === CALC2
                ? calc2.payload
                : (await this.core.retrieveChannels([k]))[0],
          ),
        ),
      readRemote: async (tr, keys, reduction) => {
        this.reads.push({ tr, reduced: reduction != null });
        await this.gate;
        return this.frame(this.within(tr), keys);
      },
      readLatest: async (keys, count, tr) =>
        this.frame(this.within(tr).slice(-count), keys),
      readEarliest: async (keys, count, tr) =>
        this.frame(this.within(tr).slice(0, count), keys),
    });
  }

  // Streams the outputs in one frame, and moves the time to the last one.
  stream(outs: Out[], keys: channel.Key[] = [CALC]): void {
    const frame = this.frame(outs, keys);
    // The core adds the time of a clock from a column of its own.
    frame.get(keys[0]).series.forEach((s) => {
      frame.push(this.clock, frame.time(s));
    });
    const last = at(outs.at(-1)!.ms);
    if (last.after(this.core.now()))
      this.core.advance(new TimeSpan(last.valueOf() - this.core.now().valueOf()));
    this.core.stream(frame);
  }
}

// Returns the time in ms and value of each sample drawn, in draw order.
const drawn = (
  sub: framer.Subscription,
  key: channel.Key = CALC,
): Array<[number, number]> | null => {
  const { series, time } = sub.value(key);
  if (time == null) return null;
  const values = series.series.flatMap((s) => Array.from(s) as number[]);
  const stamps = time.series.flatMap((s) => Array.from(s) as bigint[]);
  expect(stamps).toHaveLength(values.length);
  return stamps.map((t, i) => [Number(t - START.valueOf()) / 1e6, values[i]]);
};

// Waits until the samples drawn are the outputs. A failure names the first place where
// they differ.
const expectDrawn = async (
  sub: framer.Subscription,
  outs: Out[],
  key: channel.Key = CALC,
): Promise<void> => {
  const diff = (): string => {
    const got = drawn(sub, key);
    if (got == null) {
      const n = sub.value(key).series.length;
      return `no time for one of ${n} samples`;
    }
    const all = want(outs);
    const i = all.findIndex(([ms, v], j) => got[j]?.[0] !== ms || got[j]?.[1] !== v);
    if (i === -1 && got.length === all.length) return "same";
    const j = i === -1 ? all.length : i;
    const near = (outs: Array<[number, number]>) =>
      JSON.stringify(outs.slice(j, j + 3));
    return `${got.length} of ${all.length}, at ${j}: ${near(got)}, not ${near(all)}`;
  };
  await expect.poll(diff, POLL).toBe("same");
};

const want = (outs: Out[]): Array<[number, number]> =>
  outs.map((o) => [Number(at(o.ms).valueOf() - START.valueOf()) / 1e6, o.value]);

const RAW: framer.PointsLimit = {
  variant: "points",
  count: 2 ** 20,
  aggregation: "min_max",
};

const live = (feed: framer.Feed, seconds = 60): framer.Subscription =>
  feed.subscribe({
    keys: [CALC],
    window: dynamicWindow(TimeSpan.seconds(seconds)),
    limit: RAW,
  });

// Opens a subscription and waits until it draws the outputs in history and streams.
const joined = async (
  core: CalcCore,
  feed: framer.Feed,
  seconds?: number,
): Promise<framer.Subscription> => {
  const sub = live(feed, seconds);
  sub.onChange(() => sub.value(CALC));
  await expect.poll(() => core.core.streams(CALC), POLL).toBe(true);
  await expect.poll(() => sub.value(CALC).status.variant, POLL).toBe("success");
  await expectDrawn(sub, core.history);
  return sub;
};

const using = async (
  core: CalcCore,
  test: (feed: framer.Feed) => Promise<void>,
): Promise<void> => {
  const feed = core.open();
  try {
    await test(feed);
  } finally {
    await feed.close();
  }
};

describe("Points of a calculation on a clock of its own", () => {
  describe("a lead change while live", () => {
    const history = led(A, 0, 10_000);

    it("should keep each output in time order when the numbers go down", async () => {
      const core = new CalcCore(history, 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed);
        const streamed = [
          ...led(A, 10_000, 11_000),
          ...led(B, 11_000, 13_000),
          ...led(A, 13_000, 14_000),
          ...led(NONE, 14_000, 15_000, 100),
          ...led(B, 15_000, 16_000),
        ];
        for (let ms = 10_000; ms < 16_000; ms += 100)
          core.stream(streamed.filter((o) => o.ms >= ms && o.ms < ms + 100));
        await expectDrawn(sub, [...history, ...streamed]);
      });
    });

    it("should keep each output of one frame with several changes", async () => {
      const core = new CalcCore(history, 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed);
        const streamed = [
          ...led(A, 10_000, 10_100),
          ...led(B, 10_100, 10_200),
          ...led(A, 10_200, 10_300),
        ];
        core.stream(streamed);
        await expectDrawn(sub, [...history, ...streamed]);
      });
    });

    it("should keep each output when each one changes the number", async () => {
      const core = new CalcCore(history, 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed);
        const streamed = Array.from({ length: 200 }, (_, i) =>
          led(i % 2 === 0 ? B : A, 10_000 + i * 10, 10_010 + i * 10),
        ).flat();
        streamed.forEach((o) => core.stream([o]));
        await expectDrawn(sub, [...history, ...streamed]);
      });
    });

    it("should keep both of two frames that arrive after newer outputs", async () => {
      const core = new CalcCore(history, 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed);
        core.stream(led(A, 11_000, 12_000));
        core.stream(led(B, 10_000, 10_500));
        core.stream(led(B, 10_500, 11_000));
        core.stream(led(A, 12_000, 12_500));
        await expectDrawn(sub, [
          ...history,
          ...led(B, 10_000, 11_000),
          ...led(A, 11_000, 12_500),
        ]);
      });
    });
  });

  describe("history that joins the stream", () => {
    // Opens a feed whose first read waits while the outputs stream, then lands.
    const overlapping = async (
      streamed: Out[],
      stored: Out[],
      expected: Out[],
    ): Promise<void> => {
      const core = new CalcCore(led(A, 0, 10_000), 10_000);
      const { promise, resolve } = Promise.withResolvers<void>();
      core.gate = promise;
      await using(core, async (feed) => {
        const sub = live(feed);
        sub.onChange(() => sub.value(CALC));
        await expect.poll(() => core.core.streams(CALC), POLL).toBe(true);
        for (let i = 0; i < streamed.length; i += 10)
          core.stream(streamed.slice(i, i + 10));
        core.history = [...core.history, ...stored];
        resolve();
        await expectDrawn(sub, expected);
        // A later landing must not change it.
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(drawn(sub)).toEqual(want(expected));
      });
    };

    it("should keep each output once when both have the same numbers", async () => {
      const outs = [
        ...led(A, 10_000, 10_500),
        ...led(B, 10_500, 11_500),
        ...led(A, 11_500, 12_000),
      ];
      await overlapping(outs, outs.slice(0, 120), [...led(A, 0, 10_000), ...outs]);
    });

    it("should keep each output once when the lead changed at other times", async () => {
      await overlapping(
        [...led(A, 10_000, 10_500), ...led(B, 10_500, 12_000)],
        [...led(A, 10_000, 11_000), ...led(B, 11_000, 11_500)],
        [...led(A, 0, 11_000), ...led(B, 11_000, 12_000)],
      );
    });

    it("should keep each output once when the sums of no lead moved", async () => {
      const sums = (from: number, to: number, late: number): Out[] =>
        led(NONE, from, to, 100).map((o) => ({ ...o, index: o.index - late }));
      await overlapping(sums(10_000, 14_000, 1), sums(10_000, 12_000, 0), [
        ...led(A, 0, 10_000),
        ...sums(10_000, 14_000, 0),
      ]);
    });
  });

  describe("history that replaces the live outputs of an older block", () => {
    const history = led(A, 0, 60_000, 100);
    const same = [
      ...led(A, 60_000, 61_000, 100),
      ...led(B, 61_000, 63_000, 100),
      ...led(A, 63_000, 90_000, 100),
    ];

    const replaced = async (stored: Out[], streamed: Out[] = same): Promise<void> => {
      const core = new CalcCore(history, 60_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed, 120);
        core.history = [...history, ...stored];
        const reads = core.reads.length;
        for (let i = 0; i < streamed.length; i += 10)
          core.stream(streamed.slice(i, i + 10));
        const edge = 2 ** TILE;
        // History serves the first block, and the stream the second.
        const expected = [
          ...core.history.filter((o) => o.ms < edge),
          ...streamed.filter((o) => o.ms >= edge),
        ];
        await expect.poll(() => core.reads.length, POLL).toBeGreaterThan(reads);
        await expectDrawn(sub, expected);
      });
    };

    it("should draw history with the same numbers", async () => {
      await replaced(same);
    });

    it("should draw history whose lead changed at other times", async () => {
      await replaced([
        ...led(A, 60_000, 62_000, 100),
        ...led(B, 62_000, 64_000, 100),
        ...led(A, 64_000, 90_000, 100),
      ]);
    });

    it("should draw history with more outputs", async () => {
      // The stream missed each second output of the lead, whose numbers stay.
      const all = led(B, 61_000, 90_000, 50);
      await replaced(
        [...led(A, 60_000, 61_000, 100), ...all],
        [...led(A, 60_000, 61_000, 100), ...all.filter((_, i) => i % 2 === 0)],
      );
    });

    it("should draw history that gives the numbers of no lead to other times", async () => {
      // While no input leads, a number is the sum of the counts. A late sample moves
      // the live sums by one.
      const sums = (from: number, to: number, late: number): Out[] =>
        led(NONE, from, to, 1000).map((o) => ({ ...o, index: o.index - late }));
      await replaced(sums(60_000, 90_000, 0), sums(60_000, 90_000, 1));
    });
  });

  describe("a typed value that arrives late", () => {
    // The live output of the late value comes 1 ns after the output before it, and
    // history gives the same number at the true time.
    const setpoint = (ms: number, index: number, value: number): Out => ({
      ms,
      stretch: NONE,
      index,
      value,
    });
    const before = Array.from({ length: 60 }, (_, i) => setpoint(i * 1000, i, i));

    it("should hold one of the two outputs after history lands", async () => {
      const core = new CalcCore(before, 59_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed, 120);
        core.stream([setpoint(61_000.000001, 60, 60)]);
        core.stream([setpoint(62_000, 61, 61)]);
        core.stream([setpoint(70_000, 62, 62)]);
        core.history = [
          ...before,
          setpoint(60_500, 60, 60),
          setpoint(62_000, 61, 61),
          setpoint(70_000, 62, 62),
        ];
        core.stream([setpoint(85_000, 63, 63)]);
        await expectDrawn(sub, [...core.history, setpoint(85_000, 63, 63)]);
      });
    });

    it("should show history's once the stream leaves the block of a partial read", async () => {
      const live = [
        setpoint(60_000, 60, 60),
        setpoint(60_000.000001, 61, 61),
        setpoint(61_000, 62, 62),
      ];
      const stored = [setpoint(59_500, 60, 61), setpoint(60_000, 61, 60), live[2]];
      const core = new CalcCore(before, 59_100);
      const { promise, resolve } = Promise.withResolvers<void>();
      core.gate = promise;
      await using(core, async (feed) => {
        const sub = feed.subscribe({
          keys: [CALC],
          window: dynamicWindow(TimeSpan.seconds(120)),
          limit: RAW,
        });
        sub.onChange(() => sub.value(CALC));
        await expect.poll(() => core.core.streams(CALC), POLL).toBe(true);
        live.forEach((o) => core.stream([o]));
        core.history = [...before, ...stored];
        resolve();
        await expect.poll(() => sub.value(CALC).status.variant, POLL).toBe("success");
        const next = [setpoint(66_000, 63, 63), setpoint(68_000, 64, 64)];
        next.forEach((o) => core.stream([o]));
        await expectDrawn(sub, [...core.history, ...next]);
      });
    });
  });

  describe("the clock of an input", () => {
    it("should keep two samples at one stamp", async () => {
      // The input wrote two samples at 10 s. The read brought the first, and the stream
      // brings the second.
      const both = led(A, 0, 10_010);
      const second: Out = { ms: 10_000, stretch: A, index: 1001, value: -1 };
      const core = new CalcCore(both, 10_000, 2 ** 20 + 5);
      await using(core, async (feed) => {
        const sub = await joined(core, feed);
        const next: Out = { ms: 10_010, stretch: A, index: 1002, value: 1 };
        core.stream([second]);
        core.stream([next]);
        await expectDrawn(sub, [...both, second, next]);
      });
    });
  });

  describe("two outputs on one clock", () => {
    // The first output streams while the second is read from history.
    const both = async (seconds: number): Promise<void> => {
      const history = led(A, 0, 10_000);
      const core = new CalcCore(history, 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed, 120);
        const streamed = led(A, 10_000, seconds * 1000);
        for (let i = 0; i < streamed.length; i += 5)
          core.stream(streamed.slice(i, i + 5));
        core.history = [...history, ...streamed];
        await expectDrawn(sub, core.history);
        const second = feed.subscribe({
          keys: [CALC2],
          window: staticWindow(new TimeRange(START, at(seconds * 1000 - 5000))),
          limit: RAW,
        });
        second.onChange(() => second.value(CALC2));
        const read = core.history.filter((o) => o.ms < seconds * 1000 - 5000);
        await expectDrawn(second, read, CALC2);
        await sleep.sleep(TimeSpan.milliseconds(50));
        await expectDrawn(sub, core.history);
        await expectDrawn(second, read, CALC2);
      });
    };

    it("should find the times of both inside the open block", async () => {
      await both(40);
    });

    it("should find the times of both over a left block", async () => {
      await both(100);
    });

    it("should find the times of both when both stream", async () => {
      const history = led(A, 0, 10_000);
      const core = new CalcCore(history, 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed, 120);
        const first = led(A, 10_000, 15_000);
        for (let i = 0; i < first.length; i += 5) core.stream(first.slice(i, i + 5));
        core.history = [...history, ...first];
        const second = feed.subscribe({
          keys: [CALC2],
          window: dynamicWindow(TimeSpan.seconds(120)),
          limit: RAW,
        });
        second.onChange(() => second.value(CALC2));
        await expect.poll(() => core.core.streams(CALC2), POLL).toBe(true);
        const next = led(A, 15_000, 20_000);
        for (let i = 0; i < next.length; i += 5)
          core.stream(next.slice(i, i + 5), [CALC, CALC2]);
        const all = [...core.history, ...next];
        await expectDrawn(sub, all);
        await expectDrawn(second, all, CALC2);
      });
    });
  });

  describe("numbers with gaps inside a stretch", () => {
    it("should keep each output", async () => {
      const step2 = (from: number, to: number): Out[] =>
        led(NONE, from, to, 1000).map((o) => ({ ...o, index: o.index * 2 }));
      const core = new CalcCore(step2(0, 10_000), 10_000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed);
        const streamed = step2(10_000, 40_000);
        streamed.forEach((o) => core.stream([o]));
        await expectDrawn(sub, [...core.history, ...streamed]);
      });
    });
  });

  describe("a partial read", () => {
    // The lead changes at 20 s and 40 s of a block that ends at 65.5 s.
    const history = [
      ...led(A, 0, 20_000, 100),
      ...led(B, 20_000, 40_000, 100),
      ...led(A, 40_000, 60_000, 100),
    ];

    it("should go on from a read that ended while another input led", async () => {
      const core = new CalcCore(history, 30_000);
      await using(core, async (feed) => {
        const window = (end: number): framer.SubscribeRequest => ({
          keys: [CALC],
          window: staticWindow(new TimeRange(at(0), at(end))),
          limit: RAW,
        });
        core.history = history.filter((o) => o.ms < 30_000);
        const first = feed.subscribe(window(32_000));
        first.onChange(() => first.value(CALC));
        await expectDrawn(first, core.history);
        first.close();
        core.history = history;
        core.core.advance(TimeSpan.seconds(30.5));
        const second = feed.subscribe(window(65_000));
        second.onChange(() => second.value(CALC));
        await expectDrawn(second, history);
      });
    });

    // Input a sends each 100 ms, then waits from 28.9 s on. Until it sends again, input
    // b makes outputs at 29 s and 29.5 s. Then a goes on, so storage gives them no
    // longer. Each calculation between a and this one makes the wait 1.5 s longer.
    it.each([
      ["a calculation of the input", 30_050],
      ["a calculation of the input, just before it goes on", 30_099],
      ["the third calculation of a chain", 34_400],
    ])(
      "should drop the outputs that go away after the read of %s",
      async (_, readAt) => {
        const before = led(A, 0, 29_000, 100);
        const typed = [29_000, 29_500].map((ms, i) => ({
          ms,
          stretch: B,
          index: i,
          value: ms,
        }));
        const core = new CalcCore([...before, ...typed], readAt);
        await using(core, async (feed) => {
          const window = (end: number): framer.SubscribeRequest => ({
            keys: [CALC],
            window: staticWindow(new TimeRange(at(0), at(end))),
            limit: RAW,
          });
          const first = feed.subscribe(window(29_600));
          first.onChange(() => first.value(CALC));
          await expectDrawn(first, core.history);
          first.close();
          core.history = [...before, ...led(A, 30_100, 60_000, 100)];
          core.core.advance(TimeSpan.seconds(30));
          // The window ends at now, so it draws the raw blocks.
          const second = feed.subscribe(window(readAt + 30_000));
          second.onChange(() => second.value(CALC));
          await expectDrawn(second, core.history);
        });
      },
    );

    // A calculation with a named primary gives an output at each sample of it, so its
    // stamps stay. It reads a calculation on its own clock, whose late outputs change
    // its values.
    describe("a calculation that reads another one, with a named primary", () => {
      const stored = led(A, 0, 60_000, 100);
      const early = (to: number): Out[] =>
        stored
          .filter((o) => o.ms < to)
          .map((o) => (o.ms < 29_000 ? o : { ...o, value: -1 }));
      const PRIMARY = channel.MIN_KEY + 5;

      it.each([30_500, 34_400])(
        "should draw the values that change after a read at %s ms",
        async (readAt) => {
          const core = new CalcCore(early(readAt), readAt, PRIMARY);
          await using(core, async (feed) => {
            const window = (end: number): framer.SubscribeRequest => ({
              keys: [CALC],
              window: staticWindow(new TimeRange(at(0), at(end))),
              limit: RAW,
            });
            const first = feed.subscribe(window(readAt));
            first.onChange(() => first.value(CALC));
            await expectDrawn(first, core.history);
            first.close();
            core.history = stored;
            core.core.advance(TimeSpan.seconds(30));
            // The window ends at now, so it draws the raw blocks.
            const second = feed.subscribe(window(readAt + 30_000));
            second.onChange(() => second.value(CALC));
            await expectDrawn(second, core.history);
          });
        },
      );
    });

    it("should drop them when the first plot closes before its read lands", async () => {
      const before = led(A, 0, 29_000, 100);
      const typed = [29_000, 29_500].map((ms, i) => ({
        ms,
        stretch: B,
        index: i,
        value: ms,
      }));
      const core = new CalcCore([...before, ...typed], 30_050);
      await using(core, async (feed) => {
        const { promise, resolve } = Promise.withResolvers<void>();
        core.gate = promise;
        const first = live(feed);
        first.onChange(() => first.value(CALC));
        first.value(CALC);
        await expect.poll(() => core.reads.length, POLL).toBeGreaterThan(0);
        first.close();
        resolve();
        core.gate = null;
        await sleep.sleep(TimeSpan.milliseconds(50));
        core.history = [...before, ...led(A, 30_100, 60_000, 100)];
        core.core.advance(TimeSpan.seconds(30));
        const second = feed.subscribe({
          keys: [CALC],
          window: staticWindow(new TimeRange(at(0), at(59_950))),
          limit: RAW,
        });
        second.onChange(() => second.value(CALC));
        await expectDrawn(second, core.history);
      });
    });

    it("should cut both ends of a window inside a stretch of each input", async () => {
      const core = new CalcCore(history, 60_000);
      await using(core, async (feed) => {
        const sub = feed.subscribe({
          keys: [CALC],
          window: staticWindow(new TimeRange(at(10_050), at(59_550))),
          limit: RAW,
        });
        sub.onChange(() => sub.value(CALC));
        const outs = history.filter((o) => o.ms > 10_050 && o.ms < 59_550);
        await expect
          .poll(() => drawn(sub)?.filter(([ms]) => ms > 10_050), POLL)
          .toEqual(want(outs));
      });
    });
  });

  describe("the latest outputs", () => {
    it("should give the newest outputs, with their times, over a change", async () => {
      const core = new CalcCore(led(A, 0, 10_000), 10_000);
      await using(core, async (feed) => {
        const sub = feed.subscribe({
          keys: [CALC],
          limit: { variant: "latest", count: 30 },
        });
        sub.onChange(() => sub.value(CALC));
        await expect.poll(() => core.core.streams(CALC), POLL).toBe(true);
        await expect.poll(() => drawn(sub)?.at(-1), POLL).toEqual([9990, 9990]);
        const streamed = [...led(B, 10_000, 10_100), ...led(A, 10_100, 10_200)];
        core.stream(streamed.slice(0, 10));
        core.stream(streamed.slice(10));
        await expect.poll(() => drawn(sub)?.slice(-20), POLL).toEqual(want(streamed));
      });
    });
  });

  describe.each([
    ["inside a block", 5000],
    ["over the edge of a block", 2 ** TILE - 1000],
  ])("the shared cases, %s", (_, start) => {
    const LONG = 900;
    const before = led(1, 0, 4000, 1000);

    it.each(CASES)("should go on live: $name", async (c) => {
      const outs = outputsOf(c, start);
      const half = Math.floor(outs.length / 2);
      const history = [...before, ...outs.slice(0, half)];
      const core = new CalcCore(history, history.at(-1)!.ms);
      await using(core, async (feed) => {
        const sub = await joined(core, feed, LONG);
        outs.slice(half).forEach((o) => core.stream([o]));
        await expectDrawn(sub, [...history, ...outs.slice(half)]);
      });
    });

    it.each(CASES)("should join a read that overlaps: $name", async (c) => {
      const outs = outputsOf(c, start);
      const [a, b] = [Math.floor(outs.length / 3), Math.ceil((2 * outs.length) / 3)];
      const core = new CalcCore([...before, ...outs.slice(0, a)], start);
      const { promise, resolve } = Promise.withResolvers<void>();
      core.gate = promise;
      await using(core, async (feed) => {
        const sub = live(feed, LONG);
        sub.onChange(() => sub.value(CALC));
        await expect.poll(() => core.core.streams(CALC), POLL).toBe(true);
        outs.slice(a).forEach((o) => core.stream([o]));
        core.history = [...before, ...outs.slice(0, b)];
        resolve();
        await expectDrawn(sub, [...before, ...outs]);
        await sleep.sleep(TimeSpan.milliseconds(20));
        await expectDrawn(sub, [...before, ...outs]);
      });
    });

    it.each(CASES)("should replace a left block: $name", async (c) => {
      const outs = outputsOf(c, start);
      const core = new CalcCore(before, 4000);
      await using(core, async (feed) => {
        const sub = await joined(core, feed, LONG);
        const last = outs.at(-1)!.ms;
        const later = led(2, last + 140_000, last + 143_000, 1000);
        core.history = [...before, ...outs, ...later];
        [...outs, ...later].forEach((o) => core.stream([o]));
        const reads = core.reads.length;
        await expect.poll(() => core.reads.length, POLL).toBeGreaterThan(reads);
        await expectDrawn(sub, core.history);
      });
    });
  });
});

describe("Late outputs around the edge of a raw block", () => {
  const EDGE = 65_536;

  it.each([
    ["before the edge, after a read just past it", EDGE + 300, 200],
    ["before the edge, after a read long past it", EDGE + 1400, 1400],
    ["inside one block", EDGE - 1000, 1400],
  ])("should draw an output that arrives %s", async (_, now, silent) => {
    const all = led(A, 0, EDGE + 3000, 100);
    const history = all.filter((o) => o.ms < now - silent);
    const late = all.filter((o) => o.ms >= now - silent && o.ms < now);
    const next = all.filter((o) => o.ms >= now);
    const core = new CalcCore(history, now);
    await using(core, async (feed) => {
      const sub = await joined(core, feed, 120);
      core.stream(late);
      next.forEach((o) => core.stream([o]));
      await expectDrawn(sub, all);
    });
  });

  it("should draw an output that arrives while the read is under way", async () => {
    const now = EDGE + 300;
    const all = led(A, 0, EDGE + 3000, 100);
    const core = new CalcCore([], now);
    const { promise, resolve } = Promise.withResolvers<void>();
    core.gate = promise;
    await using(core, async (feed) => {
      const sub = live(feed, 120);
      sub.onChange(() => sub.value(CALC));
      await expect.poll(() => core.core.streams(CALC), POLL).toBe(true);
      all
        .filter((o) => o.ms >= now - 200 && o.ms < now)
        .forEach((o) => core.stream([o]));
      core.history = all.filter((o) => o.ms < now - 200);
      resolve();
      await expect.poll(() => sub.value(CALC).status.variant, POLL).toBe("success");
      all.filter((o) => o.ms >= now).forEach((o) => core.stream([o]));
      await expectDrawn(sub, all);
    });
  });
});
