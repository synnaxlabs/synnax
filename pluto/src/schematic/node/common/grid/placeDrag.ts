// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { box, type dimensions, xy } from "@synnaxlabs/x";
import { type PointerEvent, type RefObject, useRef, useState } from "react";
import { flushSync } from "react-dom";

import { CSS } from "@/css";
import type { Custom } from "@/schematic/node/common/custom";
import { useDrops } from "@/schematic/node/common/grid/DropScope";
import {
  dotsOf,
  type HintsProps,
  type Layout,
  SPACING,
} from "@/schematic/node/common/grid/Hints";
import { type Offsets, useGlide } from "@/schematic/node/common/grid/useGlide";
import { Places } from "@/schematic/node/common/places";
import { Diagram } from "@/vis/diagram";

/** ITEM_ATTRIBUTE holds the key of an item that a person can drag. */
export const ITEM_ATTRIBUTE = "data-grid-item";

/** BESIDE_CLASS marks the part that an item holds beside itself. */
export const BESIDE_CLASS = CSS.BE("grid", "beside");

/** Held is how an item draws under the pointer. */
interface Held {
  itemKey: string;
  offset: xy.XY;
  /** sides are the items as they sit after a release. */
  sides: Places.Sides;
  hints?: HintsProps;
}

/** Landed is a drop until its items come to rest. */
interface Landed<I extends Places.Placeable> {
  itemKey: string;
  places: schematic.Places;
  before: Places.Sides<I>;
}

interface Drag {
  itemKey: string;
  zoom: number;
  /** origin is where the item sat when the drag started. */
  origin: box.Box;
  spots: Places.Spot[];
  /** locate returns where the items of the sides draw. */
  locate: (sides: Places.Sides) => Map<string, box.Box>;
  /** besides are the sizes of the parts beside the items. */
  besides: Places.Sizes;
  pointer: box.Box;
  /** target is the place that the item takes on release. */
  target?: Places.Spot;
  /** layout is where the items draw with the held one on its target. */
  layout: Layout;
  free: boolean;
  listeners: AbortController;
}

export interface UsePlaceDragProps<I extends Places.Placeable> {
  nodeKey: string;
  bodyRef: RefObject<HTMLElement | null>;
  /** movable is true while a person can drag the items. */
  movable: boolean;
  items: I[];
  /** sides are the items as the places arrange them. */
  sides: Places.Sides<I>;
  places: schematic.Places;
  frame: Places.Frame;
  inside: Places.Inside;
  inset?: Custom.Placement["inset"];
  foot?: number;
  scale?: Places.Scale;
  onChange: (next: schematic.Places) => void;
}

export interface UsePlaceDragReturn<I extends Places.Placeable> {
  /** sides are the items as they draw, off their places while they move. */
  sides: Places.Sides<I>;
  /** landing are the items as they sit after a release. */
  landing: Places.Sides;
  /** resting are the items as they sat when they last stood still. */
  resting: Places.Sides;
  /** offsets is how far each item that moves draws from its place. */
  offsets: Offsets;
  hints?: HintsProps;
  /** held is the key of the item that a person drags. */
  held?: string;
  /** moving is the key of the item that a person drags, until it comes to rest. */
  moving?: string;
  startDrag: (e: PointerEvent<HTMLElement>, itemKey: string) => void;
}

const shift = <I extends Places.Placeable>(
  sides: Places.Sides<I>,
  itemKey: string,
  offset: xy.XY,
): Places.Sides<I> => {
  const next = { ...sides };
  for (const side of Object.values(sides))
    if (side.items.some(({ item }) => item.itemKey === itemKey))
      next[side.side] = Places.nudge(side, itemKey, offset);
  return next;
};

// How far each item moves from one layout to the other.
const offsetsOf = (from: Layout["boxes"], to: Layout["boxes"]): Map<string, xy.XY> => {
  const offsets = new Map<string, xy.XY>();
  for (const [key, b] of from) {
    const next = to.get(key);
    if (next != null) offsets.set(key, xy.sub(box.topLeft(next), box.topLeft(b)));
  }
  return offsets;
};

// The place that an item has already, without how far a person nudged it.
const spotOf = (
  spots: Places.Spot[],
  sides: Places.Sides,
  itemKey: string,
): Places.Spot | undefined => {
  const orderOf = ({ side, direction, align, items }: Places.Side): string =>
    [side, direction, align, ...items.map(({ item }) => item.itemKey)].join();
  const own = Object.values(sides).find(({ items }) =>
    items.some(({ item }) => item.itemKey === itemKey),
  );
  return own && spots.find(({ side }) => orderOf(side) === orderOf(own));
};

