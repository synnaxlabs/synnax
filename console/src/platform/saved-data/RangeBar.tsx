// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming } from "@synnaxlabs/lyra/theming";
import { color, TimeStamp } from "@synnaxlabs/x";
import { type CSSProperties, memo, type ReactElement } from "react";

import { CSS } from "@/platform/css";
import {
  BESIDE_GAP,
  type DrawnBar,
  isThin,
  laneHeight,
  laneTop,
  type Layout,
  widthOf,
} from "@/platform/saved-data/layout";

const B = "saved-data-timeline";

const TIMED = 130;
const NAME_PADDING = 8;

// The shades of a range bar over a plot.
const DARK = { bar: 0.17, hovered: 0.28, stroke: 0.6, label: 0.9 };
const LIGHT = { bar: 0.12, hovered: 0.21, stroke: 0.7, label: 0.34 };

export interface RangeBarProps {
  layout: Layout;
  bar: DrawnBar;
  /** A CSS color. Absent for gray. */
  color?: string;
  hovered: boolean;
  dimmed: boolean;
}

const BaseRangeBar = ({
  layout,
  bar: { range, extent, name },
  color: own,
  hovered,
  dimmed,
}: RangeBarProps): ReactElement => {
  const theme = Theming.use();
  const shades = color.isDark(theme.colors.gray.l0) ? DARK : LIGHT;
  const base = color.construct(own ?? theme.colors.gray.l8);
  const display = Theming.legible(base, theme);
  const [, chroma, hue] = color.oklch(display);
  const colors = {
    "--console-range-fill": color.hex(
      color.setOpacity(base, hovered ? shades.hovered : shades.bar),
    ),
    "--console-range-stroke": color.hex(color.setOpacity(display, shades.stroke)),
    "--console-range-solid": color.hex(display),
    "--console-range-label": color.hex(color.fromOKLCH([shades.label, chroma, hue, 1])),
  } as CSSProperties;
  const { left, right } = extent;
  const thin = isThin(range.lane);
  const top = laneTop(range.lane);
  // The name of a hovered range covers its neighbors, on the side that has room.
  const nameWidth = widthOf(range.name) + NAME_PADDING;
  let nameLeft = right + BESIDE_GAP;
  if (name === "hidden")
    nameLeft = right + nameWidth > layout.width ? left - nameWidth - 4 : right + 1;
  const dimmedClass = dimmed && CSS.BM(B, "dimmed");
  return (
    <>
      <div
        className={CSS.cls(
          CSS.BE(B, "range"),
          thin && CSS.BEM(B, "range", "thin"),
          name !== "inside" && CSS.BEM(B, "range", "narrow"),
          range.start < layout.view.start && CSS.BEM(B, "range", "cut-start"),
          range.end > layout.view.end && CSS.BEM(B, "range", "cut-end"),
          dimmedClass,
        )}
        style={{
          ...colors,
          left,
          top,
          width: right - left,
          height: laneHeight(range.lane),
        }}
      >
        {name === "inside" && (
          <>
            <span className={CSS.BE(B, "name")}>{range.name}</span>
            {right - left >= TIMED && !range.timeRange.end.equals(TimeStamp.MAX) && (
              <span className={CSS.BE(B, "length")}>
                {range.timeRange.span.toString("semantic")}
              </span>
            )}
          </>
        )}
      </div>
      {(name === "beside" || (name === "hidden" && hovered)) && (
        <span
          className={CSS.cls(
            CSS.BE(B, "beside"),
            name === "hidden" && CSS.BEM(B, "beside", "over"),
            dimmedClass,
          )}
          style={{ ...colors, left: nameLeft, top }}
        >
          {range.name}
        </span>
      )}
    </>
  );
};

/** A range in the look of a plot's range strip, with its name beside a narrow bar. */
export const RangeBar = memo(BaseRangeBar);
