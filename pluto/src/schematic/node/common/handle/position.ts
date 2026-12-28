// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { location } from "@synnaxlabs/x";
import { Position } from "@xyflow/react";

const ORIENTATION_RF_POSITIONS: Record<
  location.Outer,
  Record<location.Outer, Position>
> = {
  left: {
    left: Position.Left,
    right: Position.Right,
    top: Position.Top,
    bottom: Position.Bottom,
  },
  right: {
    left: Position.Right,
    right: Position.Left,
    top: Position.Bottom,
    bottom: Position.Top,
  },
  top: {
    left: Position.Bottom,
    right: Position.Top,
    top: Position.Left,
    bottom: Position.Right,
  },
  bottom: {
    left: Position.Top,
    right: Position.Bottom,
    top: Position.Right,
    bottom: Position.Left,
  },
};

export const smart = (
  position: location.Outer,
  orientation: location.Outer,
): Position => ORIENTATION_RF_POSITIONS[orientation][position];

export const swap = (position: Position, bypass: boolean = false): Position => {
  if (bypass) return position;
  switch (position) {
    case Position.Left:
      return Position.Right;
    case Position.Right:
      return Position.Left;
    case Position.Top:
      return Position.Bottom;
    case Position.Bottom:
      return Position.Top;
    default:
      return Position.Top;
  }
};

export const adjust = (
  top: number,
  left: number,
  orientation: location.Outer,
  prevent: boolean = false,
): { left: number; top: number } => {
  if (prevent) return { left, top };
  if (orientation === "left") return { top, left };
  if (orientation === "right") return { top: 100 - top, left: 100 - left };
  if (orientation === "top") return { top: 100 - left, left: top };
  return { top: left, left: 100 - top };
};
