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
describe("Check: an XY plot of a caller with no access to the time", () => {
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
