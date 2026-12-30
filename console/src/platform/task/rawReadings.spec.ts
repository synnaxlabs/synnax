// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Task } from "@/platform/task";

describe("rawReadings", () => {
  describe("rawChannelName", () => {
    it("should name the raw readings of scaled values without the suffix", () => {
      expect(Task.rawChannelName("tank")).toBe("tank_raw");
      expect(Task.rawChannelName("tank_scaled")).toBe("tank_raw");
      expect(Task.rawChannelName("tank_scaled_2")).toBe("tank_scaled_2_raw");
    });
  });

  describe("unbindRead", () => {
    it("should ask for new channels, and keep whether the input saves readings", () => {
      expect(Task.unbindRead({ channel: 7, raw: { channel: 8 } })).toEqual({
        channel: 0,
        raw: { channel: 0 },
      });
      expect(Task.unbindRead({ channel: 7 })).toEqual({ channel: 0 });
    });
  });
});
