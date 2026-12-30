// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, scale, Series, unit } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { convert } from "@/vis/line/aether/convert";

const between = (from: string, to: string): unit.Conversion => {
  const conversion = unit.Conversion.between(from, to);
  if (conversion == null) throw new Error(`${from} does not convert to ${to}`);
  return conversion;
};

const C_TO_F = between("°C", "°F");

const recorded = (units: string): Series =>
  new Series({ data: new Float32Array([1]), unit: units });

describe("convert", () => {
  describe("value", () => {
    it("should convert a value", () => {
      expect(convert.value(100, C_TO_F)).toBeCloseTo(212, 9);
    });
    it("should keep a value with no conversion", () => {
      expect(convert.value(100)).toBe(100);
    });
  });

  describe("bounds", () => {
    it("should convert both ends", () => {
      const { lower, upper } = convert.bounds({ lower: 0, upper: 100 }, C_TO_F);
      expect(lower).toBeCloseTo(32, 9);
      expect(upper).toBeCloseTo(212, 9);
    });
    it("should keep bounds that are not finite", () => {
      expect(convert.bounds(bounds.INVALID, C_TO_F)).toBe(bounds.INVALID);
    });
  });

  describe("scale", () => {
    it("should place a recorded value where the scale puts its converted value", () => {
      const s = scale.Transform.magnify<number>(0.01).translate(0.25);
      const converted = convert.scale(s, C_TO_F);
      for (const v of [-40, 0, 37.5, 100])
        expect(converted.pos(v)).toBeCloseTo(s.pos(C_TO_F.value(v)), 9);
    });
    it("should keep a scale with no conversion", () => {
      const s = scale.Transform.magnify(2);
      expect(convert.scale(s)).toBe(s);
    });
  });

  describe("Converter", () => {
    it("should give series in one unit the same conversion", () => {
      const converter = new convert.Converter("bar");
      const { conversion } = converter.of(recorded("psi"));
      expect(conversion?.value(100)).toBeCloseTo(6.894757, 5);
      expect(converter.of(recorded("psi")).conversion).toBe(conversion);
    });
    it("should tell a series whose unit does not convert", () => {
      expect(new convert.Converter("bar").of(recorded("°C")).mismatched).toBe(true);
    });
    it("should convert from the text that the unit of a series has now", () => {
      const converter = new convert.Converter("kPa");
      expect(converter.of(recorded("psi")).conversion).toBeDefined();
      converter.labels = { 0: "kPa" };
      const shown = converter.of(recorded("psi"));
      expect(shown).toEqual({ unit: "kPa", mismatched: false });
    });
    it("should show every series as recorded for an axis with no unit", () => {
      const shown = new convert.Converter("").of(recorded("psi"));
      expect(shown).toEqual({ unit: "psi", mismatched: false });
    });
  });
});
