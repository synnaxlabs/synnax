// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ValidationError } from "@synnaxlabs/client";
import { color, type dimensions, map, unique, xy } from "@synnaxlabs/x";
import DOMPurify from "dompurify";

const SVG_NAMESPACE = "http://www.w3.org/2000/svg";
const LINK_ATTRIBUTES = new Set(["href", "xlink:href"]);

/**
 * Parses svg without the sanitizer of {@link parseSVG}, at a small part of its cost.
 * Use it only for markup that ships with Pluto.
 * @returns the root svg element, or null when the markup is empty, malformed, or not
 * rooted in an svg element.
 */
export const parseTrusted = (svg: string): SVGSVGElement | null => {
  if (svg.length === 0) return null;
  const doc = new DOMParser().parseFromString(svg, "image/svg+xml");
  const root = doc.documentElement;
  if (
    root.namespaceURI !== SVG_NAMESPACE ||
    root.localName !== "svg" ||
    doc.querySelector("parsererror") != null
  )
    return null;
  return root as unknown as SVGSVGElement;
};

// viewBoxOf returns the view box of root, or null when it has none with a positive
// size.
const viewBoxOf = (root: SVGSVGElement): (xy.XY & dimensions.Dimensions) | null => {
  const viewBox = root.getAttribute("viewBox");
  if (!viewBox) return null;
  const [x, y, width, height] = viewBox
    .trim()
    .split(/[\s,]+/)
    .map(Number);
  if (!(width > 0 && height > 0 && Number.isFinite(width) && Number.isFinite(height)))
    return null;
  return {
    x: Number.isFinite(x) ? x : 0,
    y: Number.isFinite(y) ? y : 0,
    width,
    height,
  };
};

/**
 * @returns the size of the view box of svg, or of its width and height when it has no
 * view box, or null when the markup is empty, malformed, or not rooted in an svg
 * element. It does not sanitize the markup, so it costs a small part of
 * {@link parseSVG}.
 */
export const measure = (svg: string): dimensions.Dimensions | null => {
  const root = parseTrusted(svg);
  if (root == null) return null;
  const box = viewBoxOf(root);
  if (box != null) return { width: box.width, height: box.height };
  // With no view box, a user unit is a pixel of the root's width and height.
  return { width: pixels(root.width), height: pixels(root.height) };
};

/**
 * @returns the top left corner of the view box of root, or the origin when root has no
 * valid view box.
 */
export const origin = (root: SVGSVGElement): xy.XY => {
  const box = viewBoxOf(root);
  return box == null ? xy.ZERO : { x: box.x, y: box.y };
};

// pixels returns the size of length in pixels, or 100 when it has none, as for a
// missing, percent, or font-relative length. WebKit throws when it reads the value of a
// font-relative length in a parsed document, so only absolute units are read.
const pixels = (length: SVGAnimatedLength | undefined): number => {
  if (length == null) return 100;
  const { baseVal: l } = length;
  const relative: number[] = [
    l.SVG_LENGTHTYPE_UNKNOWN,
    l.SVG_LENGTHTYPE_PERCENTAGE,
    l.SVG_LENGTHTYPE_EMS,
    l.SVG_LENGTHTYPE_EXS,
  ];
  if (relative.includes(l.unitType)) return 100;
  const v = l.value;
  return Number.isFinite(v) && v > 0 ? v : 100;
};

/**
 * Parses svg into an inert element safe to mount in the document. It removes scripts,
 * event handlers, foreignObject, and links to anything outside the markup.
 * @returns the root svg element, or null when the markup is empty, malformed, or not
 * rooted in an svg element.
 */
