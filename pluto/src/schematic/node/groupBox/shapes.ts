// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { dimensions, xy } from "@synnaxlabs/x";

import { Region } from "@/schematic/node/common/region";

/** SHAPES are the elements of a drawing that draw an edge. */
const SHAPES = "path, rect, circle, ellipse, polygon, polyline, line";

/** STEP is the longest part of a drawn edge, in pixels of the container, that one
 * segment of a run stands for, unless the caller asks for another. */
const STEP = 2;

/** MIN_STEPS and MAX_STEPS bound the segments a run takes along one shape. */
const MIN_STEPS = 8;
const MAX_STEPS = 512;

const round = (v: number): number => Math.round(v * 100) / 100;

/** Shape is a shape that a drawing draws, as the page lays it out. */
export interface Shape {
  /** el is the element that draws the shape. */
  el: SVGGeometryElement;
  /**
   * runs holds each part of the shape's edge that its path draws without a jump, in
   * the units of the drawing's view box. A run joins its last point to its first.
   */
  runs: xy.XY[][];
}

/** Shapes holds the shapes that a drawing draws, and the size of its view box. */
export interface Shapes {
  size: dimensions.Dimensions;
  shapes: Shape[];
}

export interface ShapesOfOptions {
  /** keep returns whether to follow the shape that el draws. Absent, all are. */
  keep?: (el: SVGGeometryElement) => boolean;
  /** step is the longest segment of a run, in pixels of the container. */
  step?: number;
}

/**
 * shapesOf follows the edge of each shape that svg draws, in the units of its view box,
 * at about one point for each step of the container that svg fills.
 * @returns the shapes, or null when svg is not on the page or has no view box.
 */
export const shapesOf = (
  svg: SVGSVGElement,
  { keep, step = STEP }: ShapesOfOptions = {},
): Shapes | null => {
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
  const shapes: Shape[] = [];
  for (const el of svg.querySelectorAll<SVGGeometryElement>(SHAPES)) {
    // A shape in a clip path, a mask, or defs, or one that a look hides, draws nothing.
    // Its visibility is no sign, as a node stays hidden until the page measures it.
    if (!Region.isRendered(el) || !el.checkVisibility()) continue;
    if (keep != null && !keep(el)) continue;
    const ctm = el.getScreenCTM();
    const length = el.getTotalLength();
    if (ctm == null || !(length > 0)) continue;
    const m = toDrawing.multiply(ctm);
    const scale = Math.sqrt(Math.abs(m.a * m.d - m.b * m.c)) * perUnit;
    const steps = Math.min(
      MAX_STEPS,
      Math.max(MIN_STEPS, Math.ceil((length * scale) / step)),
    );
    // A sample farther than a step from the one before it starts a new run, as a move
    // does.
    const jump = (length / steps) * 1.5;
    const runs: xy.XY[][] = [];
    let points: xy.XY[] = [];
    const close = (): void => {
      if (points.length >= 3) runs.push(points);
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
    shapes.push({ el, runs });
  }
  return { size: { width: box.width, height: box.height }, shapes };
};
