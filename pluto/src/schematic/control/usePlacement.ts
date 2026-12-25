// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, deep, dimensions, type location, xy } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import { use, useLayoutEffect } from "react";

import {
  type Drawn,
  type Part,
  place,
  scaleIcon,
  scaleOf,
} from "@/schematic/control/placement";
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
  /** side is where a person placed the control icon. Undefined while it floats. */
  side?: location.Outer;
  /** icon is where a placed icon draws, at a scale of one. */
  icon?: box.Box;
  /** texts are the names around the body. */
  texts: box.Box[];
  /** drawing is where a drawing that leaves its node spills to. */
  drawing?: box.Box;
}

export interface UsePlacementProps {
  /**
   * read returns the bodies of the schematic, and the lines and their labels. An item
   * of drawing changes when a person edits, and when what sizes a readout loads.
   */
  read: () => { bodies: Body[]; lines: Drawn; drawing: readonly unknown[] };
  /** subscribe calls back when what read returns can differ. */
  subscribe: (onChange: () => void) => () => void;
}

// The boxes of a drawing follow an edit within this many frames.
const SETTLE_FRAMES = 4;

const resized = (a?: box.Box, b?: box.Box): boolean =>
  a != null &&
  b != null &&
  !box.areaIsZero(a) &&
  !dimensions.equals(box.dims(a), box.dims(b));

// A body or a readout takes a new size for a longer value. That can move the names
// beside it, but it adds and removes nothing.
const grew = (prev: Body, next: Body): boolean =>
  xy.equals(prev.origin, next.origin) &&
  prev.texts.length === next.texts.length &&
  (prev.readout == null) === (next.readout == null) &&
  (resized(prev.box, next.box) || resized(prev.readout, next.readout));

/**
 * usePlacement gives each icon that nobody placed a clear spot. It places every icon
 * again after a change to the drawing, the zoom step, or the set of parts. A live value
 * that makes a symbol or its readout grow moves only the icon of that symbol, and a
 * change of control moves none.
 */
export const usePlacement = ({ read, subscribe }: UsePlacementProps): void => {
  const store = Control.Parts.useStore();
  const placement = use(PlacementContext);
  const { viewportStore } = useReactFlowStoreApi();
  useLayoutEffect(() => {
    if (store == null || placement == null) return;
    let placed = "";
    let scale = 0;
    let drawn: readonly unknown[] = [];
    let measured = new Map<string, Body>();
    let spots: ReadonlyMap<string, xy.XY> = new Map();
    // How many frames the boxes can still follow the last edit.
    let settling = 0;
    let frame = 0;
    const settle = (): void => {
      settling -= 1;
      if (settling > 0) frame = requestAnimationFrame(settle);
    };
    const keysOf = (): string => store.getParts().join();
    const zoomOf = (): number => viewportStore.getState().transform[2];
    const update = (): void => {
      const { bodies, lines, drawing } = read();
      const grown = new Set<string>();
      let edited =
        keysOf() !== placed ||
        scaleOf(zoomOf()) !== scale ||
        bodies.length !== measured.size ||
        drawing.some((d, i) => d !== drawn[i]);
      for (const body of bodies) {
        if (edited) break;
        const prev = measured.get(body.key);
        if (prev != null && deep.equal(prev, body)) continue;
        if (prev != null && grew(prev, body)) grown.add(body.key);
        else edited = true;
      }
      if (edited) {
        if (settling === 0) frame = requestAnimationFrame(settle);
        settling = SETTLE_FRAMES;
      } else if (settling === 0 && grown.size === 0) return;
      placed = keysOf();
      scale = scaleOf(zoomOf());
      drawn = drawing;
      measured = new Map(bodies.map((b) => [b.key, b]));
      const keys = new Set(store.getParts());
      const parts: Part[] = [];
      const texts = [...lines.texts];
      const shapes = [...lines.shapes];
      for (const { key, origin, through, side, icon, ...body } of bodies) {
        const at = (b: box.Box): rect.Rect => rect.construct(box.translate(b, origin));
        const shape = at(body.drawing ?? body.box);
        const readout = body.readout == null ? undefined : at(body.readout);
        if (!through) shapes.push(shape);
        if (readout != null) texts.push(readout);
        body.texts.forEach((t) => texts.push(at(t)));
        if (!keys.has(key)) continue;
        if (side == null) parts.push({ key, origin, body: shape, readout });
        else if (icon != null) texts.push(scaleIcon(at(icon), side, scale));
      }
      const kept =
        settling > 0 ? undefined : new Map([...spots].filter(([k]) => !grown.has(k)));
      spots = place(parts, { texts, shapes }, scale, kept);
      placement.set({ scale, spots });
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
    return () => {
      cancelAnimationFrame(frame);
      unsubscribers.forEach((u) => u());
    };
  }, [store, placement, viewportStore, read, subscribe]);
};
