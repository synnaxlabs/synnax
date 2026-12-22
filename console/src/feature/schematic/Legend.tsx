// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/Legend.css";

import { Control, Schematic } from "@synnaxlabs/pluto";
import type { color, sticky } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Session } from "@/session";

// The right edge of the layers button, which stands in the corner of the canvas.
const BUTTON_EDGE = "6rem";

/**
 * Legend lists who controls the channels of the schematic. In edit mode it stands and
 * moves to the right of the layers button or the open layers panel. The panel takes at
 * most half of a narrow pane, so the legend stays in view.
 */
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
  let left: string | undefined;
  if (isCurrentlyEditable)
    left = layers.hidden ? BUTTON_EDGE : `min(1rem + ${layers.width}px, 50%)`;
  return (
    <div className={CSS.BE("schematic", "legend-area")} style={{ left }}>
      <Control.Legend
        position={position}
        onPositionChange={handleLegendPositionChange}
        colors={colors}
        onColorsChange={handleLegendColorsChange}
        allowEntryVisibleChange={false}
      />
    </div>
  );
};
Legend.displayName = "Schematic.Legend";
