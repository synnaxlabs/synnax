// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import { DataType } from "@/telem";
import { unit } from "@/unit";

// The Core gives the same answers. The canonical copies live in x/testdata/unit.
const readCases = <T>(file: string): T[] =>
  JSON.parse(
    readFileSync(new URL(`../../../testdata/unit/${file}`, import.meta.url), "utf-8"),
  ) as T[];

interface FindCase {
  name: string;
  text: string;
  symbol: string | null;
}

interface ConvertCase {
  name: string;
  value: number;
  from: string;
  to: string;
  expected: number;
}

interface DifferCase {
  name: string;
  a: string;
  b: string;
  differ: boolean;
}

describe("unit", () => {
  describe("find", () => {
    it.each(readCases<FindCase>("find.json"))(
      "should give the shared answer for $name",
      ({ text, symbol }) => {
        expect(unit.find(text)?.symbol ?? null).toBe(symbol);
      },
    );
  });

  describe("normalize", () => {
    it.each([
      { text: " PSI ", expected: "psi" },
      { text: "pounds per square inch", expected: "psi" },
      { text: " widgets ", expected: "widgets" },
      { text: "", expected: "" },
    ])("should turn '$text' into '$expected'", ({ text, expected }) => {
      expect(unit.normalize(text)).toBe(expected);
    });
  });

  describe("measures", () => {
    it("should take the name of a data type", () => {
      expect(unit.measures("float32")).toBe(true);
      expect(unit.measures("timestamp")).toBe(false);
    });

    it.each([
      DataType.FLOAT32,
      DataType.FLOAT64,
      DataType.INT8,
      DataType.INT64,
      DataType.UINT8,
      DataType.UINT64,
    ])("should be true for %s", (dataType) => {
      expect(unit.measures(dataType)).toBe(true);
    });

    it.each([
      DataType.BOOLEAN,
      DataType.TIMESTAMP,
      DataType.UUID,
      DataType.STRING,
      DataType.JSON,
      DataType.BYTES,
      DataType.VIDEO,
    ])("should be false for %s", (dataType) => {
      expect(unit.measures(dataType)).toBe(false);
    });
  });

  describe("differ", () => {
    it.each(readCases<DifferCase>("differ.json"))(
      "should give the shared answer for $name",
      ({ a, b, differ }) => {
        expect(unit.differ(a, b)).toBe(differ);
        expect(unit.differ(b, a)).toBe(differ);
      },
    );
  });

  describe("Conversion", () => {
    it.each(readCases<ConvertCase>("convert.json"))(
      "should give the exact answer for $name",
      ({ value, from, to, expected }) => {
        expect(unit.Conversion.between(from, to)?.value(value)).toBe(expected);
      },
    );

    it.each([
      [4.2, "bar", "kPa", 420],
      [4.3, "bar", "kPa", 430],
      [33.8, "°F", "°C", 1],
      [1.9999999, "bar", "kPa", 200],
      [118.149979, "K", "°F", -247.000046],
    ])("should give a float32 of %d %s in %s as %d", (value, from, to, expected) => {
      const conversion = unit.Conversion.between(from, to);
      const shown = conversion?.value(Math.fround(value), DataType.FLOAT32);
      expect(Math.fround(shown ?? NaN)).toBe(Math.fround(expected));
    });

    it.each([
      {
        name: "a gauge pressure and one that does not say its zero",
        a: "psig",
        b: "psi",
      },
      { name: "a pressure and a voltage", a: "psi", b: "V" },
      { name: "a unit and text that names none", a: "psi", b: "counts" },
      { name: "a unit and no text", a: "psi", b: "" },
    ])("should not convert between $name", ({ a, b }) => {
      expect(unit.Conversion.between(a, b)).toBeUndefined();
      expect(unit.Conversion.between(b, a)).toBeUndefined();
    });

    it.each([
      ["ft", 3, "in", 36],
      ["°F", 32, "°C", 0],
      ["°F", 33.8, "°C", 1],
      ["°F", 212, "°C", 100],
      ["bar", 0, "psi", 0],
      ["bar", Infinity, "psi", Infinity],
    ])("should give %s %d in %s with no stray digits", (from, value, to, want) => {
      expect(unit.Conversion.between(from, to)?.setting(value)).toBe(want);
    });

    it.each([
      ["psi", "bar"],
      ["bar", "psi"],
      ["°F", "K"],
      ["°C", "°F"],
      ["gpm", "L/min"],
      ["lbf", "kN"],
    ])("should give each setting in %s back after a pass through %s", (from, to) => {
      const conversion = unit.Conversion.between(from, to);
      const back = conversion?.invert();
      const settings = [
        -459.67,
        -40,
        0,
        0.001,
        0.1,
        1 / 8,
        1.013,
        37.5,
        800,
        12345.678,
      ];
      const passed = settings.map((v) => back?.setting(conversion?.setting(v) ?? NaN));
      expect(passed).toEqual(settings);
    });

    it.each([
      ["°C", 5, "°F", 9],
      ["°F", 9, "°C", 5],
      ["°C", 5, "K", 5],
      ["ft", 0.1, "in", 1.2],
      ["psi", 5, "bar", 0.345],
      ["psi", 1, "bar", 0.069],
    ])(
      "should give a difference of %s %d in %s by the ratio alone",
      (from, v, to, w) => {
        expect(unit.Conversion.between(from, to)?.difference(v)).toBe(w);
      },
    );

    it.each([0.1, 1, 2.5, 5, 12.5, 15, 29, 50, 250])(
      "should give a difference of %d back after a pass through another unit",
      (value) => {
        const conversion = unit.Conversion.between("psi", "bar");
        const passed = conversion?.invert().difference(conversion.difference(value));
        expect(passed).toBe(value);
      },
    );

    it.each([
      [4.2, "bar", "psi"],
      [1000.5, "psi", "bar"],
      [25.3, "°C", "K"],
      [70.1, "°F", "°C"],
      [0, "°C", "K"],
    ])("should give %d %s back from a float32 in %s", (value, shown, stored) => {
      const conversion = unit.Conversion.between(shown, stored);
      const sample = Math.fround(conversion?.value(value) ?? NaN);
      const back = conversion?.invert();
      expect(back?.storedSetting(sample, DataType.FLOAT32)).toBe(value);
      expect(back?.setting(sample)).not.toBe(value);
    });

    it.each([
      ["psi", "bar"],
      ["K", "°C"],
    ])("should give a float32 in %s a number in %s that stores as it", (from, to) => {
      const conversion = unit.Conversion.between(from, to);
      const back = conversion?.invert();
      const samples = Array.from({ length: 1000 }, (_, i) => Math.fround(i * 1.37));
      const stored = samples.map((sample) => {
        const shown = conversion?.storedSetting(sample, DataType.FLOAT32) ?? NaN;
        return Math.fround(back?.value(shown) ?? NaN);
      });
      expect(stored).toEqual(samples);
    });

    it.each([
      [10, "bar", "psi", 145],
      [6.9, "bar", "psi", 100],
      [298, "K", "°C", 25],
      [0, "bar", "psi", 0],
      [-40, "°F", "°C", -40],
    ])(
      "should give %d %s back from a whole number of %s",
      (value, shown, stored, n) => {
        const conversion = unit.Conversion.between(stored, shown);
        expect(conversion?.storedSetting(n, DataType.INT32)).toBe(value);
      },
    );

    it.each([
      [14.5, "psi", "bar", 1],
      [43.5, "psi", "bar", 3],
      [11, "lb", "kg", 5],
      [145, "psi", "MPa", 1],
      [0, "°C", "K", 273],
    ])(
      "should give %d %s, near what a coarse whole number of %s holds",
      (value, shown, stored, n) => {
        const conversion = unit.Conversion.between(stored, shown);
        expect(conversion?.storedSetting(n, DataType.INT32)).toBe(value);
      },
    );

    it("should give a whole number a setting that stores as it", () => {
      const conversion = unit.Conversion.between("psi", "bar");
      const samples = Array.from({ length: 1000 }, (_, i) => i - 500);
      const stored = samples.map((sample) => {
        const shown = conversion?.storedSetting(sample, DataType.INT16) ?? NaN;
        return Math.round(conversion?.invert().value(shown) ?? NaN);
      });
      expect(stored.map((v) => v + 0)).toEqual(samples);
    });

    it("should give a float64 the setting that a person set", () => {
      const conversion = unit.Conversion.between("bar", "psi");
      const sample = conversion?.value(0.1) ?? NaN;
      expect(conversion?.invert().storedSetting(sample, DataType.FLOAT64)).toBe(0.1);
    });

    it("should give a line with its slope and its offset", () => {
      const conversion = unit.Conversion.between("°C", "°F");
      expect(conversion?.slope).toBeCloseTo(1.8, 12);
      expect(conversion?.offset).toBeCloseTo(32, 12);
    });

    it("should convert back with its inverse", () => {
      const inverse = unit.Conversion.between("psi", "bar")?.invert();
      expect(inverse?.value(1)).toBe(unit.Conversion.between("bar", "psi")?.value(1));
    });

    it("should change no value between two units of one size", () => {
      expect(unit.Conversion.between("hPa", "mbar")?.value(0.1)).toBe(0.1);
    });
  });

  describe("show", () => {
    it("should show the recorded unit when the screen asks for none", () => {
      expect(unit.show("psi", "")).toEqual({ unit: "psi", mismatched: false });
    });

    it("should convert into the unit that the screen asks for", () => {
      const { conversion, ...rest } = unit.show("bar", "psi");
      expect(rest).toEqual({ unit: "psi", mismatched: false });
      expect(conversion?.value(1)).toBeCloseTo(14.5037738, 6);
    });

    it("should not convert when both texts name one unit", () => {
      expect(unit.show("psi", "PSI")).toEqual({ unit: "PSI", mismatched: false });
    });

    it.each([
      { name: "the unit is not known", recorded: "", asked: "psi" },
      { name: "the text names no unit", recorded: "psi", asked: "of propellant" },
      { name: "people use one unit for the other", recorded: "psi", asked: "psig" },
    ])("should show the text as a suffix when $name", ({ recorded, asked }) => {
      expect(unit.show(recorded, asked)).toEqual({ unit: asked, mismatched: false });
    });

    it.each([
      { name: "two kinds", recorded: "V", asked: "psi" },
      { name: "text that names no unit", recorded: "counts", asked: "psi" },
    ])("should keep the recorded unit of $name", ({ recorded, asked }) => {
      expect(unit.show(recorded, asked)).toEqual({ unit: recorded, mismatched: true });
    });
  });
});
