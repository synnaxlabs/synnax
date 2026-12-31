// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type color as xcolor,
  compare,
  type CrudeTimeStamp,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { type LineSpec, useContext } from "@/lineplot/Frame";
import { EntryProblem, EntryReason } from "@/lineplot/Problems";
import { axis } from "@/vis/axis";
import { Legend as Base } from "@/vis/legend";

type LineHandlers = Pick<
  Base.EntriesProps,
  "onColorChange" | "onLabelChange" | "onVisibleChange" | "onHoverChange"
>;

/** A range that the legend lists its lines under, on a relative x axis. */
export interface LegendRange {
  key: string;
  name: string;
  /** The color of each line of the range. With none, each line shows its own color. */
  color?: xcolor.Crude;
  /** The stored reference that color comes from. */
  pickedColor?: color.Ref;
  /** The time that the range draws at zero. A range with none does not draw. */
  zero?: CrudeTimeStamp;
  /**
   * The start of a range whose zero is a custom T0. Undefined when zero is the start.
   */
  start?: CrudeTimeStamp;
}

export interface LegendProps extends Omit<
  Base.SimpleProps,
  "data" | "onColorChange" | "onLabelChange" | "onVisibleChange"
> {
  onLineColorChange?: Base.EntriesProps["onColorChange"];
  onLineLabelChange?: Base.EntriesProps["onLabelChange"];
  onLineVisibleChange?: Base.EntriesProps["onVisibleChange"];
  /** Lists lines under these ranges, in order, instead of under their axes. */
  ranges?: LegendRange[];
  hiddenRanges?: Set<string>;
  onRangeVisibleChange?: Base.EntriesProps["onVisibleChange"];
  onRangeColorChange?: Base.GroupedProps["onGroupColorChange"];
  /** Returns whether the entry of the key fades. */
  isFaded?: (key: string) => boolean;
  /** Called with the key of the line or range the pointer is on, or null. */
  onHoverChange?: Base.EntriesProps["onHoverChange"];
}

type IsFaded = LegendProps["isFaded"];

const problemProps = (
  key: string,
  isFaded: IsFaded,
): Pick<Base.EntryData, "end" | "faded"> => ({
  end: <EntryProblem entryKey={key} />,
  faded: isFaded?.(key),
});

const groupLines = (lines: LineSpec[], isFaded: IsFaded): Base.GroupData[] =>
  [...Map.groupBy(lines, (l) => l.legendGroup)]
    .map(([key, data]) => ({
      key,
      name: key,
      data: data.map((l) => ({ ...l, ...problemProps(l.key, isFaded) })),
    }))
    .sort(compare.by((g) => g.name));

const ABSOLUTE_ONLY = "Shows in absolute time only";

const zeroBadge = (
  crudeZero: CrudeTimeStamp,
  start: CrudeTimeStamp,
): Base.GroupData["badge"] => {
  const zero = new TimeStamp(crudeZero);
  const offset = axis.formatRelativeTime(
    Number(new TimeStamp(start).valueOf() - zero.valueOf()),
    Number(TimeSpan.MILLISECOND.valueOf()),
  );
  return {
    label: "T0",
    tooltip: `T0 at ${zero.toString("preciseDate", "local")}. The range starts at ${offset}.`,
  };
};

// groupRanges lists each range in order with the lines registered under its key. A
// range with no zero does not draw, so it has no eye. Lines name their axis only when
// the lines use more than one.
const groupRanges = (
  ranges: LegendRange[],
  lines: LineSpec[],
  hidden: Set<string> | undefined,
  isFaded: IsFaded,
): Base.GroupData[] => {
  const axisNamed = new Set(lines.map((l) => l.axis)).size > 1;
  return ranges.map(({ key, name, color, pickedColor, zero, start }) => ({
    key,
    name,
    color,
    pickedColor,
    visible: zero == null ? undefined : hidden?.has(key) !== true,
    badge: zero != null && start != null ? zeroBadge(zero, start) : undefined,
    note: zero == null ? ABSOLUTE_ONLY : undefined,
    data: lines
      .filter((l) => l.legendGroup === key)
      .map(({ axis, ...line }) => ({
        ...line,
        color: color == null ? line.color : undefined,
        ...problemProps(line.key, isFaded),
        start:
          !axisNamed || axis == null ? undefined : (
            <Text.Text level="small" color={9} weight={500}>
              {axis.toUpperCase()}
            </Text.Text>
          ),
      })),
  }));
};

export const Legend = ({
  onLineColorChange,
  onLineLabelChange,
  onLineVisibleChange,
  ranges,
  hiddenRanges,
  onRangeVisibleChange,
  onRangeColorChange,
  isFaded,
  onHoverChange,
  ...rest
}: LegendProps): ReactElement => {
  const { lines } = useContext("LinePlot.Legend");
  const [element, setElement] = useState<HTMLElement | null>(null);
  const handlers: LineHandlers = {
    onColorChange: onLineColorChange,
    onLabelChange: onLineLabelChange,
    onVisibleChange: onLineVisibleChange,
    onHoverChange,
  };
  const reason = element != null && <EntryReason legend={element} />;
  if (ranges != null)
    return (
      <>
        <Base.Grouped
          ref={setElement}
          data={groupRanges(ranges, lines, hiddenRanges, isFaded)}
          {...handlers}
          onGroupVisibleChange={onRangeVisibleChange}
          onGroupColorChange={onRangeColorChange}
          nested
          {...rest}
        />
        {reason}
      </>
    );
  const groups = groupLines(lines, isFaded);
  return (
    <>
      {groups.length === 1 ? (
        <Base.Simple ref={setElement} data={groups[0].data} {...handlers} {...rest} />
      ) : (
        <Base.Grouped ref={setElement} data={groups} {...handlers} {...rest} />
      )}
      {reason}
    </>
  );
};
Legend.displayName = "LinePlot.Legend";
