// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, expectTypeOf, it } from "vitest";
import type { z } from "zod";

import { ni } from "@/ni";

const CHANNEL = { type: "ao_func_gen", key: "gen", port: 0 } as const;

describe("aoFuncGenChannelZ", () => {
  it("should accept a positive frequency", () => {
    expect(ni.aoFuncGenChannelZ.parse({ ...CHANNEL, frequency: 12.5 }).frequency).toBe(
      12.5,
    );
  });

  it.each([0, -5])("should reject a frequency of %d", (frequency) => {
    expect(ni.aoFuncGenChannelZ.safeParse({ ...CHANNEL, frequency }).success).toBe(
      false,
    );
  });

  it("should reject a missing frequency", () => {
    expect(ni.aoFuncGenChannelZ.safeParse(CHANNEL).success).toBe(false);
  });
});

describe("minMaxValZ", () => {
  it.each(["minVal", "maxVal"])("should reject the replaced %s key", (key) => {
    const result = ni.aiVoltageChannelZ.safeParse({
      type: "ai_voltage",
      port: 0,
      [key]: 5,
    });
    expect(result.success).toBe(false);
    expect(result.error?.issues).toEqual([
      expect.objectContaining({
        path: [key],
        message: `${key} was replaced by range: set range: { lower, upper }`,
      }),
    ]);
  });

  it("should reject the replaced keys in a counter channel", () => {
    expect(
      ni.ciFrequencyChannelZ.safeParse({ type: "ci_frequency", port: 0, minVal: 1 })
        .success,
    ).toBe(false);
  });

  it("should accept a range on a channel with no device", () => {
    const ch = ni.aiVoltageChannelZ.parse({
      type: "ai_voltage",
      port: 0,
      range: { lower: -10, upper: 10 },
    });
    expect(ch.range).toEqual({ lower: -10, upper: 10 });
    expect(ch.device).toBeUndefined();
  });
});

describe("scaledZ", () => {
  const customScale = { type: "linear", slope: 2, yIntercept: 0 };

  it.each([
    ["an analog input", ni.aiVoltageChannelZ, { type: "ai_voltage", port: 0 }],
    ["a counter input", ni.ciFrequencyChannelZ, { type: "ci_frequency", port: 0 }],
    ["an analog output", ni.aoVoltageChannelZ, { type: "ao_voltage", port: 0 }],
  ])("should reject the replaced customScale key of %s", (_, schema, channel) => {
    expect(schema.safeParse(channel).success).toBe(true);
    const result = schema.safeParse({ ...channel, customScale });
    expect(result.error?.issues).toEqual([
      expect.objectContaining({
        path: ["customScale"],
        message:
          "customScale was replaced by scale: create a scale with " +
          "client.scales.create, and set scale to its key. The range is now in the " +
          "unit of the port.",
      }),
    ]);
  });

  it("should read a scale of null as no scale", () => {
    const channel = { type: "ai_voltage", port: 0, scale: null };
    expect(ni.aiVoltageChannelZ.parse(channel).scale).toBeUndefined();
  });
});

describe("schema types", () => {
  it("should infer the record type from a schema", () => {
    expectTypeOf<
      z.infer<typeof ni.aiVoltageChannelZ>
    >().toEqualTypeOf<ni.AIVoltageChannel>();
    expectTypeOf<z.infer<typeof ni.waveTypeZ>>().toEqualTypeOf<ni.WaveType>();
  });

  it("should keep the types of derived schemas", () => {
    const picked = ni.aiVoltageChannelZ.pick({ key: true, port: true });
    expect(Object.keys(picked.shape)).toEqual(["key", "port"]);
    expectTypeOf<z.infer<typeof picked>>().toEqualTypeOf<
      Pick<ni.AIVoltageChannel, "key" | "port">
    >();
    const partial = ni.aiVoltageChannelZ.partial();
    expect(partial.safeParse({}).success).toBe(true);
    expectTypeOf<z.infer<typeof partial>>().toEqualTypeOf<
      Partial<ni.AIVoltageChannel>
    >();
    const extended = ni.aiVoltageChannelZ.extend({ wave: ni.waveTypeZ });
    type Extended = ni.AIVoltageChannel & { wave: ni.WaveType };
    expect(extended.shape.wave).toBe(ni.waveTypeZ);
    expectTypeOf<z.infer<typeof extended>>().toExtend<Extended>();
    expectTypeOf<Extended>().toExtend<z.infer<typeof extended>>();
    expectTypeOf<z.input<typeof ni.aiVoltageChannelZ>["port"]>().toEqualTypeOf<
      number | undefined
    >();
  });

  it("should type the data of a safe parse as the record", () => {
    const result = ni.aiVoltageChannelZ.safeParse({});
    if (result.success)
      expectTypeOf(result.data).toEqualTypeOf<z.infer<typeof ni.aiVoltageChannelZ>>();
    expectTypeOf(ni.aiVoltageChannelZ.shape.type.value).toEqualTypeOf<"ai_voltage">();
  });

  it("should keep the variants of a union schema", () => {
    expectTypeOf<z.infer<typeof ni.aiChannelZ>>().toEqualTypeOf<ni.AIChannel>();
    expectTypeOf<
      z.infer<(typeof ni.aiChannelZ.options)[number]>["type"]
    >().toEqualTypeOf<ni.AIChannel["type"]>();
  });
});

describe("analogReadConfigZ", () => {
  const config = (streamRate: number) => ({
    sampleRate: 1e9,
    streamRate,
    channels: [
      { type: "ai_voltage", key: "a", port: 0 },
      { type: "ai_temp_builtin", key: "b", disabled: true },
    ],
  });

  it("should refuse a read that holds more than 100,000,000 samples", () => {
    expect(ni.analogReadConfigZ.safeParse(config(9.9)).error?.issues).toEqual([
      expect.objectContaining({ path: ["sampleRate"] }),
    ]);
  });

  it("should count only the enabled channels", () => {
    expect(ni.analogReadConfigZ.safeParse(config(10)).success).toBe(true);
  });
});
