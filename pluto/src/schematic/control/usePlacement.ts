// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import { use, useLayoutEffect } from "react";

import { type Drawn, type Part, place, scaleOf } from "@/schematic/control/placement";
import { PlacementContext } from "@/schematic/control/placementStore";
import { rect } from "@/schematic/rect";
import { Control } from "@/telem/control";

/** Body is what a node draws, with its boxes from the top left of the node. */
export interface Body {
  key: string;
  origin: xy.XY;
  box: box.Box;
  /** through is true for a body that lines pass through, such as a boundary. */
  through: boolean;
  readout?: box.Box;
  /** texts are the names around the body. */
  texts: box.Box[];
  /** drawing is where a drawing that leaves its node spills to. */
  drawing?: box.Box;
}

export interface UsePlacementProps {
  /** read returns the bodies of the schematic, and the lines and their labels. */
  read: () => { bodies: Body[]; lines: Drawn };
  /** subscribe calls back when what read returns can differ. */
  subscribe: (onChange: () => void) => () => void;
}

/**
 * usePlacement gives each icon that nobody placed a clear spot. It works on a change to
 * the drawing, the zoom step, or the set of parts, and never on live data or a change
 * of control.
 */
export const usePlacement = ({ read, subscribe }: UsePlacementProps): void => {
  const store = Control.Parts.useStore();
  const placement = use(PlacementContext);
  const { viewportStore } = useReactFlowStoreApi();
  useLayoutEffect(() => {
    if (store == null || placement == null) return;
    let placed = "";
    let scale = 0;
    const keysOf = (): string => store.getParts().join();
    const zoomOf = (): number => viewportStore.getState().transform[2];
    const update = (): void => {
      placed = keysOf();
      scale = scaleOf(zoomOf());
      const keys = new Set(store.getParts());
      const { bodies, lines } = read();
      const parts: Part[] = [];
      const texts = [...lines.texts];
      const shapes = [...lines.shapes];
      for (const { key, origin, through, ...body } of bodies) {
        const at = (b: box.Box): rect.Rect => rect.construct(box.translate(b, origin));
        const shape = at(body.drawing ?? body.box);
        const readout = body.readout == null ? undefined : at(body.readout);
        if (!through) shapes.push(shape);
        if (readout != null) texts.push(readout);
        body.texts.forEach((t) => texts.push(at(t)));
        if (keys.has(key)) parts.push({ key, origin, body: shape, readout });
      }
      placement.set({ scale, spots: place(parts, { texts, shapes }, scale) });
    };
    update();
    const unsubscribers = [
      subscribe(update),
      store.subscribe(() => {
        if (keysOf() !== placed) update();
      }),
      viewportStore.subscribe(() => {
        if (scaleOf(zoomOf()) !== scale) update();
      }),
    ];
    return () => unsubscribers.forEach((u) => u());
  }, [store, placement, viewportStore, read, subscribe]);
};
