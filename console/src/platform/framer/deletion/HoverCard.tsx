// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Telem } from "@synnaxlabs/lyra/telem";
import { Size, type TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { CSSProperties, PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Bar } from "@/platform/framer/deletion/data";
import type { PlacedRange, Point } from "@/platform/framer/deletion/layout";
import { nameBin, type Step } from "@/platform/framer/deletion/time";

const B = "delete-timeline";

const MAX_NAMES = 4;

interface CardProps extends PropsWithChildren {
  pointer: Point;
  width: number;
  height: number;
}

/** A card beside the pointer, on the side that has room. */
const Card = ({ pointer, width, height, children }: CardProps): ReactElement => {
  const style: CSSProperties = {};
  if (pointer.x > width * 0.6) style.right = width - pointer.x + 14;
  else style.left = pointer.x + 14;
  if (pointer.y > height * 0.45) style.bottom = height - pointer.y + 10;
  else style.top = pointer.y + 14;
  return (
    <div className={CSS.BE(B, "hover")} style={style}>
      {children}
    </div>
  );
};

const RangeName = ({ color, name }: PlacedRange): ReactElement => (
  <span
    className={CSS.BE(B, "swatch")}
    style={{ "--console-range-color": color } as CSSProperties}
  >
    {name}
  </span>
);

export interface RangeCardProps extends Omit<CardProps, "children"> {
  range: PlacedRange;
  /** The size of the data in the range. */
  saved?: Size;
}

export const RangeCard = ({ range, saved, ...rest }: RangeCardProps): ReactElement => (
  <Card {...rest}>
    <RangeName {...range} />
    <Telem.Text.TimeRange level="small">{range.timeRange}</Telem.Text.TimeRange>
    {saved != null && <span>{saved.toString("semantic")} of saved data</span>}
  </Card>
);

export interface BarCardProps extends Omit<CardProps, "children"> {
  bar: Bar;
  step: Step;
  /** The ranges in the time of the bar. */
  ranges: PlacedRange[];
  now: TimeStamp;
}

export const BarCard = ({
  bar,
  step,
  ranges,
  now,
  ...rest
}: BarCardProps): ReactElement => (
  <Card {...rest}>
    <strong>{nameBin(bar, step, now)}</strong>
    <span>
      {bar.size === 0
        ? "No saved data"
        : `${new Size(bar.size).toString("semantic")} saved`}
    </span>
    {ranges.slice(0, MAX_NAMES).map(({ key, ...range }) => (
      <RangeName key={key} {...range} />
    ))}
    {ranges.length > MAX_NAMES && (
      <span>and {pluralize("more range", ranges.length - MAX_NAMES, true)}</span>
    )}
  </Card>
);
