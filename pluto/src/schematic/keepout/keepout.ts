// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, deep, destructor, type dimensions, observe } from "@synnaxlabs/x";
import {
  createContext,
  type RefObject,
  use,
  useLayoutEffect,
  useSyncExternalStore,
} from "react";

import { CSS } from "@/css";

export interface Part {
  box: box.Box;
  /** A pipe can meet its own drawing, a scale beside it included, but must keep clear
   * of names and supports. */
  drawing: boolean;
}

/** Reach is how far a node draws past each side of its box, with its name, its readout,
 * its placed control icon, or its frame, in diagram units. */
export interface Reach {
  above: number;
  below: number;
  left: number;
  right: number;
}

/** Extent is what a node draws past its box, in diagram units. */
export interface Extent extends Reach {
  /** label is the size of the label that a group draws inside its frame. */
  label?: dimensions.Dimensions;
  /** icon is the side that the node keeps free for a control icon that floats. */
  icon?: IconRoom;
}

export type IconRoom = "top" | "bottom";

/**
 * Store holds, for each node, the boxes outside its body that lines keep clear of: its
 * name, a drawing that spills over it, its scale, and the supports of a tank. Each box
 * is relative to the node's top left, in diagram units.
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
  /** subscribeExtents notifies when the extent of a node changes. */
  subscribeExtents: (onChange: () => void) => () => void;
  /** extents holds the extent of each node. */
  extents: () => ReadonlyMap<string, Extent>;
  /** keepIcon sets the side that a node keeps free for its control icon. */
  keepIcon: (node: string, side: IconRoom | undefined) => void;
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

/** SCALE_CLASS marks the room of a scale that the canvas draws beside a body. */
export const SCALE_CLASS = CSS.BE("grid", "scale");

const DRAWING = `:is(.pluto-custom-drawing__frame > svg, .${SCALE_CLASS})`;

/**
 * PART selects the name of a symbol, a drawing that its frame lets spill over the node,
 * as a line part drawn for a wide pipe does, its scale, and each support of a tank.
 * Lines keep clear of these only: status badges come and go with live data and control,
 * and lines must not move when they do.
 */
const PART = `.pluto-grid__item .pluto-symbol__label, ${DRAWING}, .pluto-tank__support`;

const READOUT = ".pluto-symbol__readout";

/**
 * ICON selects a control icon on a side of its symbol, or the room that it leaves. A
 * hidden icon that shows for a moment takes no room.
 */
const ICON =
  ".pluto-grid__item > " +
  ":is(.pluto-control-icon, .pluto-control-icon__room, .pluto-symbol-control-icon)" +
  ":not(.pluto-symbol-control-icon--outside)";

/** SLOT selects each side of a symbol that holds its name, its readout, or its placed
 * control icon. */
const SLOT = `.${CSS.BE("grid", "item")}`;

/** WIDE selects what widens a node. The badges beside a name do not, as they come and
 * go with live data. */
const WIDE = `${SLOT} .pluto-symbol__label, ${READOUT}, ${ICON}, .${SCALE_CLASS}`;

/** FRAME_CLASS marks the frame that a group draws around its parts and its label. */
export const FRAME_CLASS = CSS.BE("group-box", "frame");

/** LABEL_CLASS marks the label inside the frame of a group. */
export const LABEL_CLASS = CSS.BE("group-box", "label");

/** NAME_CLASS marks the name that a container draws above its wall. */
export const NAME_CLASS = CSS.BE("group-box", "name");

/** unscale returns the box that el has without its own scale, which keeps the origin of
 * its transform in place. */
const unscale = (el: HTMLElement, b: box.Box): box.Box => {
  const { offsetWidth: width, offsetHeight: height } = el;
  const grown = box.width(b) / width - 1;
  const [x, y] = getComputedStyle(el).transformOrigin.split(" ").map(parseFloat);
  const { x: left, y: top } = box.topLeft(b);
  return box.construct({ x: left + x * grown, y: top + y * grown }, { width, height });
};

/** boxIn returns the box of el from the top left of its node, in diagram units. A
 * control icon has the box of a scale of one, which is the same at each zoom. */
const boxIn = (node: DOMRect, el: Element, scale: number): box.Box => {
  const r = el.getBoundingClientRect();
  const b = box.construct(
    { x: (r.left - node.left) / scale, y: (r.top - node.top) / scale },
    { width: r.width / scale, height: r.height / scale },
  );
  return r.width > 0 && el.matches(ICON) ? unscale(el as HTMLElement, b) : b;
};

/**
 * reachOf reads how far the names, the readout, the placed control icon, and the frame
 * of a node reach past its box now, in diagram units.
 * @param scale - The pixels on the screen in one diagram unit.
 */
export const reachOf = (nodeEl: HTMLElement, scale: number): Reach => {
  const rect = nodeEl.getBoundingClientRect();
  const boxOf = (el: Element): box.Box => boxIn(rect, el, scale);
  const body = boxOf(nodeEl);
  const tall = [body];
  const wide = [body];
  for (const slot of nodeEl.querySelectorAll(SLOT))
    // A selected symbol shows empty slots, which take space but draw nothing. A nudged
    // item leaves its slot.
    if (slot.childElementCount > 0) tall.push(...[slot, ...slot.children].map(boxOf));
  for (const el of nodeEl.querySelectorAll(WIDE)) {
    const b = boxOf(el);
    if (box.width(b) > 0) wide.push(b);
  }
  const own = nodeEl.querySelector(`.${FRAME_CLASS}, .${NAME_CLASS}`);
  if (own != null) {
    const b = boxOf(own);
    tall.push(b);
    wide.push(b);
  }
  const [x, y] = [box.bound(wide), box.bound(tall)];
  return {
    above: box.top(body) - box.top(y),
    below: box.bottom(y) - box.bottom(body),
    left: box.left(body) - box.left(x),
    right: box.right(x) - box.right(body),
  };
};

