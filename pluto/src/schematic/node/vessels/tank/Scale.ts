// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type bounds, primitive, xy } from "@synnaxlabs/x";
import { useEffect } from "react";

import { Lens } from "@/schematic/lens";
import type { Places } from "@/schematic/node/common/places";
import { JACKET_GAP } from "@/schematic/node/vessels/tank/jacket";
import type { Geometry } from "@/schematic/node/vessels/tank/Primitive";
import { telem } from "@/telem/aether";
import { Gauge } from "@/vis/gauge";
import { Readout } from "@/vis/readout";

// The gap from the wall, or from the jacket around it, to the bar of the scale, in px.
const GAP = 5;
// The width of a line that has no tube, in px.
const LINE_WIDTH = 2;

/** Measured is what the canvas reports of a scale. */
export interface Measured {
  /** The width of the widest number, in px, or 0 with no numbers. */
  numberWidth: number;
  offNominal: boolean;
}

/** @returns the room that the scale of a tank takes beside it. */
export const roomOf = (
  side: Places.Scale["side"],
  numberWidth: number,
  jacketed: boolean,
): Places.Scale => ({
  side,
  gap: GAP + (jacketed ? JACKET_GAP : 0),
  width: Gauge.attachedRoom(numberWidth),
});

export interface ScaleProps {
  nodeKey: string;
  position: xy.XY;
  config: schematic.TankNodeConfig;
  geometry: Geometry;
  /** inset is how far inside the tank the liquid starts and ends, in px. */
  inset: number;
  /** gap is the distance from the tank to the scale, in px. */
  gap: number;
  onMeasure: (measured: Measured) => void;
}

/** Scale draws the level of a tank on a slim bar beside it, on the canvas. */
export const Scale = ({
  nodeKey,
  position,
  config,
  geometry,
  inset,
  gap,
  onMeasure,
}: ScaleProps): null => {
  const {
    channel,
    rollingAverage,
    units,
    bounds,
    precision,
    notation,
    stalenessTimeout,
    redline,
    targetChannel,
    scaleSide: side,
    ticksHidden,
    dimensions: { width, height },
  } = config;
  const { unit } = Readout.useUnit(channel, units);
  const covered = geometry.pipes.flatMap((pipe): bounds.Bounds[] => {
    if (pipe.side !== side) return [];
    const half = (pipe.width ?? LINE_WIDTH) / 2;
    const y = pipe.at.y - inset;
    return [{ lower: y - half, upper: y + half }];
  });
  const { numberWidth, offNominal } = Gauge.use({
    aetherKey: `${nodeKey}-scale`,
    position: xy.translate(position, {
      x: side === "left" ? -gap : width + gap,
      y: inset,
    }),
    track: {
      variant: "attached",
      side,
      // A tank shorter than its walls holds no liquid.
      length: Math.max(0, height - 2 * inset),
      covered,
    },
    numbered: !ticksHidden,
    scale: redline,
    faded: Lens.useFaded(nodeKey),
    telem: telem.streamChannelValue({ channel, rollingAverage, units: unit }),
    target: primitive.isZero(targetChannel)
      ? undefined
      : telem.streamChannelValue({ channel: targetChannel, units: unit }),
    bounds,
    units: unit,
    precision,
    notation,
    stalenessTimeout,
  });
  useEffect(
    () => onMeasure({ numberWidth, offNominal }),
    [onMeasure, numberWidth, offNominal],
  );
  return null;
};