export const parseSVG = (svg: string): SVGSVGElement | null => {
  const root = parseTrusted(svg);
  if (root == null) return null;
  // A fresh instance keeps the hook off the shared default one.
  const purify = DOMPurify(window);
  purify.addHook("uponSanitizeAttribute", (_, attr) => {
    if (LINK_ATTRIBUTES.has(attr.attrName) && !attr.attrValue.trim().startsWith("#"))
      attr.keepAttr = false;
  });
  purify.sanitize(root, {
    IN_PLACE: true,
    USE_PROFILES: { svg: true, svgFilters: true },
    ADD_TAGS: ["use"],
    // Region selectors match ids such as "body". Only HTML elements can clobber the
    // document, and the SVG profile allows none.
    SANITIZE_DOM: false,
  });
  return root;
};

/// VISUAL_ELEMENTS are the SVG tags that carry paint (fill/stroke) and therefore
/// participate in region extraction and color normalization.
export const VISUAL_ELEMENTS = [
  "path",
  "rect",
  "circle",
  "ellipse",
  "polygon",
  "polyline",
  "line",
  "text",
];

// Tags whose descendants define geometry/paint for reuse but are never themselves
// painted. Shapes inside them must be ignored, otherwise clip paths, gradient stops,
// and symbol templates surface as phantom regions. Compared by exact case because SVG
// element names are case-sensitive.
const NON_RENDERED_CONTAINERS = new Set([
  "defs",
  "clipPath",
  "mask",
  "symbol",
  "marker",
  "pattern",
]);

/** isRendered returns whether el sits outside every container that renders nothing,
 * such as a clip path or a mask. */
export const isRendered = (el: Element): boolean => {
  for (let p = el.parentElement; p != null; p = p.parentElement)
    if (NON_RENDERED_CONTAINERS.has(p.tagName)) return false;
  return true;
};

/// collectVisualElements returns every painted shape in the tree, skipping shapes that
/// live inside non-rendering containers (defs, clipPath, mask, ...).
export const collectVisualElements = (svg: Element): SVGElement[] =>
  VISUAL_ELEMENTS.flatMap((tag) =>
    Array.from(svg.querySelectorAll<SVGElement>(tag)),
  ).filter(isRendered);

export interface ColorPair {
  stroke: color.Color;
  fill: color.Color;
}

interface ElementGroup {
  elements: SVGElement[];
  colorPair: ColorPair;
}

/** Parses an SVG paint value, or returns undefined when it names no single color. */
const parsePaint = (paint: string): color.Color | undefined => {
  const res = color.colorZ.safeParse(paint);
  return res.success ? res.data : undefined;
};

/**
 * Resolves an SVG paint value to a Color. A missing or unparseable paint reads as
 * fully transparent, which is how an unpainted element renders.
 */
const normalizeColor = (colorStr: string | null | undefined): color.Color => {
  if (colorStr == null || colorStr === "") return color.TRANSPARENT;
  return parsePaint(colorStr) ?? color.TRANSPARENT;
};

const getElementColors = (element: SVGElement): ColorPair => {
  const stroke = element.style.stroke || element.getAttribute("stroke");
  const fill = element.style.fill || element.getAttribute("fill");
  return { stroke: normalizeColor(stroke), fill: normalizeColor(fill) };
};

const getColorPairKey = (colorPair: ColorPair): string =>
  `${color.hex(colorPair.stroke)}|${color.hex(colorPair.fill)}`;

const REGION_ID_ATTRIBUTE = "data-region-id";

const hasName = (el: Element): boolean =>
  el.id.length > 0 || (el.getAttribute(REGION_ID_ATTRIBUTE) ?? "") !== "";

/** Returns a CSS selector that matches the element within its SVG. */
export const selector = (element: Element): string => {
  if (element.id) return `#${CSS.escape(element.id)}`;
  const dataRegionId = element.getAttribute(REGION_ID_ATTRIBUTE);
  if (dataRegionId) return `[data-region-id="${CSS.escape(dataRegionId)}"]`;
  if (element.classList.length > 0)
    return `.${Array.from(element.classList, CSS.escape).join(".")}`;
  const tagName = element.tagName.toLowerCase();
  const parent = element.parentElement;
  if (!parent) return tagName;
  let index = 1;
  let sibling = element.previousElementSibling;
  while (sibling) {
    if (sibling.tagName.toLowerCase() === tagName) index++;
    sibling = sibling.previousElementSibling;
  }
  const parentSelector =
    parent.tagName.toLowerCase() === "svg"
      ? ""
      : parent instanceof SVGElement
        ? `${selector(parent)} > `
        : "";
  return `${parentSelector}${tagName}:nth-of-type(${index})`;
};

