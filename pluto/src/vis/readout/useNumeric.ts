// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { Aether } from "@/aether";
import type { command } from "@/vis/command/aether";
import { readout } from "@/vis/readout/aether";

export interface UseNumericProps extends Omit<
  z.input<typeof readout.Numeric.z>,
  | "stale"
  | "received"
  | "width"
  | "groupWidth"
  | "units"
  | "unitsRequired"
  | "wait"
  | "missing"
  | "gutter"
> {
  aetherKey: string;
}

export interface UseNumericReturn {
  width: number;
  /** The width of the host of a group. Undefined without one, or before it draws. */
  groupWidth?: number;
  /**
   * The text that belongs after the number, as the last sample says it. Undefined
   * before a sample arrives, and while an empty value has no placeholder.
   */
  units?: string;
  /**
   * True when the number is not in the unit of its channel, so a host with little room
   * still shows the units.
   */
  unitsRequired: boolean;
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
  /** What the control of the readout shows of the number that it sent. */
  wait: command.WaitPhase;
  /**
   * Why the sparkline has no line after its read: the channel has no samples, or it has
   * only NaN. Undefined before the read ends, and while a line draws.
   */
  missing?: readout.Missing;
  /** The width at the right of the sparkline that its marks take, in pixels. */
  gutter: number;
}

export const useNumeric = ({
  aetherKey,
  ...props
}: UseNumericProps): UseNumericReturn =>
  Aether.useControlled({
    aetherKey,
    type: readout.Numeric.TYPE,
    schema: readout.Numeric.z,
    props,
    select: ({
      width,
      minWidth,
      groupWidth,
      units,
      unitsRequired,
      stale,
      received,
      wait,
      missing,
      gutter,
    }) => ({
      width: width ?? minWidth,
      groupWidth,
      units,
      unitsRequired,
      stale,
      received,
      wait,
      missing,
      gutter,
    }),
  }).reported;
