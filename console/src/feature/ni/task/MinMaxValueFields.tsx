// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Bounds } from "@synnaxlabs/lyra/bounds";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import type { closedBounds, deep } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import { Task } from "@/platform/task";

type Range = closedBounds.ClosedBounds;

interface Held extends Range {
  /** The path of the minimum value the range was typed for. */
  at: string;
  /** The stored range when the hold started. */
  stored: Range;
}

const MESSAGE = "Minimum value must be less than maximum value";

export interface MinMaxValueFieldsProps {
  path: deep.Path<{ range: Range }>;
  units?: string;
  /** The mathjs unit of the range, when it converts. */
  unit?: string;
  /** The ranges that the device takes. When not empty, a select also picks one. */
  ranges?: Range[];
}

/**
 * Edits a channel's range. The Core refuses a range whose minimum is not below its
 * maximum, so the fields hold such a range with an error and save nothing until the
 * range is valid again. A held range stops a deploy. Leaving the channel, or a change
 * to the stored range, drops the held range.
 */
export const MinMaxValueFields = ({
  path,
  units,
  unit,
  ranges = [],
}: MinMaxValueFieldsProps) => {
  const ctx = Form.useContext();
  const lowerPath = path.range.lower;
  const upperPath = path.range.upper;
  const { value: lower, status: lowerState } = Form.useFieldState(lowerPath);
  const { value: upper, status: upperState } = Form.useFieldState(upperPath);
  Form.useStatusDisplay(lowerPath);
  Form.useStatusDisplay(upperPath);
  const lowerStatus = Status.removeVariants(lowerState.variant, "success");
  const upperStatus = Status.removeVariants(upperState.variant, "success");
  const problem = lowerStatus == null ? upperState : lowerState;
  const at = String(lowerPath);
  const [held, setHeld] = useState<Held>();
  const stale =
    held != null &&
    (held.at !== at || held.stored.lower !== lower || held.stored.upper !== upper);
  if (stale) setHeld(undefined);
  const holding = held != null && !stale;
  const shown: Range = holding ? held : { lower, upper };

  Task.useFlushFirst(async () => !holding);

  useEffect(() => {
    if (!holding) return;
    ctx.setStatus(lowerPath, { variant: "error", message: MESSAGE });
    // A check can replace the hold's error once the range saves, so only the hold's
    // own error is cleared.
    return () => {
      if (ctx.get(lowerPath, { optional: true })?.status.message === MESSAGE)
        ctx.clearStatus(lowerPath);
    };
  }, [ctx, holding, lowerPath]);

  const handleChange = (key: keyof Range) => (value: number) => {
    const next: Range = { lower: shown.lower, upper: shown.upper, [key]: value };
    if (next.lower >= next.upper) {
      setHeld({ ...next, at, stored: { lower, upper } });
      return;
    }
    setHeld(undefined);
    // A held range can differ from the stored one at both ends.
    ctx.set(path.range, next);
  };

  const handlePick = (next: Range) => {
    setHeld(undefined);
    ctx.set(path.range, next);
  };

  return (
    <Input.Item label="Range" status={problem.variant} helpText={problem.message}>
      <Flex.Box x gap="small">
        {ranges.length > 0 && (
          <Bounds.Select
            data={ranges}
            value={shown}
            onChange={handlePick}
            units={units}
            resourceName="range"
          />
        )}
        <Input.Numeric
          value={shown.lower}
          onChange={handleChange("lower")}
          preview={ctx.mode === "preview"}
          status={lowerStatus}
          aria-invalid={lowerStatus === "error"}
          endContent={units}
          unit={unit}
          grow
          aria-label="Minimum value"
        />
        <Input.Numeric
          value={shown.upper}
          onChange={handleChange("upper")}
          preview={ctx.mode === "preview"}
          status={upperStatus}
          aria-invalid={upperStatus === "error"}
          endContent={units}
          unit={unit}
          grow
          aria-label="Maximum value"
        />
      </Flex.Box>
    </Input.Item>
  );
};