/** Region is a part of a drawing whose elements share one stroke and fill color. */
export interface Region {
  key: string;
  name: string;
  selectors: string[];
  strokeColor: color.Color;
  fillColor: color.Color;
}

export const extract = (svgElement: SVGElement): Region[] => {
  const visualElements = collectVisualElements(svgElement);
  const groups = new Map<string, ElementGroup>();
  visualElements.forEach((element) => {
    const colorPair = getElementColors(element);
    const key = getColorPairKey(colorPair);
    map
      .getOrInsert(groups, key, () => ({ elements: [], colorPair }))
      .elements.push(element);
  });
  return Array.from(groups.values()).map((group, index) => {
    const selectors = group.elements.map(selector);
    const uniqueSelectors = unique.unique(selectors);
    const regionIndex = index + 1;
    return {
      key: `region-${regionIndex}`,
      name: `Part ${regionIndex}`,
      selectors: uniqueSelectors,
      strokeColor: group.colorPair.stroke,
      fillColor: group.colorPair.fill,
    };
  });
};

// GRAPHICS selects each SVG element that draws.
const GRAPHICS = [...VISUAL_ELEMENTS, "use", "image"].join(",");

/** @returns each element inside root that draws, in document order. */
export const allGraphics = (root: Element): SVGElement[] =>
  Array.from(root.querySelectorAll<SVGElement>(GRAPHICS)).filter(isRendered);

/**
 * @returns the elements that selectors match in root, in selector order. A selector
 * that matches a group stands for each element inside it that draws, in document order.
 */
export const graphics = (root: Element, selectors: string[]): SVGElement[] =>
  selectors.flatMap((s) =>
    Array.from(root.querySelectorAll<SVGElement>(s)).flatMap((el) =>
      el.tagName === "g" ? allGraphics(el) : [el],
    ),
  );

/**
 * Returns the colors a normalized SVG paints a region with when the region sets none:
 * the stroke and fill attributes of the first element that {@link graphics} returns,
 * skipping each use and image inside a group. A missing element or attribute reads as
 * transparent.
 */
export const paint = (svg: string, selectors: string[]): ColorPair => {
  const doc = new DOMParser().parseFromString(svg, "image/svg+xml");
  const [el] = graphics(doc.documentElement, selectors).filter(
    (g) => VISUAL_ELEMENTS.includes(g.tagName) || selectors.some((s) => g.matches(s)),
  );
  if (el == null) return { stroke: color.TRANSPARENT, fill: color.TRANSPARENT };
  return {
    stroke: normalizeColor(el.getAttribute("stroke")),
    fill: normalizeColor(el.getAttribute("fill")),
  };
};

/// SymbolColors holds an element's resolved fill and stroke, each expressed as the
/// value to write to the corresponding presentation attribute. A null value leaves
/// that attribute untouched.
export interface SymbolColors {
  fill: string | null;
  stroke: string | null;
}

/// ColorResolver computes the effective fill and stroke of an element. The default
/// resolver used by normalizeSVG reads the browser's cascade via getComputedStyle;
/// tests inject a deterministic resolver to exercise the rewrite without a browser.
export type ColorResolver = (el: SVGElement) => SymbolColors;

const setPaint = (el: SVGElement, attr: "fill" | "stroke", value: string | null) => {
  if (value == null) return;
  el.setAttribute(attr, value);
  // Drop the now-redundant inline declaration so the presentation attribute is the
  // single source of truth and nothing outranks a later attribute override.
  el.style.removeProperty(attr);
  if (el.getAttribute("style") === "") el.removeAttribute("style");
};

