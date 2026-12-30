// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/client";
import { type border, box, deep, type dimensions, direction, xy } from "@synnaxlabs/x";
import { useSyncExternalStore } from "react";

import type { Borders } from "@/table/borders";
import type { RowFormat } from "@/table/format";
import { Frozen } from "@/table/frozen";
import { boundsOf } from "@/table/layout";
import type { Merges } from "@/table/merge/merge";
import { offsetOf, type Sizes } from "@/table/sizing";
import type { ScrollSource } from "@/table/surface";

/** Where the content of a merged cell is, in px from the top left of its own cell. */
export interface Area extends xy.XY, dimensions.Dimensions {
  /** How much of the content is under the frozen cells, on each axis. */
  cut: xy.XY;
  /** Whether the content ends with the frozen cells, because the rest is under them. */
  isShort: Record<direction.Direction, boolean>;
}

/** The content of a merged cell. */
export interface Content {
  /** The keys of the last row and column that it covers. */
  last: Record<"row" | "column", string>;
  /** Whether it starts in the frozen cells, on each axis. */
  stays: Frozen.Stays;
  borderRadius?: border.CrudeRadius;
  /** The height that the line on its bottom edge takes from it. */
  bottomInset: number;
  /** Changes with the scroll when it goes across the edge of the frozen cells. */
  area: Pick<ScrollSource, "subscribe"> & { get: () => Area };
}

/** How a cell that is part of a merged cell draws. */
export interface Drawn {
  /** The color behind it, when the cell with the content is another one. */
  fillColor?: color.Ref;
  /** The content. The cells that the merged cell covers have none. */
  content?: Content;
}

/** The cells that are part of a merged cell, by their key. */
export type DrawnCells = ReadonlyMap<string, Drawn>;

export interface DrawnOfArgs {
  merges: Merges;
  /** The merged cells after the move in progress, if there is one. */
  landed?: Merges;
  /** The cells, the keys and the sizes, in the order that the move gives them. */
  rows: RowFormat[];
  columns: string[];
  sizes: Sizes;
  frozen: Frozen.Frozen;
  /** The height that the bottom line of each cell takes from it. */
  bottomInsetOf: (cell: string) => number;
  /** The radius of each corner of the table. */
  corners: Borders.Corners;
  /** Where the table starts in its container. */
  offset: xy.XY;
  scroll: ScrollSource;
}

// The line at the edge of the frozen cells, which a merged cell across it draws itself.
const EDGE_WIDTH = 2;

/** Where one axis of the content of a merged cell is. */
interface Span {
  start: number;
  end: number;
  /** Where its own cell starts. */
  own: number;
  startStays: boolean;
  endStays: boolean;
  ownStays: boolean;
  frozen: number;
  /** Whether what is under the frozen cells must be cut off. */
  isCut: boolean;
}

const placeOn = (span: Span, past: number) => {
  // Where a place shows, once the cells that do not stay in view are scrolled.
  const at = (place: number, stays: boolean): number => (stays ? place : place - past);
  const start = at(span.start, span.startStays);
  const end = at(span.end, span.endStays);
  const isShort = span.startStays && !span.endStays && end <= span.frozen;
  return {
    from: start - at(span.own, span.ownStays),
    size: (isShort ? span.frozen : end) - start,
    cut: span.isCut ? Math.max(0, span.frozen - start) : 0,
    isShort,
  };
};

const NEVER: ScrollSource["subscribe"] = () => () => {};

const areaOf = (
  spans: Record<direction.Direction, Span>,
  { offset, scroll }: Pick<DrawnOfArgs, "offset" | "scroll">,
): Content["area"] => {
  const read = (at: xy.XY): Area => {
    const x = placeOn(spans.x, Math.max(0, at.x - offset.x));
    const y = placeOn(spans.y, Math.max(0, at.y - offset.y));
    return {
      x: x.from,
      y: y.from,
      width: x.size,
      height: y.size,
      cut: { x: x.cut, y: y.cut },
      isShort: { x: x.isShort, y: y.isShort },
    };
  };
  const follows = (["x", "y"] as const).some((dir) => {
    const { startStays, endStays, ownStays, isCut } = spans[dir];
    return isCut || startStays !== endStays || startStays !== ownStays;
  });
  if (!follows) {
    const area = read(xy.ZERO);
    return { subscribe: NEVER, get: () => area };
  }
  // A step of the scroll that changes nothing gives the same area, and no render.
  let last: Area | null = null;
  const get = (): Area => {
    const next = read(scroll.get());
    if (last == null || !deep.equal(last, next)) last = next;
    return last;
  };
  return { subscribe: scroll.subscribe, get };
};

/**
 * @returns how each cell that is part of a merged cell draws. The content stays in the
 * cell that holds it while a move is in progress, and goes to where it will land.
 */
