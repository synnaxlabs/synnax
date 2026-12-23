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
  id,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { AccessDeniedError, type Synnax } from "@/index";
import {
  createOldChannels,
  createTestClient,
  createTestClientWithPolicy,
} from "@/testutil";

const POLL = { timeout: 10000, interval: 50 };

interface Channels {
  time: channel.Channel;
  data: channel.Channel;
  calc: channel.Channel;
}

describe("A caller that may read a calculation and its input, but not their time", () => {
  const admin = createTestClient();
  let caller: Synnax;
  let time: channel.Channel;
  let data: channel.Channel;
  let calc: channel.Channel;
  // A calculation whose input holds no samples.
  let empty: Channels;
  let window: TimeRange;
  let denied: string;

  const createChannels = async (): Promise<Channels> => {
    const [time] = await createOldChannels(admin, [
      {
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      },
    ]);
    const [data] = await createOldChannels(admin, [
      {
        name: id.create(),
        dataType: DataType.FLOAT64,
        index: time.key,
      },
    ]);
    const { output } = await admin.calculations.create({
      name: id.create(),
      expression: `return ${data.name} * 2`,
    });
    return { time, data, calc: await admin.channels.retrieve(output) };
  };
  const denialOf = ({ time, calc }: Channels): string =>
    `No access to the time of ${calc.name}. Its times are on channel ${time.key}. ` +
    "Ask an administrator for access to that channel. You can still read the values " +
    `of ${calc.name}`;

  beforeAll(async () => {
    const channels = await createChannels();
    ({ time, data, calc } = channels);
    empty = await createChannels();
    const start = TimeStamp.now().sub(TimeSpan.minutes(10));
    await admin.write(start, {
      [time.key]: [start, start.add(TimeSpan.seconds(1))],
      [data.key]: [1, 2],
    });
    window = new TimeRange(start, start.add(TimeSpan.minutes(1)));
    caller = await createTestClientWithPolicy(admin, {
      name: "no time",
      objects: [data, calc, empty.data, empty.calc].flatMap(({ key }) => [
        channel.resourceID(key),
        framer.resourceID(key.toString()),
      ]),
      actions: ["retrieve"],
    });
    denied = denialOf(channels);
  });
  afterAll(async () => {
    await caller.close();
    await admin.close();
  });

  const expectDenied = (frame: framer.Frame): void => {
    expect(() => frame.time(calc.key)).toThrow(AccessDeniedError);
    expect(() => frame.time(calc.key)).toThrow(denied);
  };

  it("should read the samples and name the refused time", async () => {
    const frame = await caller.read(window, [calc.key]);
    expect(Array.from(frame.get(calc.key))).toEqual([2, 4]);
    expectDenied(frame);
  });

  it("should name the refused time in an iterator", async () => {
    await using iter = await caller.openIterator(window, [calc.key]);
    expect(await iter.seekFirst()).toBe(true);
    expect(await iter.next()).toBe(true);
    expect(Array.from(iter.value.get(calc.key))).toEqual([2, 4]);
    expectDenied(iter.value);
  });

  it("should name the refused time in a live frame", async () => {
    await using streamer = await caller.openStreamer([calc.key]);
    const now = TimeStamp.now();
    await using writer = await admin.openWriter({
      start: now,
      channels: [time.key, data.key],
    });
    await writer.write({ [time.key]: [now], [data.key]: [3] });
    const frame = await streamer.read();
    expect(Array.from(frame.get(calc.key))).toEqual([6]);
    await vi.waitFor(() => expectDenied(frame), POLL);
  });

  // The decimate aggregation is that of a plot against another channel.
  it.each(["min_max", "decimate"] as const)(
    "should give the %s samples of a static window with the reason for no time",
    async (aggregation) => {
      const feed = caller.openFeed();
      const sub = feed.subscribe({
        keys: [calc.key],
        window: staticWindow(window),
        limit: { variant: "points", count: 1000, aggregation },
      });
      try {
        await expect
          .poll(() => {
            const { series, time, timeStatus, status } = sub.value(calc.key);
            return { samples: Array.from(series), time, timeStatus, status };
          }, POLL)
          .toMatchObject({
            samples: [2, 4],
            time: undefined,
            timeStatus: {
              variant: "error",
              description: expect.stringContaining(denied),
            },
            status: { variant: "success" },
          });
      } finally {
        sub.close();
        await feed.close();
      }
    },
  );

  it("should fail a plot of the calculation over a live window", async () => {
    const feed = caller.openFeed();
    const sub = feed.subscribe({
      keys: [calc.key],
      window: dynamicWindow(TimeSpan.hours(1)),
      limit: { variant: "points", count: 1000, aggregation: "min_max" },
    });
    try {
      await expect
        .poll(() => sub.value(calc.key).status, POLL)
        .toMatchObject({
          variant: "error",
          description: expect.stringContaining(denied),
        });
    } finally {
      sub.close();
      await feed.close();
    }
  });

  it("should fail a plot that starts with no samples when live ones arrive", async () => {
    const feed = caller.openFeed();
    const sub = feed.subscribe({
      keys: [empty.calc.key],
      window: dynamicWindow(TimeSpan.minutes(1)),
      limit: { variant: "points", count: 1000, aggregation: "min_max" },
    });
    try {
      await expect
        .poll(() => sub.value(empty.calc.key).status.variant, POLL)
        .toBe("success");
      const now = TimeStamp.now();
      await using writer = await admin.openWriter({
        start: now,
        channels: [empty.time.key, empty.data.key],
      });
      await writer.write({ [empty.time.key]: [now], [empty.data.key]: [4] });
      await expect
        .poll(() => sub.value(empty.calc.key).status, POLL)
        .toMatchObject({
          variant: "error",
          description: expect.stringContaining(denialOf(empty)),
        });
    } finally {
      sub.close();
      await feed.close();
    }
  });

  it("should still show the newest value", async () => {
    const feed = caller.openFeed();
    const sub = feed.subscribe({
      keys: [calc.key],
      limit: { variant: "latest", count: 1 },
    });
    try {
      await expect
        .poll(() => Array.from(sub.value(calc.key).series).length, POLL)
        .toBe(1);
      expect(sub.value(calc.key).status.variant).not.toBe("error");
    } finally {
      sub.close();
      await feed.close();
    }
  });
});
