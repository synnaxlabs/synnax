// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { withMotion } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it } from "vitest";

import { Region } from "@/schematic/node/common/region";

const svg = (attributes: string): string =>
  `<svg xmlns="http://www.w3.org/2000/svg" ${attributes}/>`;

describe("Region.measure", () => {
  it.each([
    ["unitless", 'width="40" height="20"', { width: 40, height: 20 }],
    ["px", 'width="40px" height="20px"', { width: 40, height: 20 }],
    ["pt", 'width="30pt" height="15pt"', { width: 40, height: 20 }],
  ])(
    "should return the %s width and height of an svg with no view box",
    (_, attributes, expected) => {
      expect(Region.measure(svg(attributes))).toEqual(expected);
    },
  );

  it.each([
    ["no size", ""],
    ["a percent size", 'width="100%" height="100%"'],
    ["an em size", 'width="2em" height="2ex"'],
  ])("should return 100 by 100 for an svg with no view box and %s", (_, attributes) => {
    expect(Region.measure(svg(attributes))).toEqual({ width: 100, height: 100 });
  });

  it.each([
    ["only whitespace", " "],
    ["three numbers", "0 0 40"],
    ["text", "none"],
    ["a zero width", "0 0 0 20"],
  ])(
    "should return the width and height of an svg whose view box has %s",
    (_, viewBox) => {
      const attributes = `viewBox="${viewBox}" width="40" height="20"`;
      expect(Region.measure(svg(attributes))).toEqual({ width: 40, height: 20 });
    },
  );
});

describe("Region.normalizeSVG", () => {
  const normalize = (style: string, body: string): Element => {
    const out = Region.normalizeSVG(
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">` +
        `<style>${style}</style>${body}</svg>`,
    );
    const doc = new DOMParser().parseFromString(out, "image/svg+xml");
    return doc.querySelector("#s") as Element;
  };

  it("should keep a stroke width that a style block sets", () => {
    const shape = normalize(
      ".a{fill:none;stroke:#000;stroke-width:4px}",
      '<path id="s" class="a" d="M0 0L10 10"/>',
    );
    expect(shape.getAttribute("stroke-width")).toBe("4px");
  });

  it("should keep a shape hidden that a style block hides", () => {
    const shape = normalize(
      ".h{display:none}",
      '<rect id="s" class="h" width="5" height="5"/>',
    );
    expect((shape as SVGElement).style.display).toBe("none");
    expect(shape.getAttribute("display")).toBeNull();
  });

  it("should keep a font size that equals the inherited one", () => {
    const shape = normalize(
      ".t{font-size:16px;font-weight:400}",
      '<text id="s" class="t">x</text>',
    );
    expect(shape.getAttribute("font-size")).toBe("16px");
    expect(shape.getAttribute("font-weight")).toBe("400");
  });

  it("should keep the base value of an animated property", () => {
    const shape = withMotion(() =>
      normalize(
        ".a{opacity:0.5;animation:fade 1s}@keyframes fade{from{opacity:0}}",
        '<rect id="s" class="a" width="5" height="5"/>',
      ),
    );
    expect(shape.getAttribute("opacity")).toBe("0.5");
  });

  it("should keep the stroke width of a group, which its shapes inherit", () => {
    const shape = normalize(
      ".g{stroke-width:3}",
      '<g id="s" class="g"><path stroke="#000" d="M0 0L10 10"/></g>',
    );
    expect(shape.getAttribute("stroke-width")).toBe("3px");
  });

  it("should write no property that no style block sets", () => {
    const shape = normalize(
      ".a{fill:red}",
      '<rect id="s" class="a" width="5" height="5"/>',
    );
    expect(shape.getAttribute("stroke-width")).toBeNull();
    expect(shape.getAttribute("display")).toBeNull();
  });
});
