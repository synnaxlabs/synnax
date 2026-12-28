// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";

import { SavedData } from "@/platform/saved-data";

/** An end of the time to delete, with a handle on the timeline. */
export type Edge = "start" | "end";

export const EDGES: Edge[] = ["start", "end"];

/** Where the handles are, in pixels. An edge out of view has none. */
export type Handles = Partial<Record<Edge, number>>;

/** The label of a handle, under the axis. */
export interface EdgeChip {
  edge: Edge;
  left: number;
}

/** The time of the edge that is closest within reach, or else a whole millisecond. */
export const snap = (time: number, edges: TimeStamp[], reach: number): TimeStamp => {
  let closest = reach;
  let snapped: TimeStamp | undefined;
  for (const edge of edges) {
    const distance = Math.abs(Number(edge.valueOf()) - time);
    if (distance >= closest) continue;
    closest = distance;
    snapped = edge;
  }
  return snapped ?? TimeStamp.milliseconds(Math.round(time / 1e6));
};

const CHIP_GAP = 4;

/** Centers each chip on its handle, and moves two apart that would overlap. */
export const placeChips = (
  layout: SavedData.Layout,
  { start: a, end: b }: Handles,
): EdgeChip[] => {
  const chips: EdgeChip[] = [];
  if (a != null) chips.push({ edge: "start", left: SavedData.chipLeft(layout, a) });
  if (b != null) chips.push({ edge: "end", left: SavedData.chipLeft(layout, b) });
  if (a == null || b == null) return chips;
  const apart = SavedData.CHIP_WIDTH + CHIP_GAP;
  const [start, stop] = chips;
  if (stop.left >= start.left + apart) return chips;
  // Both stay in the timeline, with the gap at the middle of the handles.
  const [first, last] = [-Infinity, Infinity].map((x) => SavedData.chipLeft(layout, x));
  const middle = (a + b) / 2 + CHIP_GAP / 2;
  start.left = Math.max(first, Math.min(middle, last) - apart);
  stop.left = start.left + apart;
  return chips;
};
