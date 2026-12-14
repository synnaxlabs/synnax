// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { describe, expect, it } from "vitest";

import {
  NI_9211,
  NI_9375,
  OUTPUTS,
  THERMOCOUPLES,
} from "@/components/blog/cdaq/modules";

describe("modules", () => {
  it("should number the NI 9375 pins as the NI pinout does", () => {
    const number = (label: string): number =>
      NI_9375.pins.findIndex((p) => p.label === label) + 1;
    expect(number("DO0")).toBe(10);
    expect(number("DO3")).toBe(13);
    expect(number("DO COM")).toBe(18);
    expect(number("Vsup")).toBe(36);
  });

  it("should put DO COM and Vsup side by side on the bottom row", () => {
    expect(OUTPUTS.common.y).toBe(OUTPUTS.supply.y);
    expect(OUTPUTS.common.x).toBeLessThan(OUTPUTS.supply.x);
    expect(Math.min(...NI_9375.pins.map((p) => p.y))).toBe(OUTPUTS.common.y);
  });

  it("should wire both thermocouples to the top four NI 9211 terminals", () => {
    const wired = [...THERMOCOUPLES.heater, ...THERMOCOUPLES.room];
    expect(wired).toEqual(NI_9211.terminals.slice(0, 4));
  });
});
