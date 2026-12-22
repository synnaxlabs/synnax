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
  id,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import type { Synnax } from "@/index";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const POLL = { timeout: 10000, interval: 50 };

// An XY plot draws the samples of one channel against those of another. It asks the
// feed for each with the decimate aggregation, and reads no time.
describe("Check: a plot of a caller with no access to the time", () => {
  const admin = createTestClient();
  let caller: Synnax;
  let window: TimeRange;
  let calcs: channel.Channel[];

  beforeAll(async () => {
    const time = await admin.channels.create({
      name: id.create(),
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    });
    const data = await admin.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      index: time.key,
    });
    calcs = [];
    for (const factor of [2, 3]) {
      const { output } = await admin.calculations.create({
        name: id.create(),
        expression: `return ${data.name} * ${factor}`,
      });
      calcs.push(await admin.channels.retrieve(output));
    }
    const start = TimeStamp.now().sub(TimeSpan.minutes(10));
    await admin.write(start, {
      [time.key]: [start, start.add(TimeSpan.seconds(1))],
      [data.key]: [1, 2],
    });
    window = new TimeRange(start, start.add(TimeSpan.minutes(1)));
    caller = await createTestClientWithPolicy(admin, {
      name: "no time",
      objects: [data, ...calcs].flatMap(({ key }) => [
        channel.resourceID(key),
        framer.resourceID(key.toString()),
      ]),
      actions: ["retrieve"],
    });
  });
  afterAll(async () => {
    await caller.close();
    await admin.close();
  });

  // The parts of the window with no samples have no time to refuse. The samples are at
  // the start, in the middle, and at the end of the window.
  it.each([
    [0, 60],
    [30, 30],
    [60, 1],
  ])(
    "should name the refused time in a window with %i empty minutes before the samples " +
      "and %i after",
    async (before, after) => {
      const feed = caller.openFeed();
      const { key } = calcs[0];
      const sub = feed.subscribe({
        keys: [key],
        window: staticWindow(
          new TimeRange(
            window.start.sub(TimeSpan.minutes(before)),
            window.start.add(TimeSpan.minutes(after)),
          ),
        ),
        limit: { variant: "points", count: 1000, aggregation: "min_max" },
      });
      const state = () => {
        const { series, time, timeStatus, status } = sub.value(key);
        return {
          samples: Array.from(series),
          timed: time != null,
          status: status.variant,
          timeStatus: timeStatus?.variant,
        };
      };
      try {
        await expect
          .poll(state, POLL)
          .toMatchObject({ samples: [2, 4], status: "success" });
        // Every part of the window has landed after this.
        await sleep.sleep(TimeSpan.seconds(1));
        expect(state()).toEqual({
          samples: [2, 4],
          timed: false,
          status: "success",
          timeStatus: "error",
        });
      } finally {
        sub.close();
        await feed.close();
      }
    },
  );

  it("should name the refused time after a pan to where no samples are", async () => {
    const feed = caller.openFeed();
    const { key } = calcs[0];
    const { start } = window;
    // The view moves inside the window. The samples stay in it.
    const request = (offset: TimeSpan) => ({
      keys: [key],
      window: staticWindow(
        new TimeRange(start.sub(TimeSpan.hours(1)), start.add(TimeSpan.minutes(5))),
      ),
      limit: {
        variant: "points" as const,
        count: 1000,
        aggregation: "min_max" as const,
        view: new TimeRange(
          start.sub(offset),
          start.sub(offset).add(TimeSpan.minutes(1)),
        ),
      },
    });
    const sub = feed.subscribe(request(TimeSpan.ZERO));
    const state = () => {
      const { series, time, timeStatus, status } = sub.value(key);
      return {
        samples: Array.from(series),
        timed: time != null,
        status: status.variant,
        timeStatus: timeStatus?.variant,
      };
    };
    const refused = {
      samples: [2, 4],
      timed: false,
      status: "success",
      timeStatus: "error",
    };
    try {
      await expect.poll(state, POLL).toEqual(refused);
      sub.update(request(TimeSpan.seconds(50)));
      state();
      // The tiles of the new view have landed after this.
      await sleep.sleep(TimeSpan.seconds(1));
      expect(state()).toEqual(refused);
    } finally {
      sub.close();
      await feed.close();
    }
  });

  it("should give the samples of both axes", async () => {
    const feed = caller.openFeed();
    const sub = feed.subscribe({
      keys: calcs.map(({ key }) => key),
      window: staticWindow(window),
      limit: { variant: "points", count: 1000, aggregation: "decimate" },
    });
    try {
      await expect
        .poll(
          () =>
            calcs.map(({ key }) => ({
              variant: sub.value(key).status.variant,
              samples: Array.from(sub.value(key).series),
            })),
          POLL,
        )
        .toEqual([
          { variant: "success", samples: [2, 4] },
          { variant: "success", samples: [3, 6] },
        ]);
    } finally {
      sub.close();
      await feed.close();
    }
  });
});
