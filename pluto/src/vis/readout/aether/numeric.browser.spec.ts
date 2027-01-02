// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scale, xy } from "@synnaxlabs/x";
import { afterEach, describe, expect, it } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";
import { diagram } from "@/vis/diagram/aether";
import { readout } from "@/vis/readout/aether";

const WIDTH = 240;
const HEIGHT = 120;
const BOX = box.construct(20, 16, 120, 40);
const TEXT = "-12.5";

interface Mounted {
  surface: OffscreenCanvas;
  diagram: diagram.Diagram;
  unmount: () => void;
}

const mounted: Mounted[] = [];

afterEach(() => {
  for (const m of mounted) m.unmount();
  mounted.length = 0;
});

// Mounts a value in a diagram on a canvas of WIDTH by HEIGHT CSS pixels at a device
// pixel ratio. The diagram draws the readout through its viewport scale, which zooms by
// zoom and then pans by pan.
const mount = (dpr: number, b: box.Box, zoom = 1, pan: xy.XY = xy.ZERO): Mounted => {
  const stack = buildStack({
    registry: { ...canvas.REGISTRY, ...diagram.REGISTRY, ...readout.REGISTRY },
  });
  const canvasPath = [...stack.basePath, "canvas"];
  const surface = new OffscreenCanvas(0, 0);
  stack.driver.update(canvasPath, canvas.Canvas.TYPE, {
    bootstrap: true,
    glCanvas: new OffscreenCanvas(0, 0),
    lower2dCanvas: new OffscreenCanvas(0, 0),
    upper2dCanvas: surface,
    overlay2dCanvas: new OffscreenCanvas(0, 0),
    region: box.construct(0, 0, WIDTH, HEIGHT),
    dpr,
    os: "macOS",
  });
  const diagramPath = [...canvasPath, "diagram"];
  stack.driver.update(diagramPath, diagram.Diagram.TYPE, {
    position: pan,
    zoom,
    region: box.construct(0, 0, WIDTH, HEIGHT),
    visible: true,
  });
  stack.driver.update([...diagramPath, "value"], readout.Numeric.TYPE, {
    box: b,
    look: { size: 27, weight: 400 },
    telem: telemTest.numberSourceSpec(telemTest.source(Number(TEXT))),
    precision: 1,
  });
  const m: Mounted = {
    surface,
    diagram: stack.driver.find<diagram.Diagram>(diagramPath),
    unmount: () => stack.driver.delete([aetherTest.ROOT_KEY]),
  };
  mounted.push(m);
  return m;
};

const clear = (surface: OffscreenCanvas): void => {
  const ctx = surface.getContext("2d");
  if (ctx == null) throw new Error("no 2d context");
  ctx.save();
  ctx.resetTransform();
  ctx.clearRect(0, 0, surface.width, surface.height);
  ctx.restore();
};

// The pixels in the top left width by height device pixels of the surface.
const pixels = (surface: OffscreenCanvas, width: number, height: number) => {
  const ctx = surface.getContext("2d");
  if (ctx == null) throw new Error("no 2d context");
  return ctx.getImageData(0, 0, width, height).data;
};

const inked = (data: Uint8ClampedArray): number => {
  let count = 0;
  for (let i = 3; i < data.length; i += 4) if (data[i] > 0) count++;
  return count;
};

// The largest difference of one channel between two images of the same size.
const maxChannelDiff = (a: Uint8ClampedArray, b: Uint8ClampedArray): number => {
  let max = 0;
  for (let i = 0; i < a.length; i++) max = Math.max(max, Math.abs(a[i] - b[i]));
  return max;
};

// The share of the pixels whose channels differ by more than tolerance.
const differing = (
  a: Uint8ClampedArray,
  b: Uint8ClampedArray,
  tolerance: number,
): number => {
  let count = 0;
  for (let i = 0; i < a.length; i += 4) {
    let diff = 0;
    for (let c = 0; c < 4; c++) diff = Math.max(diff, Math.abs(a[i + c] - b[i + c]));
    if (diff > tolerance) count++;
  }
  return count / (a.length / 4);
};

interface Case {
  zoom: number;
  pan: xy.XY;
  // A whole zoom lands each glyph on whole device pixels, where WebKit still resamples
  // the atlas a few levels apart. A fractional zoom also moves the antialiased edges.
  whole: boolean;
}

const WHOLE_CHANNEL_TOLERANCE = 8;

const CASES: Case[] = [
  { zoom: 1, pan: xy.construct(12, 8), whole: true },
  { zoom: 2, pan: xy.construct(-30, -20), whole: true },
  { zoom: 1.5, pan: xy.construct(-15, -9), whole: false },
];

describe("readout/aether/Numeric", () => {
  for (const { zoom, pan, whole } of CASES)
    it(`should draw at zoom ${zoom} what a ${zoom}x denser canvas draws`, () => {
      const viewport = scale.XY.magnify(xy.construct(zoom)).translate(pan);
      const zoomed = mount(1, BOX, zoom, pan);
      clear(zoomed.surface);
      zoomed.diagram.render();
      // A value at zoom z on a canvas of one pixel per CSS pixel lands on the same
      // device pixels as a value at zoom 1 on a canvas of z pixels per CSS pixel,
      // moved by the pan over z.
      const golden = mount(
        zoom,
        box.translate(BOX, xy.scale(viewport.pos(xy.ZERO), 1 / zoom)),
      );
      clear(golden.surface);
      golden.diagram.render();
      const actual = pixels(zoomed.surface, WIDTH, HEIGHT);
      const expected = pixels(golden.surface, WIDTH, HEIGHT);
      expect(inked(expected)).toBeGreaterThan(100);
      if (whole)
        expect(maxChannelDiff(actual, expected)).toBeLessThanOrEqual(
          WHOLE_CHANNEL_TOLERANCE,
        );
      else expect(differing(actual, expected, 64)).toBeLessThan(0.01);
    });
});
