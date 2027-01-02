// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, direction, type location, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Places } from "@/schematic/node/common/places";

// Matches the offset, the padding, the border, and the gap of a slot in grid.css.
const REM = 6;
export const SPACING: Places.Spacing = {
  offset: (2 / 3 + 0.5) * REM + 1,
  gap: REM / 2,
};
// Matches the gap of a part beside an item in grid.css.
const BESIDE_GAP = (2 * REM) / 3;

// From the edge of an item to the middle of the dot beside it.
const DOT_GAP = 4;
const MIN_DOT_DISTANCE = 5;
const OVERHANG = 2;

// The box that marks a landing place, a little larger than the item.
const markOf = (landing: box.Box): box.Box =>
  box.construct(
    { x: box.left(landing) - OVERHANG, y: box.top(landing) - OVERHANG },
    {
      width: box.width(landing) + 2 * OVERHANG,
      height: box.height(landing) + 2 * OVERHANG,
    },
  );

/** Layout is where the items of a symbol draw. */
export interface Layout {
  sides: Places.Sides;
  boxes: ReadonlyMap<string, box.Box>;
}

const edgeOf = ({
  direction: dir,
  before,
}: NonNullable<Places.Spot["next"]>): location.Outer => {
  if (dir === "x") return before ? "left" : "right";
  return before ? "top" : "bottom";
};

// The dot of a place on an empty side is in its middle. The dot of a place beside an
// item is next to that item where it draws now, so it never covers the item.
const dotOf = (
  { box: empty, next }: Places.Spot,
  { sides, boxes }: Layout,
  besides: Places.Sizes,
): xy.XY => {
  if (next == null) return box.center(empty);
  const { itemKey, direction: dir, before, between } = next;
  const by = boxes.get(itemKey) ?? next.box;
  const edge = edgeOf(next);
  let gap = between ? SPACING.gap / 2 : DOT_GAP;
  const beside = besides.get(itemKey);
  if (beside != null && Places.freeEdge(sides, itemKey) === edge)
    gap += BESIDE_GAP + beside[direction.dimension(dir)];
  return xy.set(box.center(by), dir, box.loc(by, edge) + (before ? -gap : gap));
};

/**
 * dotsOf returns the middles of the places that an item can take in place of its
 * target, none of them in the box of the target. Places that share a middle, such as
 * three alignments of a wide name, share a dot.
 * @param layout - Where the items draw with the held one on its target.
 * @param besides - The size of the part beside each item that has one.
 */
export const dotsOf = (
  spots: Places.Spot[],
  target: Places.Spot,
  layout: Layout,
  besides: Places.Sizes,
): xy.XY[] => {
  const dots: xy.XY[] = [];
  const mark = markOf(target.box);
  for (const spot of spots) {
    if (spot === target) continue;
    const dot = dotOf(spot, layout, besides);
    if (box.contains(mark, dot)) continue;
    if (dots.every((d) => xy.distance(d, dot) > MIN_DOT_DISTANCE)) dots.push(dot);
  }
  return dots;
};

/** HintsProps are the marks that show where a held item can land. */
export interface HintsProps {
  zoom: number;
  /** landing is the box that the item takes on release. */
  landing: box.Box;
  /** dots are the middles of the other places that the item can take. */
  dots: xy.XY[];
}

/** Hints draws a box where a held item lands, and a dot at each other place. */
export const Hints = ({ zoom, landing, dots }: HintsProps): ReactElement => (
  <svg className={CSS.BE("grid", "hints")} aria-hidden>
    {dots.map(({ x, y }) => (
      <circle key={`${x},${y}`} cx={x} cy={y} r={2.5 / zoom} />
    ))}
    <rect
      {...box.topLeft(markOf(landing))}
      {...box.dims(markOf(landing))}
      rx={4}
      strokeWidth={1.5 / zoom}
    />
  </svg>
);
