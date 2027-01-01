// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Readout } from "@/vis/readout";

interface Config {
  commandChannel: channel.Key;
  units: string;
  step?: number;
}

const path = deep.path<Config>();

/**
 * Edits how much one press of a step button changes a setpoint. While the field is
 * empty, the setpoint has no step buttons.
 */
export const StepField = (): ReactElement => {
  const commandChannel = Form.useFieldValue(path.commandChannel);
  const units = Form.useFieldValue(path.units);
  const { unit } = Readout.useUnit(commandChannel, units);
  return (
    <Form.Field<number | undefined> path={path.step} label="Step" padHelpText={false}>
      {({ value, onChange }) => (
        <Input.Numeric
          value={value}
          // The two buttons give the step its sign.
          onChange={(step) => onChange(step === 0 ? undefined : Math.abs(step))}
          onClear={() => onChange(undefined)}
          placeholder="None"
          endContent={unit === "" ? undefined : unit}
          showDragHandle={false}
        />
      )}
    </Form.Field>
  );
};
