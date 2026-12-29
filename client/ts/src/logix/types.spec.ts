// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { logix } from "@/logix";

describe("readConfigZ", () => {
  const config = (streamRate: number) => ({
    sampleRate: 1e9,
    streamRate,
    channels: [{ key: "a" }, { key: "b", disabled: true }, { key: "c" }],
  });

  it("should refuse a read that holds more than 100,000,000 samples", () => {
    expect(logix.readConfigZ.safeParse(config(19.9)).error?.issues).toEqual([
      expect.objectContaining({ path: ["sampleRate"] }),
    ]);
  });

  it("should count only the enabled channels", () => {
    expect(logix.readConfigZ.safeParse(config(20)).success).toBe(true);
  });
});

describe("readChannelZ", () => {
  it("should refuse a data type that is not a number", () => {
    const result = logix.readChannelZ.safeParse({ key: "a", dataType: "string" });
    expect(result.error?.issues).toEqual([
      expect.objectContaining({ path: ["dataType"] }),
    ]);
  });
});
