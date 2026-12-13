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

/** SHAPES are the elements of a drawing whose edges a trace follows. */
const SHAPES = "path, rect, circle, ellipse, polygon, polyline, line";

/** STEP is the longest part of a drawn edge, in pixels of the container, that one
 * segment of a trace stands for. */
const STEP = 2;

/** MIN_STEPS and MAX_STEPS bound the segments a trace takes along one shape. */
const MIN_STEPS = 8;
const MAX_STEPS = 512;

/** WALL is the width of the wall along a shape that draws no stroke. */
const WALL = 1.5;

const round = (v: number): number => Math.round(v * 100) / 100;

/**
 * traceOf follows the edge of each shape that svg draws, in the units of its view box:
 * a ring for each part of a shape that its path draws without a jump. A ring keeps
 * half the width of its shape's stroke as its wall, since a custom outline keeps the
 * width of its strokes when it stretches.
 * @returns the trace, or null when svg is not on the page or has no view box.
 */
export const traceOf = (svg: SVGSVGElement): Trace | null => {
  if (!svg.isConnected) return null;
  const box = svg.viewBox.baseVal;
  const toDrawing = svg.getScreenCTM()?.inverse();
  if (toDrawing == null || box == null || !(box.width > 0) || !(box.height > 0))
    return null;
  // Pixels of the container per unit of the drawing, so the samples fall by pixels.
  const perUnit = Math.max(
    svg.width.baseVal.value / box.width,
    svg.height.baseVal.value / box.height,
  );
  const rings: Ring[] = [];
  for (const el of svg.querySelectorAll<SVGGeometryElement>(SHAPES)) {
    const ctm = el.getScreenCTM();
    const length = el.getTotalLength();
    if (ctm == null || !(length > 0)) continue;
    const m = toDrawing.multiply(ctm);
    const scale = Math.sqrt(Math.abs(m.a * m.d - m.b * m.c)) * perUnit;
    const steps = Math.min(
      MAX_STEPS,
      Math.max(MIN_STEPS, Math.ceil((length * scale) / STEP)),
    );
    const style = getComputedStyle(el);
    const stroke = parseFloat(style.strokeWidth);
    const half = style.stroke === "none" || !(stroke > 0) ? WALL / 2 : stroke / 2;
    // A sample farther than a step from the one before it starts a new part of the
    // path, as a move does.
    const jump = (length / steps) * 1.5;
    let points: xy.XY[] = [];
    const close = (): void => {
      if (points.length >= 3) rings.push({ points, halves: points.map(() => half) });
      points = [];
    };
    let prev: DOMPoint | null = null;
    for (let i = 0; i < steps; i++) {
      const p = el.getPointAtLength((length * i) / steps);
      if (prev != null && Math.hypot(p.x - prev.x, p.y - prev.y) > jump) close();
      const q = p.matrixTransform(m);
      points.push({ x: round(q.x), y: round(q.y) });
      prev = p;
    }
    close();
  }
  return { size: { width: box.width, height: box.height }, rings };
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
