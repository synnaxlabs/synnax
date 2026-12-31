// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, DataType, schematic } from "@synnaxlabs/client";
import { Schematic } from "@synnaxlabs/pluto";
import { border, location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Category } from "@/feature/schematic/category";

const RED: color.Ref = { type: "fixed", value: [255, 0, 0, 255] };
const BLUE: color.Ref = { type: "fixed", value: [0, 0, 255, 255] };

const readoutOf = (config: Schematic.ElementConfig) =>
  "readout" in config ? config.readout : undefined;

/** The look of the label of the valve. */
const LOOK = {
  textStyle: { type: "fixed" as const, size: 21, weight: 700 },
  textColor: RED,
};

const createValve = (): Schematic.ElementConfig => ({
  ...Schematic.Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
  }),
  color: RED,
  scale: 1.5,
  label: {
    text: "V-1",
    hidden: false,
    ...LOOK,
    direction: "x",
    maxInlineSize: 120,
    align: "center",
  },
  places: schematic.placesZ.parse({ items: [{ item: "label", side: "bottom" }] }),
});

const createPipe = (): Schematic.ElementConfig =>
  schematic.elementConfigZ.parse({
    variant: "pipe",
    label: { text: "N2", positions: [] },
  });

const createReadout = (precision: number): Schematic.ElementConfig => ({
  ...Schematic.Node.createConfig({ variant: "readout" }),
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

    it("keeps a flow channel across line kinds and drops unsupported contents", () => {
      const flow = { key: "flow", source: { type: "channel", key: 9 } };
      const target = schematic.edgeConfigZ.parse({
        variant: "pipe",
        states: [flow, { key: "contents", source: { type: "local", value: 1 } }],
      });
      const source = schematic.edgeConfigZ.parse({
        variant: "power",
        states: [
          {
            key: "flow",
            source: { type: "channel", key: 1 },
            bounds: { lower: 0, upper: 8 },
          },
        ],
      });
      expect(Category.paste(source, target, ["style"])).toMatchObject({
        variant: "power",
        states: [flow],
      });
      expect(
        Category.paste(source, target, ["telemetry", "style"], false, {
          dataTypeOf: () => DataType.FLOAT32,
          unitOf: () => "",
          specOf: () => undefined,
        }),
      ).toMatchObject({
        variant: "power",
        states: [{ ...flow, bounds: { lower: 0, upper: 8 } }],
      });
    });

    describe("nominal rate of a line", () => {
      const RATE = 1;
      const RATE_KG = 5;
      const TYPES = new Map([
        [RATE, DataType.FLOAT32],
        [RATE_KG, DataType.FLOAT32],
        [2, DataType.BOOLEAN],
        [3, DataType.UINT8],
      ]);
      const lookup: Category.Lookup = {
        dataTypeOf: (key) => TYPES.get(key),
        unitOf: (key) => ({ [RATE]: "g/s", [RATE_KG]: "kg/s" })[key] ?? "",
        specOf: () => undefined,
      };
      const lineOn = (key: number, upper: number) =>
        schematic.edgeConfigZ.parse({
          variant: "pipe",
          states: [
            {
              key: "flow",
              source: { type: "channel", key },
              bounds: { lower: 0, upper },
            },
          ],
        });

      it.each([
        ["onto", "a boolean line", lineOn(RATE, 20), lineOn(2, 100)],
        ["onto", "a uint8 line", lineOn(RATE, 20), lineOn(3, 100)],
        ["onto", "a line of an unknown type", lineOn(RATE, 20), lineOn(4, 100)],
        ["from", "a boolean line", lineOn(2, 100), lineOn(RATE, 20)],
        ["from", "a uint8 line", lineOn(3, 100), lineOn(RATE, 20)],
        ["from", "a line of an unknown type", lineOn(4, 100), lineOn(RATE, 20)],
      ])("does not paste %s %s", (_, __, source, target) => {
        expect(Category.paste(source, target, ["telemetry"], false, lookup)).toEqual(
          target,
        );
      });

      it("converts between the units of the two channels", () => {
        const source = lineOn(RATE, 2000);
        const target = lineOn(RATE_KG, 100);
        expect(Category.paste(source, target, ["telemetry"], false, lookup)).toEqual(
          lineOn(RATE_KG, 2),
        );
      });

      it("pastes between two lines that show a rate", () => {
        const source = lineOn(RATE, 20);
        const target = lineOn(RATE, 100);
        expect(Category.paste(source, target, ["telemetry"], false, lookup)).toEqual(
          source,
        );
      });
    });

    it("pastes a zero nominal rate without replacing the pump source", () => {
      const bounds = { lower: -1, upper: 0 };
      const pump = (binding: Record<string, unknown>) =>
        schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name: "pump" },
          states: [{ key: "rate", ...binding }],
        });
      const source = { type: "channel", key: 9 };
      const pasted = Category.paste(pump({ bounds }), pump({ source }), ["telemetry"]);
      expect(schematic.symbolNodeConfigZ.parse(pasted).states).toEqual([
        { key: "rate", bounds, source },
      ]);
    });

    it.each([
      ["data", "messages"],
      ["pipe", "flow"],
    ])(
      "does not apply the rate of a %s to a pump or copy its channel",
      (variant, key) => {
        const source = schematic.edgeConfigZ.parse({
          variant,
          states: [
            {
              key,
              source: { type: "channel", key: 1 },
              bounds: { lower: 0, upper: 8 },
            },
          ],
        });
        const target = schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name: "pump" },
        });
        expect(Category.paste(source, target, ["telemetry"])).toEqual(target);
      },
    );

    it("keeps a vacuum line out of color edits", () => {
      const target = schematic.edgeConfigZ.parse({ variant: "vacuum" });
      expect(Category.mainColorOf(target)).toBeUndefined();
      expect(Category.paste(createValve(), target, ["style"])).toEqual(target);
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
        Category.paste(createValve(), createReadout(2), ["style"]),
      ).not.toHaveProperty("scale");
    });

    describe("symbol dimensions", () => {
      const symbol = (
        name: string,
        fields: Partial<schematic.SymbolNodeConfig> = {},
      ): schematic.SymbolNodeConfig =>
        schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name },
          ...fields,
        });

      it("keeps pipe sized fittings out of scale edits and pastes supported lengths", () => {
        const vent = symbol("vent", { scale: 2 });
        const stack = symbol("vent_stack", { scale: 3, stackHeight: 70 });
        expect(Category.paste(vent, stack, ["style"])).toMatchObject({
          scale: 3,
          stackHeight: 70,
        });
        expect(Category.paste(stack, vent, ["style"])).toMatchObject({ scale: 2 });
        expect(Category.paste(stack, symbol("flare_stack"), ["style"])).toMatchObject({
          scale: 3,
          stackHeight: 70,
        });
        const dpt = symbol("differential_pressure_transmitter", {
          mountingHeight: 60,
          portSpacing: 90,
        });
        const pressure = Category.paste(dpt, symbol("pressure_transmitter"), ["style"]);
        expect(pressure).toMatchObject({ mountingHeight: 60 });
        expect(pressure).not.toHaveProperty("portSpacing");
        const paddle = symbol("paddle_agitator", { impellerHeight: 20 });
        expect(
          Category.paste(paddle, symbol("anchor_agitator"), ["style"]),
        ).toMatchObject({ impellerHeight: 20 });
        expect(
          Category.paste(paddle, symbol("propeller_agitator"), ["style"]),
        ).not.toHaveProperty("impellerHeight");
      });

      it("pastes only dimensions that both drawings use in a mixed selection", () => {
        const source = symbol("two_impeller_agitator", {
          shaftLength: 90,
          impellerDiameter: 60,
          impellerSpacing: 25,
        });
        const targets = [
          symbol("two_impeller_agitator"),
          symbol("anchor_agitator"),
          createValve(),
          symbol("humidity_transmitter", { probeDepth: 7 }),
        ];
        const [pair, anchor, valve, probe] = targets.map((target) =>
          Category.paste(source, target, ["style"]),
        );
        expect(pair).toMatchObject({
          shaftLength: 90,
          impellerDiameter: 60,
          impellerSpacing: 25,
        });
        expect(anchor).toMatchObject({ shaftLength: 90, impellerDiameter: 60 });
        expect(anchor).not.toHaveProperty("impellerSpacing");
        expect(valve).not.toHaveProperty("shaftLength");
        expect(valve).not.toHaveProperty("impellerDiameter");
        expect(valve).toMatchObject({ label: { text: "V-1" } });
        expect(probe).toMatchObject({ probeDepth: 7 });
        expect(probe).not.toHaveProperty("shaftLength");
        expect(Category.paste(anchor, pair, ["style"])).toMatchObject({
          impellerSpacing: 25,
        });
      });

      it("pastes probe depth across probe types, including an implicit depth", () => {
        const source = symbol("temperature_transmitter", { probeDepth: 13 });
        const target = symbol("humidity_transmitter", { probeDepth: 8 });
        expect(Category.paste(source, target, ["style"])).toMatchObject({
          probeDepth: 13,
        });
        expect(
          Category.paste(symbol("temperature_transmitter"), target, ["style"]),
        ).not.toHaveProperty("probeDepth");
        expect(Category.paste(source, createValve(), ["style"])).not.toHaveProperty(
          "probeDepth",
        );
      });

      it("copies coil winding only to coils and keeps room for a full turn", () => {
        const source = symbol("immersion_coil", { turns: 3, tubeSize: 2 });
        const other = symbol("immersion_coil");
        expect(Category.paste(source, other, ["style"])).toMatchObject({
          turns: 3,
          tubeSize: 2,
        });
        const valve = Category.paste(source, createValve(), ["style"]);
        expect(valve).not.toHaveProperty("turns");
        expect(valve).not.toHaveProperty("tubeSize");
        expect(
          Category.paste(symbol("valve", { scale: 0.05 }), source, ["style"]),
        ).toMatchObject({ scale: 0.28, turns: 3, tubeSize: 2 });
      });

      it("pastes coil dimensions but leaves a fitted coil at its tank scale", () => {
        const source = symbol("immersion_coil", {
          scale: 3,
          coilDepth: 85,
          coilSpan: 61,
        });
        const target = symbol("immersion_coil", { scale: 1.5 });
        expect(Category.paste(source, target, ["style"], true)).toMatchObject({
          scale: 1.5,
          coilDepth: 85,
          coilSpan: 61,
        });
        expect(Category.paste(source, target, ["style"])).toMatchObject({
          scale: 3,
          coilDepth: 85,
          coilSpan: 61,
        });
      });

      it("pastes coverage only between jackets and preserves each level channel", () => {
        const plain = schematic.tankNodeConfigZ.parse({
          variant: "tank",
          shape: "horizontal",
          borderRadius: border.constructRadius({ x: 8, y: 6 }),
          channel: 7,
        });
        const jacket = schematic.tankNodeConfigZ.parse({
          variant: "tank",
          jacketCoverage: 70,
          channel: 9,
          shape: "vertical",
          borderRadius: border.constructRadius({ x: 3, y: 5 }),
        });
        const second = { ...jacket, jacketCoverage: 80, channel: 11 };
        expect(Category.paste(jacket, second, ["style"])).toMatchObject({
          jacketCoverage: 70,
          channel: 11,
        });
        expect(Category.paste(plain, jacket, ["style"])).toMatchObject({
          jacketCoverage: 70,
          channel: 9,
          shape: jacket.shape,
          dimensions: jacket.dimensions,
          borderRadius: jacket.borderRadius,
        });
        const tank = Category.paste(jacket, plain, ["style"]);
        expect(tank).not.toHaveProperty("jacketCoverage");
        expect(tank).toMatchObject({
          channel: 7,
          shape: "horizontal",
          dimensions: plain.dimensions,
          borderRadius: plain.borderRadius,
        });
      });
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

    describe("readout", () => {
      const builtin = (name: string, readout: schematic.ReadoutConfig = {}) => ({
        ...Schematic.Node.createConfig({
          variant: "symbol",
          spec: { type: "builtin", name },
        }),
        readout,
      });
      it("should paste a hidden readout onto a symbol that hides it by default", () => {
        const source = builtin("valve", { hidden: true });
        const pasted = Category.paste(source, builtin("pump"), ["telemetry"]);
        expect(readoutOf(pasted)).toEqual({});
      });

      it("should show the readout of a light when the source shows its own", () => {
        const pasted = Category.paste(builtin("valve"), builtin("light"), [
          "telemetry",
        ]);
        expect(readoutOf(pasted)).toEqual({ hidden: false });
      });

      it("should clear a choice that is the default of the target", () => {
        const source = builtin("light", { hidden: false });
        const pasted = Category.paste(source, builtin("valve"), ["telemetry"]);
        expect(readoutOf(pasted)).toEqual({});
      });

      it("should hide the readout of a valve when the source hides its own", () => {
        const pasted = Category.paste(builtin("switch"), builtin("valve"), [
          "telemetry",
        ]);
        expect(readoutOf(pasted)).toEqual({ hidden: true });
      });
    });

    it("should keep a valve's readout hidden on a paste from a symbol with none", () => {
      const regulator = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "regulator" },
      });
      const target = { ...createValve(), readout: { hidden: true } };
      expect(Category.paste(regulator, target, ["telemetry"])).toMatchObject({
        readout: { hidden: true },
      });
    });

    describe("readout of a custom symbol", () => {
      const VALVE = "5a3f0b52-6d0e-4a0c-9c55-0d4c7f1f3a01";
      const LAMP = "5a3f0b52-6d0e-4a0c-9c55-0d4c7f1f3a02";
      const lookup: Category.Lookup = {
        dataTypeOf: () => undefined,
        unitOf: () => "",
        specOf: (key) =>
          key === VALVE
            ? Schematic.Node.BUILTINS.get("valve")
            : key === LAMP
              ? { states: [] }
              : undefined,
      };
      const source = { ...createValve(), readout: { hidden: true } };
      const custom = (key: string) =>
        Schematic.Node.createConfig({
          variant: "symbol",
          spec: { type: "custom", key },
        });

      it("should paste onto one with the state of a valve", () => {
        expect(
          Category.paste(source, custom(VALVE), ["telemetry"], false, lookup),
        ).toMatchObject({ readout: { hidden: true } });
      });

      it.each([
        ["with no state", LAMP],
        ["that is not loaded", "5a3f0b52-6d0e-4a0c-9c55-0d4c7f1f3a03"],
      ])("should not paste onto one %s", (_, key) => {
        const pasted = Category.paste(
          source,
          custom(key),
          ["telemetry"],
          false,
          lookup,
        );
        expect(readoutOf(pasted)).toEqual({});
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
        label: { text: "P-1" },
      });
      expect(Category.paste(createValve(), pump, ["label"])).toMatchObject({
        label: { text: "P-1", ...LOOK, maxInlineSize: 120 },
        places: { items: [{ item: "label", side: "bottom" }] },
      });
    });

    it("should clear the places of a valve when a bubble that stores none pastes", () => {
      const bubble = Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "instrument_bubble" },
        label: { text: "PT-1" },
      });
      expect(Category.paste(bubble, createValve(), ["label"])).toMatchObject({
        label: { text: "V-1" },
        places: { items: [], sides: [] },
      });
    });

    const createTurned = (orientation: location.Outer, mirrored = false) =>
      Schematic.Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "valve" },
        orientation,
        mirrored,
      });

    it.each<[string, Schematic.ElementConfig]>([
      ["a valve that faces another way", createTurned("top")],
      ["a mirrored valve", createTurned("left", true)],
      ["a tank, which never turns", Schematic.Node.createConfig({ variant: "tank" })],
    ])("should keep a label on its side of the screen on %s", (_, target) => {
      const valve = createTurned("bottom");
      for (const side of location.OUTER_LOCATIONS) {
        const source = { ...valve, places: Schematic.Node.moveLabel(valve, side) };
        const pasted = Category.paste(source, target, ["label"]);
        if (!("places" in pasted)) throw new Error("the paste has no places");
        expect(Schematic.Node.labelSide(pasted)).toBe(side);
      }
    });

    it("should paste only the text style and color of a label onto a line", () => {
      expect(Category.paste(createValve(), createPipe(), ["label"])).toMatchObject({
        label: { text: "N2", ...LOOK, positions: [] },
      });
    });

    it("should hide the labels of a symbol and a line when a hidden label pastes", () => {
      const valve = createValve();
      if (!("label" in valve)) throw new Error("the valve has no label");
      const source = Schematic.Node.configZ.parse({
        ...valve,
        label: { ...valve.label, hidden: true },
      });
      for (const target of [createValve(), createPipe()])
        expect(Category.paste(source, target, ["label"])).toMatchObject({
          label: { hidden: true },
        });
    });

    it("should paste the number format and keep the channel", () => {
      const target = { ...createReadout(2), channel: 9 };
      expect(Category.paste(createReadout(5), target, ["telemetry"])).toMatchObject({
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
        control: schematic.controlStateConfigZ.parse({ hidden: true }),
      };
      const target = {
        ...Schematic.Node.createConfig({ variant: "button" }),
        commandChannel: 9,
      };
      expect(Category.paste(source, target, ["control"])).toMatchObject({
        control: { hidden: true },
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
      ).toEqual(["style", "label", "telemetry"]);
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
