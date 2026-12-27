// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { Schematic } from "@synnaxlabs/pluto";

import type { ArrangeCommand } from "@/feature/schematic/commands";

const ORDER_STEPS = {
  bringToFront: "front",
  bringForward: "forward",
  sendBackward: "backward",
  sendToBack: "back",
} as const;

const FLIP_DIRECTIONS = { flipHorizontal: "x", flipVertical: "y" } as const;

const NOTHING_TO_STRAIGHTEN = {
  variant: "info",
  message: "No lines to straighten",
  description:
    "Each line is straight, or its step is too wide, goes around something, or ends at a locked symbol.",
} as const;

const isIn = <T extends object>(command: PropertyKey, table: T): command is keyof T =>
  command in table;

/**
 * @returns a function that runs an arrange command, or Straighten lines, on the given
 * keys of the schematic in scope. Render inside the schematic, since an order change, a
 * flip, and Straighten lines read where things draw. The pointed node stays still when
 * it is in the selection.
 */
export const useCanvasArrange = (): ((
  command: ArrangeCommand | "straighten",
  keys: string[],
  pointed?: string | null,
) => void) => {
  const arrange = Schematic.useArrange();
  const order = Schematic.useOrder();
  const flip = Schematic.useFlip();
  const straighten = Schematic.useStraighten();
  const addStatus = Status.useAdder();
  return (command, keys, pointed) => {
    if (isIn(command, ORDER_STEPS)) order(keys, ORDER_STEPS[command]);
    else if (isIn(command, FLIP_DIRECTIONS)) flip(keys, FLIP_DIRECTIONS[command]);
    else if (command !== "straighten") arrange(keys, pointed)?.run(command);
    else if (!straighten(keys)) addStatus(NOTHING_TO_STRAIGHTEN);
  };
};
