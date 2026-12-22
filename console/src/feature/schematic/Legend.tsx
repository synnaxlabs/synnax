// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Control, Schematic } from "@synnaxlabs/pluto";
import type { color, sticky } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Session } from "@/session";

// The layers button and the canvas controls stand along the top of the canvas, and the
// open layers panel along its left. The legend leaves 1rem beside them.
const BELOW_CONTROLS = "7rem";
const besidePanel = (width: number): string => `2rem + ${width}px`;

export const Legend = (): ReactElement | null => {
  const key = Schematic.useKey();
  const { visible, position, colors } = Session.Schematic.useSelectLegend();
  const layers = Session.Schematic.useSelectLayers();
  const { isCurrentlyEditable } = Session.Schematic.useSelectEditable();
  const dispatch = Session.useDispatch();
  const handleLegendPositionChange = (position: sticky.XY) =>
    dispatch(Session.Schematic.moveLegend({ key, position }));
  const handleLegendColorsChange = (colors: Record<string, color.Color>) =>
    dispatch(Session.Schematic.setLegendColors({ key, colors }));
  if (!visible) return null;
  let min: Control.LegendProps["min"];
  if (isCurrentlyEditable)
    min = {
      top: BELOW_CONTROLS,
      left: layers.hidden ? undefined : besidePanel(layers.width),
    };
  return (
    <Control.Legend
      position={position}
      onPositionChange={handleLegendPositionChange}
      min={min}
      colors={colors}
      onColorsChange={handleLegendColorsChange}
      allowEntryVisibleChange={false}
    />
  );
};
Legend.displayName = "Schematic.Legend";
