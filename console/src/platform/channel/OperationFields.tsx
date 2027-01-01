// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, TimeSpan } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

const BOOLEAN_QUERY: Channel.ListQuery = {
  where: { dataType: { eq: DataType.BOOLEAN } },
};

/** The operations of a calculation, by the names the user sees. */
export const OPERATION_NAMES = {
  none: "None",
  min: "Min",
  max: "Max",
  avg: "Average",
  derivative: "Derivative",
} as const;

export type OperationType = keyof typeof OPERATION_NAMES;

/** @returns whether an operation keeps a value that a window or a channel resets. */
export const resets = (type: OperationType | null): boolean =>
  type === "min" || type === "max" || type === "avg";

export const WINDOW_HELP =
  "Resets the value after this duration. Zero disables the reset.";

export const RESET_HELP =
  "Resets the calculation when this boolean channel is triggered";

export const SelectOperation = (
  props: Input.Control<OperationType> & Pick<Select.ButtonsProps, "wrap">,
): ReactElement => (
  <Select.Buttons {...props}>
    {Object.entries(OPERATION_NAMES).map(([key, name]) => (
      <Select.Item key={key} itemKey={key}>
        {name}
      </Select.Item>
    ))}
  </Select.Buttons>
);

export const WindowInput = ({
  value,
  onChange,
}: Input.Control<TimeSpan>): ReactElement => (
  <Input.TimeSpan
    inline
    value={Number(new TimeSpan(value).valueOf())}
    onChange={(ns) => onChange(new TimeSpan(ns))}
  />
);

export const SelectReset = ({
  value,
  onChange,
  ...rest
}: Input.Control<channel.Key | undefined> &
  Pick<Channel.SelectSingleProps, "grow" | "triggerProps">): ReactElement => (
  <Channel.SelectSingle
    value={value}
    onChange={(v: channel.Key | null | undefined) => onChange(v ?? undefined)}
    query={BOOLEAN_QUERY}
    allowNone
    {...rest}
  />
);
