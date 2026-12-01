// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { aiRangeUnits, aoRangeUnits } from "@/feature/ni/task/rangeUnits";
import {
  type AIChannelType,
  type AOChannelType,
  createAIChannel,
  createAOChannel,
  type Scale,
} from "@/feature/ni/task/types";

const psiScale = (): Scale => ({
  type: "linear",
  slope: 1,
  yIntercept: 0,
  preScaledUnits: "Volts",
  scaledUnits: "psi",
});

describe("aiRangeUnits", () => {
  it.each<{ type: AIChannelType; unit: string }>([
    { type: "ai_voltage", unit: "V" },
    { type: "ai_current", unit: "A" },
    { type: "ai_resistance", unit: "Ω" },
    { type: "ai_freq_voltage", unit: "Hz" },
  ])("should convert a $type range to $unit", ({ type, unit }) => {
    expect(aiRangeUnits(createAIChannel(type))).toEqual({ units: unit, unit });
  });

  it("should show a strain range without converting it", () => {
    expect(aiRangeUnits(createAIChannel("ai_strain_gauge"))).toEqual({
      units: "strain",
      unit: undefined,
    });
  });

  it("should show the scaled units of a custom scale without converting them", () => {
    const channel = { ...createAIChannel("ai_voltage"), customScale: psiScale() };
    expect(aiRangeUnits(channel)).toEqual({ units: "psi" });
  });

  it("should show the units field of a channel without converting it", () => {
    expect(aiRangeUnits(createAIChannel("ai_thermocouple"))).not.toHaveProperty("unit");
  });
});

describe("aoRangeUnits", () => {
  it.each<{ type: AOChannelType; unit: string }>([
    { type: "ao_voltage", unit: "V" },
    { type: "ao_current", unit: "A" },
  ])("should convert a $type range to $unit", ({ type, unit }) => {
    expect(aoRangeUnits(createAOChannel(type))).toEqual({ units: unit, unit });
  });

  it.each<AOChannelType>(["ao_voltage", "ao_current"])(
    "should show the scaled units of a custom scale on %s without converting them",
    (type) => {
      const channel = { ...createAOChannel(type), customScale: psiScale() };
      expect(aoRangeUnits(channel)).toEqual({ units: "psi" });
    },
  );
});
