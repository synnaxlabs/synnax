// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/borders/Overlay.css";

import { box, color, type xy } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import {
  arcs,
  type Corners,
  type Segment,
  segments,
  type Stroke,
  type Strokes,
} from "@/table/borders/strokes";
import type { Sizes } from "@/table/sizing";

const LINE = CSS.variable("table-line");

const dashes = ({ style, width }: Stroke): string | undefined => {
  if (style === "dashed") return `${3 * width + 1} ${2 * width + 1}`;
  if (style === "dotted") return `${width} ${width + 1}`;
  return undefined;
};

export interface OverlayProps {
  strokes: Strokes;
  sizes: Sizes;
  corners: Corners;
  /** How many columns (x) and rows (y) stay in view. */
  frozen: xy.XY;
  /** The part of the table to draw lines in, from the first cell. All when absent. */
  zone?: box.Box;
  className?: string;
}

const meets = (zone: box.Box, { direction, center, start, end }: Segment): boolean =>
  direction === "x"
    ? start < box.right(zone) &&
      end > box.left(zone) &&
      center > box.top(zone) &&
      center < box.bottom(zone)
    : start < box.bottom(zone) &&
      end > box.top(zone) &&
      center > box.left(zone) &&
      center < box.right(zone);

/** Overlay draws lines over the cells, so a thick line never moves their content. */
export const Overlay = ({
  strokes,
  sizes,
  corners,
  frozen,
  zone,
  className,
}: OverlayProps): ReactElement => {
  const resolve = Color.useResolve();
  const propsOf = (stroke: Stroke, outer: boolean) => {
    const style: CSSProperties = { [LINE]: color.cssString(resolve(stroke.color)) };
    return {
      className: CSS.cls(
        CSS.BE("table-borders", "line"),
        stroke.grid && CSS.BEM("table-borders", "line", "grid"),
        stroke.grid && outer && CSS.BEM("table-borders", "line", "outer"),
        stroke.edge === true && CSS.BEM("table-borders", "line", "edge"),
      ),
      style,
      strokeWidth: stroke.width,
    };
  };
  const renderSegment = (
    { stroke, direction, outer, center, start, end }: Segment,
    i: number,
  ) => {
    const ends =
      direction === "x"
        ? { x1: start, x2: end, y1: center, y2: center }
        : { x1: center, x2: center, y1: start, y2: end };
    return (
      <line
        key={i}
        {...ends}
        {...propsOf(stroke, outer)}
        strokeDasharray={dashes(stroke)}
      />
    );
  };
  return (
    <svg className={CSS.cls(CSS.B("table-borders"), className)} aria-hidden>
      {segments(strokes, sizes, corners, frozen)
        .filter((s) => zone == null || meets(zone, s))
        .map(renderSegment)}
      {arcs(strokes, sizes, corners).map(({ stroke, path }) => (
        <path key={path} d={path} {...propsOf(stroke, true)} />
      ))}
    </svg>
  );
};
