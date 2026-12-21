// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { type CrudeTimeSpan, type deep, TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";

export interface CycleFieldProps<V extends CrudeTimeSpan> {
  /** The path of the span in the form. */
  path: deep.Target<V | undefined>;
  label: string;
  /** Shows while the form holds no span. */
  placeholder: string;
  /** @returns the value that the form stores for span. */
  toValue: (span: TimeSpan) => V;
}

// A form that holds a payload as the Core sends it holds a span as a decimal string.
const spanOf = (value: CrudeTimeSpan | string): TimeSpan =>
  new TimeSpan(typeof value === "string" ? BigInt(value) : value);

/**
 * A span of time of a message at path, such as how often it is sent. A number typed
 * alone is in milliseconds, and clearing the input removes the span. It refuses a span
 * under 1ns or past the largest time span.
 */
export const CycleField = <V extends CrudeTimeSpan>({
  path,
  label,
  placeholder,
  toValue,
}: CycleFieldProps<V>): ReactElement => {
  const { set, remove, mode } = PForm.useContext();
  const state = PForm.useFieldState<CrudeTimeSpan | string | undefined>(path, {
    optional: true,
  });
  const check = (span: TimeSpan): string | null => {
    if (span.lessThan(TimeSpan.NANOSECOND)) return `${label} must be 1ns or more`;
    if (span.greaterThan(TimeSpan.MAX)) return `${label} is too long`;
    return null;
  };
  return (
    <Input.Item
      label={label}
      padHelpText
      helpText={state?.status.message}
      status={state?.status.variant}
    >
      <Input.TimeSpan
        inline
        unit={TimeSpan.MILLISECOND}
        precision={TimeSpan.NANOSECOND}
        value={state?.value == null ? undefined : Number(spanOf(state.value).valueOf())}
        onChange={(ns) => set(path, toValue(new TimeSpan(ns)))}
        onClear={() => remove(path)}
        check={check}
        placeholder={placeholder}
        aria-label={label}
        preview={mode === "preview"}
      />
    </Input.Item>
  );
};
