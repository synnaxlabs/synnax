// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds } from "@synnaxlabs/x";
import { Background as Base, useViewportStore } from "@xyflow/react";
import type { ReactElement } from "react";

import { useContext } from "@/vis/diagram/Context";
import { snap } from "@/vis/diagram/snap";
import { selectZoom } from "@/vis/diagram/util";

// A major dot marks every fourth grid line.
const MAJOR_GAP = snap.GRID * 4;

/**
 * The dot grid of an editable diagram. While the diagram snaps, it shows the snap grid:
 * major dots that fade out below 50%, and a dot on each grid line that fades in from
 * 100% to 200%. Above 100%, the dots grow with the square root of the zoom.
 */
export const Background = (): ReactElement | null => {
  const { editable, snap: state } = useContext();
  const zoom = useViewportStore(selectZoom);
  if (!editable) return null;
  if (state == null) return <Base />;
  // React Flow grows a dot with the zoom, so these sizes undo part of that growth.
  if (state.disabled) return <Base size={1 / Math.max(zoom, 1)} />;
  const k = 1 / Math.sqrt(Math.max(zoom, 1));
  const major = bounds.clamp(bounds.DECIMAL, (zoom - 0.35) / 0.15);
  const minor = bounds.clamp(bounds.DECIMAL, zoom - 1) * 0.75;
  return (
    <>
      {major > 0 && (
        <Base id="major" gap={MAJOR_GAP} size={1.4 * k} style={{ opacity: major }} />
      )}
      {minor > 0 && (
        <Base id="minor" gap={snap.GRID} size={0.8 * k} style={{ opacity: minor }} />
      )}
    </>
  );
};
Background.displayName = "Diagram.Background";
