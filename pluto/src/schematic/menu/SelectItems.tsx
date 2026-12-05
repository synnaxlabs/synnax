// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { type Target, useContext } from "@/schematic/menu/context";
import { useAllEdges, useAllNodes, usePinned } from "@/schematic/queries";
import { Select } from "@/schematic/select";
import { Diagram } from "@/vis/diagram";

/** Select all, for the canvas in edit mode. Renders nothing otherwise. */
export const SelectAllItem = (): ReactElement | null => {
  const { editable, target, selectAll } = useContext();
  if (!editable || target !== "canvas") return null;
  return (
    <Menu.Item
      itemKey="selectAll"
      onClick={selectAll}
      triggerIndicator={Diagram.SELECT_ALL_TRIGGER}
    >
      <Icon.Selection />
      Select all
    </Menu.Item>
  );
};

const SELECTION_TARGETS = new Set<Target>(["symbol", "symbols", "line", "lines"]);

/**
 * Select connected, for symbols and lines in edit mode. The first click adds the line,
 * and the next adds the system. Renders nothing otherwise and for a locked selection.
 */
export const SelectConnectedItem = (): ReactElement | null => {
  const { editable, target, keys, locked, select } = useContext();
  const nodes = useAllNodes();
  const edges = useAllEdges();
  const pinned = usePinned();
  if (!editable || locked || !SELECTION_TARGETS.has(target)) return null;
  return (
    <Menu.Item
      itemKey="selectConnected"
      onClick={() => select(Select.connected({ nodes, edges, selected: keys, pinned }))}
    >
      <Icon.Selection />
      Select connected
    </Menu.Item>
  );
};

/**
 * Select same kind, for symbols and lines in edit mode. Adds each symbol and line of a
 * kind in the selection. Renders nothing otherwise and for a locked selection.
 */
export const SelectSameKindItem = (): ReactElement | null => {
  const { editable, target, locked, selectKind } = useContext();
  if (!editable || locked || !SELECTION_TARGETS.has(target)) return null;
  return (
    <Menu.Item
      itemKey="selectSameKind"
      onClick={selectKind}
      triggerIndicator={Diagram.SELECT_KIND_TRIGGER}
    >
      <Icon.Selection />
      Select same kind
    </Menu.Item>
  );
};
