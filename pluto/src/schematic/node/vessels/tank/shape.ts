// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type border, dimensions, xy } from "@synnaxlabs/x";

import { Border } from "@/schematic/node/common/border";
import { Coil } from "@/schematic/node/vessels/coil";

/** down returns a radius turned a quarter turn, as a tank that lies down turns. */
const down = (r: border.Radius): border.Radius => ({
  topLeft: xy.swap(r.bottomLeft),
  topRight: xy.swap(r.topLeft),
  bottomRight: xy.swap(r.topRight),
  bottomLeft: xy.swap(r.bottomRight),
});

/** up returns a radius turned back the quarter turn that down turns it. */
const up = (r: border.Radius): border.Radius => ({
  topLeft: xy.swap(r.topRight),
  topRight: xy.swap(r.bottomRight),
  bottomRight: xy.swap(r.bottomLeft),
  bottomLeft: xy.swap(r.topLeft),
});

const lies = (shape?: schematic.VesselShape): boolean => shape === "horizontal";

/** LEAST is the least width and height of a tank with no coil, in px. */
const LEAST = dimensions.construct(10);

/** leastSize returns the least size of a tank. One with a coil has room for it. */
export const leastSize = (
  shape: schematic.VesselShape | undefined,
  hasCoil: boolean,
): dimensions.Dimensions =>
  hasCoil ? { width: Coil.minTankWidth(shape), height: Coil.MIN_TANK_HEIGHT } : LEAST;

/**
 * turned returns the border radius a tank takes when its shape changes. Laying a tank
 * down or standing it up turns its corners a quarter turn, with heads or not. A sphere
 * keeps the corners of a tank that stands. An absent radius draws the corners of a tank
 * that stands, so a tank that lies down stores its turned radius.
 */
export const turned = (
  radius: border.Radius | undefined,
  from: schematic.VesselShape = "vertical",
  to: schematic.VesselShape = "vertical",
): border.Radius | undefined => {
  if (lies(from) === lies(to)) return radius;
  if (lies(to)) return down(radius ?? Border.DEFAULT_RADIUS);
  return radius == null ? undefined : up(radius);
};

/**
 * vesselBox returns the box a tank takes when its shape changes: a sphere squares its
 * box, and laying a tank down or standing it up turns its box a quarter turn. A tank
 * with no shape stands up.
 */
export const vesselBox = (
  { width, height }: dimensions.Dimensions,
  from: schematic.VesselShape = "vertical",
  to: schematic.VesselShape = "vertical",
): dimensions.Dimensions => {
  if (from === to) return { width, height };
  if (to === "sphere") {
    const side = Math.min(width, height);
    return { width: side, height: side };
  }
  if (from === "sphere") return { width, height };
  return { width: height, height: width };
};
