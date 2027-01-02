// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, table } from "@synnaxlabs/client";
import { Table } from "@synnaxlabs/pluto";
import { color as xColor, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { Category } from "@/feature/table/category";

const RED: color.Ref = { type: "fixed", value: [255, 0, 0, 255] };

type Fields<V extends Table.Cell.Variant> = Partial<Table.Cell.ConfigOf<V>>;

const create = <V extends Table.Cell.Variant>(
  variant: V,
  fields: Fields<V> = {},
): Table.Cell.ConfigOf<V> => ({ ...Table.Cell.defaultConfig(variant), ...fields });

const PSI = 1;
const BAR = 2;
const CELSIUS = 4;
const FAHRENHEIT = 5;
const DELETED = 6;
const UNITS = new Map([
  [PSI, "psi"],
  [BAR, "bar"],
  [CELSIUS, "°C"],
  [FAHRENHEIT, "°F"],
]);

const createWithRedline = (fields: Fields<"readout"> = {}) =>
  create("readout", {
    redline: xColor.scaleZ.parse({
      bands: [{ key: "high", threshold: 800, color: "#FF0000" }],
    }),
    ...fields,
  });

const paste = (
  source: Table.Cell.Config,
  target: Table.Cell.Config,
  keys: Category.Key[],
) =>
  Category.paste(source, target, keys, (key) =>
    key === DELETED ? undefined : (UNITS.get(key) ?? ""),
  );

describe("Category", () => {
  describe("applies", () => {
    it.each<[Category.Key, Table.Cell.Variant, Table.Cell.Variant, boolean]>([
      ["style", "text", "button", true],
      ["telemetry", "readout", "readout", true],
      ["telemetry", "readout", "text", false],
      ["redline", "readout", "readout", true],
      ["redline", "readout", "setpoint", false],
      ["control", "button", "button", true],
      ["control", "text", "button", false],
    ])("should tell whether %s goes from a %s to a %s", (key, from, to, expected) => {
      expect(Category.applies(create(from), create(to), key)).toBe(expected);
    });
  });

  describe("paste", () => {
    it("should paste the look of text and keep the words", () => {
      const source = create("text", {
        value: "Tank",
        textStyle: { type: "fixed", size: 21, weight: 700 },
        textColor: RED,
      });
      const target = create("text", { value: "Valve" });
      expect(paste(source, target, ["style"])).toMatchObject({
        value: "Valve",
        textStyle: { type: "fixed", size: 21, weight: 700 },
        textColor: RED,
      });
    });

    it("should clear a color that the source leaves on Auto", () => {
      const target = create("text", { textColor: RED });
      const { textColor } = paste(create("text"), target, [
        "style",
      ]) as Table.Cell.ConfigOf<"text">;
      expect(textColor).toBeUndefined();
    });

    describe("a redline", () => {
      const pasted = (source: Fields<"readout">, target: Fields<"readout">) => {
        const next = paste(createWithRedline(source), create("readout", target), [
          "redline",
        ]);
        return (next as Table.Cell.ConfigOf<"readout">).redline.bands[0].threshold;
      };

      it("should convert to the unit of the target channel", () => {
        expect(pasted({ channel: PSI }, { channel: BAR })).toBeCloseTo(55.158, 3);
      });

      it("should convert between the units that the two cells show", () => {
        const source = { channel: PSI, units: "bar" };
        expect(pasted(source, { channel: BAR })).toBe(800);
        expect(pasted(source, { channel: PSI })).toBeCloseTo(11603.019, 3);
      });

      it.each([
        ["the target has no unit", PSI, 3],
        ["the source is deleted and the target has no unit", DELETED, 3],
        ["the target is deleted and the source has no unit", 3, DELETED],
      ])("should keep its numbers when the channel of %s", (_, source, target) => {
        expect(pasted({ channel: source }, { channel: target })).toBe(800);
      });

      it.each([
        ["a copied cell", DELETED, BAR],
        ["a cell you paste onto", PSI, DELETED],
      ])("should refuse when the channel of %s is deleted", (cell, source, target) => {
        expect(() => pasted({ channel: source }, { channel: target })).toThrow(
          `The channel of ${cell} is deleted`,
        );
      });

      it("should not change the units of the target", () => {
        const next = paste(
          createWithRedline({ channel: PSI, units: "bar" }),
          create("readout", { channel: BAR, units: "kPa" }),
          ["redline", "telemetry"],
        );
        expect(next).toMatchObject({ units: "kPa" });
      });
    });

    describe("a step", () => {
      const pasted = (source: Fields<"setpoint">, target: Fields<"setpoint">) =>
        paste(create("setpoint", source), create("setpoint", target), ["control"]);

      it("should convert to the unit of the target by the ratio alone", () => {
        expect(
          pasted({ step: 5, commandChannel: CELSIUS }, { commandChannel: FAHRENHEIT }),
        ).toMatchObject({ step: 9, units: "" });
      });

      it("should clear when the source has none", () => {
        const next = pasted({}, { step: 5 }) as Table.Cell.ConfigOf<"setpoint">;
        expect(next.step).toBeUndefined();
      });
    });

    it.each<[string, Table.Cell.Config, Category.Key]>([
      ["a redline that is not pasted", createWithRedline(), "style"],
      ["an empty redline", create("readout"), "redline"],
      ["a step that is not pasted", create("setpoint", { step: 5 }), "style"],
      ["no step", create("setpoint"), "control"],
    ])("should not read the unit of a channel for %s", (_, source, category) => {
      const unitOf = vi.fn(() => "");
      Category.paste(source, create(source.variant), [category], unitOf);
      expect(unitOf).not.toHaveBeenCalled();
    });

    it("should paste a sparkline and keep the channels of the target", () => {
      const base = create("readout").sparkline;
      const source = create("readout", {
        sparkline: { ...base, visible: true, channels: [1] },
      });
      const target = create("readout", { sparkline: { ...base, channels: [2] } });
      expect(paste(source, target, ["style"])).toMatchObject({
        sparkline: { ...source.sparkline, channels: [2] },
      });
    });

    it("should paste the number format and keep what the target reads", () => {
      const source = create("readout", {
        channel: 1,
        units: "psi",
        precision: 4,
        rollingAverage: 5,
      });
      const target = create("readout", { channel: 2, units: "K" });
      expect(paste(source, target, ["telemetry"])).toMatchObject({
        channel: 2,
        units: "K",
        precision: 4,
        rollingAverage: 5,
      });
    });

    it("should paste the staleness with the telemetry, as its tab groups it", () => {
      const stalenessTimeout = TimeSpan.seconds(9).nanoseconds;
      const source = create("readout", { stalenessTimeout });
      const target = create("readout");
      expect(paste(source, target, ["style"])).toEqual(table.cellConfigZ.parse(target));
      expect(paste(source, target, ["telemetry"])).toMatchObject({
        stalenessTimeout,
      });
    });

    it("should paste only the categories it gets", () => {
      const source = create("readout", { precision: 4, textColor: RED });
      const pasted = paste(source, create("readout"), ["style"]);
      expect(pasted).toMatchObject({ textColor: RED });
      expect(pasted).not.toMatchObject({ precision: 4 });
    });

    it("should never change the type or the channels of a control", () => {
      const source = create("button", {
        commandChannel: 1,
        stateChannel: 3,
        onClickDelay: 500,
        confirmRequired: true,
      });
      const target = create("button", {
        commandChannel: 2,
        stateChannel: 4,
        label: "Open",
      });
      expect(paste(source, target, Category.KEYS)).toMatchObject({
        variant: "button",
        commandChannel: 2,
        stateChannel: 4,
        label: "Open",
        onClickDelay: 500,
        confirmRequired: true,
      });
    });

    it("should leave a target that shares no field as it was", () => {
      const target = create("setpoint", { units: "K" });
      const { redline } = create("readout");
      const source = create("readout", { redline: { ...redline, smooth: true } });
      expect(paste(source, target, ["redline"])).toEqual(
        table.cellConfigZ.parse(target),
      );
    });
  });
});
