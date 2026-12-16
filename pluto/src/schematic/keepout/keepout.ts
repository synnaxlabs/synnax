// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { createContext, type RefObject, use, useLayoutEffect } from "react";

export interface Part {
  box: box.Box;
  /** A pipe can meet its own drawing but must keep clear of names and supports. */
  drawing: boolean;
}

/**
 * Store holds, for each node, the boxes outside its body that lines keep clear of: its
 * name, a drawing that spills over it, and the supports of a tank. Each box is relative
 * to the node's top left, in diagram units.
 */
export interface Store {
  subscribe: (onChange: () => void) => () => void;
  get: () => ReadonlyMap<string, Part[]>;
  /**
   * report queues a read of the parts of the node element el. The store reads every
   * queued node in one pass on the next frame, then notifies once if any box changed.
   */
  report: (node: string, el: HTMLElement) => void;
  delete: (node: string) => void;
}

/** SAME is how far a box may drift, from rounding at another zoom, and still count as
 * unchanged. */
const SAME = 0.5;

const sameParts = (a: Part[], b: Part[]): boolean =>
  a.length === b.length &&
  a.every(
    ({ box: x, drawing }, i) =>
      drawing === b[i].drawing &&
      Math.abs(box.left(x) - box.left(b[i].box)) < SAME &&
      Math.abs(box.top(x) - box.top(b[i].box)) < SAME &&
      Math.abs(box.width(x) - box.width(b[i].box)) < SAME &&
      Math.abs(box.height(x) - box.height(b[i].box)) < SAME,
  );

const DRAWING = ".pluto-custom-drawing__frame > svg";

/**
 * PART selects the name of a symbol, a drawing that its frame lets spill over the node,
 * as a line part drawn for a wide pipe does, and each support of a tank. Lines keep
 * clear of these only: status badges come and go with live data and control, and lines
 * must not move when they do.
 */
const PART = `.pluto-grid__item > .pluto-symbol__label, ${DRAWING}, .pluto-tank__support`;

const nodeOf = (inner: RefObject<Element | null>): HTMLElement | null =>
  inner.current?.closest<HTMLElement>(".react-flow__node") ?? null;

/** measure reads the box of each part of a node element, relative to the node's top
 * left, in diagram units. */
const measure = (nodeEl: HTMLElement): Part[] => {
  const nodeRect = nodeEl.getBoundingClientRect();
  if (nodeEl.offsetWidth === 0) return [];
  const scale = nodeRect.width / nodeEl.offsetWidth;
  const out: Part[] = [];
  nodeEl.querySelectorAll(PART).forEach((el) => {
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0) return;
    out.push({
      drawing: el.matches(DRAWING),
      box: box.construct(
        { x: (r.left - nodeRect.left) / scale, y: (r.top - nodeRect.top) / scale },
        { width: r.width / scale, height: r.height / scale },
      ),
    });
  });
  return out;
};

/**
 * createStore creates an empty store. frame schedules the pass that reads queued nodes,
 * once per frame, so a render of many nodes lays the page out once.
 */
export const createStore = (
  frame: (read: () => void) => void = requestAnimationFrame,
): Store => {
  let current = new Map<string, Part[]>();
  const listeners = new Set<() => void>();
  const queued = new Map<string, HTMLElement>();
  let scheduled = false;
  const publish = (next: Map<string, Part[]>): void => {
    current = next;
    listeners.forEach((l) => l());
  };
  const read = (): void => {
    scheduled = false;
    let next: Map<string, Part[]> | null = null;
    for (const [node, el] of queued) {
      const parts = measure(el);
      const prev = current.get(node);
      if (prev != null && sameParts(prev, parts)) continue;
      next ??= new Map(current);
      next.set(node, parts);
    }
    queued.clear();
    if (next != null) publish(next);
  };
  return {
    subscribe: (onChange) => {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
    get: () => current,
    report: (node, el) => {
      queued.set(node, el);
      if (scheduled) return;
      scheduled = true;
      frame(read);
    },
    delete: (node) => {
      queued.delete(node);
      if (!current.has(node)) return;
      const next = new Map(current);
      next.delete(node);
      publish(next);
    },
  };
};

export const Context = createContext<Store | null>(null);
Context.displayName = "Keepout.Context";

/**
 * useReport keeps the store's boxes for a node in step with the parts of the symbol
 * drawn outside its body. `inner` holds any element inside the node. `layout` names
 * what places the parts, such as the side each sits on. It queues a read on mount, when
 * layout changes, and when the node or a part resizes, never on a move. Outside a
 * schematic that routes lines it does nothing.
 */
export const useReport = (
  node: string,
  inner: RefObject<HTMLElement | null>,
  layout: string,
): void => {
  const store = use(Context);
  useLayoutEffect(() => {
    const el = nodeOf(inner);
    if (store == null || el == null) return;
    store.report(node, el);
    const observer = new ResizeObserver(() => store.report(node, el));
    observer.observe(el);
    el.querySelectorAll(PART).forEach((part) => observer.observe(part));
    return () => observer.disconnect();
  }, [store, node, inner, layout]);
  useLayoutEffect(() => {
    if (store == null) return;
    return () => store.delete(node);
  }, [store, node]);
};

/**
 * useRemeasure queues a read of the node that holds inner whenever key changes. A part
 * that changes size while its node keeps its size, such as a drawing sized to its pipe,
 * passes what sizes it as key.
 */
export const useRemeasure = (inner: RefObject<Element | null>, key: unknown): void => {
  const store = use(Context);
  useLayoutEffect(() => {
    const el = nodeOf(inner);
    const node = el?.dataset.id;
    if (store == null || el == null || node == null) return;
    store.report(node, el);
  }, [store, inner, key]);
};
