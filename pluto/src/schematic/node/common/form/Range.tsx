// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/form/Range.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { bounds, type deep } from "@synnaxlabs/x";
import { type ReactElement, useId, useState } from "react";

import { CSS } from "@/css";

type Edge = keyof bounds.Bounds;

interface Held {
  typed: bounds.Bounds;
  /** The stored range when the hold started. */
  stored: bounds.Bounds;
}

const INVALID = "The range must start below its end";

export interface RangeInputProps {
  /** Names the range in the labels of its inputs. */
  label: string;
  value: bounds.Bounds;
  onChange: (next: bounds.Bounds) => void;
  /** Accepts a start at or above the end, such as the bounds of an inverted gauge. */
  unordered?: boolean;
}

/**
 * Edits a range as its start and end, with the end under the start in a column too
 * narrow for both. Unless unordered, the input holds a range whose start is not below
 * its end with an error and saves nothing until it is valid. A change to the stored
 * range drops the held one.
 */
export const RangeInput = ({
  label,
  value,
  onChange,
  unordered = false,
}: RangeInputProps): ReactElement => {
  const errorID = useId();
  const [held, setHeld] = useState<Held>();
  const stale = held != null && !bounds.equals(held.stored, value);
  if (stale) setHeld(undefined);
  const holding = held != null && !stale;
  const shown = holding ? held.typed : value;
  const handleChange = (edge: Edge) => (v: number) => {
    const next = { ...shown, [edge]: v };
    if (!unordered && next.lower >= next.upper)
      return setHeld({ typed: next, stored: value });
    setHeld(undefined);
    onChange(next);
  };
  const statusProps: Pick<
    Input.NumericProps,
    "status" | "aria-invalid" | "aria-describedby"
  > = holding
    ? { status: "error", "aria-invalid": true, "aria-describedby": errorID }
    : {};
  return (
    <Flex.Box y gap="tiny">
      <Flex.Box x align="center" gap="small" wrap className={CSS.B("range-input")}>
        <Input.Numeric
          aria-label={`${label} start`}
          value={shown.lower}
          onChange={handleChange("lower")}
          {...statusProps}
        />
        <Text.Text level="small" color={9} className={CSS.BE("range-input", "to")}>
          to
        </Text.Text>
        <Input.Numeric
          aria-label={`${label} end`}
          value={shown.upper}
          onChange={handleChange("upper")}
          {...statusProps}
        />
      </Flex.Box>
      {holding && (
        <Input.HelpText id={errorID} variant="error" overflow="wrap">
          {INVALID}
        </Input.HelpText>
      )}
    </Flex.Box>
  );
};

export interface RangeFieldProps {
  /** Path to the range within the config of the node. */
  path: deep.Target<bounds.Bounds>;
  /** Accepts a start at or above the end; see {@link RangeInputProps.unordered}. */
  unordered?: boolean;
}

/**
 * The {@link RangeInput} of the range at the path. It has no label: place it in a
 * section titled "Range".
 */
export const RangeField = ({ path, unordered }: RangeFieldProps): ReactElement => {
  const { value, onChange } = Form.useField(path);
  return (
    <RangeInput label="Range" value={value} onChange={onChange} unordered={unordered} />
  );
};