const offsetOf = ({ pointer, zoom }: Drag): xy.XY =>
  xy.scale(box.signedDims(pointer), 1 / zoom);

const isFree = (e: { metaKey: boolean; ctrlKey: boolean }): boolean =>
  e.metaKey || e.ctrlKey;

/**
 * usePlaceDrag drags the items around a body. The item follows the pointer while the
 * others make room for it, and lands on the closest place on release. With Cmd or Ctrl
 * held it lands where the pointer leaves it, off its place. Escape puts all of them
 * back.
 */
export const usePlaceDrag = <I extends Places.Placeable>({
  nodeKey,
  bodyRef,
  movable,
  items,
  sides,
  places,
  frame,
  inside,
  inset,
  foot,
  scale,
  onChange,
}: UsePlaceDragProps<I>): UsePlaceDragReturn<I> => {
  const [held, setHeld] = useState<Held | null>(null);
  const [landed, setLanded] = useState<Landed<I> | null>(null);
  const glide = useGlide();
  const pressed = useRef("");
  const drag = useRef<Drag | null>(null);

  // A floating item is on no side, so it takes a place as an item that does not float.
  const sidesWith = (itemKey: string, at = places): Places.Sides<I> => {
    const settled = items.map((i) =>
      i.itemKey === itemKey ? { ...i, floating: false } : i,
    );
    return Places.arrange(settled, at, frame, inside);
  };
  // The places once an item lands on a side.
  const placesWith = (itemKey: string, to: Places.Side): schematic.Places =>
    Places.drop(places, frame, sidesWith(itemKey), itemKey, to);
  const isMove = (itemKey: string, next: schematic.Places): boolean =>
    Places.layoutKey(sidesWith(itemKey, next)) !== Places.layoutKey(sides);

  const tellOthers = useDrops(nodeKey, movable, (itemKey, to) => {
    if (!Places.canHold(itemKey, to.side, inside)) return;
    const next = Places.dropAlike(places, frame, sidesWith(itemKey), itemKey, to);
    // A symbol that has the item there already, or has no such item, stores nothing.
    if (isMove(itemKey, next)) onChange(next);
  });

  // Boxes are in the pixels of the node, which the zoom of the canvas scales.
  const measure = (): { zoom: number; boxOf: (el: Element) => box.Box } => {
    const node = Diagram.selectNode(nodeKey);
    const outer = node.getBoundingClientRect();
    const zoom = outer.width / node.offsetWidth;
    const origin = {
      x: outer.left + node.clientLeft * zoom,
      y: outer.top + node.clientTop * zoom,
    };
    const boxOf = (el: Element): box.Box => {
      const { left, top, width, height } = el.getBoundingClientRect();
      return box.construct(
        { x: (left - origin.x) / zoom, y: (top - origin.y) / zoom },
        { width: width / zoom, height: height / zoom },
      );
    };
    return { zoom, boxOf };
  };
  const elementOf = (itemKey: string): Element | null =>
    Diagram.selectNode(nodeKey).querySelector(`[${ITEM_ATTRIBUTE}="${itemKey}"]`);
  const boxes = (): Map<string, box.Box> => {
    const { boxOf } = measure();
    const all = new Map<string, box.Box>();
    for (const { itemKey } of items) {
      const el = elementOf(itemKey);
      if (el != null) all.set(itemKey, boxOf(el));
    }
    return all;
  };

  const update = (d: Drag): void => {
    const { itemKey, origin, spots, zoom, besides, free } = d;
    const offset = offsetOf(d);
    const target = Places.choose({
      all: spots,
      held: box.translate(origin, offset),
      current: d.target,
      zoom,
    });
    if (target != null && target !== d.target) {
      d.target = target;
      const next = sidesWith(itemKey, placesWith(itemKey, target.side));
      d.layout = { sides: next, boxes: d.locate(next) };
      const room = offsetsOf(d.locate(sides), d.layout.boxes);
      room.delete(itemKey);
      glide.glideTo(room);
    }
    const { layout } = d;
    let hints: HintsProps | undefined;
    if (!free && target != null)
      hints = {
        zoom,
        landing: target.box,
        dots: dotsOf(spots, target, layout, besides),
      };
    setHeld({ itemKey, offset, sides: layout.sides, hints });
  };

  const finish = (): void => {
    drag.current?.listeners.abort();
    drag.current = null;
    setHeld(null);
  };

  // Draws the items in their places, with none of them held.
  const place = (itemKey: string, next: schematic.Places): void =>
    flushSync(() => {
      finish();
      glide.reset();
      setLanded({ itemKey, places: next, before: sides });
    });

  const settle = (
    itemKey: string,
    next: schematic.Places,
    was: Map<string, box.Box>,
  ): void => {
    place(itemKey, next);
    const from = offsetsOf(boxes(), was);
    flushSync(() => glide.glideHome(from, () => setLanded(null)));
  };

  const start = Cursor.useDrag({
    onStart: (loc, _, e) => {
      const itemKey = pressed.current;
      const el = elementOf(itemKey);
      if (bodyRef.current == null || el == null) return;
      // Items that still glide from the last drop go to their places first.
      flushSync(() => {
        setLanded(null);
        glide.reset();
      });
      const { zoom, boxOf } = measure();
      const sizes = new Map<string, dimensions.Dimensions>();
      const besides = new Map<string, dimensions.Dimensions>();
      for (const { itemKey: key } of items) {
        const item = elementOf(key);
        if (item == null) continue;
        const size = box.dims(boxOf(item));
        // An item with nothing to show takes no place.
        if (size.width > 0 && size.height > 0) sizes.set(key, size);
        const beside = item.querySelector(`.${BESIDE_CLASS}`);
        if (beside != null) besides.set(key, box.dims(boxOf(beside)));
      }
      const outer = Diagram.selectNode(nodeKey);
      const { left = 0, top = 0, right = 0, bottom = 0 } = inset ?? {};
      const drawing = box.construct(
        { x: left, y: top },
        {
          width: outer.clientWidth - left - right,
          height: outer.clientHeight - top - bottom,
        },
      );
      const body: Places.Body = { box: drawing, foot, scale };
      const listeners = new AbortController();
      const all = sidesWith(itemKey);
      const spots = Places.spots(all, itemKey, body, sizes, SPACING, inside);
      const locate: Drag["locate"] = (s) => Places.locateAll(s, body, sizes, SPACING);
      const d: Drag = {
        itemKey,
        zoom,
        origin: boxOf(el),
        spots,
        locate,
        besides,
        pointer: box.construct(loc, loc),
        // An item that floats has no place yet.
        target: Places.holds(sides, itemKey) ? spotOf(spots, all, itemKey) : undefined,
        layout: { sides, boxes: locate(sides) },
        free: isFree(e),
        listeners,
      };
      drag.current = d;
      const handleKey = (ke: KeyboardEvent): void => {
        if (d.free === isFree(ke)) return;
        d.free = isFree(ke);
        update(d);
      };
      const options = { capture: true, signal: listeners.signal };
      window.addEventListener("keydown", handleKey, options);
      window.addEventListener("keyup", handleKey, options);
    },
    onMove: (pointer, e) => {
      const d = drag.current;
      if (d == null) return;
      d.pointer = pointer;
      d.free = isFree(e);
      update(d);
    },
    onCancel: () => {
      const d = drag.current;
      // The symbol can leave the page during the drag.
      if (d == null || bodyRef.current == null) return finish();
      settle(d.itemKey, places, boxes());
    },
    onEnd: () => {
      const d = drag.current;
      if (d?.target == null) return finish();
      const { itemKey, origin, target, free } = d;
      const at = box.translate(origin, offsetOf(d));
      const was = boxes().set(itemKey, at);
      let to = target.side;
      if (free) {
        place(itemKey, placesWith(itemKey, to));
        const from = boxes().get(itemKey);
        if (from == null) return setLanded(null);
        const { x, y } = xy.sub(box.topLeft(at), box.topLeft(from));
        to = Places.nudge(to, itemKey, { x: Math.round(x), y: Math.round(y) });
      }
      const next = placesWith(itemKey, to);
      settle(itemKey, next, was);
      // An item that lands where it was moves on no symbol.
      if (!isMove(itemKey, next)) return;
      onChange(next);
      tellOthers(itemKey, to);
    },
  });

  const startDrag = (e: PointerEvent<HTMLElement>, itemKey: string): void => {
    // A press in a text that a person edits selects the text.
    if (e.target instanceof HTMLElement && e.target.isContentEditable) return;
    pressed.current = itemKey;
    start(e);
  };

  const placed =
    landed == null ? sides : Places.arrange(items, landed.places, frame, inside);
  const offsets = new Map(glide.offsets);
  if (held != null) offsets.set(held.itemKey, held.offset);
  let shown = placed;
  for (const [key, offset] of offsets) shown = shift(shown, key, offset);
  return {
    sides: shown,
    landing: held?.sides ?? placed,
    resting: landed?.before ?? sides,
    offsets,
    hints: held?.hints,
    held: held?.itemKey,
    moving: held?.itemKey ?? landed?.itemKey,
    startDrag,
  };
};
