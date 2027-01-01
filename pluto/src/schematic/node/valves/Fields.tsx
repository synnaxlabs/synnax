// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  bodiesFor,
  GRID_ACTUATORS,
  GRID_BODIES,
  type Pair,
} from "@/schematic/node/valves/symbols";

interface PartSelectProps<K extends string> {
  /** The name that each option shows. */
  names: Record<K, string>;
  /** The parts that a person can pick, in order. */
  options: K[];
  /** The part of each valve. */
  values: K[];
  onChange: (value: K) => void;
  resourceName: string;
}

// PartSelect marks no option and shows Mixed when the parts of the valves differ. With
// no option to pick, it is disabled.
const PartSelect = <K extends string>({
  names,
  options,
  values,
  onChange,
  resourceName,
}: PartSelectProps<K>): ReactElement => {
  const mixed = values.some((v) => v !== values[0]);
  return (
    <Select.Simple<K>
      resourceName={resourceName}
      allowNone={false}
      disabled={options.length === 0}
      value={mixed ? undefined : values[0]}
      onChange={onChange}
      triggerProps={mixed ? { placeholder: "Mixed" } : undefined}
    >
      {options.map((key) => (
        <Select.Item<K> key={key} itemKey={key}>
          {names[key]}
        </Select.Item>
      ))}
    </Select.Simple>
  );
};

export interface FieldsProps {
  /** The body and the actuator of each valve that the fields edit. */
  pairs: Pair[];
  /** Called with the part that a person picks, which each valve takes. */
  onChange: (change: Partial<Pair>) => void;
}

/**
 * Fields picks the body and the actuator of valves of the grid. Body offers only the
 * bodies with the same ports as every valve, so a pick never moves a pipe.
 */
export const Fields = ({ pairs, onChange }: FieldsProps): ReactElement => (
  <>
    <Input.Item label="Body" align="start" padHelpText={false}>
      <PartSelect
        names={GRID_BODIES}
        options={bodiesFor(pairs)}
        values={pairs.map((p) => p.body)}
        onChange={(body) => onChange({ body })}
        resourceName="body"
      />
    </Input.Item>
    <Input.Item label="Actuator" align="start" padHelpText={false}>
      <PartSelect
        names={GRID_ACTUATORS}
        options={record.keys(GRID_ACTUATORS)}
        values={pairs.map((p) => p.actuator)}
        onChange={(actuator) => onChange({ actuator })}
        resourceName="actuator"
      />
    </Input.Item>
  </>
);
