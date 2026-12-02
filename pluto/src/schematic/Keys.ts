// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, type xy } from "@synnaxlabs/x";
import { useReactFlow, useReactFlowStoreApi } from "@xyflow/react";

import { Edge } from "@/schematic/edge";
import { Diagram } from "@/vis/diagram";

// Shift+F10 and the Menu key open the context menu from the keyboard.
const MENU_TRIGGERS: Triggers.Trigger[] = [["Shift", "F10"], ["ContextMenu"]];

export interface KeysProps extends Diagram.UseTriggersProps {
  /** The keys of the items that the menu key opens the menu on. */
  menuKeys: string[];
  /**
   * Opens the menu of keys at a point on the screen. Without it, the menu key does
   * nothing.
   */
  onOpenMenu?: (keys: string[], at: xy.XY) => void;
}

/**
 * Binds the keys of a schematic. The menu key works in edit and view mode, and only
 * while the diagram has the focus. Render it inside the diagram.
 */
export const Keys = ({ menuKeys, onOpenMenu, ...rest }: KeysProps): null => {
  Diagram.useTriggers(rest);
  const { hasFocus } = Diagram.useContext();
  const flow = useReactFlow();
  const store = useReactFlowStoreApi();
  const lines = Edge.Lines.useStore("Schematic.Keys");

  // The screen bounds of the nodes and lines of keys, or null when none is drawn.
  const boundsOf = (keys: string[]): box.Box | null => {
    const linesByKey = new Map(lines.get().map((l) => [l.key, l]));
    const bounds = keys.flatMap((key): Array<box.Box | xy.XY> => {
      const node = flow.getInternalNode(key);
      if (node == null) return linesByKey.get(key)?.points ?? [];
      const { width = 0, height = 0 } = node.measured;
      return [box.construct(node.internals.positionAbsolute, { width, height })];
    });
    if (bounds.length === 0) return null;
    const b = box.bound(bounds);
    return box.construct(
      flow.flowToScreenPosition(box.topLeft(b)),
      flow.flowToScreenPosition(box.bottomRight(b)),
    );
  };

  Triggers.use({
    triggers: MENU_TRIGGERS,
    enabled: hasFocus,
    callback: ({ stage }) => {
      const { domNode } = store.optionsStore.getState();
      if (stage !== "start" || onOpenMenu == null || domNode == null) return;
      const canvas = box.construct(domNode);
      const selection = boundsOf(menuKeys);
      const visible =
        selection == null ? box.ZERO : box.intersection(selection, canvas);
      onOpenMenu(menuKeys, box.center(box.area(visible) > 0 ? visible : canvas));
    },
  });
  return null;
};
