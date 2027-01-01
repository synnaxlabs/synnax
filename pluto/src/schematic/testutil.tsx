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

/** @returns the handle of spec with the key. */
export const handleOf = (
  spec: schematic.symbol.Spec,
  key: string,
): schematic.symbol.Handle => {
  const handle = spec.handles.find((h) => h.key === key);
  if (handle == null) throw new Error(`expected handle ${key}`);
  return handle;
};

/** @returns the drawing of spec as an SVG document. */
export const parseDrawing = (spec: schematic.symbol.Spec): Document =>
  new DOMParser().parseFromString(spec.drawing.markup, "image/svg+xml");
