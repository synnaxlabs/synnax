// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { opcua } from "@/opcua";

const sampleRateIssues = (sampleRate: number) =>
  (opcua.readConfigZ.safeParse({ sampleRate }).error?.issues ?? []).filter(
    (issue) => issue.path[0] === "sampleRate",
  );

describe("readConfigZ", () => {
  it("should refuse a sample rate of 0, which the task config rule forbids", () => {
    expect(sampleRateIssues(0)).toHaveLength(1);
  });

  it("should accept a positive sample rate", () => {
    expect(sampleRateIssues(1)).toHaveLength(0);
  });
});

describe("readConfigZ samples per read", () => {
  const MESSAGE =
    "must be at most 100,000,000 times the stream rate, divided by the number of " +
    "channels that are not disabled, or by 1 when there are none";
  const config = (streamRate: number) => ({
    sampleRate: 1e9,
    streamRate,
    channels: [
      { key: "a", nodeID: "ns=2;i=1" },
      { key: "b", nodeID: "ns=2;i=2", disabled: true },
    ],
  });

  it("should refuse a read that holds more than 100,000,000 samples", () => {
    expect(opcua.readConfigZ.safeParse(config(9.9)).error?.issues).toEqual([
      expect.objectContaining({ path: ["sampleRate"], message: MESSAGE }),
    ]);
  });

  it("should count only the enabled channels", () => {
    expect(opcua.readConfigZ.safeParse(config(10)).success).toBe(true);
  });

  it("should not bound a read with a stream rate of 0", () => {
    expect(opcua.readConfigZ.safeParse(config(0)).success).toBe(true);
  });
});

describe("readConfigZ rates", () => {
  it.each([
    ["neither rate", {}, 50, 25],
    ["a sample rate below the default stream rate", { sampleRate: 2 }, 2, 2],
    ["a sample rate above the default stream rate", { sampleRate: 100 }, 100, 25],
    ["a stream rate above the default sample rate", { streamRate: 80 }, 80, 80],
    ["a stream rate below the default sample rate", { streamRate: 1 }, 50, 1],
    ["equal rates", { sampleRate: 2, streamRate: 2 }, 2, 2],
    ["a stored pair that conflicts", { sampleRate: 2, streamRate: 40 }, 2, 40],
  ])(
    "should move only an absent default for %s",
    (_, rates, sampleRate, streamRate) => {
      expect(opcua.readConfigZ.parse(rates)).toMatchObject({ sampleRate, streamRate });
    },
  );
});
