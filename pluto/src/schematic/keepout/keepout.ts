// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, observe } from "@synnaxlabs/x";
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
  /** subscribeItems notifies when a readout or a placed control icon moves or
   * changes size. */
  subscribeItems: (onChange: () => void) => () => void;
  /** readouts holds the box of the readout of each node, which lines may cross. */
  readouts: () => ReadonlyMap<string, box.Box>;
  /** icons holds the box of the control icon of each node that has it on a side, at a
   * scale of one. Lines may cross it. */
  icons: () => ReadonlyMap<string, box.Box>;
  /** refits counts the reads that refit asked for. Each notifies the subscribers of the
   * items. */
  refits: () => number;
  /**
   * report queues a read of the parts of the node element el. The store reads every
   * queued node in one pass on the next frame, then notifies once if any box changed.
   */
  report: (node: string, el: HTMLElement) => void;
  /**
   * refit queues a read of a node that draws at a size that no live value gave it. It
   * does nothing before the first report of the node.
   */
  refit: (node: string) => void;
  delete: (node: string) => void;
}

/** SAME is how far a box may drift, from rounding at another zoom, and still count as
 * unchanged. */
const SAME = 0.5;

const sameBox = (a: box.Box, b: box.Box): boolean =>
  Math.abs(box.left(a) - box.left(b)) < SAME &&
  Math.abs(box.top(a) - box.top(b)) < SAME &&
  Math.abs(box.width(a) - box.width(b)) < SAME &&
  Math.abs(box.height(a) - box.height(b)) < SAME;

const sameParts = (a: Part[], b: Part[]): boolean =>
  a.length === b.length &&
  a.every(({ box, drawing }, i) => drawing === b[i].drawing && sameBox(box, b[i].box));

const DRAWING = ".pluto-custom-drawing__frame > svg";

/**
 * PART selects the name of a symbol, a drawing that its frame lets spill over the node,
 * as a line part drawn for a wide pipe does, and each support of a tank. Lines keep
 * clear of these only: status badges come and go with live data and control, and lines
 * must not move when they do.
 */
const PART = `.pluto-grid__item .pluto-symbol__label, ${DRAWING}, .pluto-tank__support`;

const READOUT = ".pluto-symbol__readout";

/**
 * ICON selects a control icon on a side of its symbol, or the room that it leaves. A
 * hidden icon that shows for a moment takes no room.
 */
const ICON =
  ".pluto-grid__item > :is(.pluto-control-icon, .pluto-control-icon__room)" +
  ":not(.pluto-symbol-control-icon--outside)";

const nodeOf = (inner: RefObject<Element | null>): HTMLElement | null =>
  inner.current?.closest<HTMLElement>(".react-flow__node") ?? null;

interface Measured {
  parts: Part[];
  readout?: box.Box;
  icon?: box.Box;
}

/** unscale returns the box that el has without its own scale, which keeps the origin of
 * its transform in place. */
const unscale = (el: HTMLElement, b: box.Box): box.Box => {
  const { offsetWidth: width, offsetHeight: height } = el;
  const grown = box.width(b) / width - 1;
  const [x, y] = getComputedStyle(el).transformOrigin.split(" ").map(parseFloat);
  const { x: left, y: top } = box.topLeft(b);
  return box.construct({ x: left + x * grown, y: top + y * grown }, { width, height });
};

/** measure reads the box of each part of a node element, of its readout, and of its
 * placed icon, relative to the node's top left, in diagram units. */
const measure = (nodeEl: HTMLElement): Measured => {
  const nodeRect = nodeEl.getBoundingClientRect();
  if (nodeEl.offsetWidth === 0) return { parts: [] };
  const scale = nodeRect.width / nodeEl.offsetWidth;
  const out: Measured = { parts: [] };
  for (const el of nodeEl.querySelectorAll(`${PART}, ${READOUT}, ${ICON}`)) {
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0) continue;
    const b = box.construct(
      { x: (r.left - nodeRect.left) / scale, y: (r.top - nodeRect.top) / scale },
      { width: r.width / scale, height: r.height / scale },
    );
    if (el.matches(READOUT)) out.readout = b;
    else if (el.matches(ICON)) out.icon = unscale(el as HTMLElement, b);
    else out.parts.push({ drawing: el.matches(DRAWING), box: b });
  }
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
  const readouts = new Map<string, box.Box>();
  const icons = new Map<string, box.Box>();
  const listeners = new observe.Observer<void>();
  const itemListeners = new observe.Observer<void>();
  const elements = new Map<string, HTMLElement>();
  const queued = new Map<string, HTMLElement>();
  let scheduled = false;
  let refits = 0;
  let refitted = false;
  const publish = (next: Map<string, Part[]>): void => {
    current = next;
    listeners.notify();
  };
  /** setBox returns whether the box of the node changed. */
  const setBox = (
    boxes: Map<string, box.Box>,
    node: string,
    next: box.Box | undefined,
  ): boolean => {
    if (next == null) return boxes.delete(node);
    const prev = boxes.get(node);
    if (prev != null && sameBox(prev, next)) return false;
    boxes.set(node, next);
    return true;
  };
  const read = (): void => {
    scheduled = false;
    let next: Map<string, Part[]> | null = null;
    let itemChanged = refitted;
    if (refitted) refits += 1;
    refitted = false;
    for (const [node, el] of queued) {
      const { parts, readout, icon } = measure(el);
      if (setBox(readouts, node, readout)) itemChanged = true;
      if (setBox(icons, node, icon)) itemChanged = true;
      const prev = current.get(node);
      if (prev != null && sameParts(prev, parts)) continue;
      next ??= new Map(current);
      next.set(node, parts);
    }
    queued.clear();
    if (next != null) publish(next);
    if (itemChanged) itemListeners.notify();
  };
  const report = (node: string, el: HTMLElement): void => {
    elements.set(node, el);
    queued.set(node, el);
    if (scheduled) return;
    scheduled = true;
    frame(read);
  };
  return {
    subscribe: (onChange) => listeners.onChange(onChange),
    get: () => current,
    subscribeItems: (onChange) => itemListeners.onChange(onChange),
    readouts: () => readouts,
    icons: () => icons,
    refits: () => refits,
    report,
    refit: (node) => {
      const el = elements.get(node);
      if (el == null) return;
      refitted = true;
      report(node, el);
    },
    delete: (node) => {
      elements.delete(node);
      queued.delete(node);
      const [hadReadout, hadIcon] = [readouts.delete(node), icons.delete(node)];
      if (hadReadout || hadIcon) itemListeners.notify();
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
    for (const p of el.querySelectorAll(`${PART}, ${READOUT}`)) observer.observe(p);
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

/**
 * useRefit places the control icons again when key changes. key is what sizes the
 * readout of the node or shows its icon, such as the names that a readout can show. It
 * is null until that loads, and it never comes from a live value.
 */
export const useRefit = (node: string, key: unknown): void => {
  const store = use(Context);
  useLayoutEffect(() => {
    if (key != null) store?.refit(node);
  }, [store, node, key]);
};
