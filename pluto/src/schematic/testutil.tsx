// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Menu as SchematicMenu } from "@/schematic/menu";
import { Node } from "@/schematic/node";

/** The menu parts that Pluto owns, in the order of the Console's schematic menu. */
export const PartsMenu = (): ReactElement => (
  <>
    <SchematicMenu.ClipboardItems />
    <SchematicMenu.SelectAllItem />
    <Menu.Divider />
    <SchematicMenu.GroupItems />
    <SchematicMenu.LockItems />
    <SchematicMenu.LineItems />
    <SchematicMenu.SelectConnectedItem />
    <SchematicMenu.SelectSameKindItem />
    <SchematicMenu.ZoomItems />
    <Menu.Divider />
    <SchematicMenu.HistoryItems />
    <Menu.Divider />
    <SchematicMenu.DeleteItem />
  </>
);

// srgb returns a CSS color as the 8-bit sRGB channels that a canvas draws, so that an
// oklch() and an rgb() value compare.
export const srgb = (css: string): number[] => {
  const ctx = new OffscreenCanvas(1, 1).getContext("2d");
  if (ctx == null) throw new Error("no 2D canvas context");
  ctx.fillStyle = css;
  ctx.fillRect(0, 0, 1, 1);
  return [...ctx.getImageData(0, 0, 1, 1).data];
};

/** @returns the spec of the built-in symbol name. */
export const specOf = (name: string): schematic.symbol.Spec => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`expected a spec for ${name}`);
  return spec;
};

/** Expects each handle of spec on the edge of its box or inside it. */
export const expectHandlesInBox = (spec: schematic.symbol.Spec): void => {
  for (const { position } of spec.handles) {
    expect(position.x).toBeGreaterThanOrEqual(0);
    expect(position.x).toBeLessThanOrEqual(1);
    expect(position.y).toBeGreaterThanOrEqual(0);
    expect(position.y).toBeLessThanOrEqual(1);
  }
};

/** Sides are the keys of the handles of a part, each with the side it sits on. */
export type Sides = Array<[key: string, side: string]>;

/**
 * describeSteelParts specifies that each part keeps its handles on their sides and in
 * its box, draws in pixels with strokes that keep their width, and changes no whole
 * drawing.
 */
export const describeSteelParts = (parts: Array<[name: string, sides: Sides]>): void =>
  describe.each(parts)("%s", (name, sides) => {
    it("should keep its handle keys on their sides", () => {
      expect(
        specOf(name).handles.map(({ key, orientation }) => [key, orientation]),
      ).toEqual(sides);
    });

    it("should keep each handle on the edge of its box or inside it", () => {
      expectHandlesInBox(specOf(name));
    });

    it("should draw in pixels, with strokes that keep their width", () => {
      const spec = specOf(name);
      expect(spec.scale).toBe(1);
      expect(spec.strokeScaled).toBe(false);
    });

    it("should change no whole drawing, so its steel keeps its grays", () => {
      expect(specOf(name).looks.filter((l) => l.part == null)).toEqual([]);
    });
  });

/** @returns the definition of the built-in, or undefined for a name with none. */
export const definitionOf = (name: string): Node.Custom.Definition | undefined =>
  Node.definitionOf({ type: "builtin", name });

/** @returns how the built-in draws in the box that it keeps. */
export const sizedOf = (name: string): Node.Custom.Sized => {
  const { spec, draw, frame, ...rest } = definitionOf(name) ?? {};
  if (spec == null || draw == null || frame == null)
    throw new Error(`expected ${name} to keep its box`);
  return { ...rest, spec, draw, frame };
};

/** Expects a line part that fits its pipe, and draws its spec for the default pipe. */
export const expectLinePart = (name: string): void => {
  const { linePart, draw } = definitionOf(name) ?? {};
  expect(linePart).toBe(true);
  const at = (tube: number) => draw?.(new Map([["1", tube]]));
  expect(at(20)?.drawing.markup).not.toBe(at(6)?.drawing.markup);
  expect(at(10)).toEqual(specOf(name));
};

/** @returns the handle of spec with the key. */
export const handleOf = (
  spec: schematic.symbol.Spec,
  key: string,
): schematic.symbol.Handle => {
  const handle = spec.handles.find((h) => h.key === key);
  if (handle == null) throw new Error(`expected handle ${key}`);
  return handle;
};

/** @returns the look of spec with the key. */
export const lookOf = (
  spec: schematic.symbol.Spec,
  key: string,
): schematic.symbol.Look => {
  const look = spec.looks.find((l) => l.key === key);
  if (look == null) throw new Error(`expected a look keyed ${key}`);
  return look;
};

/** @returns the drawing of spec as an SVG document. */
export const parseDrawing = (spec: schematic.symbol.Spec): Document =>
  new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");

/** @returns the condition that holds while state equals value. */
export const equals = (state: string, value: number): schematic.symbol.Condition => ({
  type: "equals",
  state,
  values: [value],
});

/** @returns when each look of spec hides the part with the key. */
export const hiddenWhen = (spec: schematic.symbol.Spec, part: string) =>
  spec.looks.filter((l) => l.part === part && l.hidden === true).map((l) => l.when);

const SWITCH_ENUMERATION = "d396f0f9-46ba-45a3-b9b5-36fc8b610625";

/** The key of the built-in pump enumeration. */
export const PUMP_ENUMERATION = "21709d6c-c7a8-41ca-89d0-6e946236491e";

/** ON and OFF hold while the active state of a symbol is on or off. */
export const ON = equals("active", 1);
export const OFF = equals("active", 0);

/** @returns the active state that a switching symbol reads through the enumeration. */
export const switchState = (
  enumeration: string = SWITCH_ENUMERATION,
): schematic.symbol.State => ({
  type: "enumeration",
  key: "active",
  name: "State",
  enumeration,
  match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
  default: 0,
});

/** @returns the commands that set the active state of a symbol to 0 and to 1. */
export const switchCommands = (
  deactivate: string,
  activate: string,
): schematic.symbol.Command[] => [
  {
    key: "deactivate",
    name: deactivate,
    state: "active",
    value: { type: "fixed", value: 0 },
  },
  {
    key: "activate",
    name: activate,
    state: "active",
    value: { type: "fixed", value: 1 },
  },
];

/** Expects each medium of symbols filled, and each wall stroked, in the node color. */
export const expectMediaInNodeColor = (symbols: readonly string[]): void => {
  for (const name of symbols) {
    const spec = specOf(name);
    const solid = spec.looks.find((l) => l.key === "solid");
    if (solid != null)
      expect({ name, solid }).toEqual({
        name,
        solid: { key: "solid", part: "solid", fill: { type: "node" } },
      });
    const wall = spec.looks.find((l) => l.key === "wall");
    if (wall != null)
      expect({ name, wall }).toEqual({
        name,
        wall: { key: "wall", part: "wall", stroke: { type: "node" } },
      });
  }
};
