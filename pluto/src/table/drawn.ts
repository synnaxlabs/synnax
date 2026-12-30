// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { direction, xy } from "@synnaxlabs/x";

import { Borders } from "@/table/borders";
import type { RowFormat } from "@/table/format";
import { Frozen } from "@/table/frozen";
import { Merge } from "@/table/merge";
import { Move } from "@/table/move";
import type { Sizes } from "@/table/sizing";
import type { ScrollSource } from "@/table/surface";

export interface UseDrawnArgs extends Frozen.ConstructArgs {
  formats: RowFormat[];
  /** The keys of the columns, in order. */
  columns: string[];
  merges: Merge.Merges;
  /** The rows and columns that stay in view with no move in progress. */
  frozen: Frozen.Frozen;
  /** The axes on which the table is scrolled. */
  scrolled: Record<direction.Direction, boolean>;
  scroll: ScrollSource;
  /** Where the table starts in its container. */
  offset: xy.XY;
  gridlines: boolean;
  indicators: boolean;
  /** The radius of a round corner, in px. */
  radius: number;
  movedRows: Move.Plan | null;
  movedColumns: Move.Plan | null;
}

export interface UseDrawnReturn {
  sizes: Sizes;
  formats: RowFormat[];
  strokes: Borders.Strokes;
  corners: Borders.Corners;
  /** The height that the bottom line of each cell takes from it, by row. */
  bottomInsets: number[][];
  frozen: Frozen.Frozen;
  /** Where cells are out of view. */
  covered: Borders.Covered;
  lefts?: Frozen.Places;
  tops?: Frozen.Places;
  /** The cells that are part of a merged cell, for each row that has any. */
  merged: (Merge.DrawnCells | undefined)[];
}

// The compiler caches no value across a hook, and ties values that share an object to
// each other. What a hook returns is final to it, so each of these keeps its value
// until its own inputs change. New corners render every row.
const useStrokes = (
  formats: RowFormat[],
  gridlines: boolean,
  indicators: boolean,
  merges: Merge.Merges,
): Borders.Strokes => Borders.construct(formats, { gridlines, indicators, merges });

const useBottomInsets = (strokes: Borders.Strokes, kept: number): number[][] =>
  Borders.bottomInsets(strokes, kept);

const useMerged = (
  rows: RowFormat[],
  bottomInsets: number[][],
  args: Omit<Merge.DrawnOfArgs, "bottomInsetOf">,
): UseDrawnReturn["merged"] => {
  if (args.merges.size === 0) return [];
  const insets = new Map(
    rows.flatMap(({ cells }, y) =>
      cells.map(({ key }, x) => [key, bottomInsets[y][x]]),
    ),
  );
  const drawn = Merge.drawnOf({
    ...args,
    bottomInsetOf: (cell) => insets.get(cell) ?? 0,
  });
  return rows.map(({ cells }) =>
    cells.some(({ key }) => drawn.has(key)) ? drawn : undefined,
  );
};

const useCovered = (
  scrolled: UseDrawnArgs["scrolled"],
  { count: { x, y } }: Frozen.Frozen,
): Borders.Covered => ({
  x: scrolled.x && x > 0 ? x : undefined,
  y: scrolled.y && y > 0 ? y : undefined,
});

/**
 * @returns what the table draws, and where. A move in progress shows its rows and
 * columns in their new order, so it can carry one across the edge of the frozen ones.
 */
export const useDrawn = ({
  sizes: { x: widths, y: heights },
  formats: given,
  columns,
  merges,
  frozen: { count: kept },
  count,
  view,
  inset,
  scrolled,
  scroll,
  offset,
  gridlines,
  indicators,
  radius,
  movedRows,
  movedColumns,
}: UseDrawnArgs): UseDrawnReturn => {
  const sizes = {
    x: Move.arrange(widths, movedColumns),
    y: Move.arrange(heights, movedRows),
  };
  const frozen = Frozen.use({
    sizes,
    count: {
      x: Move.countAfter(count.x, movedColumns),
      y: Move.countAfter(count.y, movedRows),
    },
    view,
    inset,
  });
  const covered = useCovered(scrolled, frozen);
  const still = useStrokes(given, gridlines, indicators, merges);
  const isMoving = movedRows != null || movedColumns != null;
  const { merges: landed = merges, lines } = movedRows ?? movedColumns ?? {};
  const formats = isMoving
    ? Move.arrange(given, movedRows).map((row) => ({
        ...row,
        cells: Move.arrange(row.cells, movedColumns).map((cell) => ({
          ...cell,
          borders: lines?.get(cell.key) ?? cell.borders,
        })),
      }))
    : given;
  const strokes = isMoving
    ? Borders.construct(formats, { gridlines, indicators, merges: landed })
    : still;
  // A row keeps its corners and its insets while a move slides it.
  const corners = Borders.corners(still, { indicators, radius, covered });
  const bottomInsets = useBottomInsets(still, kept.y);
  const merged = useMerged(given, bottomInsets, {
    merges,
    landed,
    rows: formats,
    columns: Move.arrange(columns, movedColumns),
    sizes,
    frozen,
    corners,
    offset,
    scroll,
  });
  return {
    sizes,
    formats,
    strokes: Borders.showEdges(strokes, covered),
    corners,
    bottomInsets,
    merged,
    frozen,
    covered,
    lefts: Frozen.placesOf(
      widths,
      Move.firstOf(widths.length, frozen.count.x, movedColumns),
      inset,
    ),
    tops: Frozen.placesOf(
      heights,
      Move.firstOf(heights.length, frozen.count.y, movedRows),
      inset,
    ),
  };
};
