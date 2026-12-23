// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Diagram } from "@synnaxlabs/pluto";
import { box, xy } from "@synnaxlabs/x";

// The label slots of a symbol, which sit outside the box that the canvas measures.
const LABEL_SLOT = ".pluto-grid__item";

/**
 * @returns a symbol's box with its labels, which can be above or below it, and how far
 * the labels lift the top of the box above the symbol's position. The handles are
 * relative to the lifted box.
 * @throws {Error} if the canvas does not draw the symbol.
 */
export const spacingLayoutOf = (
  key: string,
  position: xy.XY,
  zoom: number,
): { layout: Diagram.NodeLayout; lift: number } => {
  const symbol = Diagram.measureNode(key, position, zoom);
  const el = Diagram.selectNode(key);
  const rect = el.getBoundingClientRect();
  let top = rect.top;
  let bottom = rect.bottom;
  el.querySelectorAll(LABEL_SLOT).forEach((slot) => {
    // A selected symbol shows empty label slots, which take space but draw nothing.
    if (slot.childElementCount === 0) return;
    // A nudged item leaves its slot.
    [slot, ...slot.children].forEach((item) => {
      const itemRect = item.getBoundingClientRect();
      top = Math.min(top, itemRect.top);
      bottom = Math.max(bottom, itemRect.bottom);
    });
  });
  const lift = (rect.top - top) / zoom;
  const handles = symbol.handles.map(
    (h) =>
      new Diagram.HandleLayout(xy.translateY(h.position, lift), h.orientation, h.param),
  );
  const dims = { width: box.width(symbol.box), height: (bottom - top) / zoom };
  const lifted = box.construct(xy.translateY(position, -lift), dims);
  return { layout: new Diagram.NodeLayout(key, lifted, handles), lift };
};

/**
 * @returns the end of a line on the symbol at position, which moves with mover, or null
 * when the symbol draws no handle for the end.
 * @throws {Error} if the canvas does not draw the symbol.
 */
export const lineEndOf = (
  end: schematic.Handle,
  mover: string,
  position: xy.XY,
  zoom: number,
): Diagram.LineEnd | null => {
  const symbol = Diagram.measureNode(end.node, position, zoom);
  const handle = symbol.handles.find((h) => h.param === end.param);
  if (handle == null) return null;
  return {
    mover,
    box: symbol.box,
    position: handle.absolutePosition,
    side: handle.orientation,
  };
};
