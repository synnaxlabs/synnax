// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ValidationError } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Region } from "@/schematic/node/common/region";

describe("Region.extract", () => {
  const createSVG = (content: string): SVGElement => {
    const parser = new DOMParser();
    const doc = parser.parseFromString(
      `<svg xmlns="http://www.w3.org/2000/svg">${content}</svg>`,
      "image/svg+xml",
    );
    return doc.documentElement as unknown as SVGElement;
  };

  it("should extract regions from elements with identical colors", () => {
    const svg = createSVG(`
      <rect style="stroke: #ff0000; fill: #00ff00" />
      <circle style="stroke: #ff0000; fill: #00ff00" />
      <path style="stroke: #0000ff; fill: #ffff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(2);

    const redGreenRegion = regions.find(
      (r) =>
        color.equals(r.strokeColor, "#ff0000") && color.equals(r.fillColor, "#00ff00"),
    );
    expect(redGreenRegion).toBeDefined();
    expect(redGreenRegion?.selectors).toHaveLength(2);
    expect(redGreenRegion?.selectors).toContain("rect:nth-of-type(1)");
    expect(redGreenRegion?.selectors).toContain("circle:nth-of-type(1)");

    const blueYellowRegion = regions.find(
      (r) =>
        color.equals(r.strokeColor, "#0000ff") && color.equals(r.fillColor, "#ffff00"),
    );
    expect(blueYellowRegion).toBeDefined();
    expect(blueYellowRegion?.selectors).toHaveLength(1);
    expect(blueYellowRegion?.selectors).toContain("path:nth-of-type(1)");
  });

  it("should name the regions Part 1, Part 2, and so on", () => {
    const svg = createSVG(`
      <rect style="stroke: #ff0000" />
      <circle style="stroke: #0000ff" />
    `);
    expect(Region.extract(svg).map((r) => r.name)).toEqual(["Part 1", "Part 2"]);
  });

  it("should treat 'none', undefined, and null as the same", () => {
    const svg = createSVG(`
      <rect style="stroke: none; fill: #00ff00" />
      <circle style="fill: #00ff00" />
      <path style="stroke: none; fill: none" />
      <line />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(2);

    const greenFillRegion = regions.find((r) => color.equals(r.fillColor, "#00ff00"));
    expect(greenFillRegion).toBeDefined();
    expect(greenFillRegion?.selectors).toHaveLength(2);
    expect(color.equals(greenFillRegion?.strokeColor, color.TRANSPARENT)).toBe(true);

    const noColorRegion = regions.find(
      (r) =>
        color.equals(r.strokeColor, color.TRANSPARENT) &&
        color.equals(r.fillColor, color.TRANSPARENT),
    );
    expect(noColorRegion).toBeDefined();
    expect(noColorRegion?.selectors).toHaveLength(2);
  });

  it("should use element IDs when available", () => {
    const svg = createSVG(`
      <rect id="rect1" style="stroke: #ff0000; fill: #00ff00" />
      <circle id="circle1" style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toContain("#rect1");
    expect(regions[0].selectors).toContain("#circle1");
  });

  it("should escape IDs and class names that are not CSS identifiers", () => {
    const content =
      '<rect id="1" stroke="#ff0000" fill="#00ff00" />' +
      '<rect class="a.b" stroke="#0000ff" fill="#00ff00" />';
    const regions = Region.extract(createSVG(content));
    const markup = `<svg xmlns="http://www.w3.org/2000/svg">${content}</svg>`;
    expect(regions).toHaveLength(2);
    regions.forEach(({ strokeColor, selectors }) =>
      expect(Region.paint(markup, selectors).stroke).toEqual(strokeColor),
    );
  });

  it("should escape data-region-id values that contain quotes", () => {
    const content = `<rect data-region-id='a"b' stroke="#ff0000" fill="#00ff00" />`;
    const regions = Region.extract(createSVG(content));
    const markup = `<svg xmlns="http://www.w3.org/2000/svg">${content}</svg>`;
    expect(Region.paint(markup, regions[0].selectors).stroke).toEqual(
      regions[0].strokeColor,
    );
  });

  it("should use class names when available", () => {
    const svg = createSVG(`
      <rect class="red-rect primary" style="stroke: #ff0000; fill: #00ff00" />
      <circle class="red-circle" style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toContain(".red-rect.primary");
    expect(regions[0].selectors).toContain(".red-circle");
  });

  it("should generate nth-of-type selectors for elements without IDs or classes", () => {
    const svg = createSVG(`
      <rect style="stroke: #ff0000; fill: #00ff00" />
      <rect style="stroke: #ff0000; fill: #00ff00" />
      <circle style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toContain("rect:nth-of-type(1)");
    expect(regions[0].selectors).toContain("rect:nth-of-type(2)");
    expect(regions[0].selectors).toContain("circle:nth-of-type(1)");
  });

  it("should handle nested elements", () => {
    const svg = createSVG(`
      <g>
        <rect style="stroke: #ff0000; fill: #00ff00" />
        <g>
          <circle style="stroke: #ff0000; fill: #00ff00" />
        </g>
      </g>
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toHaveLength(2);
    expect(regions[0].selectors[0]).toContain("rect");
    expect(regions[0].selectors[1]).toContain("circle");
  });

  it("should handle direct attributes as fallback to styles", () => {
    const svg = createSVG(`
      <rect stroke="#ff0000" fill="#00ff00" />
      <circle style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toHaveLength(2);
    expect(color.hex(regions[0].strokeColor)).toBe("#ff0000");
    expect(color.hex(regions[0].fillColor)).toBe("#00ff00");
  });

  it("should handle empty SVG", () => {
    const svg = createSVG("");

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(0);
  });

  it("should handle all visual element types", () => {
    const svg = createSVG(`
      <path style="stroke: #ff0000; fill: #00ff00" />
      <rect style="stroke: #ff0000; fill: #00ff00" />
      <circle style="stroke: #ff0000; fill: #00ff00" />
      <ellipse style="stroke: #ff0000; fill: #00ff00" />
      <polygon style="stroke: #ff0000; fill: #00ff00" />
      <polyline style="stroke: #ff0000; fill: #00ff00" />
      <line style="stroke: #ff0000" />
      <text style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(2);

    const mainRegion = regions.find((r) => color.equals(r.fillColor, "#00ff00"));
    expect(mainRegion?.selectors).toHaveLength(7);

    const lineRegion = regions.find((r) =>
      color.equals(r.fillColor, color.TRANSPARENT),
    );
    expect(lineRegion?.selectors).toHaveLength(1);
    expect(color.hex(lineRegion?.strokeColor)).toBe("#ff0000");
  });

  it("should normalize colors to lowercase", () => {
    const svg = createSVG(`
      <rect style="stroke: #FF0000; fill: #00FF00" />
      <circle style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toHaveLength(2);
    expect(color.hex(regions[0].strokeColor)).toBe("#ff0000");
    expect(color.hex(regions[0].fillColor)).toBe("#00ff00");
  });

  it("should normalize every CSS paint form to the same color", () => {
    const svg = createSVG(`
      <rect style="stroke: red; fill: blue" />
      <circle style="stroke: rgb(255, 0, 0); fill: rgb(0, 0, 255)" />
      <path style="stroke: #f00; fill: #00f" />
      <line style="stroke: RED; fill: BLUE" />
    `);

    const regions = Region.extract(svg);

    // Every element paints the same red on blue through a different CSS spelling,
    // so they collapse into one region.
    expect(regions).toHaveLength(1);
    expect(color.equals(regions[0].strokeColor, "#ff0000")).toBe(true);
    expect(color.equals(regions[0].fillColor, "#0000ff")).toBe(true);

    const redStrokeBlue = regions.find(
      (r) =>
        color.equals(r.strokeColor, "#ff0000") && color.equals(r.fillColor, "#0000ff"),
    );
    expect(redStrokeBlue).toBeDefined();
    expect(redStrokeBlue?.selectors).toHaveLength(4);
  });

  it("should use data-region-id attributes when available", () => {
    const svg = createSVG(`
      <rect data-region-id="region-123" style="stroke: #ff0000; fill: #00ff00" />
      <circle data-region-id="region-456" style="stroke: #ff0000; fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(regions[0].selectors).toContain('[data-region-id="region-123"]');
    expect(regions[0].selectors).toContain('[data-region-id="region-456"]');
  });

  it("should handle complex nested structures", () => {
    const svg = createSVG(`
      <g id="group1">
        <rect class="shape" style="stroke: #ff0000; fill: #00ff00" />
        <g id="group2">
          <circle style="stroke: #ff0000; fill: #00ff00" />
          <path id="path1" style="stroke: #ff0000; fill: #00ff00" />
        </g>
      </g>
      <rect style="stroke: #0000ff; fill: #ffff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(2);

    const redGreenRegion = regions.find((r) => color.equals(r.strokeColor, "#ff0000"));
    expect(redGreenRegion?.selectors).toHaveLength(3);
    expect(redGreenRegion?.selectors).toContain(".shape");
    expect(redGreenRegion?.selectors).toContain("#path1");

    const blueYellowRegion = regions.find((r) =>
      color.equals(r.strokeColor, "#0000ff"),
    );
    expect(blueYellowRegion?.selectors).toHaveLength(1);
  });

  it("should ignore shapes inside non-rendered containers", () => {
    const svg = createSVG(`
      <defs>
        <clipPath id="clip"><rect style="fill: #ff0000" /></clipPath>
        <mask id="m"><circle style="fill: #ff0000" /></mask>
      </defs>
      <rect style="fill: #00ff00" />
    `);

    const regions = Region.extract(svg);

    expect(regions).toHaveLength(1);
    expect(color.hex(regions[0].fillColor)).toBe("#00ff00");
  });
});

describe("Region.paint", () => {
  const SVG =
    '<svg xmlns="http://www.w3.org/2000/svg">' +
    '<rect id="a" stroke="#ff0000" fill="#00ff00" />' +
    '<rect id="b" stroke="#0000ff" fill="none" />' +
    '<rect id="c" stroke="transparent" fill="RebeccaPurple" />' +
    "</svg>";

  it("should return the paint of the first element the selectors match", () => {
    expect(Region.paint(SVG, ["#missing", "#a", "#b"])).toEqual({
      stroke: color.construct("#ff0000"),
      fill: color.construct("#00ff00"),
    });
  });

  it("should read a fill of none as transparent", () => {
    expect(Region.paint(SVG, ["#b"])).toEqual({
      stroke: color.construct("#0000ff"),
      fill: color.TRANSPARENT,
    });
  });

  it("should read a named paint and the transparent keyword", () => {
    expect(Region.paint(SVG, ["#c"])).toEqual({
      stroke: color.TRANSPARENT,
      fill: color.construct("#663399"),
    });
  });

  it("should return the paint of the first shape inside a group", () => {
    const grouped =
      '<svg xmlns="http://www.w3.org/2000/svg"><g id="g" fill="#000000">' +
      '<rect stroke="#ff0000" fill="#00ff00" /></g></svg>';
    expect(Region.paint(grouped, ["#g"])).toEqual({
      stroke: color.construct("#ff0000"),
      fill: color.construct("#00ff00"),
    });
  });

  it("should return the paint of the first shape of a group in document order", () => {
    const grouped =
      '<svg xmlns="http://www.w3.org/2000/svg"><g id="g">' +
      '<rect stroke="#ff0000" fill="#0000ff" /><path fill="#00ff00" /></g></svg>';
    expect(Region.paint(grouped, ["#g"])).toEqual({
      stroke: color.construct("#ff0000"),
      fill: color.construct("#0000ff"),
    });
  });

  it("should skip a use at the start of a group", () => {
    const grouped =
      '<svg xmlns="http://www.w3.org/2000/svg"><defs><rect id="t"/></defs><g id="g">' +
      '<use href="#t" /><rect stroke="#ff0000" fill="#0000ff" /></g></svg>';
    expect(Region.paint(grouped, ["#g"])).toEqual({
      stroke: color.construct("#ff0000"),
      fill: color.construct("#0000ff"),
    });
  });

  it("should skip a shape in a clip path of a group", () => {
    const grouped =
      '<svg xmlns="http://www.w3.org/2000/svg"><g id="g">' +
      '<clipPath id="c"><rect fill="#000000" /></clipPath>' +
      '<rect stroke="#ff0000" fill="#0000ff" /></g></svg>';
    expect(Region.paint(grouped, ["#g"])).toEqual({
      stroke: color.construct("#ff0000"),
      fill: color.construct("#0000ff"),
    });
  });

  it("should read a use that a selector names", () => {
    const used =
      '<svg xmlns="http://www.w3.org/2000/svg"><defs><rect id="t"/></defs>' +
      '<use id="u" href="#t" stroke="#ff0000" fill="#0000ff" /></svg>';
    expect(Region.paint(used, ["#u"])).toEqual({
      stroke: color.construct("#ff0000"),
      fill: color.construct("#0000ff"),
    });
  });

  it("should return transparent when no selector matches", () => {
    expect(Region.paint(SVG, ["#missing"])).toEqual({
      stroke: color.TRANSPARENT,
      fill: color.TRANSPARENT,
    });
  });
});

describe("Region.measure", () => {
  it("should return the size of the view box", () => {
    expect(
      Region.measure('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20"/>'),
    ).toEqual({ width: 40, height: 20 });
  });

  it.each([
    ["commas", "0,0,40,20"],
    ["a comma and a space", "0, 0, 40, 20"],
    ["repeated spaces", "0  0  40  20"],
    ["padding", " 0 0 40 20 "],
  ])("should read a view box separated by %s", (_, viewBox) => {
    expect(
      Region.measure(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="${viewBox}"/>`),
    ).toEqual({ width: 40, height: 20 });
  });

  it.each([
    ["empty markup", ""],
    ["malformed markup", '<svg xmlns="http://www.w3.org/2000/svg"><rect></svg>'],
    ["a root that is not an svg", '<div xmlns="http://www.w3.org/1999/xhtml"/>'],
  ])("should return null for %s", (_, svg) => {
    expect(Region.measure(svg)).toBeNull();
  });
});

describe("Region.origin", () => {
  const originOf = (attributes: string) => {
    const root = Region.parseTrusted(
      `<svg xmlns="http://www.w3.org/2000/svg" ${attributes}/>`,
    );
    if (root == null) throw new Error("markup did not parse");
    return Region.origin(root);
  };

  it("should return the top left corner of the view box", () => {
    expect(originOf('viewBox="-5,10 40 20"')).toEqual({ x: -5, y: 10 });
  });

  it.each([
    ["no view box", 'width="40" height="20"'],
    ["a view box with no size", 'viewBox="5 5 0 0"'],
  ])("should return the origin for %s", (_, attributes) => {
    expect(originOf(attributes)).toEqual({ x: 0, y: 0 });
  });
});

const parse = (markup: string): SVGSVGElement => {
  const doc = new DOMParser().parseFromString(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">${markup}</svg>`,
    "image/svg+xml",
  );
  return doc.documentElement as unknown as SVGSVGElement;
};

// readResolver mimics the browser cascade engine closely enough for the rewrite logic:
// it reports the element's effective fill/stroke from its inline style, falling back to
// its presentation attribute. This lets the pure transform be exercised without a
// browser; the real getComputedStyle resolver (which also resolves <style> rules and
// inheritance) is covered by the integration suite.
const readResolver: Region.ColorResolver = (el) => {
  const read = (prop: "fill" | "stroke"): string | null =>
    el.style.getPropertyValue(prop) || el.getAttribute(prop) || null;
  return { fill: read("fill"), stroke: read("stroke") };
};

describe("Region.normalizeElement", () => {
  describe("color flattening", () => {
    it("should move an inline-style fill onto the presentation attribute", () => {
      const svg = parse('<rect style="fill:#5a87c5" id="r"/>');
      Region.normalizeElement(svg, () => ({ fill: "#5a87c5", stroke: null }));
      const rect = svg.querySelector("rect")!;
      expect(rect.getAttribute("fill")).toBe("#5a87c5");
      expect(rect.style.getPropertyValue("fill")).toBe("");
    });

    it("should move both fill and stroke and remove the now-empty style attribute", () => {
      const svg = parse('<rect style="fill:#111;stroke:#222" id="r"/>');
      Region.normalizeElement(svg, () => ({ fill: "#111111", stroke: "#222222" }));
      const rect = svg.querySelector("rect")!;
      expect(rect.getAttribute("fill")).toBe("#111111");
      expect(rect.getAttribute("stroke")).toBe("#222222");
      expect(rect.hasAttribute("style")).toBe(false);
    });

    it("should preserve non-color inline style declarations", () => {
      const svg = parse('<rect style="fill:#111;stroke-width:3" id="r"/>');
      Region.normalizeElement(svg, () => ({ fill: "#111111", stroke: null }));
      const rect = svg.querySelector("rect")!;
      expect(rect.getAttribute("fill")).toBe("#111111");
      expect(rect.style.getPropertyValue("stroke-width")).toBe("3");
    });

    it("should write a resolved class-based color (simulating getComputedStyle)", () => {
      const svg = parse('<path class="st0" d="M0 0h10v10h-10z"/>');
      Region.normalizeElement(svg, () => ({ fill: "#06ac38", stroke: null }));
      const path = svg.querySelector("path")!;
      expect(path.getAttribute("fill")).toBe("#06ac38");
    });

    it("should leave an attribute untouched when the resolver returns null", () => {
      const svg = parse('<rect fill="#abcdef" id="r"/>');
      Region.normalizeElement(svg, () => ({ fill: null, stroke: null }));
      expect(svg.querySelector("rect")!.getAttribute("fill")).toBe("#abcdef");
    });

    it("should resolve each shape independently", () => {
      const svg = parse(
        '<rect style="fill:#aaa" id="a"/><circle style="fill:#bbb" id="b"/>',
      );
      Region.normalizeElement(svg, (el) => ({
        fill: el.id === "a" ? "#aaaaaa" : "#bbbbbb",
        stroke: null,
      }));
      expect(svg.querySelector("rect")!.getAttribute("fill")).toBe("#aaaaaa");
      expect(svg.querySelector("circle")!.getAttribute("fill")).toBe("#bbbbbb");
    });
  });

  describe("paint server / keyword preservation", () => {
    it("should preserve a gradient url() reference rather than destroy it", () => {
      const svg = parse('<rect fill="url(#grad)" id="r"/>');
      Region.normalizeElement(svg, () => ({ fill: "url(#grad)", stroke: null }));
      expect(svg.querySelector("rect")!.getAttribute("fill")).toBe("url(#grad)");
    });

    it("should preserve the none keyword", () => {
      const svg = parse('<rect stroke="#111" id="r"/>');
      Region.normalizeElement(svg, () => ({ fill: "none", stroke: "#111111" }));
      const rect = svg.querySelector("rect")!;
      expect(rect.getAttribute("fill")).toBe("none");
      expect(rect.getAttribute("stroke")).toBe("#111111");
    });
  });

  describe("<style> stripping", () => {
    it("should remove <style> blocks so their rules cannot leak globally", () => {
      const svg = parse('<style>.st0{fill:#06ac38}</style><path class="st0"/>');
      Region.normalizeElement(svg, () => ({ fill: "#06ac38", stroke: null }));
      expect(svg.querySelector("style")).toBeNull();
      // the class color survives because it was flattened onto the element
      expect(svg.querySelector("path")!.getAttribute("fill")).toBe("#06ac38");
    });

    it("should retain the class attribute (existing selectors keep matching)", () => {
      const svg = parse('<style>.st0{fill:#06ac38}</style><path class="st0"/>');
      Region.normalizeElement(svg, () => ({ fill: "#06ac38", stroke: null }));
      expect(svg.querySelector("path")!.getAttribute("class")).toBe("st0");
    });
  });

  describe("region id tagging", () => {
    it("should tag shapes lacking an id with a data-region-id", () => {
      const svg = parse('<rect width="1" height="1"/>');
      Region.normalizeElement(svg, readResolver);
      expect(svg.querySelector("rect")!.getAttribute("data-region-id")).toMatch(
        /^region-/,
      );
    });

    it("should not tag shapes that already carry an id", () => {
      const svg = parse('<rect id="keep" width="1" height="1"/>');
      Region.normalizeElement(svg, readResolver);
      expect(svg.querySelector("rect")!.hasAttribute("data-region-id")).toBe(false);
    });

    it("should tag the shapes inside a nested svg, but not the svg", () => {
      const svg = parse('<svg><rect width="1" height="1"/></svg>');
      Region.normalizeElement(svg, readResolver);
      const nested = svg.querySelector("svg")!;
      expect(nested.hasAttribute("data-region-id")).toBe(false);
      const rect = nested.querySelector("rect")! as SVGElement;
      expect(Region.selector(rect)).toMatch(/^\[data-region-id="region-.+"\]$/);
    });

    it("should skip a region-N that a shape already takes", () => {
      const svg = parse(
        '<rect data-region-id="region-1" width="1" height="1"/><circle r="1"/>',
      );
      Region.normalizeElement(svg, readResolver);
      expect(svg.querySelector("circle")!.getAttribute("data-region-id")).toBe(
        "region-2",
      );
    });

    it("should not overwrite an existing data-region-id", () => {
      const svg = parse('<rect data-region-id="region-fixed" width="1" height="1"/>');
      Region.normalizeElement(svg, readResolver);
      expect(svg.querySelector("rect")!.getAttribute("data-region-id")).toBe(
        "region-fixed",
      );
    });
  });

  describe("non-rendered containers", () => {
    it("should not flatten colors onto shapes inside a clipPath or defs", () => {
      const svg = parse(
        '<defs><clipPath id="clip"><path id="cp" d="M0 0h1v1z"/></clipPath></defs>' +
          '<rect id="vis" width="5" height="5"/>',
      );
      Region.normalizeElement(svg, () => ({ fill: "#123123", stroke: null }));
      expect(svg.querySelector("#cp")!.getAttribute("fill")).toBeNull();
      expect(svg.querySelector("#vis")!.getAttribute("fill")).toBe("#123123");
    });
  });

  describe("idempotency & backwards compatibility", () => {
    it("should be idempotent: re-normalizing a normalized SVG is a no-op", () => {
      const svg = parse('<style>.st0{fill:#06ac38}</style><path class="st0"/>');
      Region.normalizeElement(svg, () => ({ fill: "#06ac38", stroke: null }));
      const first = new XMLSerializer().serializeToString(svg);
      // second pass reads the now-attribute color back, matching the browser resolver's
      // behavior on an already-flattened element.
      Region.normalizeElement(svg, readResolver);
      expect(new XMLSerializer().serializeToString(svg)).toBe(first);
    });

    it("should leave an already-attribute-based SVG visually identical", () => {
      const svg = parse('<rect id="r" fill="#123456" stroke="#654321"/>');
      Region.normalizeElement(svg, readResolver);
      const rect = svg.querySelector("rect")!;
      expect(rect.getAttribute("fill")).toBe("#123456");
      expect(rect.getAttribute("stroke")).toBe("#654321");
      expect(rect.hasAttribute("style")).toBe(false);
    });
  });
});

describe("Region.normalizeSVG", () => {
  it("should throw a ValidationError when the input does not parse as an SVG", () => {
    expect(() => Region.normalizeSVG("<not-svg>nope")).toThrow(ValidationError);
  });

  it("should throw a ValidationError when the input is empty", () => {
    expect(() => Region.normalizeSVG("   ")).toThrow(ValidationError);
  });

  it("should strip <style> and tag shapes when run end-to-end", () => {
    const out = Region.normalizeSVG(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><style>.a{fill:red}</style><rect class="a" width="5" height="5"/></svg>',
    );
    expect(out).not.toContain("<style");
    expect(out).toContain("data-region-id");
  });

  it("should remove event handlers and scripts from the output", () => {
    const out = Region.normalizeSVG(
      '<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect onclick="alert(1)" /><script>alert(1)</script></svg>',
    );
    expect(out).not.toContain("onload");
    expect(out).not.toContain("onclick");
    expect(out).not.toContain("<script");
  });
});

describe("Region.parseTrusted", () => {
  it("should return the root without sanitizing the markup", () => {
    const href = "https://example.com/a.svg#a";
    const root = Region.parseTrusted(
      `<svg xmlns="http://www.w3.org/2000/svg"><use href="${href}" /></svg>`,
    );
    expect(root?.querySelector("use")?.getAttribute("href")).toBe(href);
  });

  it("should return null for malformed markup", () => {
    expect(
      Region.parseTrusted('<svg xmlns="http://www.w3.org/2000/svg"><rect></svg>'),
    ).toBeNull();
  });
});

describe("Region.parseSVG", () => {
  const NS =
    'xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"';
  const wrap = (content: string): string => `<svg ${NS}>${content}</svg>`;
  const allElements = (root: Element): Element[] => [
    root,
    ...Array.from(root.querySelectorAll("*")),
  ];

  it("should return the root of valid markup", () => {
    const root = Region.parseSVG(wrap('<rect width="5" height="5" />'));
    expect(root?.tagName).toBe("svg");
    expect(root?.querySelector("rect")?.getAttribute("width")).toBe("5");
  });

  it.each([
    ["empty", ""],
    ["malformed", `<svg ${NS}><rect></svg>`],
    ["not rooted in svg", "<div><svg /></div>"],
    ["outside the SVG namespace", '<svg viewBox="0 0 10 10"><rect /></svg>'],
  ])("should return null for %s markup", (_, svg) => {
    expect(Region.parseSVG(svg)).toBeNull();
  });

  it.each([
    ["an onload handler on the root", `<svg ${NS} onload="alert(1)"><rect /></svg>`],
    ["an onclick handler on a shape", wrap('<rect onclick="alert(1)" />')],
    ["an upper case handler", wrap('<rect ONCLICK="alert(1)" />')],
    ["a script element", wrap("<script>alert(1)</script><rect />")],
    [
      "a foreignObject element",
      wrap(
        '<foreignObject><img xmlns="http://www.w3.org/1999/xhtml" src="x" onerror="alert(1)" /></foreignObject>',
      ),
    ],
    [
      "an animation that sets an href",
      wrap(
        '<a><animate attributeName="href" to="javascript:alert(1)" /><set attributeName="href" to="javascript:alert(1)" /><rect /></a>',
      ),
    ],
  ])("should remove %s", (_, svg) => {
    const root = Region.parseSVG(svg);
    expect(root).not.toBeNull();
    allElements(root as Element).forEach((el) => {
      expect(["script", "foreignObject", "animate", "set", "img"]).not.toContain(
        el.localName,
      );
      Array.from(el.attributes).forEach((attr) =>
        expect(attr.name.toLowerCase().startsWith("on")).toBe(false),
      );
    });
  });

  it.each([
    ["a javascript href", '<a href="javascript:alert(1)"><rect /></a>'],
    ["a javascript xlink:href", '<a xlink:href="javascript:alert(1)"><rect /></a>'],
    ["a data href", '<image href="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=" />'],
    ["an external href", '<image href="https://example.com/a.png" />'],
    ["a use pointing outside the markup", '<use href="https://example.com/a.svg#a" />'],
  ])("should remove %s", (_, content) => {
    const root = Region.parseSVG(wrap(content));
    expect(root).not.toBeNull();
    allElements(root as Element).forEach((el) => {
      expect(el.getAttribute("href")).toBeNull();
      expect(el.getAttributeNS("http://www.w3.org/1999/xlink", "href")).toBeNull();
    });
  });

  it("should keep ids that name document properties", () => {
    const root = Region.parseSVG(wrap('<rect id="body" /><rect id="title" />'));
    expect(root?.querySelector("#body")).not.toBeNull();
    expect(root?.querySelector("#title")).not.toBeNull();
  });

  it("should keep a use that points into the markup", () => {
    const root = Region.parseSVG(
      wrap('<defs><rect id="a" width="5" /></defs><use href="#a" />'),
    );
    expect(root?.querySelector("use")?.getAttribute("href")).toBe("#a");
  });

  it("should keep a gradient fill that points into the markup", () => {
    const root = Region.parseSVG(
      wrap(
        '<defs><linearGradient id="g"><stop offset="0" stop-color="red" /></linearGradient></defs><rect fill="url(#g)" />',
      ),
    );
    expect(root?.querySelector("linearGradient")).not.toBeNull();
    expect(root?.querySelector("rect")?.getAttribute("fill")).toBe("url(#g)");
  });
});

describe("Region.selector", () => {
  it("should match the selector that extract stores for the element", () => {
    const doc = new DOMParser().parseFromString(
      '<svg xmlns="http://www.w3.org/2000/svg"><rect id="1" stroke="#f00" /></svg>',
      "image/svg+xml",
    );
    const svg = doc.documentElement as unknown as SVGElement;
    const rect = svg.querySelector("rect") as SVGElement;
    expect(Region.extract(svg)[0].selectors).toEqual([Region.selector(rect)]);
  });
});

describe("Region.nameAll", () => {
  const svg = (content: string): string =>
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">${content}</svg>`;

  const regionIDs = (markup: string): (string | null)[] => {
    const root = Region.parseSVG(markup);
    assertDefined(root);
    return Array.from(root.querySelectorAll("*"), (el) =>
      el.getAttribute("data-region-id"),
    );
  };

  it("should give each unnamed shape and group a region-N that no shape takes", () => {
    const markup = svg(
      '<rect data-region-id="region-2"/><g><circle r="1"/><rect id="body"/></g>',
    );
    expect(regionIDs(Region.nameAll(markup))).toEqual([
      "region-2",
      "region-1",
      "region-3",
      null,
    ]);
  });

  it("should name a shape with an empty data-region-id", () => {
    const markup = svg('<rect data-region-id=""/>');
    expect(regionIDs(Region.nameAll(markup))).toEqual(["region-1"]);
  });

  it("should return the markup as given when every shape has a name", () => {
    const markup = svg(
      '<rect id="body"/><g data-region-id="region-1"><circle id="c"/></g>',
    );
    expect(Region.nameAll(markup)).toBe(markup);
  });

  it("should return markup that does not parse as given", () => {
    expect(Region.nameAll("")).toBe("");
    expect(Region.nameAll("<not-svg>nope")).toBe("<not-svg>nope");
  });
});

describe("Region.nameOf", () => {
  const shape = (content: string): Element => {
    const root = Region.parseSVG(
      `<svg xmlns="http://www.w3.org/2000/svg">${content}</svg>`,
    );
    const el = root?.firstElementChild;
    assertDefined(el);
    return el;
  };

  it("should return the selector of the id of a shape", () => {
    expect(Region.nameOf(shape('<rect id="body" class="seat"/>'))).toBe("#body");
  });

  it("should return the selector of the data-region-id of a shape", () => {
    expect(Region.nameOf(shape('<g data-region-id="region-1"/>'))).toBe(
      '[data-region-id="region-1"]',
    );
  });

  it("should throw for a shape with no name", () => {
    expect(() => Region.nameOf(shape('<rect class="seat"/>'))).toThrow(
      "the rect has no name",
    );
  });
});
