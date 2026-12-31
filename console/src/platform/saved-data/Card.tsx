// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useNow } from "@synnaxlabs/lyra/hooks";
import { Telem } from "@synnaxlabs/lyra/telem";
import type { CSSProperties, PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Bar } from "@/platform/saved-data/data";
import type { DrawnRange } from "@/platform/saved-data/layout";
import { Swatch } from "@/platform/saved-data/marks";
import { nameBin } from "@/platform/saved-data/time";
import type { TimelineState } from "@/platform/saved-data/useTimeline";

const B = "saved-data-timeline";

export interface CardProps extends PropsWithChildren {
  timeline: Pick<TimelineState, "pointer" | "size">;
  /** Whether the card can be as high as the timeline, so it stays near the top. */
  tall?: boolean;
}

/** A card beside the pointer, on the side that has room. */
export const Card = ({
  timeline: { pointer, size },
  tall = false,
  children,
}: CardProps): ReactElement | null => {
  if (pointer == null) return null;
  const style: CSSProperties = {};
  if (pointer.x > size.width * 0.6) style.right = size.width - pointer.x + 14;
  else style.left = pointer.x + 14;
  if (tall) style.top = Math.min(pointer.y, size.height * 0.15);
  else if (pointer.y > size.height * 0.45) style.bottom = size.height - pointer.y + 10;
  else style.top = pointer.y + 14;
  return (
    <div className={CSS.BE(B, "card")} style={style}>
      {children}
    </div>
  );
};

export interface RangeCardProps extends CardProps {
  range: DrawnRange;
}

/** Shows the name and the time of a range, with more lines from the caller. */
export const RangeCard = ({
  range: { name, color, timeRange },
  children,
  ...rest
}: RangeCardProps): ReactElement => (
  <Card {...rest}>
    <Swatch color={color}>{name}</Swatch>
    <Telem.Text.TimeRange level="small">{timeRange}</Telem.Text.TimeRange>
    {children}
  </Card>
);

export interface BarCardProps extends CardProps {
  timeline: TimelineState;
  bar: Bar;
}

/** Shows the time of a bar, with what it holds from the caller. */
export const BarCard = ({
  bar,
  timeline,
  children,
}: BarCardProps): ReactElement | null => {
  const now = useNow(Telem.Text.nextMidnight);
  const { step } = timeline;
  if (step == null) return null;
  return (
    <Card timeline={timeline}>
      <strong>{nameBin(bar, step, now)}</strong>
      {bar.size === 0 && <span>No saved data</span>}
      {children}
    </Card>
  );
};
