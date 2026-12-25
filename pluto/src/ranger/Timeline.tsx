// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/ranger/Timeline.css";

import type { ranger } from "@synnaxlabs/client";
import type { Button } from "@synnaxlabs/lyra/button";
import type { Component } from "@synnaxlabs/lyra/component";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type StringTimeRange,
  type StringTimeStamp,
  type text,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/css";
import { checkEnd, checkStart, moveStart, UNSET } from "@/ranger/move";
import {
  getStage,
  moveToStage,
  STAGE_ICONS,
  STAGE_NAMES,
  useClock,
} from "@/ranger/stage";
import { describeChanges, TimelineEffect } from "@/ranger/TimelineEffect";

/**
 * The finest unit the row's labels show, chosen by the span between the range's
 * ends: a day-long range reads to the minute, an hour-long one to the second, a
 * second-long one to the millisecond, anything shorter to the microsecond.
 */
const resolutionFor = (span: TimeSpan): TimeSpan => {
  if (span.greaterThanOrEqual(TimeSpan.DAY)) return TimeSpan.MINUTE;
  if (span.greaterThanOrEqual(TimeSpan.MINUTE)) return TimeSpan.SECOND;
  if (span.greaterThanOrEqual(TimeSpan.SECOND)) return TimeSpan.MILLISECOND;
  return TimeSpan.MICROSECOND;
};

/**
 * The resolution for the labels of `range`. An open range is measured to `now`, and
 * never reads finer than the second its elapsed clock ticks by.
 */
const rangeResolution = ({ start, end }: TimeRange, now: TimeStamp): TimeSpan => {
  const open = end.equals(TimeStamp.MAX);
  const far = open ? now : end;
  const near = start.equals(TimeStamp.MAX) ? far : start;
  const resolution = resolutionFor(far.span(near));
  return open && resolution.lessThan(TimeSpan.SECOND) ? TimeSpan.SECOND : resolution;
};

interface Transition {
  to: ranger.Stage;
  name: string;
}

/** The transitions offered from each stage, most common first. */
const TRANSITIONS: Record<ranger.Stage, Transition[]> = {
  to_do: [
    { to: "in_progress", name: "Start" },
    { to: "completed", name: "Stop" },
  ],
  in_progress: [
    { to: "completed", name: "Stop" },
    { to: "to_do", name: "Move to to do" },
  ],
  completed: [{ to: "in_progress", name: "Reopen" }],
};

/**
 * The transitions out of the range's stage, over the effect of the hovered one. It
 * mounts with the menu, so the hover and the time it previews at reset each time the
 * menu opens.
 */
const StageMenu = ({
  value,
  onChange,
}: Input.Control<StringTimeRange>): ReactElement => {
  const [hovered, setHovered] = useState<ranger.Stage | null>(null);
  const [openedAt] = useState(() => TimeStamp.now());
  const range = new TimeRange(value);
  return (
    <>
      <Flex.Box y gap="tiny" className={CSS.BE("stage-button", "items")}>
        <Menu.Menu
          onChange={(to) => onChange(moveToStage(range, to as ranger.Stage).string)}
        >
          {TRANSITIONS[getStage(range, openedAt)].map(({ to, name }) => {
            const ToIcon = STAGE_ICONS[to];
            return (
              <Menu.Item
                key={to}
                itemKey={to}
                onMouseEnter={() => setHovered(to)}
                onMouseLeave={() => setHovered(null)}
                onFocus={() => setHovered(to)}
                onBlur={() => setHovered(null)}
              >
                <ToIcon />
                {name}
              </Menu.Item>
            );
          })}
        </Menu.Menu>
      </Flex.Box>
      <Input.Effect className={CSS.BE("stage-button", "effect")}>
        {hovered == null ? null : (
          <TimelineEffect
            changes={describeChanges(range, moveToStage(range, hovered, openedAt))}
            resolution={rangeResolution(range, openedAt)}
          />
        )}
      </Input.Effect>
    </>
  );
};

interface StageButtonProps extends Input.Control<StringTimeRange> {
  variant?: Button.Variant;
  level?: text.Level;
  size?: Component.Size;
  disabled?: boolean;
  preview?: boolean;
}

