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
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeRange, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { MARKS } from "@/platform/framer/download/marks";
import { closed, type Kind, type Time } from "@/platform/framer/download/time";
import type { Edge } from "@/platform/framer/time/edges";
import { EdgeField, Fields, RangeField } from "@/platform/framer/time/Fields";

const B = "download";

const PRESETS = [
  TimeSpan.minutes(1),
  TimeSpan.minutes(15),
  TimeSpan.HOUR,
  TimeSpan.hours(8),
  TimeSpan.DAY,
];

export interface TimeFieldsProps {
  value: Time;
  onChange: (value: Time) => void;
  /** The time that "Between" starts from when it has none yet. */
  shown: TimeRange;
  now: TimeStamp;
  /** Called with the edge whose field is under the pointer or has the focus. */
  onLight: (edge?: Edge) => void;
}

export const TimeFields = ({
  value,
  onChange,
  shown,
  now,
  onLight,
}: TimeFieldsProps): ReactElement => {
  const { kind, last, ranges, between } = value;
  const set = (next: Partial<Time>): void => onChange({ ...value, ...next });
  const handleKind = (next: Kind): void =>
    set({
      kind: next,
      between: next === "between" && between.length === 0 ? [shown] : between,
    });
  return (
    <Fields>
      <Select.Buttons<Kind> value={kind} onChange={handleKind}>
        <Select.Item<Kind> itemKey="last">Last</Select.Item>
        <Select.Item<Kind> itemKey="range">In a range</Select.Item>
        <Select.Item<Kind> itemKey="between">Between</Select.Item>
        <Select.Item<Kind> itemKey="all">All time</Select.Item>
      </Select.Buttons>
      {kind === "last" && (
        <LastField value={last} onChange={(next) => set({ last: next })} />
      )}
      {kind === "range" &&
        (ranges.length > 1 ? (
          <Text.Text weight={450}>{ranges.length} ranges</Text.Text>
        ) : (
          <RangeField
            value={ranges.at(0)}
            onChange={(next: ranger.Key) => set({ ranges: [next] })}
          />
        ))}
      {kind === "between" &&
        (between.length > 1 ? (
          <Text.Text weight={450}>{between.length} times</Text.Text>
        ) : (
          <BetweenFields
            value={between[0]}
            onChange={(next) => set({ between: [next] })}
            now={now}
            onLight={onLight}
          />
        ))}
    </Fields>
  );
};

interface LastFieldProps {
  value: TimeSpan;
  onChange: (value: TimeSpan) => void;
}

const checkLast = (span: TimeSpan): string | null =>
  span.greaterThan(TimeSpan.ZERO) ? null : "Must be longer than 0s";

const LastField = ({ value, onChange }: LastFieldProps): ReactElement => {
  const nanoseconds = Number(value.valueOf());
  const isPreset = PRESETS.some((preset) => preset.equals(value));
  const handleChange = (next: number | null): void => {
    if (next != null) onChange(new TimeSpan(next));
  };
  return (
    <Flex.Box x align="center" gap="medium">
      <Select.Buttons<number>
        allowNone
        value={isPreset ? nanoseconds : undefined}
        onChange={handleChange}
      >
        {PRESETS.map((preset) => {
          const key = Number(preset.valueOf());
          return (
            <Select.Item<number> key={key} itemKey={key}>
              {preset.toString()}
            </Select.Item>
          );
        })}
      </Select.Buttons>
      <Input.TimeSpan
        value={isPreset ? undefined : nanoseconds}
        onChange={handleChange}
        placeholder="Other"
        unit={TimeSpan.MINUTE}
        check={checkLast}
        className={CSS.BE(B, "last")}
      />
    </Flex.Box>
  );
};

interface BetweenFieldsProps extends Pick<TimeFieldsProps, "now" | "onLight"> {
  value: TimeRange;
  onChange: (value: TimeRange) => void;
}

const BetweenFields = ({
  value,
  onChange,
  now,
  onLight,
}: BetweenFieldsProps): ReactElement => {
  const { start, end } = closed(value, now);
  const edge = { color: MARKS.chosen.color, onLight };
  return (
    <>
      <EdgeField
        edge="start"
        value={start.valueOf().toString()}
        // An open end stays open.
        onChange={(next) => onChange(new TimeRange(BigInt(next), value.end))}
        other={end.valueOf().toString()}
        placeholder="Set a start time"
        {...edge}
      />
      <EdgeField
        edge="end"
        value={end.valueOf().toString()}
        onChange={(next) => onChange(new TimeRange(start, BigInt(next)))}
        other={start.valueOf().toString()}
        placeholder="Set an end time"
        {...edge}
      />
    </>
  );
};
