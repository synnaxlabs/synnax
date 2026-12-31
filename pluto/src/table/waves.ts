// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import type { Frozen } from "@/table/frozen";
import type { RowLayout } from "@/table/layout";
import { MARGIN, STEP } from "@/table/surface";
import type { Lane, Lanes } from "@/table/window";

/** How many new cells get their content in one frame. */
const WAVE = 50;

export interface UseLateArgs {
  rows: RowLayout[];
  /** The rows and columns on the page, or null for all of them. */
  lanes: Lanes | null;
  /** The part of the table on the page, with its margin. */
  zone: box.Box;
  /** Whether the size of the view is known. */
  isMeasured: boolean;
  /** Where each column and row stays in view, if it does. */
  lefts?: Frozen.Places;
  tops?: Frozen.Places;
  /** The cells that stay on the page wherever they are, by row. They never wait. */
  kept: ReadonlyMap<number, ReadonlySet<number>>;
  /** The cells that a person uses now, which never wait. */
  pinned: Partial<xy.XY>[];
}

/** The keys of the cells that wait for their content, by the index of their row. */
export type Late = ReadonlyMap<number, ReadonlySet<string>>;

// The cells that have their content: some of them, every cell of a small table, or null
// before the first draw.
type Page = ReadonlySet<string> | RowLayout[] | null;

interface State {
  page: Page;
  /** How many new cells got their content in this frame. */
  used: number;
}

const NOTHING: State = { page: null, used: 0 };
const NONE: Late = new Map();

// A cell fills after the ones of a lower rank: 0 in view at the last step of the zone,
// 1 where a scroll shorter than a step can bring it into view, and 2 further out.
type Rank = 0 | 1 | 2;
const RANKS: Rank[] = [0, 1, 2];

interface Place {
  index: number;
  rank: Rank;
}

const placesOf = (
  lanes: Lane[],
  [from, to]: [number, number],
  stays?: Frozen.Places,
): Place[] => {
  let start = 0;
  return lanes.flatMap(({ kind, index, size }) => {
    const at = start;
    start += size;
    if (kind !== "shown") return [];
    const isWithin = (by: number) => at < to + by && at + size > from - by;
    const rank = stays?.[index] != null || isWithin(0) ? 0 : isWithin(STEP) ? 1 : 2;
    return [{ index, rank }];
  });
};

interface Plan {
  page: Set<string>;
  late: Map<number, Set<string>>;
  /** How many cells of the frame the new ones take. */
  spent: number;
  /** Whether a new cell has its content now, also one that never waits. */
  added: boolean;
}

// planOf picks the cells that have their content now. The lowest rank comes first,
// from the top.
const planOf = (
  { rows, zone, lefts, tops, kept, pinned }: UseLateArgs,
  lanes: Lanes,
  page: Page,
  left: number,
): Plan => {
  const before = Array.isArray(page) ? new Set(page.flatMap((r) => r.cells)) : page;
  const plan: Plan = { page: new Set(), late: new Map(), spent: 0, added: false };
  const ys = placesOf(
    lanes.y,
    [box.top(zone) + MARGIN, box.bottom(zone) - MARGIN],
    tops,
  );
  const xs = placesOf(
    lanes.x,
    [box.left(zone) + MARGIN, box.right(zone) - MARGIN],
    lefts,
  );
  const waits = (x: number, y: number): boolean =>
    kept.get(y)?.has(x) !== true && !pinned.some((p) => p.x === x && p.y === y);
  for (const rank of RANKS)
    for (const y of ys)
      for (const x of xs) {
        if (Math.max(y.rank, x.rank) !== rank) continue;
        const key = rows[y.index].cells[x.index];
        if (before?.has(key) === true) {
          plan.page.add(key);
          continue;
        }
        if (before != null && waits(x.index, y.index)) {
          if (plan.spent >= left) {
            const row = plan.late.get(y.index);
            if (row == null) plan.late.set(y.index, new Set([key]));
            else row.add(key);
            continue;
          }
          plan.spent++;
        }
        plan.added = true;
        plan.page.add(key);
      }
  return plan;
};

/**
 * Spreads the content of many new cells over some frames, so a large edit or a long
 * scroll drops none. A cell that has its content keeps it, and the first draw of a
 * table is whole.
 * @returns the cells to show with no content for now.
 */
export const useLate = (args: UseLateArgs): Late => {
  const { rows, lanes, isMeasured } = args;
  const [{ page, used }, setState] = useState(NOTHING);
  // The state changes in the render that draws the cells, so no later one can take the
  // content of a cell away.
  let late: Late = NONE;
  if (!isMeasured) {
    if (page != null) setState(NOTHING);
  } else if (lanes == null) {
    if (page !== rows) setState({ page: rows, used: 0 });
  } else {
    const plan = planOf(args, lanes, page, WAVE - used);
    ({ late } = plan);
    const isSame = !plan.added && page instanceof Set && page.size === plan.page.size;
    if (!isSame) setState({ page: plan.page, used: used + plan.spent });
  }
  useEffect(() => {
    if (used === 0) return;
    const frame = requestAnimationFrame(() => setState((s) => ({ ...s, used: 0 })));
    return () => cancelAnimationFrame(frame);
  }, [page, used]);
  return late;
};
