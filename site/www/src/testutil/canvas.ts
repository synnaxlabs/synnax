// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { vi } from "vitest";

type Point = [x: number, y: number];

interface Stroke {
  style: string;
  points: Point[];
}

interface Fill {
  style: string;
  /** The center and radius of each arc in the path. */
  arcs: Array<[x: number, y: number, r: number]>;
}

interface CanvasRecord {
  strokes: Stroke[];
  fills: Fill[];
  scales: Point[];
  /** The offset and color of each gradient stop. */
  stops: Array<[offset: number, color: string]>;
}

/**
 * Gives every canvas a 2D context that records the paths drawn on it, since jsdom has
 * no canvas.
 */
export const recordCanvas = (): CanvasRecord => {
  const record: CanvasRecord = { strokes: [], fills: [], scales: [], stops: [] };
  let points: Point[] = [];
  let arcs: Fill["arcs"] = [];
  const context = {
    strokeStyle: "",
    fillStyle: "",
    lineWidth: 1,
    lineJoin: "miter",
    lineCap: "butt",
    scale: (x: number, y: number) => record.scales.push([x, y]),
    setTransform: () => {},
    clearRect: () => {},
    beginPath: () => {
      points = [];
      arcs = [];
    },
    moveTo: (x: number, y: number) => points.push([x, y]),
    lineTo: (x: number, y: number) => points.push([x, y]),
    arc: (x: number, y: number, r: number) => arcs.push([x, y, r]),
    createLinearGradient: () => ({
      addColorStop: (offset: number, color: string) => {
        if (!(offset >= 0 && offset <= 1))
          throw new RangeError(`the color stop ${offset} is not between 0 and 1`);
        record.stops.push([offset, color]);
      },
    }),
    stroke: () => record.strokes.push({ style: context.strokeStyle, points }),
    fill: () => record.fills.push({ style: context.fillStyle, arcs }),
  };
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(
    context as unknown as CanvasRenderingContext2D,
  );
  return record;
};
