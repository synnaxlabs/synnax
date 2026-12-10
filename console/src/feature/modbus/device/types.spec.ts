// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";

describe("Modbus.Device byte order", () => {
  it.each([
    ["ABCD", { swapBytes: false, swapWords: true }],
    ["BADC", { swapBytes: true, swapWords: true }],
    ["CDAB", { swapBytes: false, swapWords: false }],
    ["DCBA", { swapBytes: true, swapWords: false }],
  ] as const)("should map %s to the Driver's swap settings", (order, swaps) => {
    expect(Modbus.Device.swapsOf(order)).toEqual(swaps);
    expect(Modbus.Device.byteOrderOf(swaps)).toBe(order);
  });
});
