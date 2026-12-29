// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type dimensions, xy } from "@synnaxlabs/x";

import { Tube } from "@/schematic/tube";

/** WIDTH is the width of an immersion coil at a scale of 1. */
export const WIDTH = 125;

/** HEIGHT is the height of an immersion coil at a scale of 1. */
export const HEIGHT = 128;

/** MIN_SCALE is the least scale of a coil: a turn still fits beside the widest pipe. */
export const MIN_SCALE =
  (2 * (Tube.SMALL + Tube.WALL) + Math.max(...Tube.WIDTHS)) / HEIGHT;

// HEIGHT_SHARE is the share of a tank's height that its coil fills.
const HEIGHT_SHARE = 0.8;

const MIN_WIDTH = Math.ceil(WIDTH * MIN_SCALE);

type Shape = schematic.TankNodeConfig["shape"];

/** MIN_TANK_HEIGHT is the least height of a tank that holds a coil. */
export const MIN_TANK_HEIGHT = Math.ceil((HEIGHT * MIN_SCALE) / HEIGHT_SHARE);

/** minTankWidth returns the least width of a tank of the shape that holds a coil. */
export const minTankWidth = (shape: Shape): number =>
  shape === "sphere" ? Math.max(MIN_WIDTH, MIN_TANK_HEIGHT) : MIN_WIDTH;

/** fits returns whether the tank is large enough to hold a coil. */
export const fits = ({
  dimensions: { width, height },
  shape,
}: schematic.TankNodeConfig): boolean =>
  width >= minTankWidth(shape) && height >= MIN_TANK_HEIGHT;

/** growTank returns the dimensions, grown where a tank needs more to hold a coil. */
export const growTank = (
  { width, height }: dimensions.Dimensions,
  shape: Shape,
): dimensions.Dimensions => ({
  width: Math.max(width, minTankWidth(shape)),
  height: Math.max(height, MIN_TANK_HEIGHT),
});

/**
 * placeIn returns the position and scale of the coil of a tank: its two ports span the
 * tank, with a turn clear of both heads.
 */
export const placeIn = (
  position: xy.XY,
  { width, height }: dimensions.Dimensions,
): { position: xy.XY; scale: number } => {
  const scale = Math.min(width / WIDTH, (height * HEIGHT_SHARE) / HEIGHT);
  return {
    scale,
    position: xy.translate(position, {
      x: (width - scale * WIDTH) / 2,
      y: (height - scale * HEIGHT) / 2,
    }),
  };
};
