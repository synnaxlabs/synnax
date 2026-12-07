// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import { box, type xy } from "@synnaxlabs/x";
import { useReactFlow, useReactFlowStoreApi } from "@xyflow/react";
import { type ReactElement, useEffect } from "react";

import { Edge } from "@/schematic/edge";
import { Diagram } from "@/vis/diagram";

export interface CommandsProps extends Diagram.CommandsProps {
  /** The keys of the items that the menu key opens the menu on. */
  menuKeys: string[];
  /**
   * Opens the menu of keys at a point on the screen. Without it, the menu key does
   * nothing.
   */
  onOpenMenu?: (keys: string[], at: xy.XY) => void;
}

// The bounds of a straight line have no area, so the test is on the edges.
const overlaps = (a: box.Box, b: box.Box): boolean =>
  box.left(a) <= box.right(b) &&
  box.left(b) <= box.right(a) &&
  box.top(a) <= box.bottom(b) &&
  box.top(b) <= box.bottom(a);

/**
 * Provides the commands of a schematic, and binds the menu key. Shift+F10 and the Menu
 * key work in edit and view mode, and only while the diagram has the focus. Render it
 * inside the diagram.
 */
export const Commands = ({
  menuKeys,
  onOpenMenu,
  ...rest
}: CommandsProps): ReactElement => {
  const { hasFocus } = Diagram.useContext();
  const flow = useReactFlow();
  const store = useReactFlowStoreApi();
  const lines = Edge.Lines.useStore("Schematic.Commands");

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

  // Opens the menu at the visible part of the selection, or at the canvas center.
  const openMenu = (): void => {
    const { domNode } = store.optionsStore.getState();
    if (onOpenMenu == null || domNode == null) return;
    const canvas = box.construct(domNode);
    const selection = boundsOf(menuKeys);
    const at =
      selection != null && overlaps(selection, canvas)
        ? box.intersection(selection, canvas)
        : canvas;
    onOpenMenu(menuKeys, box.center(at));
  };
  const openMenuRef = useSyncedRef(openMenu);
  const canOpen = onOpenMenu != null;

  // The keys lose their default, so the webview does not open its own menu too.
  useEffect(() => {
    if (!canOpen) return;
    const open = (): void => openMenuRef.current();
    const handleKeyDown = (e: KeyboardEvent): void => {
      if (hasFocus()) Menu.menuKeyDown(e, open);
    };
    const handleKeyUp = (e: KeyboardEvent): void => {
      if (hasFocus()) Menu.menuKeyUp(e, open);
    };
    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener("keyup", handleKeyUp);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener("keyup", handleKeyUp);
    };
  }, [canOpen, hasFocus, openMenuRef]);
  return <Diagram.Commands {...rest} />;
};
