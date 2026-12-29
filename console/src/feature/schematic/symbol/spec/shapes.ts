// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Schematic } from "@synnaxlabs/pluto";
import { map, strings } from "@synnaxlabs/x";

/** KINDS names each kind of shape that a drawing can hold, by its tag. */
export const KINDS = {
  path: "Path",
  rect: "Rectangle",
  circle: "Circle",
  ellipse: "Ellipse",
  polygon: "Polygon",
  polyline: "Polyline",
  line: "Line",
  text: "Text",
  use: "Copy",
  image: "Image",
  g: "Group",
} as const satisfies Record<string, string>;

/** Kind is the tag of a kind of shape in {@link KINDS}. */
export type Kind = keyof typeof KINDS;

/** @returns whether tag is the tag of a kind of shape in {@link KINDS}. */
export const isKind = (tag: string): tag is Kind => tag in KINDS;

// The attribute that holds the name a user gives a shape. Illustrator writes it too.
const NAME_ATTRIBUTE = "data-name";

// Drawing tools name shapes after their kind, often with a number, such as path12,
// Vector_2, or Layer_1. A tag such as P101 or Bolt_3 is a real name.
const TOOL_WORDS = [
  ...Object.keys(KINDS),
  ...["rectangle", "star", "vector", "frame", "group", "tspan", "layer", "shape"],
  ...["object", "union", "subtract", "mask"],
];
const TOOL_ID = new RegExp(`^(${TOOL_WORDS.join("|")})([-_ ]?\\d+)?_?$`, "i");

// filename returns the name the file gives a shape: its data-name, a meaningful id, its
// title, or the content of a text.
const filename = (shape: Element): string | undefined => {
  const named = shape.getAttribute(NAME_ATTRIBUTE)?.trim();
  if (named != null && named !== "") return named;
  const { id } = shape;
  if (id !== "" && !TOOL_ID.test(id)) return strings.toProperNoun(id);
  const title = shape.querySelector(":scope > title")?.textContent.trim();
  if (title != null && title !== "") return title;
  if (shape.localName !== "text") return undefined;
  const text = shape.textContent.trim();
  return text === "" ? undefined : `Text "${text}"`;
};

/**
 * @returns the root of the drawing that markup holds, to look up its shapes. Nothing
 * sanitizes it, so never mount it: Region.parseSVG parses a drawing to mount. Markup
 * that is no drawing gives a root with none of its shapes.
 */
export const parseDrawing = (markup: string): SVGSVGElement =>
  new DOMParser().parseFromString(markup, "image/svg+xml")
    .documentElement as unknown as SVGSVGElement;

/** Shape is a shape that a part picks with one of its selectors. */
export interface Shape {
  selector: string;
  /** kind is the tag of the shape, such as path or rect. */
  kind: string;
  /** name is the name from the file, else the kind and place of the shape. */
  name: string;
  /** count is how many shapes the selector draws, more than one for a group. */
  count: number;
}

/**
 * @returns a shape for each selector that picks one in root, in drawing order. A
 * shape with no name takes its kind and its number among the shapes of that kind in the
 * drawing, such as "Path 4", so its name holds while parts change.
 */
export const shapesOf = (root: Element, selectors: string[]): Shape[] => {
  const numbers = new Map<string, Map<Element, number>>();
  const numberOf = (shape: Element): number =>
    map
      .getOrInsert(
        numbers,
        shape.localName,
        () =>
          new Map(
            Array.from(root.querySelectorAll(shape.localName)).map((el, i) => [
              el,
              i + 1,
            ]),
          ),
      )
      .get(shape) ?? 0;
  return selectors
    .flatMap((selector) => {
      const shape = root.querySelector(selector);
      if (shape == null) return [];
      const name =
        filename(shape) ??
        `${isKind(shape.localName) ? KINDS[shape.localName] : "Shape"} ${numberOf(shape)}`;
      const count = Schematic.Node.Region.graphics(root, [selector]).length;
      return [{ el: shape, shape: { selector, kind: shape.localName, name, count } }];
    })
    .sort((a, b) =>
      a.el.compareDocumentPosition(b.el) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1,
    )
    .map(({ shape }) => shape);
};

/**
 * @returns markup with name given to the shape that selector picks. An empty name
 * removes it.
 * @throws if markup does not parse, or selector picks no shape.
 */
export const renameShape = (markup: string, selector: string, name: string): string => {
  const root = Schematic.Node.Region.parseSVG(markup);
  if (root == null) throw new Error("the markup of the drawing does not parse");
  const shape = root.querySelector(selector);
  if (shape == null) throw new Error(`no shape matches ${selector}`);
  const trimmed = name.trim();
  if (trimmed === "") shape.removeAttribute(NAME_ATTRIBUTE);
  else shape.setAttribute(NAME_ATTRIBUTE, trimmed);
  return new XMLSerializer().serializeToString(root);
};
