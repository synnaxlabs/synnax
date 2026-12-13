// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type closedBounds, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Select as Base } from "@/select";

/** Props for {@link Select}. */
export interface SelectProps extends Omit<
  Base.SingleSimpleProps<string>,
  "value" | "onChange" | "children" | "allowNone" | "resourceName"
> {
  /** The bounds to pick from. */
  data: closedBounds.ClosedBounds[];
  /** The picked bounds. A value whose ends match none of `data` shows "Custom". */
  value: closedBounds.ClosedBounds;
  onChange: (next: closedBounds.ClosedBounds) => void;
  /** Shown after the numbers, such as a unit. */
  units?: string;
  /** Singular name of what the bounds are. Defaults to "bounds". */
  resourceName?: string;
}

const toKey = ({ lower, upper }: closedBounds.ClosedBounds): string =>
  `${lower}:${upper}`;

/**
 * @returns "±10 V" for bounds symmetric about zero with the lower end first, and "0 to
 * 5 V" or "10 to -10 V" for others.
 */
export const format = (
  { lower, upper }: closedBounds.ClosedBounds,
  units?: string,
): string => {
  const text = lower === -upper && upper > 0 ? `±${upper}` : `${lower} to ${upper}`;
  return primitive.isNonZero(units) ? `${text} ${units}` : text;
};

/**
 * A dropdown that picks one of a list of bounds, such as the input bounds that a device
 * supports.
 *
 * @example
 * <Bounds.Select data={options} value={{ lower: min, upper: max }} onChange={set} />
 */
export const Select = ({
  data,
  value,
  onChange,
  units,
  resourceName = "bounds",
  triggerProps,
  ...rest
}: SelectProps): ReactElement => {
  const options = [...new Map(data.map((b) => [toKey(b), b])).values()];
  const picked = options.find((b) => toKey(b) === toKey(value));
  const handleChange = (key: string | null) => {
    const next = options.find((b) => toKey(b) === key);
    if (next != null) onChange(next);
  };
  return (
    <Base.Simple<string>
      searchHidden
      resourceName={resourceName}
      value={picked == null ? undefined : toKey(picked)}
      onChange={handleChange}
      // The label is a few characters, so the select keeps its width beside fields that
      // grow.
      shrink={0}
      triggerProps={{ placeholder: "Custom", ...triggerProps }}
      {...rest}
    >
      {options.map((b) => (
        <Base.Item key={toKey(b)} itemKey={toKey(b)}>
          {format(b, units)}
        </Base.Item>
      ))}
    </Base.Simple>
  );
};
