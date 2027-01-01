// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bounds,
  box,
  color,
  DataType,
  type dimensions,
  MultiSeries,
  scale,
  Series,
  TimeRange,
  xy,
} from "@synnaxlabs/x";
import { afterEach, assert, describe, expect, it } from "vitest";

import { aetherTest } from "@/aether/testutil";
import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { render } from "@/vis/render";

const WIDTH = 200;
const HEIGHT = 100;

// Data values are CSS pixels from the bottom left of the canvas, so a sample at x and y
// lands on device pixel x * dpr, y * dpr of readPixels, whose origin is also the bottom
// left.
const propsOf = ({ width, height }: dimensions.Dimensions): line.LineProps => ({
  region: box.construct(0, 0, width, height),
  dataToDecimalScale: new scale.XY(
    scale.Transform.scale<number>(0, width).scale(0, 1),
    scale.Transform.scale<number>(0, height).scale(0, 1),
  ),
});

interface DrawProps {
  x: number[];
  y: number[];
  strokeWidth: number;
  dpr?: number;
  /** The samples that start a new series, so the line joins one series to the next. */
  splits?: number[];
  /** The size of the canvas in CSS pixels. */
  size?: dimensions.Dimensions;
  xType?: DataType;
  yType?: DataType;
  glCanvas?: OffscreenCanvas;
}

// seriesSpec returns a source of data cut into series at splits. Each series touches
// the next in time.
const seriesSpec = (
  data: number[],
  splits: number[],
  dataType: DataType = DataType.FLOAT64,
): telem.SeriesSourceSpec => {
  const starts = [0, ...splits];
  const series = starts.map(
    (start, i) =>
      new Series({
        data: data.slice(start, starts[i + 1]),
        dataType,
        timeRange: new TimeRange(i, i + 1),
        alignment: BigInt(start),
      }),
  );
  return telemTest.seriesSourceSpec(
    telemTest.source<[bounds.Bounds, MultiSeries]>([
      bounds.union(series.map((s) => s.bounds)),
      new MultiSeries(series),
    ]),
  );
};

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
  for (const t of teardowns) t();
  teardowns.length = 0;
});

interface Mounted {
  renderCtx: render.GLContext;
  /** Draws the line, then reads the drawing buffer back. */
  read: () => Drawn;
}

// Mounts a line in the real canvas, with its render context and the line programs.
const mount = ({
  x,
  y,
  strokeWidth,
  dpr = 1,
  splits = [],
  size = { width: WIDTH, height: HEIGHT },
  xType,
  yType,
  glCanvas = new OffscreenCanvas(0, 0),
}: DrawProps): Mounted => {
  const props = propsOf(size);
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
    glCanvas,
    lower2dCanvas: new OffscreenCanvas(0, 0),
    upper2dCanvas: new OffscreenCanvas(0, 0),
    overlay2dCanvas: new OffscreenCanvas(0, 0),
    region: props.region,
    dpr,
    os: "macOS",
  });
  const hostPath = [...canvasPath, "host"];
  stack.driver.update(hostPath, lineTest.Host.TYPE, {});
  const linePath = [...hostPath, "line"];
  stack.driver.update(linePath, line.Line.TYPE, {
    x: seriesSpec(x, splits, xType),
    y: seriesSpec(y, splits, yType),
    color: color.construct("#000000"),
    strokeWidth,
  });
  const { renderCtx } = stack.driver.find<canvas.Canvas>(canvasPath);
  if (!(renderCtx instanceof render.GLContext))
    throw new Error("the canvas has no WebGL2 context");
  const read = (): Drawn => {
    lineTest.frame(stack.driver.find<line.Line>(linePath), props);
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
  return { renderCtx, read };
};

const draw = (props: DrawProps): Drawn => mount(props).read();

