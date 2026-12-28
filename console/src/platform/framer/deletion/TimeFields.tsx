// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Ranger } from "@synnaxlabs/pluto";
import { type StringTimeStamp, TimeRange, TimeStamp } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Edge } from "@/platform/framer/deletion/layout";

const B = "delete-data";

type Kind = "all" | "before" | "range" | "between";

/** The time that a delete takes, as the fields hold it. Each kind keeps its values. */
export interface Time {
  /** Absent until the user chooses one. */
  kind?: Kind;
  before?: StringTimeStamp;
  range?: ranger.Key;
  start?: StringTimeStamp;
  end?: StringTimeStamp;
}

const parse = (time: StringTimeStamp): TimeStamp => new TimeStamp(BigInt(time));

const format = (time: TimeStamp): StringTimeStamp => time.valueOf().toString();

/** @returns the time to delete, or null while a value is missing. */
export const timeRangeOf = (
  { kind, before, start, end }: Time,
  range?: TimeRange,
): TimeRange | null => {
  if (kind === "all") return TimeRange.MAX;
  if (kind === "range") return range ?? null;
  if (kind === "before")
    return before == null ? null : new TimeRange(TimeStamp.MIN, parse(before));
  if (kind == null || start == null || end == null) return null;
  return new TimeRange(parse(start), parse(end));
};

/** @returns the fields after the timeline sets a time, or only one edge of it. */
export const withTimeRange = (
  time: Time,
  { start, end }: TimeRange,
  edge?: Edge,
): Time => {
  if (edge === "end" && (time.kind === "all" || time.kind === "before"))
    return { ...time, kind: "before", before: format(end) };
  return { ...time, kind: "between", start: format(start), end: format(end) };
};

const RANGE_DIALOG = {};

export interface TimeFieldsProps {
  value: Time;
  onChange: (value: Time) => void;
  disabled: boolean;
  /** Called with the edge whose field is under the pointer or has the focus. */
  onLight: (edge?: Edge) => void;
}

export const TimeFields = ({
  value,
  onChange,
  disabled,
  onLight,
}: TimeFieldsProps): ReactElement => {
  const { kind, before, range, start, end } = value;
  const set = (next: Partial<Time>): void => onChange({ ...value, ...next });
  return (
    <Flex.Box x align="center" className={CSS.BE(B, "bar")}>
      <Text.Text color={9} className={CSS.BE(B, "label")}>
        Time
      </Text.Text>
      <Select.Buttons<Kind>
        value={kind}
        onChange={(next: Kind) => set({ kind: next })}
        disabled={disabled}
      >
        <Select.Item<Kind> itemKey="all">All time</Select.Item>
        <Select.Item<Kind> itemKey="before">Before</Select.Item>
        <Select.Item<Kind> itemKey="range">In a range</Select.Item>
        <Select.Item<Kind> itemKey="between">Between</Select.Item>
      </Select.Buttons>
      {kind === "before" && (
        <EdgeField edge="end" onLight={onLight}>
          <Input.DateTime
            value={before}
            onChange={(next) => set({ before: next })}
            bound="end"
            placeholder="Set a date"
            className={CSS.BE(B, "field")}
          />
        </EdgeField>
      )}
      {kind === "range" && (
        <Ranger.Select
          variant="connected"
          dialogProps={RANGE_DIALOG}
          value={range}
          onChange={(next: ranger.Key) => set({ range: next })}
          className={CSS.BE(B, "picker")}
        />
      )}
      {kind === "between" && (
        <>
          <EdgeField edge="start" onLight={onLight}>
            <Input.DateTime
              value={start}
              onChange={(next) => set({ start: next })}
              bound="start"
              anchors={{ end }}
              placeholder="Set a start time"
              className={CSS.BE(B, "field")}
            />
          </EdgeField>
          <EdgeField edge="end" onLight={onLight}>
            <Input.DateTime
              value={end}
              onChange={(next) => set({ end: next })}
              bound="end"
              anchors={{ start }}
              placeholder="Set an end time"
              className={CSS.BE(B, "field")}
            />
          </EdgeField>
        </>
      )}
    </Flex.Box>
  );
};

interface EdgeFieldProps extends PropsWithChildren {
  edge: Edge;
  onLight: (edge?: Edge) => void;
}

/** A field with the mark of the handle that it moves on the timeline. */
const EdgeField = ({ edge, onLight, children }: EdgeFieldProps): ReactElement => (
  <div
    className={CSS.BE(B, "edge")}
    onPointerEnter={() => onLight(edge)}
    onPointerLeave={() => onLight(undefined)}
    onFocus={() => onLight(edge)}
    onBlur={() => onLight(undefined)}
  >
    {children}
  </div>
);
