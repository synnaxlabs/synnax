// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/download/Download.css";

import type { ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { type Size, type TimeRange, TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Time } from "@/platform/framer/download/time";
import { SavedData } from "@/platform/saved-data";

const B = "download";

export interface ChosenProps {
  time: Time;
  /** The chosen times without their overlaps. Empty until they are known. */
  shown: TimeRange[];
  /** The size of the saved data in the times. Absent until it loads. */
  size?: Size;
  /** Whether a calculated channel can give samples where no data is saved. */
  calculated: boolean;
}

const precisionOf = (length: TimeSpan): TimeSpan => {
  if (length.greaterThanOrEqual(TimeSpan.DAY)) return TimeSpan.MINUTE;
  if (length.greaterThanOrEqual(TimeSpan.HOUR)) return TimeSpan.SECOND;
  return TimeSpan.MILLISECOND;
};

/** Says how long the chosen time is, when it is, and how much data is saved in it. */
export const Chosen = ({
  time: { kind, last },
  shown,
  size,
  calculated,
}: ChosenProps): ReactElement => {
  if (!shown.every((time) => time.isValid))
    return (
      <SavedData.Total title="No time chosen">
        <Status.Summary
          variant="error"
          message="The end time is before the start time"
        />
      </SavedData.Total>
    );
  if (shown.length === 0) {
    if (kind === "all") return <SavedData.Total title="All time" />;
    if (kind === "last")
      return (
        <SavedData.Total title={last.toString()}>
          <Text.Text color={9}>up to the newest sample</Text.Text>
        </SavedData.Total>
      );
    return (
      <SavedData.Total title="No time chosen">
        <Text.Text color={9}>Choose a range.</Text.Text>
      </SavedData.Total>
    );
  }
  const length = shown.reduce((sum, { span }) => sum.add(span), TimeSpan.ZERO);
  return (
    <SavedData.Total title={length.truncate(precisionOf(length)).toString()}>
      {shown.length === 1 ? (
        <Telem.Text.TimeRange color={11}>{shown[0]}</Telem.Text.TimeRange>
      ) : (
        <Text.Text color={11}>in {shown.length} separate times</Text.Text>
      )}
      {size?.isZero === false && (
        <Text.Text level="small" color={9}>
          {size.toString("semantic")} of saved data
        </Text.Text>
      )}
      {size?.isZero === true && !calculated && (
        <Text.Text level="small" status="warning">
          <Icon.Warning />
          No saved data at this time
        </Text.Text>
      )}
    </SavedData.Total>
  );
};

/** A chosen time in the list, with the range that it is of. */
export interface ListedTime {
  timeRange: TimeRange;
  range?: SavedData.DrawnRange;
}

export interface TimesProps {
  times: ListedTime[];
  onRemove: (index: number) => void;
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
}

/** The chosen times, when there are several, with a button to leave each one out. */
export const Times = ({
  times,
  onRemove,
  hovered,
  onHover,
}: TimesProps): ReactElement => (
  <div className={CSS.BE(B, "times")} onPointerLeave={() => onHover(undefined)}>
    {times.map(({ timeRange, range }, i) => (
      <Flex.Box
        key={range?.key ?? timeRange.toString()}
        x
        align="center"
        className={CSS.cls(
          CSS.BE(B, "time"),
          range != null && range.key === hovered && CSS.BEM(B, "time", "hovered"),
        )}
        onPointerEnter={() => onHover(range?.key)}
      >
        {range == null ? (
          <Telem.Text.TimeRange level="small">{timeRange}</Telem.Text.TimeRange>
        ) : (
          <Text.Text overflow="fade">
            <SavedData.Swatch color={range.color}>{range.name}</SavedData.Swatch>
          </Text.Text>
        )}
        <Button.Button
          variant="text"
          size="tiny"
          aria-label={`Leave out ${range?.name ?? "this time"}`}
          onClick={() => onRemove(i)}
          className={CSS.BE(B, "remove")}
        >
          <Icon.Close />
        </Button.Button>
      </Flex.Box>
    ))}
  </div>
);
