// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { dimensions, xy } from "@synnaxlabs/x";
import { createContext, type RefObject, use, useLayoutEffect } from "react";

import type { Ring, Trace } from "@/schematic/node/groupBox/outline";
import { shapesOf } from "@/schematic/node/groupBox/shapes";

const sameRing = (a: Ring, b: Ring): boolean =>
  a.points.length === b.points.length &&
  a.halves.length === b.halves.length &&
  a.points.every((p, i) => xy.equals(p, b.points[i])) &&
  a.halves.every((h, i) => h === b.halves[i]);

/** same returns whether two traces hold the same rings at the same size. */
const same = (a: Trace, b: Trace): boolean =>
  dimensions.equals(a.size, b.size) &&
  a.rings.length === b.rings.length &&
  a.rings.every((r, i) => sameRing(r, b.rings[i]));

/**
 * TraceStore holds the trace of each container whose custom outline is drawn, by the
 * key of its node, for the schematic's lines to read.
 */
export interface TraceStore {
  subscribe: (onChange: () => void) => () => void;
  get: () => ReadonlyMap<string, Trace>;
  /** report sets the trace of a node, and notifies when it changed. */
  report: (node: string, trace: Trace) => void;
  delete: (node: string) => void;
}

/** createTraceStore creates an empty store. */
export const createTraceStore = (): TraceStore => {
  let current = new Map<string, Trace>();
  const listeners = new Set<() => void>();
  const publish = (next: Map<string, Trace>): void => {
    current = next;
    listeners.forEach((l) => l());
  };
  return {
    subscribe: (onChange) => {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
    get: () => current,
    report: (node, trace) => {
      const prev = current.get(node);
      if (prev != null && same(prev, trace)) return;
      publish(new Map(current).set(node, trace));
    },
    delete: (node) => {
      if (!current.has(node)) return;
      const next = new Map(current);
      next.delete(node);
      publish(next);
    },
  };
};

/** TraceContext holds the store of the schematic a container draws in. */
export const TraceContext = createContext<TraceStore | null>(null);
TraceContext.displayName = "GroupBox.TraceContext";

/** WALL is the width of the wall along a shape that draws no stroke. */
const WALL = 1.5;

/** CLOSED are the shapes whose edge always closes on itself. */
const CLOSED = new Set(["rect", "circle", "ellipse", "polygon"]);

/**
 * walls returns whether el draws a wall: a shape whose edge closes on itself, as each
 * subpath of a path that ends in a close does, and that paints its fill or its stroke.
 * A line or an open path has no inside, so it bounds nothing.
 */
const walls = (el: SVGGeometryElement): boolean => {
  const style = getComputedStyle(el);
  if (style.fill === "none" && style.stroke === "none") return false;
  if (CLOSED.has(el.tagName)) return true;
  if (el.tagName !== "path") return false;
  const subpaths = (el.getAttribute("d") ?? "")
    .split(/(?=[Mm])/)
    .map((sub) => sub.trim())
    .filter((sub) => sub !== "");
  return subpaths.length > 0 && subpaths.every((sub) => /[Zz]$/.test(sub));
};

/**
 * traceOf follows the edge of each shape of svg that draws a wall, in the units of its
 * view box: a ring for each part of a shape that its path draws without a jump. A ring
 * keeps half the width of its shape's stroke as its wall, since a custom outline keeps
 * the width of its strokes when it stretches.
 * @returns the trace, or null when svg is not on the page or has no view box.
 */
export const traceOf = (svg: SVGSVGElement): Trace | null => {
  const drawn = shapesOf(svg, { keep: walls });
  if (drawn == null) return null;
  const rings = drawn.shapes.flatMap(({ el, runs }): Ring[] => {
    const style = getComputedStyle(el);
    const stroke = parseFloat(style.strokeWidth);
    const half = style.stroke === "none" || !(stroke > 0) ? WALL / 2 : stroke / 2;
    return runs.map((points) => ({ points, halves: points.map(() => half) }));
  });
  return { size: drawn.size, rings };
};

/**
 * useTrace keeps the store's trace of a node in step with the custom outline that svg
 * draws, while traced is true. It traces again when drawn changes, such as when the
 * outline loads. Outside a schematic that routes lines it does nothing.
 */
export const useTrace = (
  node: string | undefined,
  svg: RefObject<SVGSVGElement | null>,
  drawn: unknown,
  traced: boolean,
): void => {
  const store = use(TraceContext);
  useLayoutEffect(() => {
    if (store == null || node == null) return;
    const trace = traced && svg.current != null ? traceOf(svg.current) : null;
    if (trace == null) store.delete(node);
    else store.report(node, trace);
  }, [store, node, svg, drawn, traced]);
  useLayoutEffect(() => {
    if (store == null || node == null) return;
    return () => store.delete(node);
  }, [store, node]);
};
