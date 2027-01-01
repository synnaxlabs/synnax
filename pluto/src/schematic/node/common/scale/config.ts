// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Color } from "@/color";
import { Text } from "@/text";
import type { Scale } from "@/vis/scale";

/** Stored shape of a live scale indicator, shared by every symbol that renders one. */
export type Config = schematic.ScaleIndicatorConfig;

/** The indicator fields the vis scale draws from. */
export type VisConfig = Pick<
  Config,
  | "bounds"
  | "levelColor"
  | "axisColor"
  | "textStyle"
  | "textColor"
  | "units"
  | "stalenessTimeout"
  | "notation"
  | "precision"
  | "side"
  | "caretSide"
  | "levelHidden"
  | "caretHidden"
  | "scaleHidden"
>;

/** useVisProps translates the stored indicator fields into the vis scale's props. */
export const useVisProps = ({
  levelColor,
  axisColor,
  levelHidden,
  caretHidden,
  scaleHidden,
  bounds,
  textStyle,
  textColor,
  units,
  stalenessTimeout,
  notation,
  precision,
  side,
  caretSide,
}: VisConfig): Omit<Scale.UseProps, "aetherKey" | "box"> & {
  showScale: boolean;
} => {
  const [level, axis] = Color.useValues([levelColor, axisColor]);
  const look = Text.useLook(textStyle, textColor);
  return {
    bounds,
    color: level,
    axisColor: axis,
    look,
    units,
    stalenessTimeout,
    notation,
    precision,
    side,
    caretSide,
    showFill: !levelHidden,
    showCaret: !caretHidden,
    showScale: !scaleHidden,
  };
};
