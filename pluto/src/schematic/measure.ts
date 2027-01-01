// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";

import type { Arrange } from "@/schematic/arrange";
import type { Group } from "@/schematic/group";
import { Keepout } from "@/schematic/keepout";
import { Diagram } from "@/vis/diagram";

// The canvas writes each step of a zoom here first, before its CSS variable.
const zoomOf = (node: Element): number => {
  const viewport = node.closest(".react-flow__viewport");
  if (viewport == null) return 1;
  return new DOMMatrixReadOnly(getComputedStyle(viewport).transform).a;
};

/**
 * layoutOf reads the box and the handles of a node as the canvas draws them. With
 * labels, the box holds the names and the readout that reach above or below the symbol.
 * @throws {Error} if the canvas does not draw the node.
 */
export const layoutOf: Arrange.SelectParams["layoutOf"] = (key, position, labels) => {
  const el = Diagram.selectNode(key);
  const zoom = zoomOf(el);
  const symbol = Diagram.measureNode(key, position, zoom);
  if (!labels) return symbol;
  const { above, below } = Keepout.reachOf(el, zoom);
  // The handles are relative to the lifted box.
  const handles = symbol.handles.map(
    (h) =>
      new Diagram.HandleLayout(
        xy.translateY(h.position, above),
        h.orientation,
        h.param,
      ),
  );
  const { width, height } = box.dims(symbol.box);
  const dims = { width, height: height + above + below };
  const lifted = box.construct(xy.translateY(position, -above), dims);
  return new Diagram.NodeLayout(key, lifted, handles);
};

/**
 * drawnOf reads what the canvas draws of a node, or null when it does not draw it. A
 * tab that does not show can hold the node too, so the first one laid out counts.
 */
export const drawnOf: Group.DrawnOf = (key) => {
  const selector = `${Diagram.NODE_SELECTOR}[data-id="${key}"]`;
  for (const el of document.querySelectorAll<HTMLElement>(selector)) {
    const extent = Keepout.extentOf(el);
    if (extent == null) continue;
    return { ...extent, size: { width: el.offsetWidth, height: el.offsetHeight } };
  }
  return null;
};
