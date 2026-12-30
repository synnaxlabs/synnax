// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type panel, resource, ValidationError } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Mosaic } from "@synnaxlabs/pluto";
import type { DragEvent, ReactElement } from "react";

import {
  useGetInOpenProject,
  useRetrieveProject,
} from "@/platform/panel/useOpenResource";

/** @returns the item a dragged resource carries, which the layout opens as its tab. */
export const createHaulItem = (id: resource.ID): Haul.Item =>
  Mosaic.createTabCreateHaulItem(resource.idToString(id));

/** Says why the layout refuses a drop of what another project holds. */
export const OTHER_PROJECT =
  "What you dropped belongs to another project. Open it from its toolbar to switch to " +
  "that project.";

/**
 * Returns a function that resolves the key of a dropped item from
 * {@link createHaulItem} to the tab it opens. Any other key resolves to undefined. It
 * rejects for a resource of another project: a click switches to that project, but a
 * drop names a place in the layout of this one.
 */
export const useResolveHaulKey = (): ((
  key: string,
) => Promise<panel.NewTab | undefined>) => {
  const inOpenProject = useGetInOpenProject();
  const retrieveProject = useRetrieveProject();
  return async (key) => {
    const parsed = resource.idZ.safeParse(key);
    if (!parsed.success) return undefined;
    const id = parsed.data;
    if (!inOpenProject(await retrieveProject(id)))
      throw new ValidationError(OTHER_PROJECT);
    return { variant: "resource", resource: id };
  };
};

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
