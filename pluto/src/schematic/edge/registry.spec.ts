// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";

const STROKES: Array<[Edge.Variant, Edge.Draw]> = [
  ["connection", {}],
  ["capillary", { glyph: "cross" }],
  ["electric", { dashed: true }],
  ["power", { heavy: true }],
  ["data", { glyph: "circle" }],
];

const DRAWN = STROKES.filter(([name]) => name !== "power").map(([variant]) => variant);

describe("Schematic.Edge.isConfig", () => {
  it("should accept an edge config", () => {
    expect(Edge.isConfig(schematic.edgeConfigZ.parse({ variant: "hose" }))).toBe(true);
  });

  it("should reject a node config", () => {
    expect(Edge.isConfig(schematic.nodeConfigZ.parse({ variant: "tank" }))).toBe(false);
  });
});

describe("edge registry", () => {
  it.each(STROKES)("should draw a %s as a stroke", (variant, draw) => {
    expect(Edge.REGISTRY[variant].draw).toEqual(draw);
  });

  it.each([
    ["pipe", "tube"],
    ["pneumatic", "pneumatic"],
    ["hydraulic", "hydraulic"],
    ["vacuum", "vacuum"],
    ["jacketed", "jacketed"],
    ["hose", "hose"],
  ] satisfies Array<[Edge.Variant, Edge.Draw]>)(
    "should draw a %s as a tube",
    (variant, draw) => {
      expect(Edge.REGISTRY[variant].draw).toBe(draw);
      expect(Edge.tubular(Edge.REGISTRY[variant].draw)).toBe(true);
    },
  );

  // Each variant is listed, so a new one must say whether it is a wire.
  const WIRES: Record<Edge.Variant, boolean> = {
    pipe: false,
    vacuum: false,
    power: true,
    electric: true,
    jacketed: false,
    hydraulic: false,
    pneumatic: false,
    data: true,
    connection: false,
    hose: false,
    capillary: false,
  };

  it.each(Object.entries(WIRES))("should mark a %s as a wire: %s", (variant, wire) => {
    expect(Edge.REGISTRY[variant as Edge.Variant].wire === true).toBe(wire);
  });
});

describe("default config", () => {
  it("should leave the color absent so the theme picks it", () => {
    const config = Edge.resolveSpec("pipe").defaultConfig();
    expect(config.variant).toBe("pipe");
    expect(config.segments).toEqual([]);
    expect(config.strokeColor).toBeUndefined();
  });
});

const widthOf = (variant: Edge.Variant, strokeWidth: number): number =>
  Edge.Lines.widthOf(Edge.REGISTRY[variant].draw, strokeWidth);

describe("widthOf", () => {
  it.each(DRAWN)("should be the stroke width for a %s edge", (variant) => {
    expect(widthOf(variant, 6)).toBe(6);
  });

  it("should draw power with a 3 px pen at the default width", () => {
    expect(widthOf("power", 2)).toBe(3);
  });

  it.each([
    "pipe",
    "hose",
    "hydraulic",
    "pneumatic",
    "vacuum",
  ] satisfies Edge.Variant[])("should be the tube width for a %s", (variant) => {
    expect(widthOf(variant, 6)).toBe(Edge.Lines.tubeWidth(6));
  });

  it.each([2, 8, 20])(
    "should be the jacket width for a jacketed edge at %i px",
    (strokeWidth) => {
      const width = widthOf("jacketed", strokeWidth);
      expect(width).toBe(Edge.Lines.jacketWidth(strokeWidth));
      expect(width).toBeGreaterThan(Edge.Lines.tubeWidth(strokeWidth));
    },
  );
});
