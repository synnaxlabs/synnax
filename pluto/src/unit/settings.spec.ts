// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Unit } from "@/unit";

const redline = (threshold: number): color.Scale =>
  color.scaleZ.parse({
    bands: [{ key: "high", threshold, color: "#FF0000" }],
  });

const thresholds = ({ redline: r }: Unit.Settings): number[] | undefined =>
  r?.bands.map(({ threshold }) => threshold);

const BOUNDS = { lower: 0, upper: 1000 };

describe("change", () => {
  it("should convert the range and the redline to the new unit", () => {
    const next = Unit.change(
      { units: "", bounds: BOUNDS, redline: redline(800) },
      "psi",
      "bar",
    );
    expect(next.units).toBe("bar");
    expect(next.bounds?.lower).toBe(0);
    expect(next.bounds?.upper).toBeCloseTo(68.94757, 5);
    expect(thresholds(next)?.[0]).toBeCloseTo(55.158, 3);
  });

  // 5 °C of change is 9 °F of change. The number 5 °C itself is 41 °F.
  it("should convert a step by the ratio of the units alone", () => {
    const celsius = { units: "°C", bounds: { lower: 0, upper: 100 }, step: 5 };
    const fahrenheit = Unit.change(celsius, "°C", "°F");
    expect(fahrenheit).toEqual({
      units: "°F",
      bounds: { lower: 32, upper: 212 },
      step: 9,
    });
    expect(Unit.change(fahrenheit, "°C", "°C")).toEqual(celsius);
  });

  it("should give the same numbers back when the old unit comes back", () => {
    const settings = { units: "", bounds: BOUNDS, redline: redline(800) };
    const bar = Unit.change(settings, "psi", "bar");
    expect(Unit.change(bar, "psi", "")).toEqual(settings);
  });

  it("should convert from the picked unit, not from the unit of the channel", () => {
    const next = Unit.change({ units: "bar", bounds: BOUNDS }, "psi", "kPa");
    expect(next.bounds).toEqual({ lower: 0, upper: 100_000 });
  });

  it("should keep each other field", () => {
    const settings = { units: "bar", bounds: BOUNDS, precision: 3 };
    expect(Unit.change(settings, "psi", "kPa").precision).toBe(3);
  });

  it("should convert from the unit of the channel after a plain suffix", () => {
    const next = Unit.change({ units: "of max", bounds: BOUNDS }, "bar", "kPa");
    expect(next.bounds).toEqual({ lower: 0, upper: 100_000 });
  });

  it.each([
    { name: "the channel has no unit", from: "psi", recorded: "", to: "bar" },
    { name: "the next text names no unit", from: "", recorded: "psi", to: "of max" },
    { name: "both name one unit", from: "", recorded: "psi", to: "psi" },
    { name: "the old unit measures another thing", from: "V", recorded: "psi", to: "" },
  ])("should keep the numbers when $name", ({ from, recorded, to }) => {
    const settings = { units: from, bounds: BOUNDS, redline: redline(800) };
    expect(Unit.change(settings, recorded, to)).toEqual({ ...settings, units: to });
  });
});

describe("carry", () => {
  const settings = { units: "", bounds: BOUNDS, redline: redline(800) };

  it("should convert from the unit of the source to the unit of the target", () => {
    const next = Unit.carry(settings, "bar", { recorded: "psi", units: "kPa" });
    expect(next.bounds).toEqual({ lower: 0, upper: 100_000 });
    expect(thresholds(next)).toEqual([80_000]);
  });

  it("should convert to the unit of the target channel when the target names none", () => {
    const next = Unit.carry({ ...settings, units: "bar" }, "psi", { recorded: "kPa" });
    expect(next.bounds).toEqual({ lower: 0, upper: 100_000 });
  });

  it("should keep the units of the source", () => {
    const next = Unit.carry(settings, "bar", { recorded: "psi", units: "kPa" });
    expect(next.units).toBe("");
  });

  it.each([
    { name: "the source has no unit", recorded: "", target: { recorded: "psi" } },
    { name: "the target has no unit", recorded: "psi", target: { recorded: "" } },
    { name: "they measure two things", recorded: "psi", target: { recorded: "V" } },
  ])("should keep the numbers when $name", ({ recorded, target }) => {
    expect(Unit.carry(settings, recorded, target)).toEqual(settings);
  });
});
