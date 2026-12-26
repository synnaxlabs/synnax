// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Iso } from "@/schematic/node/iso";

const SHAPES = "path, rect, circle, ellipse, line, polygon, polyline";
const BODY = "pluto-iso__body";
/** STEP is the distance, in drawing units, between the points read along a stroke. */
const STEP = 0.25;

const strokeWidth = (el: Element): number => {
  const style = getComputedStyle(el);
  return style.stroke === "none" ? 0 : parseFloat(style.strokeWidth);
};

/** @returns whether the body paints over the point when it draws. */
const covers = (body: SVGGeometryElement, point: DOMPoint): boolean =>
  body.isPointInFill(point) &&
  // Chromium puts every point on a stroke of zero width.
  !(strokeWidth(body) > 0 && body.isPointInStroke(point));

/**
 * @returns the tag and index of each shape in the markup with a stroke that runs under
 * the fill of a body drawn after it.
 */
const hiddenStrokes = (markup: string): string[] => {
  const host = document.createElement("div");
  host.innerHTML = markup;
  document.body.append(host);
  const svg = host.querySelector("svg");
  if (svg == null) throw new Error("the markup holds no svg");
  svg.setAttribute("stroke", "black");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("fill", "none");
  const shapes = Array.from(svg.querySelectorAll<SVGGeometryElement>(SHAPES));
  const hidden = shapes.flatMap((shape, i) => {
    const bodies = shapes.slice(i + 1).filter((s) => s.classList.contains(BODY));
    if (bodies.length === 0 || strokeWidth(shape) === 0) return [];
    const length = shape.getTotalLength();
    for (let at = 0; at <= length; at += STEP) {
      const { x, y } = shape.getPointAtLength(at);
      const point = new DOMPoint(x, y);
      if (bodies.some((body) => covers(body, point))) return [`${shape.tagName} ${i}`];
    }
    return [];
  });
  host.remove();
  return hidden;
};

describe("Iso drawings", () => {
  it.each(Object.entries(Iso.DEFINITIONS))(
    "should draw no stroke of %s under a body drawn after it",
    (_, { spec }) => {
      expect(hiddenStrokes(spec.drawing.markup)).toEqual([]);
    },
  );
});
