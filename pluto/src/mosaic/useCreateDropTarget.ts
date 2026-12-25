// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";

import { useContext } from "@/mosaic/Frame";
import { filterTabCreateHaulItems } from "@/mosaic/haul";

export interface UseCreateDropTargetParams {
  /** The key of the leaf that holds the button, as passed to its Leaf. */
  nodeKey: number;
}

/**
 * useCreateDropTarget wires a leaf's new tab button up as a drop target. A dropped
 * tab-create item opens as a new tab at the end of the leaf, through the Frame's
 * onCreate handler. Spread the returned props onto the button.
 */
export const useCreateDropTarget = ({
  nodeKey,
}: UseCreateDropTargetParams): Haul.UseDropTargetReturn => {
  const { onCreate, disabled } = useContext("Mosaic.useCreateDropTarget");
  return Haul.useDropTarget({
    type: "Mosaic.CreateTab",
    key: String(nodeKey),
    canDrop: ({ items }) => !disabled && filterTabCreateHaulItems(items).length > 0,
    onDrop: ({ items }) => {
      const created = filterTabCreateHaulItems(items);
      onCreate?.({
        nodeKey,
        location: "center",
        tabKeys: created.map(({ key }) => key),
      });
      return created;
    },
  });
};
