// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import type { bounds } from "@/spatial/bounds";
import type { dimensions } from "@/spatial/dimensions";
import { direction } from "@/spatial/direction";
import { location } from "@/spatial/location";
import { xy } from "@/spatial/xy";

export const box = z.object({
  one: xy.xyZ,
  two: xy.xyZ,
  root: location.cornerZ,
});

export type Box = z.infer<typeof box>;

export interface DOMRect {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

export type Crude = DOMRect | Box | { getBoundingClientRect: () => DOMRect };

/** A box centered at (0,0) with a width and height of 0. */
export const ZERO: Box = Object.freeze({
  one: xy.ZERO,
  two: xy.ZERO,
  root: location.TOP_LEFT,
});

/**
 * A box centered at (0,0) with a width and height of 1, and rooted in the bottom left.
 * Pixel space is typically rooted in the top left.
 */
export const DECIMAL: Box = Object.freeze({
  one: xy.ZERO,
  two: xy.ONE,
  root: location.BOTTOM_LEFT,
});

export const copy = (b: Crude, root?: location.Corner): Box => {
  const b_ = asBox(b);
  return { one: b_.one, two: b_.two, root: root ?? b_.root };
};

const isBox = (value: unknown): value is Box => {
  if (typeof value !== "object" || value == null) return false;
  return "one" in value && "two" in value && "root" in value;
};

// asBox returns b itself when it is a Box, so it does not allocate on hot paths. Use it
// only where the result is read, never changed.
const asBox = (b: Crude): Box => (isBox(b) ? b : construct(b));

/** @returns the coordinates the box covers along dir, whatever corner it roots in. */
const span = (b: Box, dir: direction.Direction): bounds.Bounds => {
  const one = b.one[dir];
  const two = b.two[dir];
  return { lower: Math.min(one, two), upper: Math.max(one, two) };
};

/**
 * Constructs a box in 2D space, typically a DOM bounding box but also usable for clip
 * or decimal space. Behavior depends on the coordinate system the box is rooted in.
 */
export const construct = (
  first: number | DOMRect | xy.XY | Box | { getBoundingClientRect: () => DOMRect },
  second?: number | xy.XY | dimensions.Dimensions | dimensions.Signed,
  width: number = 0,
  height: number = 0,
  coordinateRoot?: location.Corner,
): Box => {
  if (isBox(first)) return { ...first, root: coordinateRoot ?? first.root };
  const b: Box = {
    one: { ...xy.ZERO },
    two: { ...xy.ZERO },
    root: coordinateRoot ?? location.TOP_LEFT,
  };

  if (typeof first === "number") {
    if (typeof second !== "number")
      throw new Error("Box constructor called with invalid arguments");
    b.one = { x: first, y: second };
    b.two = { x: b.one.x + width, y: b.one.y + height };
    return b;
  }

  if ("getBoundingClientRect" in first) first = first.getBoundingClientRect();
  if ("left" in first) {
    b.one = { x: first.left, y: first.top };
    b.two = { x: first.right, y: first.bottom };
    return b;
  }

  b.one = first;
  if (second == null) b.two = { x: b.one.x + width, y: b.one.y + height };
  else if (typeof second === "number")
    b.two = { x: b.one.x + second, y: b.one.y + width };
  else if ("width" in second)
    b.two = {
      x: b.one.x + second.width,
      y: b.one.y + second.height,
    };
  else if ("signedWidth" in second)
    b.two = {
      x: b.one.x + second.signedWidth,
      y: b.one.y + second.signedHeight,
    };
  else b.two = second;
  return b;
};

interface Resize {
  /**
   * Sets the dimensions of the box to the given dimensions.
   * @example resize(b, { width: 10, height: 10 }) // Sets the box to a 10x10 box.
   */
  (b: Crude, dims: dimensions.Dimensions | dimensions.Signed): Box;
  /**
   * Sets the dimension along the given direction to the given amount.
   * @example resize(b, "x", 10) // Sets the width of the box to 10.
   * @example resize(b, "y", 10) // Sets the height of the box to 10.
   */
  (b: Crude, direction: direction.Direction, amount: number): Box;
}

export const resize: Resize = (
  b: Crude,
  dims: dimensions.Dimensions | dimensions.Signed | direction.Direction,
  amount?: number,
): Box => {
  const b_ = asBox(b);
  if (typeof dims === "string") {
    if (amount == null) throw new Error("Invalid arguments for resize");
    const dir = direction.construct(dims);
    return construct(
      b_.one,
      undefined,
      dir === "x" ? amount : width(b_),
      dir === "y" ? amount : height(b_),
      b_.root,
    );
  }
  return construct(b_.one, dims, undefined, undefined, b_.root);
};

/**
 * @returns true if container holds the given point or box. `inclusive` decides whether
 * the container's edges count.
 */
export const contains = (
  container: Crude,
  value: Box | xy.XY,
  inclusive: boolean = true,
): boolean => {
  const b_ = asBox(container);
  const comp = inclusive
    ? (a: number, b: number) => a <= b
    : (a: number, b: number) => a < b;
  const holds = (dir: direction.Direction): boolean => {
    const outer = span(b_, dir);
    const inner =
      "one" in value ? span(value, dir) : { lower: value[dir], upper: value[dir] };
    return comp(outer.lower, inner.lower) && comp(inner.upper, outer.upper);
  };
  return holds("x") && holds("y");
};

/** @returns true if the two boxes describe the same region. */
export const equals = (a: Crude, b: Crude): boolean => {
  const a_ = asBox(a);
  const b_ = asBox(b);
  return (
    xy.equals(a_.one, b_.one) &&
    xy.equals(a_.two, b_.two) &&
    location.xyEquals(a_.root, b_.root)
  );
};

/** @returns the box's always-positive dimensions. See {@link signedDims} for signed. */
export const dims = (b: Crude): dimensions.Dimensions => {
  const b_ = asBox(b);
  return { width: width(b_), height: height(b_) };
};

/** @returns the box's possibly-negative dimensions. See {@link dims} for unsigned. */
export const signedDims = (b: Crude): dimensions.Signed => {
  const b_ = asBox(b);
  return { signedWidth: signedWidth(b_), signedHeight: signedHeight(b_) };
};

/** @returns the box as CSS top/left/width/height. */
export const css = (
  b: Crude,
): { top: number; left: number; width: number; height: number } => {
  const b_ = asBox(b);
  return { top: top(b_), left: left(b_), width: width(b_), height: height(b_) };
};

export const dim = (
  b: Crude,
  dir: direction.Crude,
  signed: boolean = false,
): number => {
  const dim: number =
    direction.construct(dir) === "y" ? signedHeight(b) : signedWidth(b);
  return signed ? dim : Math.abs(dim);
};

/** @returns the pont corresponding to the given corner of the box. */
export const xyLoc = (b: Crude, l: location.XY): xy.XY => {
  const b_ = asBox(b);
  return {
    x: l.x === "center" ? center(b_).x : loc(b_, l.x),
    y: l.y === "center" ? center(b_).y : loc(b_, l.y),
  };
};

/**
 * @returns a one dimensional coordinate corresponding to the location of the given
 * side of the box i.e. the x coordinate of the left side, the y coordinate of the
 * top side, etc.
 */
export const loc = (b: Crude, loc: location.Outer): number => {
  const b_ = asBox(b);
  const f = location.xyMatches(b_.root, loc) ? Math.min : Math.max;
  return location.direction(loc) === "x"
    ? f(b_.one.x, b_.two.x)
    : f(b_.one.y, b_.two.y);
};

/** @returns true if the area of the box is 0 and false otherwise. */
export const areaIsZero = (b: Crude): boolean => area(b) === 0;

/** @returns the width of the box. */
export const width = (b: Crude): number => dim(b, "x");

/** @returns the height of the box. */
export const height = (b: Crude): number => dim(b, "y");

/**
 * @returns the signed width of the box, which will be negative if the x value of the
 * first coordinate is less than the x value of the second coordinate.
 */
export const signedWidth = (b: Crude): number => {
  const b_ = asBox(b);
  return b_.two.x - b_.one.x;
};

/**
 * @returns the signed height of the box, which will be negative if the y value of the
 * first coordinate is less than the y value of the second coordinate.
 */
export const signedHeight = (b: Crude): number => {
  const b_ = asBox(b);
  return b_.two.y - b_.one.y;
};

export const topLeft = (b: Crude): xy.XY => xyLoc(b, location.TOP_LEFT);

export const topRight = (b: Crude): xy.XY => xyLoc(b, location.TOP_RIGHT);

export const bottomLeft = (b: Crude): xy.XY => xyLoc(b, location.BOTTOM_LEFT);

export const bottomRight = (b: Crude): xy.XY => xyLoc(b, location.BOTTOM_RIGHT);

export const right = (b: Crude): number => loc(b, "right");

export const bottom = (b: Crude): number => loc(b, "bottom");

export const left = (b: Crude): number => loc(b, "left");

export const top = (b: Crude): number => loc(b, "top");

export const center = (b: Crude): xy.XY => {
  const b_ = asBox(b);
  return xy.average(b_.one, b_.two);
};

const x = (b: Crude): number => {
  const b_ = asBox(b);
  return b_.root.x === "left" ? left(b_) : right(b_);
};

const y = (b: Crude): number => {
  const b_ = asBox(b);
  return b_.root.y === "top" ? top(b_) : bottom(b_);
};

export const root = (b: Crude): xy.XY => ({ x: x(b), y: y(b) });

/**
 * @returns the bounds of the box along the x axis i.e. if the box root is top left,
 * the lower bound is the x coordinate of the left side of the box and the upper bound
 * is the x coordinate of the right side of the box.
 * @param b - The box to get the bounds of.
 */
export const xBounds = (b: Crude): bounds.Bounds => {
  const b_ = asBox(b);
  return { lower: b_.one.x, upper: b_.two.x };
};

/**
 * @returns the bounds of the box along the y axis i.e. if the box root is top left,
 * the lower bound is the y coordinate of the top side of the box and the upper bound
 * is the y coordinate of the bottom side of the box.
 * @param b - The box to get the bounds of.
 */
export const yBounds = (b: Crude): bounds.Bounds => {
  const b_ = asBox(b);
  return { lower: b_.one.y, upper: b_.two.y };
};

export const reRoot = (b: Crude, corner: location.Corner): Box => copy(b, corner);

export const edgePoints = (b: Crude, loc: location.Outer): [xy.XY, xy.XY] => {
  const b_ = asBox(b);
  const dir = location.direction(loc);
  const f = loc === "top" || loc === "left" ? Math.min : Math.max;
  const one = { ...b_.one };
  const two = { ...b_.two };
  one[dir] = f(b_.one[dir], b_.two[dir]);
  two[dir] = f(b_.one[dir], b_.two[dir]);
  return [one, two];
};

/**
 * Reposition a box so that it is centered within a given bound.
 *
 * @param target - The box to reposition - Only works if the root is topLeft
 * @param bound - The box to reposition within - Only works if the root is topLeft
 * @returns the repositioned box
 */
export const positionInCenter = (target_: Crude, bound_: Crude): Box => {
  const target = asBox(target_);
  const bound = asBox(bound_);
  const x_ = x(bound) + (width(bound) - width(target)) / 2;
  const y_ = y(bound) + (height(bound) - height(target)) / 2;
  return construct({ x: x_, y: y_ }, dims(target));
};

export const aspect = (b: Crude): number => {
  const b_ = asBox(b);
  return width(b_) / height(b_);
};

interface Translate {
  /** @returns the box translated by the given coordinates. */
  (b: Crude, t: xy.Crude): Box;
  /** @returns the box translated in the given direction by the given amount. */
  (b: Crude, direction: direction.Direction, amount: number): Box;
}

export const translate: Translate = (
  b: Crude,
  t: xy.Crude | direction.Direction,
  amount?: number,
): Box => {
  if (typeof t === "string") {
    if (amount == null) throw new Error(`Undefined amount passed into box.translate`);
    const dir = direction.construct(t);
    t = xy.construct(dir, amount);
  }
  const b_ = asBox(b);
  return construct(
    xy.translate(b_.one, t),
    xy.translate(b_.two, t),
    undefined,
    undefined,
    b_.root,
  );
};

/** @returns a box representing the intersection of the two given boxes. */
export const intersection = (a: Crude, b: Crude): Box => {
  const a_ = asBox(a);
  const b_ = asBox(b);
  const overlap = (dir: direction.Direction): bounds.Bounds => {
    const sa = span(a_, dir);
    const sb = span(b_, dir);
    return {
      lower: Math.max(sa.lower, sb.lower),
      upper: Math.min(sa.upper, sb.upper),
    };
  };
  const x = overlap("x");
  const y = overlap("y");
  if (x.lower > x.upper || y.lower > y.upper) return ZERO;
  return construct(
    { x: x.lower, y: y.lower },
    { x: x.upper, y: y.upper },
    undefined,
    undefined,
    a_.root,
  );
};

export const area = (b: Crude): number => {
  const b_ = asBox(b);
  return width(b_) * height(b_);
};

/**
 * @returns the smallest box that contains all the given boxes and points. The box is
 * rooted in the top left, so its one is the top-left corner and its two is the
 * bottom-right corner.
 * @throws {Error} when given no boxes or points.
 */
export const bound = (items: ReadonlyArray<Crude | xy.XY>): Box => {
  if (items.length === 0) throw new Error("cannot bound zero boxes or points");
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const item of items) {
    const { one, two } =
      "one" in item || "left" in item || "getBoundingClientRect" in item
        ? asBox(item)
        : { one: item, two: item };
    minX = Math.min(minX, one.x, two.x);
    minY = Math.min(minY, one.y, two.y);
    maxX = Math.max(maxX, one.x, two.x);
    maxY = Math.max(maxY, one.y, two.y);
  }
  return construct({ x: minX, y: minY }, { x: maxX, y: maxY });
};