export const drawnOf = ({
  merges,
  landed = merges,
  rows,
  columns,
  sizes,
  frozen,
  bottomInsetOf,
  corners,
  offset,
  scroll,
}: DrawnOfArgs): DrawnCells => {
  const drawn = new Map<string, Drawn>();
  if (merges.size === 0) return drawn;
  const places = new Map<string, xy.XY & { fillColor?: color.Ref }>();
  rows.forEach(({ cells }, y) =>
    cells.forEach(({ key, fillColor }, x) => places.set(key, { x, y, fillColor })),
  );
  const after = new Map([...landed.values()].map((merged) => [merged.mark, merged]));
  const last = { x: columns.length - 1, y: rows.length - 1 };
  for (const merged of new Set(merges.values())) {
    const [holder] = merged.cells;
    const own = places.get(holder);
    if (own == null) continue;
    // Another session can remove some of the cells after the last step of the move.
    const left = after.get(merged.mark)?.cells.filter((key) => places.has(key)) ?? [];
    const cells = left.length > 0 ? left : [holder];
    const { start, end } = boundsOf(cells.flatMap((key) => places.get(key) ?? []));
    const startStays = Frozen.staysOf(frozen, start);
    const endStays = Frozen.staysOf(frozen, end);
    const ownStays = Frozen.staysOf(frozen, own);
    const spanOf = (dir: direction.Direction): Span => {
      const other = direction.swap(dir);
      return {
        start: offsetOf(sizes[dir], start[dir]),
        end: offsetOf(sizes[dir], end[dir] + 1),
        own: offsetOf(sizes[dir], own[dir]),
        startStays: startStays[dir],
        endStays: endStays[dir],
        ownStays: ownStays[dir],
        frozen: frozen.size[dir],
        // Frozen rows are in front of frozen columns, so only a cell that goes down out
        // of them can show over the columns.
        isCut:
          dir === "x" &&
          frozen.count.x > 0 &&
          !startStays.x &&
          startStays[other] !== endStays[other],
      };
    };
    const isTop = start.y === 0;
    const isBottom = end.y === last.y;
    const isLeft = start.x === 0;
    const isRight = end.x === last.x;
    const width = end.x - start.x + 1;
    cells.forEach((cell) => drawn.set(cell, { fillColor: own.fillColor }));
    drawn.set(holder, {
      content: {
        last: { row: rows[end.y].key, column: columns[end.x] },
        stays: startStays,
        borderRadius: {
          topLeft: isTop && isLeft ? corners.topLeft : 0,
          topRight: isTop && isRight ? corners.topRight : 0,
          bottomRight: isBottom && isRight ? corners.bottomRight : 0,
          bottomLeft: isBottom && isLeft ? corners.bottomLeft : 0,
        },
        bottomInset: Math.max(
          ...cells.slice(-width).map(bottomInsetOf),
          startStays.y && !endStays.y ? EDGE_WIDTH : 0,
        ),
        area: areaOf({ x: spanOf("x"), y: spanOf("y") }, { offset, scroll }),
      },
    });
  }
  return drawn;
};

/** The merged cells of a table, and what places them. */
export interface Placed extends Pick<DrawnOfArgs, "merges" | "sizes" | "frozen"> {}

const edgesOf = (sizes: number[]): number[] => {
  let edge = 0;
  return [0, ...sizes.map((size) => (edge += size))];
};

// marksNear returns the marks of the merged cells with a part in the zone.
const marksNear = ({ merges, sizes, frozen }: Placed, zone: box.Box): Set<string> => {
  const edges = { x: edgesOf(sizes.x), y: edgesOf(sizes.y) };
  const from = { x: box.left(zone), y: box.top(zone) };
  const to = { x: box.right(zone), y: box.bottom(zone) };
  const near = [...new Set(merges.values())].filter(({ start, end }) =>
    (["x", "y"] as const).every(
      (dir) =>
        start[dir] < frozen.count[dir] ||
        (edges[dir][start[dir]] < to[dir] && edges[dir][end[dir] + 1] > from[dir]),
    ),
  );
  return new Set(near.map(({ mark }) => mark));
};

/**
 * @returns the places of the cells that hold the content of the merged cells with a
 * part in a zone of the table. The cell itself can be outside of it.
 * @param zone - The zone, in px from the first cell.
 * @param landed - The merged cells after the move in progress, if there is one.
 */
export const holdersIn = (
  zone: box.Box,
  still: Placed,
  landed: Placed = still,
): xy.XY[] => {
  if (still.merges.size === 0) return [];
  const near = marksNear(still, zone);
  if (landed !== still) marksNear(landed, zone).forEach((mark) => near.add(mark));
  return [...new Set(still.merges.values())].flatMap(({ mark, start }) =>
    near.has(mark) ? [start] : [],
  );
};

const noArea = (): null => null;

/** @returns where the content of a merged cell is now, or null without any. */
export const useArea = (content?: Content): Area | null =>
  useSyncExternalStore<Area | null>(
    content?.area.subscribe ?? NEVER,
    content?.area.get ?? noArea,
  );
