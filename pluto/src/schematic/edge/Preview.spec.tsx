// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";

/** drawn returns the title of a preview and the shapes under it. */
const drawn = (variant?: Edge.Variant): { title: string | null; shapes: Element[] } => {
  const svg = render(<Edge.Preview variant={variant} />).container.firstElementChild;
  assert(svg != null);
  const [title, ...shapes] = svg.children;
  return { title: title.textContent, shapes };
};

describe("Schematic.Edge.Preview", () => {
  it("should stand for many lines without a variant", () => {
    const { title, shapes } = drawn();
    expect(title).toBe("Lines");
    expect(shapes).toHaveLength(1);
  });

  it.each([
    ["connection", null, null],
    ["electric", "3 2", null],
    ["power", null, "2.5"],
  ] satisfies Array<[Edge.Variant, string | null, string | null]>)(
    "should draw a %s as one stroke with its dash and width",
    (variant, dash, width) => {
      const { title, shapes } = drawn(variant);
      expect(title).toBe(Edge.REGISTRY[variant].name);
      expect(shapes).toHaveLength(1);
      expect(shapes[0].getAttribute("stroke-dasharray")).toBe(dash);
      expect(shapes[0].getAttribute("stroke-width")).toBe(width);
    },
  );

  it.each([
    ["capillary", "path"],
    ["data", "circle"],
  ] satisfies Array<[Edge.Variant, string]>)(
    "should repeat the glyph of a %s on its stroke",
    (variant, glyph) => {
      const { shapes } = drawn(variant);
      expect(shapes.map((s) => s.tagName)).toEqual(["path", glyph, glyph]);
    },
  );

  it.each([
    ["pipe", 1],
    ["hose", 1],
    ["vacuum", 1],
    ["jacketed", 2],
    ["pneumatic", 2],
    ["hydraulic", 2],
  ] satisfies Array<[Edge.Variant, number]>)(
    "should draw a %s as a tube of %i paths",
    (variant, count) => {
      const { shapes } = drawn(variant);
      expect(shapes.map((s) => s.tagName)).toEqual(Array(count).fill("path"));
    },
  );
});
