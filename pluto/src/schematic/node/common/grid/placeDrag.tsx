// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { box, deep, type dimensions, xy } from "@synnaxlabs/x";
import {
  type PointerEvent,
  type ReactElement,
  type RefObject,
  useEffect,
  useRef,
  useState,
} from "react";
import { flushSync } from "react-dom";

import { CSS } from "@/css";
import type { Custom } from "@/schematic/node/common/custom";
import { Places } from "@/schematic/node/common/places";
import { Diagram } from "@/vis/diagram";

/** ITEM_ATTRIBUTE holds the key of an item that a person can drag. */
export const ITEM_ATTRIBUTE = "data-grid-item";

// Matches the offset, the padding, the border, and the gap of a slot in grid.css.
const REM = 6;
const SPACING: Places.Spacing = { offset: (2 / 3 + 0.5) * REM + 1, gap: REM / 2 };

/** HintsProps are the marks that show where a held item can land. */
export interface HintsProps {
  zoom: number;
  /** spots are the places that the item can take. */
  spots: Places.Spot[];
  /** target is the place that the item takes on release. */
  target: Places.Spot;
}

const MIN_DOT_DISTANCE = 5;

// Places that share a middle, such as three alignments of a wide name, share a dot.
const dotsOf = ({ spots, target }: HintsProps): xy.XY[] => {
  const dots: xy.XY[] = [];
  spots.forEach((spot) => {
    if (spot === target) return;
    const at = box.center(spot.box);
    if (dots.every((d) => xy.distance(d, at) > MIN_DOT_DISTANCE)) dots.push(at);
  });
  return dots;
};

const OVERHANG = 2;

const Insertion = ({
  next: { box: by, direction, before },
  zoom,
}: {
  next: NonNullable<Places.Spot["next"]>;
  zoom: number;
}): ReactElement => {
  const half = SPACING.gap / 2;
  const line =
    direction === "x"
      ? {
          x1: before ? box.left(by) - half : box.right(by) + half,
          y1: box.top(by) - OVERHANG,
          y2: box.bottom(by) + OVERHANG,
        }
      : {
          y1: before ? box.top(by) - half : box.bottom(by) + half,
          x1: box.left(by) - OVERHANG,
          x2: box.right(by) + OVERHANG,
        };
  return <line x2={line.x1} y2={line.y1} {...line} strokeWidth={3 / zoom} />;
};

/** Hints draws a dot at each place that a held item can take, and marks the target. */
export const Hints = (props: HintsProps): ReactElement => {
  const { zoom, target } = props;
  return (
    <svg className={CSS.BE("grid", "hints")} aria-hidden>
      {dotsOf(props).map(({ x, y }) => (
        <circle key={`${x},${y}`} cx={x} cy={y} r={2.5 / zoom} />
      ))}
      {target.next == null ? (
        <rect
          x={box.left(target.box) - OVERHANG}
          y={box.top(target.box) - OVERHANG}
          width={box.width(target.box) + 2 * OVERHANG}
          height={box.height(target.box) + 2 * OVERHANG}
          rx={2}
          strokeWidth={1.5 / zoom}
        />
      ) : (
        <Insertion next={target.next} zoom={zoom} />
      )}
    </svg>
  );
};

interface Drawn {
  itemKey: string;
  offset: xy.XY;
  hints?: HintsProps;
}

interface Drag {
  itemKey: string;
  /** sides are the items as the places arrange them, the held one included. */
  sides: Places.Sides;
  zoom: number;
  /** origin is where the item sat when the drag started. */
  origin: box.Box;
  spots: Places.Spot[];
  pointer: box.Box;
  target?: Places.Spot;
  free: boolean;
  listeners: AbortController;
}

export interface UsePlaceDragProps<I extends Places.Placeable> {
  nodeKey: string;
  bodyRef: RefObject<HTMLElement | null>;
  items: I[];
  /** sides are the items as the places arrange them. */
  sides: Places.Sides<I>;
  places: schematic.Places;
  frame: Places.Frame;
  allowCenter: boolean;
  inset?: Custom.Placement["inset"];
  foot?: number;
  onChange: (next: schematic.Places) => void;
}

export interface UsePlaceDragReturn<I extends Places.Placeable> {
  /** sides are the items as they draw, with the held item under the pointer. */
  sides: Places.Sides<I>;
  hints?: HintsProps;
  /** held is the key of the item that a person drags. */
  held?: string;
  /** offset is how far a held item that is on no side sits from its place. */
  offset: xy.XY;
  startDrag: (e: PointerEvent<HTMLElement>, itemKey: string) => void;
}

const shift = <I extends Places.Placeable>(
  sides: Places.Sides<I>,
  itemKey: string,
  offset: xy.XY,
): Places.Sides<I> => {
  const next = { ...sides };
  Object.values(sides).forEach((side) => {
    if (side.items.some(({ item }) => item.itemKey === itemKey))
      next[side.side] = Places.nudge(side, itemKey, offset);
  });
  return next;
};

const isFree = (e: { metaKey: boolean; ctrlKey: boolean }): boolean =>
  e.metaKey || e.ctrlKey;

