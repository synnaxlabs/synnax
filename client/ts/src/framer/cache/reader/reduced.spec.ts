// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Reduction, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { reader } from "@/framer/cache/reader";
import { UnexpectedError, Unreachable } from "@/index";

const REQUEST: reader.ReducedRequest = {
  keys: [1],
  range: new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2)),
  pointLimit: 100,
  aggregation: "min_max",
};

describe("createReduced", () => {
  it.each<[string, Partial<reader.ReducedRequest>]>([
    [
      "start",
      { range: new TimeRange(TimeStamp.seconds(1).add(1), TimeStamp.seconds(2)) },
    ],
    [
      "end",
      { range: new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2).add(1)) },
    ],
    ["point limit", { pointLimit: 200 }],
    ["aggregation", { aggregation: "average" }],
  ])("should read requests that differ in their %s apart", async (_, change) => {
    const calls: Array<[TimeRange, channel.Key[], Reduction?]> = [];
    const reduced = reader.createReduced({
      batchDebounce: TimeSpan.milliseconds(5),
      readRemote: async (...args) => {
        calls.push(args);
        return new framer.Frame();
      },
    });
    const other = { ...REQUEST, ...change };
    await Promise.all(
      [REQUEST, { ...REQUEST, keys: [2] }, other].map(
        async (request) => await reduced.read(request),
      ),
    );
    expect(calls).toEqual(
      [{ ...REQUEST, keys: [1, 2] }, other].map(
        ({ range, keys, pointLimit, aggregation }) => [
          range,
          keys,
          { variant: "limit", pointLimit, aggregation },
        ],
      ),
    );
  });

  it("should reject a read that outlasts the deadline with Unreachable", async () => {
    const reduced = reader.createReduced({
      batchDebounce: TimeSpan.ZERO,
      fetchTimeout: TimeSpan.milliseconds(20),
      readRemote: async () => await new Promise(() => {}),
    });
    const read = reduced.read(REQUEST);
    await expect(read).rejects.toSatisfy((e) => Unreachable.matches(e));
    await expect(read).rejects.toThrow("timed out after 20ms");
  });

  it("should reject a read that throws at once", async () => {
    const reduced = reader.createReduced({
      batchDebounce: TimeSpan.ZERO,
      readRemote: () => {
        throw new UnexpectedError("sync failure");
      },
    });
    await expect(reduced.read(REQUEST)).rejects.toThrow("sync failure");
  });
});
