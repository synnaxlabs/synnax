// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";

/** TOLERANCE is how far, in pixels, a drawing may sit from where a spec wants it. */
const TOLERANCE = 1;
const SHAPES = "path, rect, circle, ellipse, line, polyline, polygon";

const WIDGETS = [
  "button",
  "gauge",
  "input",
  "off_page_reference",
  "select",
  "setpoint",
  "state_indicator",
  "string_display",
  "text_box",
  "value",
] as const;

type Variant = "box" | "line" | "scale" | (typeof WIDGETS)[number];

const SynnaxWrapper = createSynnaxWrapper({ client: null });

/** drawingOf returns the box on the screen that every shape of the drawing fills. */
const drawingOf = (root: Element): DOMRect => {
  // A shape in defs, such as a mask, is not drawn.
  const rects = [...root.querySelectorAll(SHAPES)]
    .filter((shape) => shape.closest("defs") == null)
    .map((shape) => shape.getBoundingClientRect())
    .filter((r) => r.width > 0 || r.height > 0);
  if (rects.length === 0) throw new Error("no drawing");
  const left = Math.min(...rects.map((r) => r.left));
  const top = Math.min(...rects.map((r) => r.top));
  const right = Math.max(...rects.map((r) => r.right));
  const bottom = Math.max(...rects.map((r) => r.bottom));
  return new DOMRect(left, top, right - left, bottom - top);
};

const center = (r: DOMRect): xy.XY => ({
  x: r.left + r.width / 2,
  y: r.top + r.height / 2,
});

/** renderThumbnail returns the square of a thumbnail of a node of the variant. */
const renderThumbnail = async (variant: Variant): Promise<Element> => {
  const config = Node.createConfig({ variant });
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Node.Thumbnail config={config} />
    </SynnaxWrapper>,
  );
  const root = container.querySelector(`.${CSS.B("symbol-thumbnail")}`);
  if (root == null) throw new Error("no thumbnail");
  return root;
};

describe("Thumbnail", () => {
  // Each draws a picture larger than the thumbnail's square at the size of a node.
  it.each(["box", "line", "scale", ...WIDGETS] as const)(
    "should draw all of a %s inside its square",
    async (variant) => {
      const root = await renderThumbnail(variant);
      const square = root.getBoundingClientRect();
      const drawing = drawingOf(root);
      expect(drawing.left).toBeGreaterThanOrEqual(square.left - TOLERANCE);
      expect(drawing.right).toBeLessThanOrEqual(square.right + TOLERANCE);
      expect(drawing.top).toBeGreaterThanOrEqual(square.top - TOLERANCE);
      expect(drawing.bottom).toBeLessThanOrEqual(square.bottom + TOLERANCE);
    },
  );

  it.each(WIDGETS)("should draw %s without text or controls", async (variant) => {
    const root = await renderThumbnail(variant);
    expect(root.textContent?.trim()).toBe("");
    expect(
      root.querySelector("input, button, select, textarea, [tabindex]"),
    ).toBeNull();
    const drawing = drawingOf(root);
    expect(drawing.width).toBeGreaterThan(0);
    expect(drawing.height).toBeGreaterThan(0);
    const shape = root.querySelector(SHAPES);
    if (shape == null) throw new Error("no outline");
    expect(getComputedStyle(shape).stroke).toBe(
      resolve("var(--pluto-gray-l10)", "stroke"),
    );
  });

  // The scale draws its bar on the left of its own box, so it sits left of center.
  it.each(["box", "line"] as const)(
    "should draw a %s at the center of its square",
    async (variant) => {
      const root = await renderThumbnail(variant);
      const drawing = drawingOf(root);
      const square = root.getBoundingClientRect();
      expect(xy.distance(center(drawing), center(square))).toBeLessThan(TOLERANCE);
    },
  );

  // A drawing scales down to fit, and its strokes keep the thumbnail's width.
  it.each(["line", "scale", ...WIDGETS] as const)(
    "should keep the stroke width of a %s as its drawing scales",
    async (variant) => {
      const root = await renderThumbnail(variant);
      const stroked = [...root.querySelectorAll(SHAPES)].filter(
        (shape) => getComputedStyle(shape).stroke !== "none",
      );
      expect(stroked.length).toBeGreaterThan(0);
      for (const shape of stroked) {
        const style = getComputedStyle(shape);
        expect(style.vectorEffect).toBe("non-scaling-stroke");
        expect(style.strokeWidth).toBe("1.25px");
      }
    },
  );
});
