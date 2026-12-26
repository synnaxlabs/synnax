// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";
import { createContext, type RefObject, use, useLayoutEffect } from "react";

import type { Reported } from "@/schematic/reported";

/**
 * Starts returns the point on the pipe at each port of a node where the pipe's ends
 * look starts, from the top left of the node's box, in diagram units. A tank reports
 * the face of each nozzle's neck, clear of the nozzle's fillets, where the pipe and its
 * look begin. The first call measures the node, so a call before every symbol has drawn
 * lays the page out once per symbol.
 */
export type Starts = () => ReadonlyMap<string, xy.XY>;

const Context = createContext<Reported.Store<Starts> | null>(null);
Context.displayName = "Handle.StartsContext";

/** StartsProvider gives the nodes of a schematic the store they report starts to. */
export const StartsProvider = Context;

const round = (v: number): number => Math.round(v * 100) / 100;

/** measure moves each point from the top left of inner to that of the node's box, from
 * which the schematic reads a start, as it reads a keepout. */
const measure = (
  nodeEl: HTMLElement,
  inner: Element,
  points: Array<[string, xy.XY]>,
): ReadonlyMap<string, xy.XY> => {
  const box = nodeEl.getBoundingClientRect();
  const own = inner.getBoundingClientRect();
  const scale = nodeEl.offsetWidth === 0 ? 1 : box.width / nodeEl.offsetWidth;
  const origin = { x: (own.left - box.left) / scale, y: (own.top - box.top) / scale };
  return new Map(points.map(([port, at]) => [port, xy.translate(origin, at)]));
};

/**
 * useReportStarts reports the point on the pipe at each port of the node that holds
 * inner where the pipe's look starts. Each point is from the top left of inner. Outside
 * a schematic that draws pipes it does nothing.
 */
export const useReportStarts = (
  inner: RefObject<Element | null>,
  starts: ReadonlyMap<string, xy.XY>,
): void => {
  const store = use(Context);
  // Rounded, so a start that drifts by a rounding error does not lay lines out again.
  const key = JSON.stringify(
    [...starts].map(([port, { x, y }]) => [port, { x: round(x), y: round(y) }]),
  );
  useLayoutEffect(() => {
    const el = inner.current;
    const nodeEl = el?.closest<HTMLElement>(".react-flow__node");
    const node = nodeEl?.dataset.id;
    if (store == null || el == null || nodeEl == null || node == null) return;
    const points = JSON.parse(key) as Array<[string, xy.XY]>;
    if (points.length === 0) return;
    let measured: ReadonlyMap<string, xy.XY> | null = null;
    store.set(node, () => {
      if (measured == null) measured = measure(nodeEl, el, points);
      return measured;
    });
    return () => store.delete(node);
  }, [store, inner, key]);
};
