// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { task } from "@/task";

describe("readConfigZ", () => {
  it.each([
    ["neither rate", {}, 10, 5],
    ["a sample rate below the default stream rate", { sampleRate: 2 }, 2, 2],
    ["a sample rate above the default stream rate", { sampleRate: 100 }, 100, 5],
    ["a stream rate above the default sample rate", { streamRate: 80 }, 80, 80],
    ["a stream rate below the default sample rate", { streamRate: 1 }, 10, 1],
    ["equal rates", { sampleRate: 2, streamRate: 2 }, 2, 2],
    ["a stored pair that conflicts", { sampleRate: 2, streamRate: 40 }, 2, 40],
  ])(
    "should move only an absent default for %s",
    (_, rates, sampleRate, streamRate) => {
      expect(task.readConfigZ.parse(rates)).toMatchObject({ sampleRate, streamRate });
    },
  );

  it("should name only the stream rate when it is above 1 GHz", () => {
    const result = task.readConfigZ.safeParse({ streamRate: 2e9 });
    expect(result.error?.issues).toEqual([
      expect.objectContaining({ path: ["streamRate"] }),
    ]);
  });
});

describe("validateReadConfigStreamRate", () => {
  const savedZ = task.readConfigZ.check(task.validateReadConfigStreamRate);

  it("should reject a stream rate above the sample rate", () => {
    expect(savedZ.safeParse({ sampleRate: 2, streamRate: 40 }).error?.issues).toEqual([
      expect.objectContaining({
        path: ["streamRate"],
        message: "Stream rate must be less than or equal to the sample rate",
      }),
    ]);
  });

  it.each([
    ["equal rates", { sampleRate: 2, streamRate: 2 }],
    ["one rate", { sampleRate: 2 }],
  ])("should accept %s", (_, rates) => {
    expect(savedZ.safeParse(rates).success).toBe(true);
  });
});
