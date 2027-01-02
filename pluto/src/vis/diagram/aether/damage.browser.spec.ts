// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, type record, scale, xy } from "@synnaxlabs/x";
import { afterEach, describe, expect, it } from "vitest";

import type { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";
import { diagram } from "@/vis/diagram/aether";
import { gauge } from "@/vis/gauge/aether";
import { level } from "@/vis/level/aether";
import { render } from "@/vis/render";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const WIDTH = 240;
const HEIGHT = 160;
const REGION = box.construct(0, 0, WIDTH, HEIGHT);
const REGISTRY: aether.ComponentRegistry = {
  ...canvas.REGISTRY,
  ...diagram.REGISTRY,
  ...value.REGISTRY,
  ...stringValue.REGISTRY,
  ...gauge.REGISTRY,
  ...level.REGISTRY,
};

// What a diagram gives each element to lay out.
interface LayoutContext extends render.LayoutContext {
  viewportScale: scale.XY;
}

type Layout = render.BoxedLayout | null;

interface Child {
  key: string;
  type: string;
  state: record.Unknown;
}

interface Mounted {
  /** The canvas that most elements draw on. */
  surface: OffscreenCanvas;
  /** The canvas under it, for what the page paints over. */
  lower: OffscreenCanvas;
  find: (key: string) => aether.Component;
  unmount: () => void;
}

const mounted: Mounted[] = [];

afterEach(() => {
  for (const m of mounted) m.unmount();
  mounted.length = 0;
});

// Mounts children in a diagram on a canvas of WIDTH by HEIGHT CSS pixels, drawn by the
// render loop of the canvas.
const mount = (dpr: number, zoom: number, pan: xy.XY, children: Child[]): Mounted => {
  const stack = buildStack({ registry: REGISTRY });
  const canvasPath = [...stack.basePath, "canvas"];
  const surface = new OffscreenCanvas(0, 0);
  const lower = new OffscreenCanvas(0, 0);
  stack.driver.update(canvasPath, canvas.Canvas.TYPE, {
    bootstrap: true,
    glCanvas: new OffscreenCanvas(0, 0),
    lower2dCanvas: lower,
    upper2dCanvas: surface,
    region: REGION,
    dpr,
    os: "macOS",
  });
  const diagramPath = [...canvasPath, "diagram"];
  stack.driver.update(diagramPath, diagram.Diagram.TYPE, {
    position: pan,
    zoom,
    region: REGION,
    visible: true,
  });
  for (const { key, type, state } of children)
    stack.driver.update([...diagramPath, key], type, state);
  const m: Mounted = {
    surface,
    lower,
    find: (key) => stack.driver.find([...diagramPath, key]),
    unmount: () => stack.driver.delete([aetherTest.ROOT_KEY]),
  };
  mounted.push(m);
  return m;
};

// frames waits for the render loop to draw what it was asked to.
const frames = async (count = 4): Promise<void> => {
  for (let i = 0; i < count; i++)
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
};

const pixels = (surface: OffscreenCanvas): Uint8ClampedArray => {
  const ctx = surface.getContext("2d");
  if (ctx == null) throw new Error("no 2d context");
  return ctx.getImageData(0, 0, surface.width, surface.height).data;
};

const inked = (data: Uint8ClampedArray): number => {
  let count = 0;
  for (let i = 3; i < data.length; i += 4) if (data[i] > 0) count++;
  return count;
};

// The bound of the inked pixels of the surface, in device pixels.
const inkBound = (surface: OffscreenCanvas): box.Box => {
  const data = pixels(surface);
  let [left, top, right, bottom] = [Infinity, Infinity, -Infinity, -Infinity];
  for (let i = 3; i < data.length; i += 4) {
    if (data[i] === 0) continue;
    const x = ((i - 3) / 4) % surface.width;
    const y = Math.floor((i - 3) / 4 / surface.width);
    left = Math.min(left, x);
    top = Math.min(top, y);
    right = Math.max(right, x + 1);
    bottom = Math.max(bottom, y + 1);
  }
  return box.construct({ x: left, y: top }, { x: right, y: bottom });
};

// The largest difference of one channel between two images of the same size.
const maxChannelDiff = (a: Uint8ClampedArray, b: Uint8ClampedArray): number => {
  let max = 0;
  for (let i = 0; i < a.length; i++) max = Math.max(max, Math.abs(a[i] - b[i]));
  return max;
};

const valueChild = (
  key: string,
  source: telemTest.TestSource<number>,
  b: box.Box,
  extra: record.Unknown = {},
): Child => ({
  key,
  type: value.Value.TYPE,
  state: { box: b, level: "h2", telem: telemTest.numberSourceSpec(source), ...extra },
});

interface Alone {
  name: string;
  // Builds the element for one spec, as each spec's unmount releases its sources.
  child: () => Child;
  /** The canvas that the element draws on. Defaults to the upper one. */
  canvas?: "lower2d" | "upper2d";
}

const NARROW = box.construct(20, 16, 40, 20);

const gaugeAlone = (
  name: string,
  track: record.Unknown,
  sample: number,
  extra: record.Unknown = {},
): Alone => ({
  name,
  child: () => ({
    key: "gauge",
    type: gauge.Gauge.TYPE,
    state: {
      position: { x: 12, y: 8 },
      track,
      size: "small",
      scale: {
        bands: [
          {
            key: "high",
            threshold: 80,
            color: color.construct("#ff0000"),
            flashing: false,
            normal: false,
          },
        ],
        smooth: false,
      },
      units: "psi",
      color: color.construct("#3b84e5"),
      telem: telemTest.numberSourceSpec(telemTest.source(sample)),
      target: telemTest.numberSourceSpec(telemTest.source(100)),
      ...extra,
    },
  }),
});

const STANDING = { variant: "straight", direction: "y", length: 50 };
const LYING = { variant: "straight", direction: "x", length: 80 };
const BESIDE = { variant: "attached", side: "left", length: 100 };

const GAUGES = [
  gaugeAlone("a gauge", { variant: "round", shape: "two_thirds" }, 42),
  gaugeAlone("half a gauge past its end", { variant: "round", shape: "half" }, 900),
  gaugeAlone("a gauge that stands", STANDING, 42, { size: "medium", numbered: true }),
  gaugeAlone("a gauge that lies", LYING, -900, { size: "medium", numbered: true }),
  gaugeAlone("a gauge beside a body", BESIDE, 42, {
    position: { x: 80, y: 20 },
    numbered: true,
  }),
];

const ALONE: Alone[] = [
  {
    name: "a value",
    child: () =>
      valueChild("value", telemTest.source(-12.5), box.construct(20, 16, 120, 40)),
  },
  {
    name: "a value wider than its box",
    child: () =>
      valueChild("value", telemTest.source(-123456.75), NARROW, {
        minWidth: 10,
      }),
  },
  {
    name: "a clipped value",
    child: () =>
      valueChild("value", telemTest.source(-123456.75), NARROW, {
        minWidth: 10,
        clip: true,
      }),
  },
  {
    name: "a string value that overflows",
    child: () => ({
      key: "string",
      type: stringValue.StringValue.TYPE,
      state: {
        box: box.construct(20, 16, 60, 24),
        level: "p",
        telem: telemTest.stringSourceSpec(telemTest.source("a value that overflows")),
      },
    }),
  },
  ...GAUGES,
  {
    name: "a level",
    canvas: "lower2d",
    child: () => ({
      key: "level",
      type: level.Level.TYPE,
      state: {
        box: box.construct(80, 20, 24, 120),
        outline: "M0,0H24V120H0Z",
        color: color.construct("#3b84e5"),
        telem: telemTest.numberSourceSpec(telemTest.source(40)),
      },
    }),
  },
];

describe("Diagram damage", () => {
  describe("an element alone", () => {
    for (const dpr of [1, 2])
      for (const { name, canvas = "upper2d", child: createChild } of ALONE)
        it(`should draw ${name} inside its box at dpr ${dpr}`, async () => {
          const child = createChild();
          const zoom = 1.25;
          const pan = xy.construct(3.3, 5.6);
          const m = mount(dpr, zoom, pan, [child]);
          await frames();
          const el = m.find(child.key);
          if (!render.isElement<LayoutContext, aether.Component, Layout>(el))
            throw new Error(`${child.type} is not an element`);
          const layout = el.layout({
            region: REGION,
            canvases: [canvas],
            pointer: null,
            viewportScale: scale.XY.magnify(xy.construct(zoom)).translate(pan),
          });
          if (layout == null) throw new Error(`${name} laid out nothing`);
          const surface = canvas === "lower2d" ? m.lower : m.surface;
          expect(inked(pixels(surface))).toBeGreaterThan(20);
          // The box holds every pixel the element draws, rounded out to device pixels.
          const ink = inkBound(surface);
          expect(box.left(ink)).toBeGreaterThanOrEqual(
            Math.floor(box.left(layout.box) * dpr),
          );
          expect(box.top(ink)).toBeGreaterThanOrEqual(
            Math.floor(box.top(layout.box) * dpr),
          );
          expect(box.right(ink)).toBeLessThanOrEqual(
            Math.ceil(box.right(layout.box) * dpr),
          );
          expect(box.bottom(ink)).toBeLessThanOrEqual(
            Math.ceil(box.bottom(layout.box) * dpr),
          );
        });
  });

  // The neighbor overlaps the box of the changed value, so the damage of the change
  // clears and draws part of it.
  const CHANGED = box.construct(20, 16, 120, 40);
  const NEIGHBOR = box.construct(136, 16, 80, 40);

  const VIEWS = [
    { dpr: 1, zoom: 1, pan: xy.ZERO },
    { dpr: 2, zoom: 1, pan: xy.ZERO },
    { dpr: 1, zoom: 1.5, pan: xy.construct(-15, -9) },
    { dpr: 1.5, zoom: 1.25, pan: xy.construct(7.3, 2.6) },
  ];

  for (const { dpr, zoom, pan } of VIEWS)
    it(`should leave what a full draw leaves when a value shrinks, at dpr ${dpr} and zoom ${zoom}`, async () => {
      const children = (changed: telemTest.TestSource<number>): Child[] => [
        valueChild("changed", changed, CHANGED),
        valueChild("neighbor", telemTest.source(88), NEIGHBOR),
      ];
      const changed = telemTest.source(-1000);
      const redrawn = mount(dpr, zoom, pan, children(changed));
      await frames();
      expect(inked(pixels(redrawn.surface))).toBeGreaterThan(100);
      changed.setValue(1);
      await frames();
      const fresh = mount(dpr, zoom, pan, children(telemTest.source(1)));
      await frames();
      const actual = pixels(redrawn.surface);
      const expected = pixels(fresh.surface);
      expect(actual).toHaveLength(expected.length);
      expect(inked(expected)).toBeGreaterThan(50);
      expect(maxChannelDiff(actual, expected)).toBeLessThanOrEqual(8);
    });
});
