// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

/** TOLERANCE is how far, in pixels, a drawing may sit from where a spec wants it. */
const TOLERANCE = 1;
const SHAPES = "path, rect, circle, ellipse, line, polyline, polygon";

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

/** drawingOf returns the box on the screen that every shape of the drawing fills. */
const drawingOf = (root: Element): DOMRect => {
  // A mask is not drawn, and the mask of a tank's stand reaches far past the tank.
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

/** renderThumbnail returns the thumbnail's square and the box its drawing fills. */
const renderThumbnail = async (
  variant: "box" | "line" | "scale",
): Promise<{ square: DOMRect; drawing: DOMRect }> => {
  const config = Node.createConfig({ variant });
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Node.Thumbnail config={config} />
    </SynnaxWrapper>,
  );
  const root = container.querySelector(`.${CSS.B("symbol-thumbnail")}`);
  if (root == null) throw new Error("no thumbnail");
  return { square: root.getBoundingClientRect(), drawing: drawingOf(root) };
};

describe("Thumbnail", () => {
  // Each draws a picture larger than the thumbnail's square at the size of a node.
  it.each(["box", "line", "scale"] as const)(
    "should draw all of a %s inside its square",
    async (variant) => {
      const { square, drawing } = await renderThumbnail(variant);
      expect(drawing.left).toBeGreaterThanOrEqual(square.left - TOLERANCE);
      expect(drawing.right).toBeLessThanOrEqual(square.right + TOLERANCE);
      expect(drawing.top).toBeGreaterThanOrEqual(square.top - TOLERANCE);
      expect(drawing.bottom).toBeLessThanOrEqual(square.bottom + TOLERANCE);
    },
  );

  // The scale draws its bar on the left of its own box, so it sits left of center.
  it.each(["box", "line"] as const)(
    "should draw a %s at the center of its square",
    async (variant) => {
      const { square, drawing } = await renderThumbnail(variant);
      expect(xy.distance(center(drawing), center(square))).toBeLessThan(TOLERANCE);
    },
  );
});