const takenRegionIDs = (root: Element): Set<string> =>
  new Set(
    Array.from(
      root.querySelectorAll(`[${REGION_ID_ATTRIBUTE}]`),
      (el) => el.getAttribute(REGION_ID_ATTRIBUTE) ?? "",
    ),
  );

// addRegionID gives an unnamed el region-N, with the smallest N that no shape takes,
// and returns whether it did. The Core's symbol migration names shapes the same way.
const addRegionID = (el: Element, taken: Set<string>): boolean => {
  if (el.tagName === "svg" || hasName(el)) return false;
  for (let n = 1; ; n++) {
    const regionID = `region-${n}`;
    if (taken.has(regionID)) continue;
    taken.add(regionID);
    el.setAttribute(REGION_ID_ATTRIBUTE, regionID);
    return true;
  }
};

// addRegionIDs names el and each shape inside it, and returns whether it named any.
const addRegionIDs = (el: Element, taken: Set<string>): boolean => {
  if (!(el instanceof SVGElement)) return false;
  let named = addRegionID(el, taken);
  for (const child of el.children) named = addRegionIDs(child, taken) || named;
  return named;
};

/**
 * Gives a data-region-id to each shape and group of markup that has no name, as
 * {@link normalizeSVG} does.
 * @returns markup with the new names, or markup as given when every shape has a name
 * or markup does not parse.
 */
export const nameAll = (markup: string): string => {
  const root = parseSVG(markup);
  if (root == null || !addRegionIDs(root, takenRegionIDs(root))) return markup;
  return new XMLSerializer().serializeToString(root);
};

/**
 * @returns the selector of the id or data-region-id of shape.
 * @throws if shape has neither. {@link nameAll} gives one to every shape.
 */
export const nameOf = (shape: Element): string => {
  if (!hasName(shape)) throw new Error(`the ${shape.localName} has no name`);
  return selector(shape);
};

/// normalizeElement rewrites an SVG in place into the canonical symbol form: every
/// painted element's effective fill and stroke (resolved via resolveColors) are
/// flattened onto presentation attributes, <style> blocks are removed, and each shape
/// without an id is tagged with a stable data-region-id. The result is
/// self-contained: its colors no longer depend on inline styles, <style> rules, or
/// ancestor inheritance, so extract and the renderer's color override operate on a
/// single predictable source. The transform is idempotent.
export const normalizeElement = (
  svg: SVGSVGElement,
  resolveColors: ColorResolver,
): void => {
  // Resolve every element's colors before mutating anything: a live getComputedStyle
  // resolver depends on the <style> block and ancestor paint that the rewrite removes.
  const resolved = collectVisualElements(svg).map((el): [SVGElement, SymbolColors] => [
    el,
    resolveColors(el),
  ]);
  resolved.forEach(([el, { fill, stroke }]) => {
    setPaint(el, "fill", fill);
    setPaint(el, "stroke", stroke);
  });
  svg.querySelectorAll("style").forEach((styleEl) => styleEl.remove());
  addRegionIDs(svg, takenRegionIDs(svg));
};

const paintToAttribute = (computed: string): string | null => {
  const trimmed = computed.trim();
  if (trimmed.length === 0) return null;
  // Paint servers (gradients, patterns) are not reducible to a single color; preserve
  // the reference verbatim.
  if (trimmed.startsWith("url(")) return trimmed;
  if (trimmed === "none") return "none";
  const parsed = parsePaint(trimmed);
  // Fall back to the raw computed value for anything unparseable (e.g. context-fill);
  // it remains a valid presentation-attribute value.
  return parsed == null ? trimmed : color.hex(parsed);
};

const computedColorResolver: ColorResolver = (el) => {
  const computed = getComputedStyle(el);
  return {
    fill: paintToAttribute(computed.fill),
    stroke: paintToAttribute(computed.stroke),
  };
};