// byte returns coverage as the 8-bit value the drawing buffer stores. Two draws of one
// line may round a pixel one step of 255 apart.
const byte = (c: number): number => Math.round(c * 255);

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
    it("should draw after a restore when its canvas mounted on a lost context", async () => {
      const glCanvas = new OffscreenCanvas(0, 0);
      const extension = glCanvas
        .getContext("webgl2")
        ?.getExtension("WEBGL_lose_context");
      assert(extension != null);
      extension.loseContext();
      const lost = new Promise((resolve) => {
        glCanvas.addEventListener("webglcontextlost", resolve, { once: true });
      });
      const x = [20, 180];
      const y = [50.5, 50.5];
      const { renderCtx, read } = mount({ x, y, strokeWidth: 2, glCanvas });
      expect(renderCtx.gl.isContextLost()).toBe(true);
      await lost;
      // The browser allows a restore only after every listener of the loss ran.
      setTimeout(() => extension.restoreContext());
      await expect.poll(() => renderCtx.generation).toBe(1);
      expect(uncoveredOnPath(read(), x, y)).toEqual([]);
    });

    describe("width", () => {
      // Multisampling covers each pixel by the share of its samples inside the line, so
      // the coverage of a column summed across the band is about the width of the line.
      it.each([
        { strokeWidth: 1, dpr: 1, device: 1 },
        { strokeWidth: 2, dpr: 1, device: 1.375 },
        { strokeWidth: 2, dpr: 2, device: 2.125 },
        { strokeWidth: 6, dpr: 2, device: 5.125 },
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

      it("should keep its width where the canvas is not whole device pixels", () => {
        // 203 by 103 px at DPR 1.25 is 253.75 by 128.75 device pixels, and GL truncates
        // the drawing buffer to whole pixels. Pixels near the top move the most.
        const dpr = 1.25;
        const size = { width: 203, height: 103 };
        const column = 100 * dpr;
        const bands = Array.from({ length: 10 }, (_, i) => {
          const at = 91 + i * 0.1;
          const drawn = draw({ x: [20, 180], y: [at, at], strokeWidth: 4, dpr, size });
          let band = 0;
          for (let py = 0; py < drawn.height; py++) band += drawn.coverage(column, py);
          return band;
        });
        for (const band of bands) expect(band).toBeCloseTo(2.5, 1);
      });
    });

    describe("caps", () => {
      it("should end a line half its width past its last sample", () => {
        // A 9 px stroke draws a line 4 device pixels wide at DPR 1.
        const strokeWidth = 9;
        const halfWidth = 2;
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

      // Each segment reaches half the width past its samples, so the segments on each
      // side of a turn overlap, and a sample that comes again draws a segment of zero
      // length.
      it.each([
        { turn: "on the pixel grid", dx: 0, dy: 0, repeats: 1 },
        { turn: "off the pixel grid", dx: 0.25, dy: 0.7, repeats: 1 },
        { turn: "at a sample that comes twice", dx: 0, dy: 0, repeats: 2 },
        { turn: "at a sample that comes three times", dx: 0, dy: 0, repeats: 3 },
      ])(
        "should cover each pixel of a turn $turn at least as much as its nearer segment does",
        ({ dx, dy, repeats }) => {
          const dpr = 2;
          const x = [20, 60, 100, 140, 180].map((v) => v + dx);
          const y = [30, 70, 30, 70, 30].map((v) => v + dy);
          const repeat = (v: number[]) =>
            v.flatMap((s) => Array.from({ length: repeats }, () => s));
          const turned = draw({ x: repeat(x), y: repeat(y), strokeWidth: 2, dpr });
          const alone = x
            .slice(1)
            .map((_, i) =>
              draw({ x: x.slice(i, i + 2), y: y.slice(i, i + 2), strokeWidth: 2, dpr }),
            );
          const under: xy.XY[] = [];
          for (let px = 0; px < turned.width; px++)
            for (let py = 0; py < turned.height; py++) {
              const nearer = Math.max(...alone.map((d) => d.coverage(px, py)));
              if (byte(turned.coverage(px, py)) < byte(nearer) - 1)
                under.push({ x: px, y: py });
            }
          expect(under).toEqual([]);
        },
      );
    });

    describe("dense samples", () => {
      // A sample every 3 device pixels, the spacing of a plot zoomed in on fast data.
      const dense = (from: number, to: number, f: (x: number) => number) => {
        const x: number[] = [];
        for (let v = from; v <= to; v += 1.5) x.push(v);
        return { x, y: x.map(f) };
      };

      it("should keep the coverage of each row the same along a flat line", () => {
        const dpr = 2;
        const { x, y } = dense(20, 180, () => 50.3);
        const drawn = draw({ x, y, strokeWidth: 4, dpr });
        // The middle of the line, clear of the caps.
        const [from, to] = [60 * dpr, 140 * dpr];
        const rows: number[] = [];
        for (let row = 0; row < drawn.height; row++)
          if (drawn.coverage(from, row) > 0) rows.push(row);
        expect(rows.length).toBeGreaterThan(1);
        for (const row of rows) {
          const values = new Set<number>();
          for (let col = from; col < to; col++) values.add(drawn.coverage(col, row));
          expect([...values]).toEqual([drawn.coverage(from, row)]);
        }
      });

      // A GPU snaps each corner to a sub-pixel grid, 1/16 of a device pixel or finer.
      // At a slope of 3/4, with samples on that grid and a line 2.5 device pixels wide,
      // every corner lands on the grid, so two drawings of the line have the same
      // edges. At other angles a corner moves by up to half a step, and two drawings
      // can differ by a sample that an edge passes that close to.
      const slope = (v: number) => 0.75 * v - 22.5;

      // differ returns the pixels where a straight line drawn through x and y differs
      // from the same line drawn through its two end samples.
      const differ = (x: number[], y: number[], splits: number[] = []): xy.XY[] => {
        const dpr = 2;
        const strokeWidth = 2.5;
        const many = draw({ x, y, strokeWidth, dpr, splits });
        const ends = (v: number[]) => [v[0], v[v.length - 1]];
        const two = draw({ x: ends(x), y: ends(y), strokeWidth, dpr });
        const out: xy.XY[] = [];
        for (let col = 40 * dpr; col < 160 * dpr; col++)
          for (let row = 0; row < many.height; row++)
            if (
              Math.abs(byte(many.coverage(col, row)) - byte(two.coverage(col, row))) > 1
            )
              out.push({ x: col, y: row });
        return out;
      };

      // A split joins two series with a segment between them, and a split one sample
      // after another leaves a series of one sample between them.
      it.each([
        { within: "one series", splits: [] },
        { within: "two series", splits: [50] },
        { within: "series of one sample between two", splits: [50, 51] },
      ])(
        "should draw a straight line with many samples in $within as with two",
        ({ splits }) => {
          const { x, y } = dense(20, 180, slope);
          expect(differ(x, y, splits)).toEqual([]);
        },
      );

      // A min-max group of equal samples reduces to two equal points.
      it.each([
        { line: "flat", f: () => 50.3 },
        { line: "slanted", f: slope },
      ])(
        "should draw a $line line whose samples come in equal pairs as with two",
        ({ f }) => {
          const { x, y } = dense(20, 180, f);
          const pairs = (v: number[]) => v.flatMap((s) => [s, s]);
          expect(differ(pairs(x), pairs(y))).toEqual([]);
        },
      );

      // Four samples per CSS pixel reduce in groups of 8. 441 samples hold 55 groups
      // and a partial group of one sample, which reduces into a tail. A flat group
      // reduces to two equal points.
      it.each([
        { line: "flat", f: () => 50.3 },
        { line: "slanted", f: slope },
      ])(
        "should draw a $line line that reduces to groups and a tail as with two samples",
        ({ f }) => {
          const x = Array.from({ length: 441 }, (_, i) => 45 + i * 0.25);
          expect(differ(x, x.map(f))).toEqual([]);
        },
      );
    });

    describe("uint8 samples", () => {
      // The uint8 program reads y as unsigned integers, so a falling segment must not
      // wrap below zero.
      it("should draw uint8 samples as it draws the same float samples", () => {
        const x = [20, 60, 100, 140, 180];
        const y = [20, 80, 30, 70, 10];
        const uint8 = draw({ x, y, strokeWidth: 2, yType: DataType.UINT8 });
        const float = draw({ x, y, strokeWidth: 2 });
        expect(uncoveredOnPath(uint8, x, y)).toEqual([]);
        const differ: xy.XY[] = [];
        for (let px = 0; px < float.width; px++)
          for (let py = 0; py < float.height; py++)
            if (
              Math.abs(byte(uint8.coverage(px, py)) - byte(float.coverage(px, py))) > 1
            )
              differ.push({ x: px, y: py });
        expect(differ).toEqual([]);
      });

      it.each([
        { name: "float", yType: DataType.FLOAT64 },
        { name: "uint8", yType: DataType.UINT8 },
      ])("should draw uint8 x samples against $name y samples", ({ yType }) => {
        const x = [20, 60, 100, 140, 180];
        const y = [20, 80, 30, 70, 10];
        const drawn = draw({ x, y, strokeWidth: 2, xType: DataType.UINT8, yType });
        expect(uncoveredOnPath(drawn, x, y)).toEqual([]);
      });
    });

    describe("non-finite samples", () => {
      it("should draw nothing between the samples on each side of a NaN", () => {
        // A 1 px stroke draws a line 1 device pixel wide at DPR 1.
        const strokeWidth = 1;
        const reach = 0.5 + 0.5;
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
