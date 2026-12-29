// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/time/Time.css";

import {
  type StringTimeRange,
  type StringTimeStamp,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import type { Component } from "@/component";
import { CSS } from "@/css";
import { useNow } from "@/hooks";
import { Icon } from "@/icon";
import {
  type Action,
  type BaseProps,
  Editor,
  type EditorProps,
} from "@/input/time/Editor";
import {
  type Anchors,
  nudge,
  parseTimeStamp,
  unitAt,
  zoneName,
} from "@/input/time/grammar";
import { type Bound, type Suggestion, suggestTimeStamps } from "@/input/time/suggest";
import { useLanguage } from "@/input/time/useLanguage";
import type { Control } from "@/input/types";
import { Text as TelemText } from "@/telem/text";
import { Text } from "@/text";

/** The instants an input may anchor typed expressions on, as form values. */
export interface DateTimeAnchors {
  /** The other end of the range the input belongs to. */
  start?: StringTimeStamp;
  end?: StringTimeStamp;
  /** The parent range, the `T` in `T+3.2s`. */
  parent?: StringTimeRange;
}

export interface DateTimeProps
  extends
    Control<StringTimeStamp | undefined, StringTimeStamp>,
    BaseProps,
    Pick<EditorProps<TimeStamp>, "check"> {
  anchors?: DateTimeAnchors;
  /**
   * An instant whose day is already shown beside this input; the label drops its own
   * day when the two match.
   */
  sharedDay?: StringTimeStamp;
  /** The end of a range the input holds; decides what a bare duration or time means. */
  bound?: Bound;
  /**
   * Rendered under the options with the value the highlighted reading or the hovered
   * action would commit. Use it to say what else a commit would change, and return
   * null when nothing else would.
   */
  effect?: Component.RenderProp<{ candidate: StringTimeStamp }>;
  /**
   * The finest unit the label shows; the tooltip and editor keep every digit. A day or
   * more makes the input pick whole days. Each value is then midnight UTC of its day,
   * so it names the same day in every time zone.
   */
  resolution?: TimeSpan;
  /**
   * Renders a value equal to this as an empty input and commits it when the field is
   * cleared.
   */
  emptyValue?: StringTimeStamp;
  /** What the empty input says at rest, as a prompt: `Set a start time`. */
  placeholder?: string;
  /** The action that clears the input back to `emptyValue`. */
  clearLabel?: string;
}

const resolveAnchors = (
  start: StringTimeStamp | undefined,
  end: StringTimeStamp | undefined,
  parentStart: StringTimeStamp | undefined,
): Anchors => {
  const anchors: Anchors = { now: TimeStamp.now() };
  // An end at the edge of time is open, not an instant to offset from.
  const startStamp = start == null ? null : new TimeStamp(start);
  if (startStamp?.after(TimeStamp.MIN)) anchors.start = startStamp;
  const endStamp = end == null ? null : new TimeStamp(end);
  if (endStamp?.before(TimeStamp.MAX)) anchors.end = endStamp;
  if (parentStart != null) anchors.parent = new TimeStamp(parentStart);
  return anchors;
};

const describeOffset = (value: TimeStamp, from: TimeStamp): string => {
  const span = value.span(from);
  if (span.isZero) return "";
  const text = span.toString("semantic");
  return value.after(from) ? `${text} from now` : `${text} ago`;
};

const describeParent = (value: TimeStamp, parent: TimeStamp): string => {
  const sign = value.before(parent) ? "-" : "+";
  return `T${sign}${value.span(parent).toString()}`;
};

/** Reads each suggestion as its local day, and keeps the first one of each day. */
const toDays = (suggestions: Suggestion<TimeStamp>[]): Suggestion<TimeStamp>[] => {
  const seen = new Set<bigint>();
  return suggestions.flatMap((s) => {
    const day = TelemText.startOfDay(s.value);
    if (seen.has(day.valueOf())) return [];
    seen.add(day.valueOf());
    return [{ ...s, value: day }];
  });
};

const FIXED_LAYOUT_RE =
  /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(?:\.\d{3}(?: \d{3}){0,2})?$/;

/**
 * A date-time input. The value is nanoseconds since the Unix epoch. At rest it reads
 * as content (`Today 14:05:32`); clicking opens an editor with the instant in a fixed
 * local layout, where typing replaces it with an expression and Up and Down nudge
 * the unit under the caret (Shift for ten). Enter or a click outside commits. Unlisted
 * props go to the trigger.
 */
export const DateTime = ({
  value,
  onChange,
  anchors: { start, end, parent } = {},
  emptyValue,
  placeholder,
  sharedDay,
  bound,
  effect,
  resolution,
  clearLabel = "Clear",
  className,
  tooltip,
  ...rest
}: DateTimeProps): ReactElement => {
  const isEmpty = value == null || (emptyValue != null && value === emptyValue);
  const wholeDays =
    resolution != null && resolution.valueOf() >= TimeSpan.DAY.valueOf();
  // The editor works in local time, so a whole day is local midnight inside it.
  const read = (v: StringTimeStamp): TimeStamp =>
    wholeDays ? TelemText.fromUTCDay(v) : new TimeStamp(v);
  const write = (ts: TimeStamp): StringTimeStamp =>
    String((wholeDays ? TelemText.toUTCDay(ts) : ts).valueOf());
  const stamp = isEmpty ? null : read(value);
  const formatted =
    (wholeDays
      ? stamp?.toString("ISODate", "local")
      : stamp?.toPreciseString("local")) ?? "";
  // A whole day is a date on record, so it always says its year.
  const nameDay = (day: TimeStamp, now: TimeStamp): string =>
    wholeDays ? TelemText.formatDate(day) : TelemText.describeDay(day, now);
  const parentStart = parent?.start;
  const language = useLanguage();
  const today = useNow(TelemText.nextMidnight);

  // Editor memoizes the readings on this function. Anchors resolve on each call, so
  // `now` inside a reading is the moment of the edit.
  const suggest = (text: string): Suggestion<TimeStamp>[] => {
    const suggestions = suggestTimeStamps(text, {
      anchors: resolveAnchors(start, end, parentStart),
      language,
      current: stamp ?? undefined,
      bound,
    });
    return wholeDays ? toDays(suggestions) : suggestions;
  };

  // Digits in the fixed layout nudge; a phrase walks its readings.
  const nudgeText = (text: string, caret: number, steps: number): string | null => {
    if (!FIXED_LAYOUT_RE.test(text.trim())) return null;
    const parsed = parseTimeStamp(text, resolveAnchors(start, end, parentStart));
    if (!parsed.ok) return null;
    return nudge(parsed.value, unitAt(caret), steps).toPreciseString("local");
  };

  const commit = (next: StringTimeStamp): void => {
    if (next !== value) onChange(next);
  };

  const actions: Action<TimeStamp>[] = [
    {
      key: "now",
      icon: <Icon.Time />,
      label: wholeDays ? "Today" : "Now",
      value: () =>
        wholeDays ? TelemText.startOfDay(TimeStamp.now()) : TimeStamp.now(),
    },
  ];
  if (emptyValue != null && !isEmpty)
    actions.push({
      key: "empty",
      icon: <Icon.Close />,
      label: clearLabel,
      value: () => read(emptyValue),
    });
  if (parent != null) {
    actions.push({
      key: "parentStart",
      icon: <Icon.Range />,
      label: "Parent start",
      hint: "T+0",
      value: () => new TimeStamp(parent.start),
    });
    if (new TimeStamp(parent.end).before(TimeStamp.MAX))
      actions.push({
        key: "parentEnd",
        icon: <Icon.Range />,
        label: "Parent end",
        value: () => new TimeStamp(parent.end),
      });
  }

  let label: ReactNode;
  if (stamp == null)
    label = <span className={CSS.BE("datetime", "empty")}>{placeholder}</span>;
  else {
    const showDay =
      sharedDay == null || !stamp.isSameDay(new TimeStamp(sharedDay), "local");
    label = (
      <>
        {showDay && (
          <span className={CSS.BE("datetime", "day")}>{nameDay(stamp, today)}</span>
        )}
        {!wholeDays && <span>{TelemText.formatTime(stamp, resolution)}</span>}
      </>
    );
  }

  const exactTooltip =
    stamp == null || wholeDays ? undefined : `${formatted} ${zoneName(stamp)}`;

  return (
    <Editor<TimeStamp>
      label={label}
      tooltip={tooltip ?? exactTooltip}
      className={CSS.cls(CSS.B("datetime"), className)}
      initialText={formatted}
      suggest={suggest}
      nudge={nudgeText}
      onCommit={(next) => commit(write(next))}
      onClear={emptyValue == null ? undefined : () => commit(emptyValue)}
      hint={
        wholeDays
          ? "Try Dec 1, next March, or in 1 year"
          : "Try 14:05, tomorrow 3pm, now - 5min, or 2h"
      }
      unreadMessage={wholeDays ? "Not a date" : "Not a time"}
      fieldPlaceholder={
        wholeDays ? "Dec 1, in 1 year" : "14:05, tomorrow 3pm, now - 5min"
      }
      actions={actions}
      effect={
        effect == null
          ? undefined
          : ({ candidate }) => effect({ candidate: write(candidate) })
      }
      {...rest}
    >
      {({ value: candidate, reading }) => {
        const now = TimeStamp.now();
        // A reading relative to now already says what the offset would.
        const details = wholeDays ? [] : [reading];
        if (!/\b(now|ago)$/.test(reading))
          details.push(
            describeOffset(candidate, wholeDays ? TelemText.startOfDay(now) : now),
          );
        if (parentStart != null)
          details.push(describeParent(candidate, new TimeStamp(parentStart)));
        return (
          <>
            <span>
              <span className={CSS.BE("datetime", "day")}>
                {nameDay(candidate, now)}
              </span>{" "}
              {!wholeDays && TelemText.formatTime(candidate)}
            </span>
            <Text.Text
              level="small"
              color={9}
              overflow="fade"
              className={CSS.BE("time-editor", "detail")}
            >
              {details.filter((d) => d.length > 0).join(" · ")}
            </Text.Text>
          </>
        );
      }}
    </Editor>
  );
};