// The presentation attributes other than fill and stroke that a <style> rule can set.
const STYLED_PROPERTIES = [
  "clip-path",
  "clip-rule",
  "display",
  "dominant-baseline",
  "fill-opacity",
  "fill-rule",
  "filter",
  "font-family",
  "font-size",
  "font-style",
  "font-weight",
  "letter-spacing",
  "marker-end",
  "marker-mid",
  "marker-start",
  "mask",
  "opacity",
  "paint-order",
  "stop-color",
  "stop-opacity",
  "stroke-dasharray",
  "stroke-dashoffset",
  "stroke-linecap",
  "stroke-linejoin",
  "stroke-miterlimit",
  "stroke-opacity",
  "stroke-width",
  "text-anchor",
  "visibility",
];

const STILL_ATTRIBUTE = "data-pluto-normalize";

type Styled = Map<Element, Array<[property: string, value: string]>>;

const styleRules = (rules: CSSRuleList): CSSStyleRule[] =>
  Array.from(rules).flatMap((rule) => {
    if (rule instanceof CSSStyleRule) return [rule];
    if (rule instanceof CSSGroupingRule) return styleRules(rule.cssRules);
    return [];
  });

// styledOf reads the computed value of each property that a <style> rule of svg
// declares on an element. It decides from the rules, since a declared value can equal
// the inherited one.
const styledOf = (svg: SVGSVGElement): Styled => {
  const rules = Array.from(svg.querySelectorAll("style")).flatMap((el) =>
    el.sheet == null ? [] : styleRules(el.sheet.cssRules),
  );
  return new Map(
    [svg, ...svg.querySelectorAll("*")].map((el) => {
      const matched = rules.filter((rule) => el.matches(rule.selectorText));
      const computed = getComputedStyle(el);
      const values = STYLED_PROPERTIES.filter((p) =>
        matched.some((rule) => rule.style.getPropertyValue(p) !== ""),
      ).map((p): [string, string] => [p, computed.getPropertyValue(p)]);
      return [el, values];
    }),
  );
};

// keepStyled writes each value of styled onto its element. A look hides and shows a
// part through its inline display, so display goes inline, where a look can override
// it.
const keepStyled = (styled: Styled): void =>
  styled.forEach((values, el) => {
    if (!el.isConnected) return;
    values.forEach(([p, value]) => {
      if (p === "display" && el instanceof SVGElement) el.style.setProperty(p, value);
      else el.setAttribute(p, value);
    });
  });

/// normalizeSVG parses an SVG string, rewrites it into the canonical symbol form (see
/// normalizeElement), and serializes it back. It also keeps the other presentation
/// properties that <style> rules set, such as stroke-width. Colors are resolved with
/// the browser's cascade engine, so it must run in a DOM environment; the SVG is
/// briefly attached off-screen so getComputedStyle can resolve <style> rules and
/// inherited paint. Throws a ValidationError if the input is empty or does not parse as
/// an SVG, so callers can surface the failure to the user rather than storing an
/// unusable symbol.
export const normalizeSVG = (svgString: string): string => {
  if (svgString.trim().length === 0) throw new ValidationError("The file is empty.");
  const svg = parseSVG(svgString);
  if (svg == null)
    throw new ValidationError("The file does not contain a valid SVG image.");
  const host = document.createElement("div");
  host.setAttribute("aria-hidden", "true");
  host.style.cssText =
    "position:absolute;width:0;height:0;overflow:hidden;opacity:0;pointer-events:none";
  // Stops animations, so computed values are the base values and not a keyframe.
  const still = document.createElement("style");
  still.textContent = `[${STILL_ATTRIBUTE}] *{animation:none!important;transition:none!important}`;
  host.setAttribute(STILL_ATTRIBUTE, "");
  host.appendChild(still);
  host.appendChild(svg);
  document.body.appendChild(host);
  try {
    const styled = styledOf(svg);
    normalizeElement(svg, computedColorResolver);
    keepStyled(styled);
  } finally {
    host.remove();
  }
  return new XMLSerializer().serializeToString(svg);
};
