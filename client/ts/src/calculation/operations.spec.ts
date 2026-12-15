// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { calculation } from "@/calculation";
import type { channel } from "@/channel";

describe("fromChannelOperations", () => {
  it.each(["min", "max", "avg"] as const)(
    "should keep the window of a %s operation",
    (type) => {
      const ops: channel.Operation[] = [
        { type, resetChannel: 12, duration: TimeSpan.seconds(5) },
      ];
      expect(calculation.fromChannelOperations(ops)).toEqual([
        { type, reset: 12, duration: TimeSpan.seconds(5) },
      ]);
    },
  );

  it("should leave the reset of a window out when the reset channel is 0", () => {
    const ops: channel.Operation[] = [
      { type: "avg", resetChannel: 0, duration: TimeSpan.seconds(1) },
    ];
    expect(calculation.fromChannelOperations(ops)).toEqual([
      { type: "avg", duration: TimeSpan.seconds(1) },
    ]);
  });

  it("should drop the window of a derivative", () => {
    const ops: channel.Operation[] = [
      { type: "derivative", resetChannel: 12, duration: TimeSpan.seconds(1) },
    ];
    expect(calculation.fromChannelOperations(ops)).toEqual([{ type: "derivative" }]);
  });

  it("should drop a none operation and keep the order of the rest", () => {
    const ops: channel.Operation[] = [
      { type: "max", resetChannel: 0, duration: TimeSpan.ZERO },
      { type: "none", resetChannel: 0, duration: TimeSpan.ZERO },
      { type: "derivative", resetChannel: 0, duration: TimeSpan.ZERO },
    ];
    expect(calculation.fromChannelOperations(ops)).toEqual([
      { type: "max", duration: TimeSpan.ZERO },
      { type: "derivative" },
    ]);
  });
});