/**
 * The range's stage as a chip whose menu holds the transitions out of it. A
 * transition writes the timestamps that define the next stage: Start stamps the
 * start, Stop stamps the end, Reopen clears it. The menu says what the hovered
 * transition would change.
 */
const StageButton = ({
  value,
  onChange,
  variant = "text",
  level,
  size,
  disabled,
  preview,
}: StageButtonProps): ReactElement => {
  const [open, setOpen] = useState(false);
  const range = new TimeRange(value);
  const now = useClock(range);
  const stage = getStage(range, now);
  const I = STAGE_ICONS[stage];
  return (
    <Dialog.Frame
      variant="floating"
      visible={open}
      onVisibleChange={setOpen}
      className={CSS.B("stage-button")}
    >
      <Dialog.Trigger
        hideCaret
        variant={variant}
        level={level}
        size={size}
        disabled={disabled}
        preview={preview}
        className={CSS.BE("stage-button", "trigger")}
      >
        <I />
        {STAGE_NAMES[stage]}
      </Dialog.Trigger>
      <Dialog.Dialog className={CSS.BE("stage-button", "menu")} background={1}>
        <StageMenu
          value={value}
          onChange={(next) => {
            onChange(next);
            setOpen(false);
          }}
        />
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};

const Dot = ({ level }: { level?: text.Level }): ReactElement => (
  <Text.Text level={level} color={8} className={CSS.BE("range-timeline", "dot")}>
    <Icon.Circle />
  </Text.Text>
);

export interface TimelineProps extends Input.Control<StringTimeRange> {
  /** The parent range, which enables `T+` expressions and actions. */
  parent?: StringTimeRange;
  variant?: Input.Variant;
  level?: text.Level;
  size?: Component.Size;
  disabled?: boolean;
  preview?: boolean;
  className?: string;
}

/**
 * A range's stage and the timestamps that define it, in one row. To do shows the
 * planned start and, once it is set, the planned end; In progress shows the start, the
 * elapsed time, and the planned end; Completed shows start, end, and duration.
 * Editing a timestamp keeps the other in place, and the editor refuses an edit that
 * crosses it. The editor says which stage the highlighted reading would land the range
 * in before it is taken. Editing the duration moves the end. The stage chip's menu
 * holds the transitions, which stamp the timestamps.
 */
export const Timeline = ({
  value,
  onChange,
  parent,
  variant = "outlined",
  level,
  size,
  disabled,
  preview,
  className,
}: TimelineProps): ReactElement => {
  const range = new TimeRange(value);
  const now = useClock(range);
  const { start, end } = value;
  const stage = getStage(range, now);
  const scheduled = !range.start.equals(TimeStamp.MAX);
  const ended = !range.end.equals(TimeStamp.MAX);
  const resolution = rangeResolution(range, now);

  const handleStart = (next: StringTimeStamp): void =>
    onChange(moveStart(range, new TimeStamp(next)).string);
  const handleEnd = (next: StringTimeStamp): void => onChange({ start, end: next });
  const handleSpan = (span: number): void =>
    onChange({ start, end: String(range.start.add(span).valueOf()) });

  const effectOf = (next: TimeRange, editing: Input.Bound): ReactElement | null => {
    const changes = describeChanges(range, next, editing);
    if (changes.length === 0) return null;
    return <TimelineEffect changes={changes} resolution={resolution} />;
  };
  const startEffect = ({
    candidate,
  }: {
    candidate: StringTimeStamp;
  }): ReactElement | null =>
    effectOf(moveStart(range, new TimeStamp(candidate)), "start");
  const endEffect = ({
    candidate,
  }: {
    candidate: StringTimeStamp;
  }): ReactElement | null =>
    effectOf(new TimeRange(range.start, new TimeStamp(candidate)), "end");
  const startCheck = (to: TimeStamp): string | null => checkStart(range, to);
  const endCheck = (to: TimeStamp): string | null => checkEnd(range, to);

  const startAnchors = { end: ended ? end : undefined, parent };
  const endAnchors = { start, parent };

  const cell = { variant, level, size, disabled, preview, resolution };

  // A cell's content is its value alone, so its name says which end it holds.
  const cellName = (bound: string, instant: TimeStamp): string =>
    instant.equals(TimeStamp.MAX)
      ? `${bound}, not set`
      : `${bound}, ${Input.formatInstant(instant, now, resolution)}`;
  const startName = cellName("Start", range.start);
  const endName = cellName("End", range.end);

  const endCell = (
    <Flex.Box x align="center" gap="small">
      {ended && (
        <Text.Text level={level} color={9} className={CSS.BE("range-timeline", "word")}>
          ends
        </Text.Text>
      )}
      <Input.DateTime
        value={end}
        onChange={handleEnd}
        anchors={endAnchors}
        aria-label={endName}
        emptyValue={UNSET}
        placeholder="Set an end time"
        clearLabel="Remove end"
        sharedDay={start}
        bound="end"
        effect={endEffect}
        check={endCheck}
        {...cell}
      />
    </Flex.Box>
  );

  return (
    <Flex.Box
      x
      wrap
      align="center"
      gap="small"
      className={CSS.cls(CSS.B("range-timeline"), className)}
    >
      <StageButton
        value={value}
        onChange={onChange}
        variant={variant === "outlined" ? "outlined" : "text"}
        level={level}
        size={size}
        disabled={disabled}
        preview={preview}
      />
      {stage === "to_do" && (
        <>
          <Flex.Box x align="center" gap="small">
            {scheduled && (
              <Text.Text
                level={level}
                color={9}
                className={CSS.BE("range-timeline", "word")}
              >
                starts
              </Text.Text>
            )}
            <Input.DateTime
              value={start}
              onChange={handleStart}
              anchors={startAnchors}
              aria-label={startName}
              emptyValue={UNSET}
              placeholder="Set a start time"
              clearLabel="Unschedule"
              bound="start"
              effect={startEffect}
              check={startCheck}
              {...cell}
            />
          </Flex.Box>
          {scheduled && endCell}
        </>
      )}
      {stage === "in_progress" && (
        <>
          <Flex.Box x align="center" gap="small">
            <Text.Text
              level={level}
              color={9}
              className={CSS.BE("range-timeline", "word")}
            >
              started
            </Text.Text>
            <Input.DateTime
              value={start}
              onChange={handleStart}
              anchors={startAnchors}
              aria-label={startName}
              bound="start"
              effect={startEffect}
              check={startCheck}
              {...cell}
            />
          </Flex.Box>
          {ended && endCell}
          <Flex.Box x align="center" gap="small">
            <Dot level={level} />
            <Input.TimeSpan
              value={0}
              onChange={handleSpan}
              elapsedSince={range.start.nanoseconds}
              {...cell}
            />
          </Flex.Box>
          {!ended && endCell}
        </>
      )}
      {stage === "completed" && (
        <>
          <Flex.Box x align="center" gap="small">
            <Text.Text
              level={level}
              color={9}
              className={CSS.BE("range-timeline", "word")}
            >
              started
            </Text.Text>
            <Input.DateTime
              value={start}
              onChange={handleStart}
              anchors={startAnchors}
              aria-label={startName}
              bound="start"
              effect={startEffect}
              check={startCheck}
              {...cell}
            />
          </Flex.Box>
          <Flex.Box x align="center" gap="small">
            <Text.Text
              level={level}
              color={9}
              className={CSS.BE("range-timeline", "word")}
            >
              ended
            </Text.Text>
            <Input.DateTime
              value={end}
              onChange={handleEnd}
              anchors={endAnchors}
              aria-label={endName}
              sharedDay={start}
              bound="end"
              effect={endEffect}
              check={endCheck}
              {...cell}
            />
          </Flex.Box>
          <Flex.Box x align="center" gap="small">
            <Dot level={level} />
            <Input.TimeSpan
              value={range.span.nanoseconds}
              onChange={handleSpan}
              {...cell}
            />
          </Flex.Box>
        </>
      )}
    </Flex.Box>
  );
};
