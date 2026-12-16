// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

import { Tube } from "@/schematic/tube";

/** JACKET_GAP is the distance between a jacket and the vessel inside it. */
export const JACKET_GAP = 16;

export const COIL_WIDTH = 125;
export const COIL_HEIGHT = 128;
export const COIL_HEIGHT_RATIO = 0.8;
export const COIL_MIN_SCALE =
  (2 * (Tube.SMALL + Tube.WALL) + Math.max(...Tube.WIDTHS)) / COIL_HEIGHT;
const COIL_MIN_WIDTH = Math.ceil(COIL_WIDTH * COIL_MIN_SCALE);
export const COIL_MIN_HEIGHT = Math.ceil(
  (COIL_HEIGHT * COIL_MIN_SCALE) / COIL_HEIGHT_RATIO,
);

export const coilMinWidth = (shape: schematic.TankNodeConfig["shape"]): number =>
  shape === "sphere" ? Math.max(COIL_MIN_WIDTH, COIL_MIN_HEIGHT) : COIL_MIN_WIDTH;

export const fitsCoil = ({
  dimensions: { width, height },
  shape,
}: schematic.TankNodeConfig): boolean =>
  width >= coilMinWidth(shape) && height >= COIL_MIN_HEIGHT;

export const fitCoil = (
  { width, height }: schematic.TankNodeConfig["dimensions"],
  shape: schematic.TankNodeConfig["shape"],
) => ({
  width: Math.max(width, coilMinWidth(shape)),
  height: Math.max(height, COIL_MIN_HEIGHT),
});

export type Tank = schematic.Node & { config: schematic.TankNodeConfig };

export const jacketOf = ({ position, config }: Tank, coverage: number) => {
  const { width, height } = config.dimensions;
  const covered = (height * coverage) / 100;
  return {
    position: xy.translate(position, { x: -JACKET_GAP, y: height - covered }),
    dimensions: { width: width + 2 * JACKET_GAP, height: covered + JACKET_GAP },
    shape: config.shape,
    heads: config.heads,
    borderRadius: config.borderRadius,
  };
};

/** The coil's two ports span the tank, with a turn clear of both heads. */
export const coilOf = ({
  position,
  config: {
    dimensions: { width, height },
  },
}: Tank) => {
  const scale = Math.min(
    width / COIL_WIDTH,
    (height * COIL_HEIGHT_RATIO) / COIL_HEIGHT,
  );
  return {
    scale,
    position: xy.translate(position, {
      x: (width - scale * COIL_WIDTH) / 2,
      y: (height - scale * COIL_HEIGHT) / 2,
    }),
  };
};
