// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Lines } from "@/schematic/edge/common/lines";
import { createSynnaxWrapper } from "@/testutil";

const Wrapper = createSynnaxWrapper({ client: null });

const SIZE = { width: 120, height: 40 };

/** The crossing sits off the pixel grid, so its cuts end inside a pixel. */
const AT = { x: 60.5, y: 20 };

const line = (draw: "tube" | "jacketed"): Lines.Line => ({
  key: "over",
  draw,
  points: [
    { x: 0, y: AT.y },
    { x: SIZE.width, y: AT.y },
  ],
  bridges: [{ at: AT, direction: { x: 0, y: 1 }, under: 10 }],
  gaps: [],
  strokeWidth: 2,
  width: draw === "jacketed" ? Lines.jacketWidth(2) : Lines.tubeWidth(2),
  labels: [],
});

/** @returns how much the red of the pixels at y varies along the drawing. */
const variation = async (svg: SVGElement, y: number): Promise<number> => {
  const shot = await page.screenshot({ element: svg, save: false });
  const blob = await (await fetch(`data:image/png;base64,${shot}`)).blob();
  const image = await createImageBitmap(blob);
  const ctx = new OffscreenCanvas(image.width, image.height).getContext("2d")!;
  ctx.drawImage(image, 0, 0);
  const at = Math.floor((y * image.height) / SIZE.height);
  const reds = ctx
    .getImageData(0, at, image.width, 1)
    .data.filter((_, i) => i % 4 === 0)
    .slice(10, -10);
  return Math.max(...reds) - Math.min(...reds);
};

describe("Drawing", () => {
  it.each([
    { draw: "tube", part: "bore", y: 20 },
    { draw: "jacketed", part: "bore", y: 20 },
    { draw: "jacketed", part: "jacket", y: 13 },
  ] as const)(
    "should show no wall across the $part of a $draw line that passes over another",
    async ({ draw, y }) => {
      const { container } = await renderThemed(
        <Wrapper>
          <svg {...SIZE} style={{ display: "block" }}>
            <Lines.Drawing lines={[line(draw)]} />
          </svg>
        </Wrapper>,
      );
      expect(await variation(container.querySelector("svg")!, y)).toBeLessThan(8);
    },
  );
});
