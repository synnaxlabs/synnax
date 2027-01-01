// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, scale as xScale, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { backdrop } from "@/vis/backdrop/aether";
import { diagram } from "@/vis/diagram/aether";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";

const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });
const LEVEL = color.construct("#0080ff");
const FACE = color.construct("#444444");

describe("Backdrop", () => {
  it("should fill its shapes under a level that the view drew before it", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      theming: { theme: theme.themeZ.parse(theme.SYNNAX_DARK), fontURLs: [] },
      render: recorder,
      registry: { ...scale.REGISTRY, ...backdrop.REGISTRY },
      children: {
        level: {
          type: scale.Scale.TYPE,
          state: scale.Scale.z.parse({
            box: box.construct({ x: 20, y: 20 }, { width: 60, height: 100 }),
            telem: telemTest.numberSourceSpec(telemTest.source<number>(50)),
            color: LEVEL,
            outline: "M0,0H60V100H0Z",
          }),
        },
        face: {
          type: backdrop.Backdrop.TYPE,
          state: backdrop.Backdrop.z.parse({
            box: box.construct({ x: 0, y: 0 }, { width: 200, height: 200 }),
            shapes: [
              {
                runs: [
                  [
                    { x: 0, y: 0 },
                    { x: 200, y: 0 },
                    { x: 200, y: 200 },
                  ],
                ],
                fill: FACE,
              },
            ],
          }),
        },
      },
    });
    h.component.render();
    const fills = recorder.lower2d.calls
      .filter((c) => c.op === "set:fillStyle")
      .map((c) => c.args[0]);
    const face = fills.indexOf(color.hex(FACE));
    expect(face).toBeGreaterThanOrEqual(0);
    expect(face).toBeLessThan(fills.indexOf(color.hex(LEVEL)));
  });

  it("should draw a backdrop of a lower order first, whatever the order it mounts in", () => {
    const recorder = canvasTest.record();
    const square = (fill: color.Color, order: number) => ({
      type: backdrop.Backdrop.TYPE,
      state: backdrop.Backdrop.z.parse({
        box: box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
        shapes: [
          {
            runs: [
              [
                { x: 0, y: 0 },
                { x: 100, y: 0 },
                { x: 100, y: 100 },
              ],
            ],
            fill,
          },
        ],
        order,
      }),
    });
    const INNER = color.construct("#111111");
    const OUTER = color.construct("#222222");
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      theming: { theme: theme.themeZ.parse(theme.SYNNAX_DARK), fontURLs: [] },
      render: recorder,
      registry: backdrop.REGISTRY,
      children: { inner: square(INNER, 1), outer: square(OUTER, 0) },
    });
    h.component.render();
    const fills = recorder.lower2d.calls
      .filter((c) => c.op === "set:fillStyle")
      .map((c) => c.args[0]);
    expect(fills).toEqual([color.hex(OUTER), color.hex(INNER)]);
  });

  it("should lay out a box that holds each point of its shapes past its own box", () => {
    const h = renderAether(backdrop.Backdrop, {
      state: backdrop.Backdrop.z.parse({
        box: box.construct({ x: 10, y: 10 }, { width: 100, height: 100 }),
        shapes: [
          {
            runs: [
              [
                { x: -4, y: 20 },
                { x: 50, y: -3 },
                { x: 106, y: 108 },
              ],
            ],
            fill: FACE,
          },
        ],
      }),
      render: canvasTest.record(),
    });
    const { box: laid } = h.component.layout({
      region: REGION,
      canvases: ["lower2d"],
      pointer: null,
      viewportScale: xScale.XY.magnify(xy.construct(1)),
    });
    expect(box.left(laid)).toBe(6);
    expect(box.top(laid)).toBe(7);
    expect(box.right(laid)).toBe(116);
    expect(box.bottom(laid)).toBe(118);
  });
});
