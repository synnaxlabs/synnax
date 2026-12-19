// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Mosaic } from "@synnaxlabs/pluto";
import type { DragEvent, ReactElement } from "react";

/** @returns the item a dragged resource carries, which the layout opens as its tab. */
export const createHaulItem = (id: resource.ID): Haul.Item =>
  Mosaic.createTabCreateHaulItem(resource.idToString(id));

/** Props that make an element a drag source for a resource. */
export interface UseDragReturn {
  draggable: true;
  onDragStart: (event: DragEvent) => void;
  onDragEnd: (event: DragEvent) => void;
}

/**
 * useDrag makes an element a drag source for a resource, which the layout opens as
 * its tab. Spread the returned props onto the element.
 */
export const useDrag = (id: resource.ID, preview: ReactElement): UseDragReturn => {
  const { startDrag, onDragEnd } = Haul.useDrag({
    type: "Panel.useDrag",
    key: resource.idToString(id),
  });
  return {
    draggable: true,
    onDragStart: (event) => startDrag({ event, items: [createHaulItem(id)], preview }),
    onDragEnd: (event) => onDragEnd(event.nativeEvent),
  };
};
