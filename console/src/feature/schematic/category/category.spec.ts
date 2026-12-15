// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, schematic } from "@synnaxlabs/client";
import { Schematic } from "@synnaxlabs/pluto";
import { describe, expect, it } from "vitest";

import { Category } from "@/feature/schematic/category";

const RED: color.Ref = { type: "fixed", value: [255, 0, 0, 255] };
const BLUE: color.Ref = { type: "fixed", value: [0, 0, 255, 255] };

const createValve = (): Schematic.ElementConfig => ({
  ...Schematic.Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
  }),
  color: RED,
  scale: 1.5,
  label: {
    label: "V-1",
    level: "h3",
    orientation: "bottom",
    direction: "x",
    maxInlineSize: 120,
    align: "center",
  },
});

const createPipe = (): Schematic.ElementConfig =>
  schematic.elementConfigZ.parse({
    variant: "pipe",
    label: { text: "N2", level: "small", positions: [] },
  });

const createValue = (precision: number): Schematic.ElementConfig => ({
  ...Schematic.Node.createConfig({ variant: "value" }),
  channel: 7,
  precision,
});

describe("Category", () => {
  describe("paste", () => {
    it("should give a pipe the main color of a symbol", () => {
      expect(Category.paste(createValve(), createPipe(), ["style"])).toMatchObject({
        variant: "pipe",
        strokeColor: RED,
      });
    });

    it("should give a line the type and width of another line", () => {
      const source = schematic.elementConfigZ.parse({
        variant: "data",
        strokeWidth: 4,
      });
      expect(Category.paste(source, createPipe(), ["style"])).toMatchObject({
        variant: "data",
        strokeWidth: 4,
      });
    });

    it("should paste a symbol size only onto the same kind of symbol", () => {
      const pump = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "pump" },
      });
      expect(Category.paste(createValve(), pump, ["style"])).toMatchObject({
        scale: 1.5,
      });
      expect(
        Category.paste(createValve(), createValue(2), ["style"]),
      ).not.toHaveProperty("scale");
    });

    it("should paste a tank's shape and heads onto a tank, and turn its box", () => {
      const source = {
        ...Schematic.Node.createConfig({ variant: "tank" }),
        shape: "horizontal" as const,
        heads: "dished" as const,
        dimensions: { width: 200, height: 125 },
      };
      const target = {
        ...Schematic.Node.createConfig({ variant: "tank" }),
        dimensions: { width: 100, height: 160 },
      };
      expect(Category.paste(source, target, ["style"])).toMatchObject({
        shape: "horizontal",
        heads: "dished",
        dimensions: { width: 160, height: 100 },
      });
    });

    it("should square the box of a tank that a sphere's shape pastes onto", () => {
      const source = {
        ...Schematic.Node.createConfig({ variant: "tank" }),
        shape: "sphere" as const,
        dimensions: { width: 125, height: 125 },
      };
      const target = {
        ...Schematic.Node.createConfig({ variant: "tank" }),
        dimensions: { width: 100, height: 160 },
      };
      expect(Category.paste(source, target, ["style"])).toMatchObject({
        shape: "sphere",
        dimensions: { width: 100, height: 100 },
      });
    });

    it("should paste a tank's supports onto a tank", () => {
      const source = {
        ...Schematic.Node.createConfig({ variant: "tank" }),
        supports: "legs" as const,
      };
      const target = Schematic.Node.createConfig({ variant: "tank" });
      expect(Category.paste(source, target, ["style"])).toMatchObject({
        supports: "legs",
      });
    });

    it("should paste the pipe ends of a symbol onto a tank", () => {
      const source = { ...createValve(), ends: "welded" as const };
      const tank = Schematic.Node.createConfig({ variant: "tank" });
      expect(Category.paste(source, tank, ["style"])).toMatchObject({
        variant: "tank",
        ends: "welded",
      });
    });

    it("should remove the pipe ends of a target when the source takes the schematic's", () => {
      const target = {
        ...Schematic.Node.createConfig({ variant: "tank" }),
        ends: "flanged" as const,
      };
      expect(Category.paste(createValve(), target, ["style"])).not.toHaveProperty(
        "ends",
      );
    });

    it("should keep a symbol's pipe ends on a paste from a line part", () => {
      const flange = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "flange" },
      });
      const target = { ...createValve(), ends: "welded" as const };
      expect(Category.paste(flange, target, ["style"])).toMatchObject({
        ends: "welded",
      });
    });

    it("should paste no pipe ends onto a line part", () => {
      const flange = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "flange" },
      });
      const source = { ...createValve(), ends: "welded" as const };
      expect(Category.paste(source, flange, ["style"])).not.toHaveProperty("ends");
    });

    it("should paste the look of a symbol label and keep its text", () => {
      const pump = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "pump" },
        label: { label: "P-1" },
      });
      expect(Category.paste(createValve(), pump, ["label"])).toMatchObject({
        label: { label: "P-1", level: "h3", orientation: "bottom", maxInlineSize: 120 },
      });
    });

    it("should keep a label above a valve when a bubble's label inside it pastes", () => {
      const bubble = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "instrument_bubble" },
        label: { label: "PT-1", orientation: "center" },
      });
      expect(Category.paste(bubble, createValve(), ["label"])).toMatchObject({
        label: { label: "V-1", orientation: "top" },
      });
    });

    it("should paste only the size of a label onto a line", () => {
      expect(Category.paste(createValve(), createPipe(), ["label"])).toMatchObject({
        label: { text: "N2", level: "h3", positions: [] },
      });
    });

    it("should paste the number format and keep the channel", () => {
      const target = { ...createValue(2), channel: 9 };
      expect(Category.paste(createValue(5), target, ["telemetry"])).toMatchObject({
        precision: 5,
        channel: 9,
      });
    });

    it("should paste the main color onto a main color that the source has as a second color", () => {
      const box = {
        ...Schematic.Node.createConfig({ variant: "box" }),
        strokeColor: RED,
      };
      const button = Schematic.Node.createConfig({ variant: "button" });
      expect(Category.paste(box, button, ["style"])).toMatchObject({ fillColor: RED });
    });

    it("should keep a second color that has the name of the source's main color", () => {
      const button = {
        ...Schematic.Node.createConfig({ variant: "button" }),
        fillColor: RED,
      };
      const box = {
        ...Schematic.Node.createConfig({ variant: "box" }),
        fillColor: BLUE,
      };
      expect(Category.paste(button, box, ["style"])).toMatchObject({
        strokeColor: RED,
        fillColor: BLUE,
      });
    });

    it("should remove a field that the source leaves on Auto", () => {
      const source = Schematic.Node.createConfig({ variant: "box" });
      const target = {
        ...Schematic.Node.createConfig({ variant: "box" }),
        fillColor: RED,
      };
      expect(Category.paste(source, target, ["style"])).not.toHaveProperty("fillColor");
    });

    it("should paste the control settings and keep the command channel", () => {
      const source = {
        ...Schematic.Node.createConfig({ variant: "button" }),
        control: schematic.controlStateConfigZ.parse({ hidden: true, authority: 100 }),
      };
      const target = {
        ...Schematic.Node.createConfig({ variant: "button" }),
        commandChannel: 9,
      };
      expect(Category.paste(source, target, ["control"])).toMatchObject({
        control: { hidden: true, authority: 100 },
        commandChannel: 9,
      });
    });

    it("should change only the given categories", () => {
      expect(Category.paste(createValve(), createPipe(), ["label"])).not.toHaveProperty(
        "strokeColor",
      );
    });
  });

  describe("applies", () => {
    it("should list only the categories that change the target", () => {
      expect(
        Category.KEYS.filter((c) => Category.applies(createValve(), createPipe(), c)),
      ).toEqual(["style", "label"]);
    });
  });

  describe("mainColorOf", () => {
    it("should prefer the symbol color, then the stroke, then the fill", () => {
      expect(Category.mainColorOf(createValve())).toBe("color");
      expect(Category.mainColorOf(createPipe())).toBe("strokeColor");
      expect(
        Category.mainColorOf(Schematic.Node.createConfig({ variant: "button" })),
      ).toBe("fillColor");
    });
  });
});
