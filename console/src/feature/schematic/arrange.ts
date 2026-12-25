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
import type { direction } from "@synnaxlabs/x";

import { type Operations, useOperations } from "@/feature/schematic/arrangeOperations";

/** A command that moves or turns the symbols of a selection. */
export type Command =
  | "alignLeft"
  | "alignCenter"
  | "alignRight"
  | "alignTop"
  | "alignMiddle"
  | "alignBottom"
  | "spaceAcross"
  | "spaceDown"
  | "rotateRight"
  | "rotateLeft"
  | "rotateEachRight"
  | "rotateEachLeft"
  | "rotateTogetherRight"
  | "rotateTogetherLeft";

/** A command that moves a selection up or down in the order things draw in. */
type OrderCommand = "bringToFront" | "bringForward" | "sendBackward" | "sendToBack";

type FlipCommand = "flipHorizontal" | "flipVertical";

/**
 * A command that the canvas runs: an arrange command, an order change, a flip, or
 * Straighten lines.
 */
export type CanvasCommand = Command | OrderCommand | FlipCommand | "straighten";

const COMMANDS: Record<Command, (op: Operations) => void> = {
  alignLeft: (op) => op.alignTo("left"),
  alignCenter: (op) => op.alignAlong("y"),
  alignRight: (op) => op.alignTo("right"),
  alignTop: (op) => op.alignTo("top"),
  alignMiddle: (op) => op.alignAlong("x"),
  alignBottom: (op) => op.alignTo("bottom"),
  spaceAcross: (op) => op.distribute("x"),
  spaceDown: (op) => op.distribute("y"),
  rotateRight: (op) => op.rotate("clockwise"),
  rotateLeft: (op) => op.rotate("counterclockwise"),
  rotateEachRight: (op) => op.rotateEach("clockwise"),
  rotateEachLeft: (op) => op.rotateEach("counterclockwise"),
  rotateTogetherRight: (op) => op.rotateTogether("clockwise"),
  rotateTogetherLeft: (op) => op.rotateTogether("counterclockwise"),
};

/**
 * @returns a function that runs an arrange command on the given keys of the schematic
 * in scope. The pointed node stays still when it is in the selection.
 */
export const useArrange = (): ((
  command: Command,
  keys: string[],
  pointed?: string | null,
) => void) => {
  const operations = useOperations();
  return (command, keys, pointed) => {
    const op = operations(keys, pointed);
    if (op != null) COMMANDS[command](op);
  };
};

const ORDER_STEPS: Record<OrderCommand, Schematic.Order.Step> = {
  bringToFront: "front",
  bringForward: "forward",
  sendBackward: "backward",
  sendToBack: "back",
};

const FLIP_DIRECTIONS: Record<FlipCommand, direction.Direction> = {
  flipHorizontal: "x",
  flipVertical: "y",
};

const NOTHING_TO_STRAIGHTEN = {
  variant: "info",
  message: "No lines to straighten",
  description:
    "Each line is straight, or its step is too wide, goes around something, or ends at a locked symbol.",
} as const;

const isOrder = (command: CanvasCommand): command is OrderCommand =>
  command in ORDER_STEPS;

const isFlip = (command: CanvasCommand): command is FlipCommand =>
  command in FLIP_DIRECTIONS;

/**
 * @returns a function that runs a canvas command on the given keys of the schematic in
 * scope. Render inside the schematic, since an order change, a flip, and Straighten
 * lines read where things draw. The pointed node stays still when it is in the
 * selection.
 */
export const useCanvasArrange = (): ((
  command: CanvasCommand,
  keys: string[],
  pointed?: string | null,
) => void) => {
  const arrange = useArrange();
  const order = Schematic.useOrder();
  const flip = Schematic.useFlip();
  const straighten = Schematic.useStraighten();
  const addStatus = Status.useAdder();
  return (command, keys, pointed) => {
    if (isOrder(command)) order(keys, ORDER_STEPS[command]);
    else if (isFlip(command)) flip(keys, FLIP_DIRECTIONS[command]);
    else if (command !== "straighten") arrange(command, keys, pointed);
    else if (!straighten(keys)) addStatus(NOTHING_TO_STRAIGHTEN);
  };
};
