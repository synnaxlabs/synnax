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

// The layers button and the panel stand in the top left corner of the canvas. Each
// distance leaves 1rem beside them. In a narrow pane the legend starts at half, so it
// stays in view and a wide panel can lie under it.
const BESIDE_BUTTON = "7rem";
const besidePanel = (width: number): string => `min(2rem + ${width}px, 50%)`;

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
  let minLeft: string | undefined;
  if (isCurrentlyEditable)
    minLeft = layers.hidden ? BESIDE_BUTTON : besidePanel(layers.width);
  return (
    <Control.Legend
      position={position}
      onPositionChange={handleLegendPositionChange}
      minLeft={minLeft}
      colors={colors}
      onColorsChange={handleLegendColorsChange}
      allowEntryVisibleChange={false}
    />
  );
};
Legend.displayName = "Schematic.Legend";