/**
 * extentOf reads what the element of a node draws past its box now, or returns null
 * when the page does not lay the element out. Its numbers are whole pixels, so they are
 * the same at each zoom.
 */
export const extentOf = (nodeEl: HTMLElement): Extent | null => {
  const { offsetWidth } = nodeEl;
  if (offsetWidth === 0) return null;
  const scale = nodeEl.getBoundingClientRect().width / offsetWidth;
  const { above, below, left, right } = reachOf(nodeEl, scale);
  const extent: Extent = {
    above: Math.round(above),
    below: Math.round(below),
    left: Math.round(left),
    right: Math.round(right),
  };
  const label = nodeEl.querySelector<HTMLElement>(`.${LABEL_CLASS}`);
  if (label != null)
    extent.label = { width: label.offsetWidth, height: label.offsetHeight };
  return extent;
};

const nodeOf = (inner: RefObject<Element | null>): HTMLElement | null =>
  inner.current?.closest<HTMLElement>(".react-flow__node") ?? null;

interface Measured {
  parts: Part[];
  readout?: box.Box;
  icon?: box.Box;
}

/** measure reads the box of each part of a node element, of its readout, and of its
 * placed icon, relative to the node's top left, in diagram units. */
const measure = (nodeEl: HTMLElement): Measured => {
  const out: Measured = { parts: [] };
  if (nodeEl.offsetWidth === 0) return out;
  const nodeRect = nodeEl.getBoundingClientRect();
  const scale = nodeRect.width / nodeEl.offsetWidth;
  for (const el of nodeEl.querySelectorAll(`${PART}, ${READOUT}, ${ICON}`)) {
    const b = boxIn(nodeRect, el, scale);
    if (box.width(b) === 0 || box.height(b) === 0) continue;
    if (el.matches(READOUT)) out.readout = b;
    else if (el.matches(ICON)) out.icon = b;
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
  let extents = new Map<string, Extent>();
  const rooms = new Map<string, IconRoom>();
  const listeners = new observe.Observer<void>();
  const itemListeners = new observe.Observer<void>();
  const extentListeners = new observe.Observer<void>();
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
    let nextExtents: Map<string, Extent> | null = null;
    let itemChanged = refitted;
    if (refitted) refits += 1;
    refitted = false;
    for (const [node, el] of queued) {
      const { parts, readout, icon } = measure(el);
      if (setBox(readouts, node, readout)) itemChanged = true;
      if (setBox(icons, node, icon)) itemChanged = true;
      const extent = extentOf(el);
      if (extent != null) {
        extent.icon = rooms.get(node);
        if (!deep.equal(extents.get(node), extent))
          (nextExtents ??= new Map(extents)).set(node, extent);
      }
      const prev = current.get(node);
      if (prev != null && sameParts(prev, parts)) continue;
      next ??= new Map(current);
      next.set(node, parts);
    }
    queued.clear();
    if (next != null) publish(next);
    if (itemChanged) itemListeners.notify();
    if (nextExtents == null) return;
    extents = nextExtents;
    extentListeners.notify();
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
    subscribeExtents: (onChange) => extentListeners.onChange(onChange),
    extents: () => extents,
    keepIcon: (node, side) => {
      if (rooms.get(node) === side) return;
      if (side == null) rooms.delete(node);
      else rooms.set(node, side);
      const extent = extents.get(node);
      if (extent == null) return;
      extents = new Map(extents).set(node, { ...extent, icon: side });
      extentListeners.notify();
    },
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
      if (extents.has(node)) {
        extents = new Map(extents);
        extents.delete(node);
        extentListeners.notify();
      }
      if (!current.has(node)) return;
      const next = new Map(current);
      next.delete(node);
      publish(next);
    },
  };
};

const NO_EXTENTS = (): null => null;
const NO_SUBSCRIPTION = (): destructor.Destructor => destructor.NOOP;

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

/** useIconRoom keeps the side of the node free for its control icon. */
export const useIconRoom = (node: string, side: IconRoom | undefined): void => {
  const store = use(Context);
  useLayoutEffect(() => {
    store?.keepIcon(node, side);
  }, [store, node, side]);
  useLayoutEffect(() => {
    if (store == null) return;
    return () => store.keepIcon(node, undefined);
  }, [store, node]);
};

/**
 * useObserve queues a read of the node that holds ref whenever the element of ref
 * resizes, for a part that comes and goes while its node stays.
 */
export const useObserve = (ref: RefObject<HTMLElement | null>): void => {
  const store = use(Context);
  useLayoutEffect(() => {
    const el = nodeOf(ref);
    const node = el?.dataset.id;
    if (store == null || el == null || node == null || ref.current == null) return;
    const observer = new ResizeObserver(() => store.report(node, el));
    observer.observe(ref.current);
    return () => observer.disconnect();
  }, [store, ref]);
};

/**
 * useExtents returns the extent of each node, and draws its caller again when one
 * changes. Outside a schematic that routes lines it returns null.
 */
export const useExtents = (): ReadonlyMap<string, Extent> | null => {
  const store = use(Context);
  return useSyncExternalStore<ReadonlyMap<string, Extent> | null>(
    store?.subscribeExtents ?? NO_SUBSCRIPTION,
    store?.extents ?? NO_EXTENTS,
  );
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
