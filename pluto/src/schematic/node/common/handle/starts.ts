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

/**
 * Starts holds, for each node that reports them, the point on the pipe at each of its
 * ports where the pipe's ends look starts, from the top left of the node's box, in
 * diagram units. A tank reports where the flange of each nozzle stands, so a pipe draws
 * its look there, clear of the nozzle's fillets.
 */
export interface Starts {
  subscribe: (onChange: () => void) => () => void;
  get: () => ReadonlyMap<string, ReadonlyMap<string, xy.XY>>;
  set: (node: string, starts: ReadonlyMap<string, xy.XY>) => void;
  delete: (node: string) => void;
}

const same = (a: ReadonlyMap<string, xy.XY>, b: ReadonlyMap<string, xy.XY>): boolean =>
  a.size === b.size &&
  [...a].every(([port, at]) => {
    const other = b.get(port);
    return other != null && xy.equals(other, at);
  });

/** createStarts creates an empty store, which notifies only when a node's starts
 * change. */
export const createStarts = (): Starts => {
  let current = new Map<string, ReadonlyMap<string, xy.XY>>();
  const listeners = new Set<() => void>();
  const publish = (next: Map<string, ReadonlyMap<string, xy.XY>>): void => {
    current = next;
    listeners.forEach((l) => l());
  };
  return {
    subscribe: (onChange) => {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
    get: () => current,
    set: (node, starts) => {
      const prev = current.get(node) ?? new Map<string, xy.XY>();
      if (same(prev, starts)) return;
      publish(new Map(current).set(node, starts));
    },
    delete: (node) => {
      if (!current.has(node)) return;
      const next = new Map(current);
      next.delete(node);
      publish(next);
    },
  };
};

const Context = createContext<Starts | null>(null);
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
    // The schematic reads a start from the top left of the node's box, as it reads a
    // keepout, so inner's place in the box is measured.
    const box = nodeEl.getBoundingClientRect();
    const own = el.getBoundingClientRect();
    const scale = nodeEl.offsetWidth === 0 ? 1 : box.width / nodeEl.offsetWidth;
    const origin = { x: (own.left - box.left) / scale, y: (own.top - box.top) / scale };
    const points = JSON.parse(key) as Array<[string, xy.XY]>;
    store.set(
      node,
      new Map(points.map(([port, at]) => [port, xy.translate(origin, at)])),
    );
    return () => store.delete(node);
  }, [store, inner, key]);
};
