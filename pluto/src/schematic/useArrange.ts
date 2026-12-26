// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, type schematic } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { box, type direction, xy } from "@synnaxlabs/x";

import { CSS } from "@/css";
import { Arrange } from "@/schematic/arrange";
import { useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";
import { Diagram } from "@/vis/diagram";

// The label slots of a symbol, which sit outside the box that the canvas measures.
const LABEL_SLOT = `.${CSS.BE("grid", "item")}`;

// The canvas writes each step of a zoom here first, before its CSS variable.
const zoomOf = (node: Element): number => {
  const viewport = node.closest(".react-flow__viewport");
  if (viewport == null) return 1;
  return new DOMMatrixReadOnly(getComputedStyle(viewport).transform).a;
};

const layoutOf: Arrange.SelectParams["layoutOf"] = (key, position, labels) => {
  const el = Diagram.selectNode(key);
  const zoom = zoomOf(el);
  const symbol = Diagram.measureNode(key, position, zoom);
  if (!labels) return symbol;
  const rect = el.getBoundingClientRect();
  let { top, bottom } = rect;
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
  // The handles are relative to the lifted box.
  const lift = (rect.top - top) / zoom;
  const handles = symbol.handles.map(
    (h) =>
      new Diagram.HandleLayout(xy.translateY(h.position, lift), h.orientation, h.param),
  );
  const dims = { width: box.width(symbol.box), height: (bottom - top) / zoom };
  const lifted = box.construct(xy.translateY(position, -lift), dims);
  return new Diagram.NodeLayout(key, lifted, handles);
};

/** The arrange operations on a selection, each dispatched as one undoable step. */
export interface Arrangement extends Pick<Arrange.Selection, "sharedGaps"> {
  run: (command: Arrange.Command) => void;
  /** Places the items that can move with the gap between neighbors, from the anchor. */
  setGap: (dir: direction.Direction, gap: number) => void;
  /**
   * Starts a drag that changes every gap, from `from` or from the average gap.
   * @returns a function that changes the gaps by its argument and returns the gap.
   */
  beginSpread: (dir: direction.Direction, from?: number) => (change: number) => number;
}

/**
 * useArrange returns a function that selects the given keys of the schematic in scope
 * to arrange, or null while the schematic is not loaded. It reads the schematic and the
 * canvas when it runs, so its caller does not render when they change, and it works
 * outside the canvas. The pointed node stays still when it is in the selection.
 */
export const useArrange = (): ((
  keys: readonly string[],
  pointed?: string | null,
) => Arrangement | null) => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const handleError = Status.useErrorHandler();
  return (keys, pointed) => {
    const doc = client?.schematics.watch({ key }).getCached();
    if (!query.isLive(doc)) return null;
    const s = Arrange.select({ doc, keys, pointed, layoutOf, handleError });
    const apply = (actions: schematic.Action[]): void => {
      if (actions.length > 0) dispatch(actions);
    };
    return {
      sharedGaps: s.sharedGaps,
      run: (command) => apply(s.run(command)),
      setGap: (dir, gap) => apply(s.setGap(dir, gap)),
      beginSpread: (dir, from) => {
        const spread = s.beginSpread(dir, from);
        return (change) => {
          const { gap, actions } = spread(change);
          apply(actions);
          return gap;
        };
      },
    };
  };
};
