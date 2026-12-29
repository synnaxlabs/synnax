// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { modbus } from "@/modbus";

describe("readConfigZ", () => {
  const config = (streamRate: number) => ({
    sampleRate: 1e9,
    streamRate,
    channels: [
      { type: "coil", key: "a", address: 1 },
      { type: "coil", key: "b", address: 2, disabled: true },
      { type: "coil", key: "c", address: 3 },
    ],
  });

  it("should refuse a read that holds more than 100,000,000 samples", () => {
    expect(modbus.readConfigZ.safeParse(config(19.9)).error?.issues).toEqual([
      expect.objectContaining({ path: ["sampleRate"] }),
    ]);
  });

  it("should count only the enabled channels", () => {
    expect(modbus.readConfigZ.safeParse(config(20)).success).toBe(true);
  });
});
