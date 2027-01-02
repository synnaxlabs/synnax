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
import { type Size, type TimeRange, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Time } from "@/platform/framer/download/time";
import { SavedData } from "@/platform/saved-data";

const B = "download";

/** Something that did not load. */
export interface Failure {
  message: string;
  /** Absent when only a reconnect reads again what failed. */
  retry?: () => void;
}

export interface ChosenProps {
  time: Time;
  /** The chosen times without their overlaps. Empty until they are known. */
  shown: TimeRange[];
  /** The size of the saved data in the times. Absent until it loads. */
  size?: Size;
  failure?: Failure;
  /** Whether the channels have only saved samples, with no calculated channel. */
  allSaved: boolean;
  now: TimeStamp;
}

interface DatesProps extends Pick<Text.TextProps, "level" | "color"> {
  timeRange: TimeRange;
  now: TimeStamp;
}

/** The start and the end of a time, with the year when it is not this year. */
const Dates = ({
  timeRange: { start, end },
  now,
  color = 9,
  level,
}: DatesProps): ReactElement => {
  const startTime = `${Telem.Text.formatDate(start, now)} ${start.toString("time", "local")}`;
  let endTime = end.toString("time", "local");
  if (!end.isSameDay(start, "local"))
    endTime = `${Telem.Text.formatDate(end, now)} ${endTime}`;
  return (
    <Text.Text
      level={level}
      color={color}
      weight={450}
      gap="tiny"
      overflow="nowrap"
      wrap
    >
      {startTime}
      <Icon.Arrow.Right color={9} size="1em" />
      {endTime}
    </Text.Text>
  );
};

const precisionOf = (length: TimeSpan): TimeSpan => {
  if (length.greaterThanOrEqual(TimeSpan.DAY)) return TimeSpan.MINUTE;
  if (length.greaterThanOrEqual(TimeSpan.HOUR)) return TimeSpan.SECOND;
  if (length.greaterThanOrEqual(TimeSpan.SECOND)) return TimeSpan.MILLISECOND;
  return TimeSpan.MICROSECOND;
};

/** Says how long the chosen time is, when it is, and how much data is saved in it. */
export const Chosen = ({
  time: { kind, last },
  shown,
  size,
  failure,
  allSaved,
  now,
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
        <Dates timeRange={shown[0]} now={now} color={11} />
      ) : (
        <Text.Text color={11}>in {shown.length} separate times</Text.Text>
      )}
      {size?.isZero === false && (
        <Text.Text level="small" color={9}>
          {size.toString("semantic")} of saved data
        </Text.Text>
      )}
      {size?.isZero === true && allSaved && (
        <Text.Text level="small" status="warning">
          <Icon.Warning />
          No saved data at this time
        </Text.Text>
      )}
      {failure != null && (
        <Flex.Box x align="center" gap="large">
          <Text.Text level="small" status="error">
            {failure.message}
          </Text.Text>
          {failure.retry != null && (
            <Button.Button size="small" variant="text" onClick={failure.retry}>
              Try again
            </Button.Button>
          )}
        </Flex.Box>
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
  now: TimeStamp;
  onRemove: (index: number) => void;
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
}

/** The chosen times, when there are several, with a button to leave each one out. */
export const Times = ({
  times,
  now,
  onRemove,
  hovered,
  onHover,
}: TimesProps): ReactElement => (
  <div className={CSS.BE(B, "times")} onPointerLeave={() => onHover(undefined)}>
    {times.map(({ timeRange, range }, i) => (
      <Flex.Box
        key={range?.key ?? i}
        x
        align="center"
        className={CSS.cls(
          CSS.BE(B, "time"),
          range != null && range.key === hovered && CSS.BEM(B, "time", "hovered"),
        )}
        onPointerEnter={() => onHover(range?.key)}
      >
        {range == null ? (
          <Dates timeRange={timeRange} now={now} level="small" />
        ) : (
          <Text.Text overflow="fade">
            <SavedData.Swatch color={range.color}>{range.name}</SavedData.Swatch>
          </Text.Text>
        )}
        <Button.Button
          variant="text"
          size="tiny"
          tooltip="Leave out"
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
