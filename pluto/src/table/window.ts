// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { box, type direction, type xy } from "@synnaxlabs/x";

import type { Frozen } from "@/table/frozen";
import type { RowLayout } from "@/table/layout";
import type { Sizes } from "@/table/sizing";

/** A table with no more cells than this has all of them on the page. */
const WHOLE = 2500;

/** @returns whether a table is small enough to have all of its cells on the page. */
export const isWhole = (rows: { cells: unknown[] }[]): boolean =>
  rows.length * (rows[0]?.cells.length ?? 0) <= WHOLE;

/**
 * Some of the rows or columns of a table, in order. A shown one has its cells on the
 * page, and a kept one only the cells that must stay there. A gap stands for a run of
 * the others.
 */
export interface Lane {
  kind: "shown" | "kept" | "gap";
  /** The index of the row or column, or of the first one of a gap. */
  index: number;
  size: number;
}

/** The rows and columns of a table that are on the page. */
export type Lanes = Record<direction.Direction, Lane[]>;

const lanesAlong = (
  sizes: number[],
  shifts: number[] | undefined,
  [from, to]: [number, number],
  pinned: number[],
  places: Frozen.Places | undefined,
  kept: number[],
): Lane[] => {
  const lanes: Lane[] = [];
  const pins = new Set(pinned);
  const keeps = new Set(kept);
  let start = 0;
  sizes.forEach((size, index) => {
    const meets = (at: number): boolean => at < to && at + size > from;
    let kind: Lane["kind"] = "gap";
    if (
      meets(start) ||
      meets(start + (shifts?.[index] ?? 0)) ||
      pins.has(index) ||
      places?.[index] != null
    )
      kind = "shown";
    else if (keeps.has(index)) kind = "kept";
    start += size;
    const last = lanes.at(-1);
    if (kind === "gap" && last?.kind === "gap") last.size += size;
    else lanes.push({ kind, index, size });
  });
  return lanes;
};

export interface UseLanesProps {
  rows: RowLayout[];
  sizes: Sizes;
  /** The part of the table to have on the page, from its first cell, in px. */
  zone: box.Box;
  /** How far a move in progress slides each row and column. */
  rowShifts?: number[];
  columnShifts?: number[];
  /** Rows (y) and columns (x) that show wherever they are. */
  pinned: Partial<xy.XY>[];
  /** Where each column and row stays in view, if it does. Those always show. */
  lefts?: Frozen.Places;
  tops?: Frozen.Places;
  /** Cells that stay on the page wherever they are. */
  kept: xy.XY[];
}

/**
 * @returns the rows and columns to have on the page, or null for all of them. Each axis
 * keeps its identity until it changes.
 */
export const useLanes = ({
  rows,
  sizes,
  zone,
  rowShifts,
  columnShifts,
  pinned,
  lefts,
  tops,
  kept,
}: UseLanesProps): Lanes | null => {
  const left = box.left(zone);
  const right = box.right(zone);
  const top = box.top(zone);
  const bottom = box.bottom(zone);
  const x = useAxis("x", sizes.x, columnShifts, left, right, pinned, lefts, kept);
  const y = useAxis("y", sizes.y, rowShifts, top, bottom, pinned, tops, kept);
  return isWhole(rows) ? null : { x, y };
};

// A hook, so the compiler caches the lanes of one axis apart from the other.
const useAxis = (
  dir: direction.Direction,
  sizes: number[],
  shifts: number[] | undefined,
  from: number,
  to: number,
  pinned: Partial<xy.XY>[],
  places: Frozen.Places | undefined,
  kept: xy.XY[],
): Lane[] =>
  useMemoDeepEqual(
    lanesAlong(
      sizes,
      shifts,
      [from, to],
      pinned.flatMap((p) => p[dir] ?? []),
      places,
      kept.map((k) => k[dir]),
    ),
  );
