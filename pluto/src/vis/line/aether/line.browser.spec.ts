// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, scale, xy } from "@synnaxlabs/x";
import { afterEach, describe, expect, it } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";

const WIDTH = 200;
const HEIGHT = 100;

// Data values are CSS pixels from the bottom left of the canvas, so a sample at x and y
// lands on device pixel x * dpr, y * dpr of readPixels, whose origin is also the bottom
// left.
const PROPS: line.LineProps = {
  region: box.construct(0, 0, WIDTH, HEIGHT),
  dataToDecimalScale: new scale.XY(
    scale.Transform.scale<number>(0, WIDTH).scale(0, 1),
    scale.Transform.scale<number>(0, HEIGHT).scale(0, 1),
  ),
};

interface DrawProps {
  x: number[];
  y: number[];
  strokeWidth: number;
  dpr?: number;
}

interface Drawn {
  /** The width of the drawing buffer in device pixels. */
  width: number;
  /** The height of the drawing buffer in device pixels. */
  height: number;
  /** @returns the coverage, from 0 to 1, of the device pixel at column x and row y. */
  coverage: (x: number, y: number) => number;
}

const teardowns: Array<() => void> = [];

afterEach(() => {
  teardowns.forEach((t) => t());
  teardowns.length = 0;
});

// Draws a line through the real canvas, its render context, and the line programs,
// then reads the drawing buffer back.
const draw = ({ x, y, strokeWidth, dpr = 1 }: DrawProps): Drawn => {
  const stack = buildStack({
    registry: {
      ...canvas.REGISTRY,
      ...line.REGISTRY,
      [lineTest.Host.TYPE]: lineTest.Host,
    },
  });
  teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
  const canvasPath = [...stack.basePath, "canvas"];
  stack.driver.update(canvasPath, canvas.Canvas.TYPE, {
    bootstrap: true,
    glCanvas: new OffscreenCanvas(0, 0),
    lower2dCanvas: new OffscreenCanvas(0, 0),
    upper2dCanvas: new OffscreenCanvas(0, 0),
    region: PROPS.region,
    dpr,
    os: "macOS",
  });
  const hostPath = [...canvasPath, "host"];
  stack.driver.update(hostPath, lineTest.Host.TYPE, {});
  const linePath = [...hostPath, "line"];
  stack.driver.update(linePath, line.Line.TYPE, {
    x: telemTest.seriesSpec(x),
    y: telemTest.seriesSpec(y),
    color: color.construct("#000000"),
    strokeWidth,
  });
  stack.driver.find<line.Line>(linePath).render(PROPS);
  const { renderCtx } = stack.driver.find<canvas.Canvas>(canvasPath);
  if (renderCtx == null) throw new Error("the canvas has no WebGL2 context");
  const { gl } = renderCtx;
  const width = gl.drawingBufferWidth;
  const height = gl.drawingBufferHeight;
  const pixels = new Uint8Array(width * height * 4);
  gl.readPixels(0, 0, width, height, gl.RGBA, gl.UNSIGNED_BYTE, pixels);
  return {
    width,
    height,
    coverage: (px, py) => pixels[(py * width + px) * 4 + 3] / 255,
  };
};

// The coverage of each pixel within half a pixel of a sample point steps along each
// segment, so the steps visit every pixel that the segment's center line crosses.
const uncoveredOnPath = (drawn: Drawn, x: number[], y: number[]): xy.XY[] => {
  const uncovered: xy.XY[] = [];
  for (let i = 0; i < x.length - 1; i++) {
    const start = { x: x[i], y: y[i] };
    const end = { x: x[i + 1], y: y[i + 1] };
    const steps = Math.ceil(xy.distance(start, end) * 4);
    for (let s = 0; s <= steps; s++) {
      const t = s / steps;
      const px = Math.floor(start.x + (end.x - start.x) * t);
      const py = Math.floor(start.y + (end.y - start.y) * t);
      if (drawn.coverage(px, py) === 0) uncovered.push({ x: px, y: py });
    }
  }
  return uncovered;
};

describe("line", () => {
  describe("Line in a WebGL canvas", () => {
    describe("width", () => {
      // The coverage of the shader falls from 1 to 0 over one pixel at each edge, so
      // the coverage of a column summed across the band is the width of the line for
      // any sub-pixel position of the line.
      it.each([
        { strokeWidth: 1, dpr: 1, device: 1 },
        { strokeWidth: 2, dpr: 1, device: 2 },
        { strokeWidth: 2, dpr: 2, device: 4 },
      ])(
        "should draw a $strokeWidth px line $device device pixels wide at DPR $dpr",
        ({ strokeWidth, dpr, device }) => {
          const drawn = draw({ x: [20, 180], y: [50.3, 50.3], strokeWidth, dpr });
          const column = (WIDTH / 2) * dpr;
          let band = 0;
          for (let row = 0; row < drawn.height; row++)
            band += drawn.coverage(column, row);
          expect(band).toBeCloseTo(device, 0);
        },
      );
    });

    describe("caps", () => {
      it("should cap a 4 px line 2 px past its last sample", () => {
        const strokeWidth = 4;
        const halfWidth = strokeWidth / 2;
        // The line runs along the center of row 50 and ends on the edge of column 100.
        const end = 100;
        const row = 50;
        const drawn = draw({ x: [20, end], y: [row + 0.5, row + 0.5], strokeWidth });
        let reach = 0;
        let farthest = 0;
        for (let col = end; col < drawn.width; col++) {
          const c = drawn.coverage(col, row);
          reach += c;
          if (c > 0) farthest = col + 0.5 - end;
        }
        expect(reach).toBeCloseTo(halfWidth, 0);
        // Coverage falls to zero half a pixel past half the width.
        expect(farthest).toBeLessThan(halfWidth + 0.5);
      });
    });

    describe("joins", () => {
      it("should cover every pixel on the path where min-max data turns back", () => {
        const x = [20, 30, 40, 50, 60, 70, 71, 72, 73];
        const y = [20, 80, 20, 80, 20, 80, 20, 80, 20];
        const drawn = draw({ x, y, strokeWidth: 1 });
        expect(uncoveredOnPath(drawn, x, y)).toEqual([]);
      });
    });

    describe("non-finite samples", () => {
      it("should draw nothing between the samples on each side of a NaN", () => {
        const strokeWidth = 2;
        const reach = strokeWidth / 2 + 0.5;
        const [before, after] = [40, 80];
        const row = 50;
        const drawn = draw({
          x: [20, before, 60, after, 100],
          y: [row + 0.5, row + 0.5, NaN, row + 0.5, row + 0.5],
          strokeWidth,
        });
        expect(drawn.coverage(30, row)).toBe(1);
        expect(drawn.coverage(90, row)).toBe(1);
        const lit: xy.XY[] = [];
        for (let col = before; col < after; col++) {
          const center = col + 0.5;
          if (center - before < reach || after - center < reach) continue;
          for (let r = 0; r < drawn.height; r++)
            if (drawn.coverage(col, r) > 0) lit.push({ x: col, y: r });
        }
        expect(lit).toEqual([]);
      });
    });
  });
});
