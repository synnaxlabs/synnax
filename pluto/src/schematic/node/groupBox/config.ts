// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { bounds, xy } from "@synnaxlabs/x";

export const VARIANT = "group_box" as const;

/** PADDING is the gap between an assembly's edge and its members' bounds. */
export const PADDING = 20;

/** TOP_PADDING is the larger gap above the members' bounds of an assembly. */
export const TOP_PADDING = 40;

/** FRAMED_PADDING is the padding of a group with a fill or a border that sets none. */
const FRAMED_PADDING = 16;

/** BORDER_RADIUS is the radius of the corners of a group that sets none. */
export const BORDER_RADIUS = 9;

/** SPACING_BOUNDS are the gaps and the paddings that a person can set, in pixels. */
export const SPACING_BOUNDS: bounds.Bounds = { lower: 0, upper: 200 };

export type Config = schematic.GroupBoxNodeConfig;

/** createConfig returns the config of a new group, with the fields that are given. */
export const createConfig = (fields: Partial<Omit<Config, "variant">> = {}): Config =>
  schematic.groupBoxNodeConfigZ.parse({ ...fields, variant: VARIANT });

/** isConfig returns whether the config is that of a group box. */
export const isConfig = (c: schematic.ElementConfig | undefined): c is Config =>
  c?.variant === VARIANT;

/** isAssembly returns whether the group box holds a tank and its accessories. */
export const isAssembly = (c: schematic.ElementConfig | undefined): boolean =>
  isConfig(c) && c.assembly === true;

/** Container is the config of a group box that a wall makes a container. */
export interface Container extends Config {
  wall: schematic.Wall;
}

/** isContainer returns whether a wall makes the config a container. */
export const isContainer = (c: schematic.ElementConfig | undefined): c is Container =>
  isConfig(c) && c.wall != null;

/**
 * isPlain returns whether the config is that of a plain group, one that is neither a
 * container nor an assembly.
 */
export const isPlain = (c: schematic.ElementConfig | undefined): c is Config =>
  isConfig(c) && !isContainer(c) && !isAssembly(c);

/** LaidOut is the config of a group that places its own parts. */
export interface LaidOut extends Config {
  layout: schematic.GroupLayout;
}

/** isLaidOut returns whether the config is that of a group that places its own parts.
 * Only a plain group does. */
export const isLaidOut = (c: schematic.ElementConfig | undefined): c is LaidOut =>
  isPlain(c) && c.layout != null;

/** evenly returns a padding of the value on all four sides. */
export const evenly = (value: number): schematic.Padding => ({
  top: value,
  right: value,
  bottom: value,
  left: value,
});

export type Side = keyof schematic.Padding;

export const SIDES: readonly Side[] = ["top", "right", "bottom", "left"];

/** withSides returns the padding with the value on the sides. */
export const withSides = (
  padding: schematic.Padding,
  sides: readonly Side[],
  value: number,
): schematic.Padding => {
  const next = { ...padding };
  for (const side of sides) next[side] = value;
  return next;
};

/** paddingOf returns the room between the edge of a group and what it holds. */
export const paddingOf = ({
  assembly,
  fillColor,
  strokeColor,
  padding,
}: Pick<
  Config,
  "assembly" | "fillColor" | "strokeColor" | "padding"
>): schematic.Padding => {
  if (assembly === true) return { ...evenly(PADDING), top: TOP_PADDING };
  return (
    padding ?? evenly(fillColor == null && strokeColor == null ? 0 : FRAMED_PADDING)
  );
};

/** cornerOf returns the position of a group whose parts have their top left at the
 * point. */
export const cornerOf = (config: Config, { x, y }: xy.XY): xy.XY => {
  const { left, top } = paddingOf(config);
  return { x: x - left, y: y - top };
};