/**
 * usePlaceDrag drags the items around a body. The item follows the pointer and lands
 * on the closest place on release. With Cmd or Ctrl held it lands where the pointer
 * leaves it, off its place. Escape puts it back.
 */
export const usePlaceDrag = <I extends Places.Placeable>({
  nodeKey,
  bodyRef,
  items,
  sides,
  places,
  frame,
  allowCenter,
  inset,
  foot,
  onChange,
}: UsePlaceDragProps<I>): UsePlaceDragReturn<I> => {
  const [drawn, setDrawn] = useState<Drawn | null>(null);
  // The places of a free drop with no nudge, drawn only to measure the nudge.
  const [preview, setPreview] = useState<schematic.Places | null>(null);
  const pressed = useRef("");
  const drag = useRef<Drag | null>(null);
  useEffect(
    () => () => {
      drag.current?.listeners.abort();
      // The release still comes after the node goes, and must store nothing.
      drag.current = null;
    },
    [],
  );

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

  const update = (d: Drag): void => {
    const offset = xy.scale(box.signedDims(d.pointer), 1 / d.zoom);
    d.target = Places.nearest(d.spots, box.translate(d.origin, offset));
    const { target, spots, zoom, itemKey } = d;
    const hints = d.free || target == null ? undefined : { spots, target, zoom };
    setDrawn({ itemKey, offset, hints });
  };

  const finish = (): void => {
    drag.current?.listeners.abort();
    drag.current = null;
    setDrawn(null);
    setPreview(null);
  };

  const placesOf = ({ itemKey, sides }: Drag, side: Places.Side): schematic.Places =>
    Places.drop(places, frame, sides, itemKey, side);

  // A floating item is on no side, so it takes a place as an item that does not float.
  const sidesWith = (itemKey: string): Places.Sides<I> => {
    const settled = items.map((i) =>
      i.itemKey === itemKey ? { ...i, floating: false } : i,
    );
    return Places.arrange(settled, places, frame, allowCenter);
  };

  const start = Cursor.useDrag({
    onStart: (loc, _, e) => {
      const itemKey = pressed.current;
      const body = bodyRef.current;
      const el = elementOf(itemKey);
      if (body == null || el == null) return;
      const { zoom, boxOf } = measure();
      const sizes = new Map<string, dimensions.Dimensions>();
      items.forEach(({ itemKey: key }) => {
        const item = elementOf(key);
        if (item == null) return;
        const size = box.dims(boxOf(item));
        // An item with nothing to show takes no place.
        if (size.width > 0 && size.height > 0) sizes.set(key, size);
      });
      const outer = Diagram.selectNode(nodeKey);
      const { left = 0, top = 0, right = 0, bottom = 0 } = inset ?? {};
      const drawing = box.construct(
        { x: left, y: top },
        {
          width: outer.clientWidth - left - right,
          height: outer.clientHeight - top - bottom,
        },
      );
      const listeners = new AbortController();
      const all = sidesWith(itemKey);
      const d: Drag = {
        itemKey,
        sides: all,
        zoom,
        origin: boxOf(el),
        spots: Places.spots(
          all,
          itemKey,
          { box: drawing, foot },
          sizes,
          SPACING,
          allowCenter,
        ),
        pointer: box.construct(loc, loc),
        free: isFree(e),
        listeners,
      };
      drag.current = d;
      const handleKey = (ke: KeyboardEvent): void => {
        if (ke.key === "Escape") {
          // Escape ends the drag only, and the selection stays.
          ke.stopPropagation();
          ke.preventDefault();
          finish();
          return;
        }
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
    onEnd: (_, e) => {
      const d = drag.current;
      if (d?.target == null || e.type === "pointercancel") return finish();
      let next = placesOf(d, d.target.side);
      if (d.free) {
        const offset = xy.scale(box.signedDims(d.pointer), 1 / d.zoom);
        const at = box.topLeft(box.translate(d.origin, offset));
        flushSync(() => {
          setDrawn(null);
          setPreview(next);
        });
        const el = elementOf(d.itemKey);
        if (el == null) return finish();
        const from = box.topLeft(measure().boxOf(el));
        const nudge = {
          x: Math.round(at.x - from.x),
          y: Math.round(at.y - from.y),
        };
        next = placesOf(d, Places.nudge(d.target.side, d.itemKey, nudge));
      }
      if (!deep.equal(next, places)) onChange(next);
      finish();
    },
  });

  const startDrag = (e: PointerEvent<HTMLElement>, itemKey: string): void => {
    // A press in a text that a person edits selects the text.
    if (e.target instanceof HTMLElement && e.target.isContentEditable) return;
    pressed.current = itemKey;
    start(e);
  };

  let shown = sides;
  if (preview != null) shown = Places.arrange(items, preview, frame, allowCenter);
  else if (drawn != null) shown = shift(sides, drawn.itemKey, drawn.offset);
  return {
    sides: shown,
    hints: drawn?.hints,
    held: drawn?.itemKey,
    offset: drawn?.offset ?? xy.ZERO,
    startDrag,
  };
};
