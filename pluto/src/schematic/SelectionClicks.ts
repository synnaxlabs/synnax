// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { xy } from "@synnaxlabs/x";
import { useOptionsStore, useReactFlowStoreApi } from "@xyflow/react";
import { type Ref, useEffect, useImperativeHandle } from "react";

import { type Hits, useHits } from "@/schematic/useHits";
import { Diagram } from "@/vis/diagram";

/** CLICK_SLOP is how far, in screen pixels, a press may move and still be a click. */
const CLICK_SLOP = 3;

export interface SelectionClicksProps {
  ref?: Ref<Hits>;
  editable: boolean;
  selected?: readonly string[];
  /**
   * Handles a click with no drag on an item, or on empty canvas when the item is null.
   * inBox is whether the click landed in the box around a selection.
   * @returns whether it handled the click. A handled click reaches nothing else.
   */
  onClick: (
    item: string | null,
    shift: boolean,
    inBox: boolean,
    before: readonly string[],
  ) => boolean;
}

interface Press {
  before: readonly string[];
  at: xy.XY;
  inBox: boolean;
}

const clientOf = (e: MouseEvent): xy.XY => ({ x: e.clientX, y: e.clientY });

/**
 * SelectionClicks gives the schematic the clicks that React Flow keeps: a click in the
 * box around a selection, which covers the items in it, and a click on an item of a
 * selection. Its ref finds the items that a press does not reach. Render it inside the
 * diagram.
 */
export const SelectionClicks = ({
  ref,
  editable,
  selected,
  onClick,
}: SelectionClicksProps): null => {
  const store = useReactFlowStoreApi();
  const hits = useHits();
  const domNode = useOptionsStore((s) => s.domNode);
  const selectedRef = useSyncedRef(selected);
  const onClickRef = useSyncedRef(onClick);

  useImperativeHandle(ref, () => hits, [hits]);

  useEffect(() => {
    if (!editable || domNode == null) return;
    let press: Press | null = null;
    const handlePointerDown = (e: PointerEvent): void => {
      press =
        e.button === 0 && e.target instanceof Element
          ? {
              before: selectedRef.current ?? [],
              at: clientOf(e),
              inBox: e.target.closest(Diagram.BOX_SELECTOR) != null,
            }
          : null;
    };
    const handleClick = (e: MouseEvent): void => {
      const start = press;
      press = null;
      if (start == null || !(e.target instanceof Element)) return;
      const client = clientOf(e);
      if (xy.distance(start.at, client) > CLICK_SLOP) return;
      const item = start.inBox
        ? hits.itemAt(client)
        : (e.target.closest(Diagram.ITEM_SELECTOR)?.getAttribute("data-id") ?? null);
      const shift = Diagram.MULTI_SELECT_KEYS.some((k) => e.getModifierState(k));
      if (!onClickRef.current(item, shift, start.inBox, start.before)) return;
      e.stopPropagation();
      store.optionsStore.setState({ nodesSelectionActive: false });
    };
    domNode.addEventListener("pointerdown", handlePointerDown, true);
    domNode.addEventListener("click", handleClick, true);
    return () => {
      domNode.removeEventListener("pointerdown", handlePointerDown, true);
      domNode.removeEventListener("click", handleClick, true);
    };
  }, [editable, domNode, store, hits, onClickRef, selectedRef]);
  return null;
};
