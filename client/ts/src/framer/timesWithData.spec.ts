// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { createTestClient, newStoredChannel, secondsLinspace } from "@/testutil";

const client = createTestClient();

// The time range of samples from the second first to the second last.
const held = (first: number, last: number): TimeRange =>
  new TimeRange(
    TimeStamp.seconds(first),
    TimeStamp.seconds(last).add(TimeSpan.nanoseconds(1)),
  );

describe("timesWithData", () => {
  it("should give a time range for each write, cut to the time range asked for", async () => {
    const ch = await newStoredChannel(client);
    for (const start of [5, 50])
      await client.write(TimeStamp.seconds(start), {
        time: secondsLinspace(start, 3),
        [ch.key]: [1, 2, 3],
      });
    expect(await client.timesWithData(TimeRange.MAX, ch.key)).toEqual([
      held(5, 7),
      held(50, 52),
    ]);
    const after = { start: TimeStamp.seconds(6), end: TimeStamp.seconds(40) };
    expect(await client.timesWithData(after, ch.name)).toEqual([held(6, 7)]);
  });

  it("should take a channel object", async () => {
    const ch = await newStoredChannel(client);
    await client.write(TimeStamp.seconds(5), ch, [1, 2, 3], {
      time: secondsLinspace(5, 3),
    });
    expect(await client.timesWithData(TimeRange.MAX, ch)).toEqual([held(5, 7)]);
  });

  it("should refuse a channel object with no key", async () => {
    const ch = { ...(await newStoredChannel(client)).payload, key: 0 };
    await expect(client.timesWithData(TimeRange.MAX, ch)).rejects.toThrow(
      ValidationError,
    );
  });

  it("should give no time ranges for a channel with no stored samples", async () => {
    const ch = await newStoredChannel(client);
    expect(await client.timesWithData(TimeRange.MAX, ch.key)).toEqual([]);
  });

  it("should refuse a calculated channel", async () => {
    const ch = await newStoredChannel(client);
    const { output } = await client.calculations.create({
      name: id.create(),
      expression: `return ${ch.name} * 2`,
    });
    await expect(client.timesWithData(TimeRange.MAX, output)).rejects.toThrow(
      "key: a calculated channel stores no samples",
    );
  });

  it("should refuse a name that no channel has", async () => {
    await expect(
      client.timesWithData(TimeRange.MAX, "no_such_channel"),
    ).rejects.toThrow(NotFoundError);
  });
});