/**
 * Truncates the coordinates of the box to the given precision.
 * @param b - The box to truncate.
 * @param precision - The number of decimal places to truncate to.
 * @returns the truncated box.
 */
export const truncate = (b: Crude, precision: number): Box => {
  const b_ = asBox(b);
  return construct(
    xy.truncate(b_.one, precision),
    xy.truncate(b_.two, precision),
    undefined,
    undefined,
    b_.root,
  );
};

/**
 * Constructs a box from a particular corner, and then reinterprets the box in order
 * to define it from a different corner.
 *
 * @example
 * const b = box.construct(0, 0, 10, 10, location.BOTTOM_LEFT, location.TOP_LEFT);
 * // b is now a box rooted in the top left corner with it's first coordinate at
 * // (0, 10) and it's second coordinate at (10, 0).
 *
 * @param x - The x coordinate of the first point.
 * @param y - The y coordinate of the first point.
 * @param width - The width of the box.
 * @param height - The height of the box.
 * @param currRoot - The current root of the box i.e. the corner that x and y represent.
 * @param newRoot - The new root of the box i.e. the corner that the box should be
 * reinterpreted from.
 * @returns the box reinterpreted from the new root.
 */
export const constructWithAlternateRoot = (
  x: number,
  y: number,
  width: number,
  height: number,
  currRoot: location.XY,
  newRoot: location.Corner,
): Box => {
  const first = { x, y };
  const second = { x: x + width, y: y + height };
  if (currRoot.x !== newRoot.x)
    if (currRoot.x === "center") {
      first.x -= width / 2;
      second.x -= width / 2;
    } else {
      first.x -= width;
      second.x -= width;
    }
  if (currRoot.y !== newRoot.y)
    if (currRoot.y === "center") {
      first.y -= height / 2;
      second.y -= height / 2;
    } else {
      first.y -= height;
      second.y -= height;
    }
  return construct(first, second, undefined, undefined, newRoot);
};

export const round = (b: Crude): Box => {
  const b_ = asBox(b);
  return construct(xy.round(b_.one), xy.round(b_.two), undefined, undefined, b_.root);
};
