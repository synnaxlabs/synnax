// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/x";
import type { z } from "zod";

import { Aether } from "@/aether";
import { bands } from "@/vis/bands/aether";
import { gauge } from "@/vis/gauge/aether";

export const attachedRoom = gauge.attachedRoom;
export const dimensionsOf = gauge.dimensionsOf;
export const takesNumbers = gauge.takesNumbers;

export interface UseProps extends Omit<
  z.input<typeof gauge.Gauge.z>,
  "clock" | "numberWidth" | "offNominal" | "scale" | "stale" | "received"
> {
  aetherKey: string;
  scale: color.Scale;
}

export interface UseReturn {
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
  /** Whether the latest value is in a band that has a color and is not normal. */
  offNominal: boolean;
  /** The width of the widest number along the track, in px, or 0 with no numbers. */
  numberWidth: number;
}

/** Draws a gauge on the canvas, and reports what the page shows of its value. */
export const use = ({ aetherKey, ...rest }: UseProps): UseReturn =>
  Aether.useControlled({
    aetherKey,
    type: gauge.Gauge.TYPE,
    schema: gauge.Gauge.z,
    props: { ...rest, clock: bands.clockSource(rest.scale) },
    select: ({ stale, received, offNominal, numberWidth }) => ({
      stale,
      received,
      offNominal,
      numberWidth,
    }),
  }).reported;
