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
 * Starts holds the point on the pipe at each port of a node where the pipe's ends look
 * starts, from the top left of the node's box, in diagram units. A tank reports the
 * face of each nozzle's neck, clear of the nozzle's fillets, where the pipe and its
 * look begin.
 */
export type Starts = ReadonlyMap<string, xy.XY>;

const Context = createContext<Reported.Store<Starts> | null>(null);
Context.displayName = "Handle.StartsContext";

/** StartsProvider gives the nodes of a schematic the store they report starts to. */
export const StartsProvider = Context;

const round = (v: number): number => Math.round(v * 100) / 100;

/**
 * useReportStarts reports the point on the pipe at each port of the node that holds
 * inner where the pipe's look starts. Each point is from the top left of inner. Outside
 * a schematic that draws pipes it does nothing.
 */
export const useReportStarts = (
  inner: RefObject<Element | null>,
  starts: Starts,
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
    // The schematic reads a start from the top left of the node's box, as it reads a
    // keepout, so inner's place in the box is measured.
    const box = nodeEl.getBoundingClientRect();
    const own = el.getBoundingClientRect();
    const scale = nodeEl.offsetWidth === 0 ? 1 : box.width / nodeEl.offsetWidth;
    const origin = { x: (own.left - box.left) / scale, y: (own.top - box.top) / scale };
    const points = JSON.parse(key) as Array<[string, xy.XY]>;
    if (points.length === 0) return;
    store.set(
      node,
      new Map(points.map(([port, at]) => [port, xy.translate(origin, at)])),
    );
    return () => store.delete(node);
  }, [store, inner, key]);
};
