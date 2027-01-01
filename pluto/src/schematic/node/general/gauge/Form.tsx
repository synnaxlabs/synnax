// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Gauge } from "@/schematic/node/common/gauge";
import type { FormProps } from "@/schematic/node/spec";
import { Gauge as VisGauge } from "@/vis/gauge";

const path = deep.path<schematic.GaugeNodeConfig>();

const SHAPES: { key: schematic.GaugeShape; name: string }[] = [
  { key: "half", name: "180°" },
  { key: "two_thirds", name: "240°" },
  { key: "three_quarters", name: "270°" },
];

const ShapeField = (): ReactElement => (
  <Base.Field<schematic.GaugeShape> path={path.shape} padHelpText={false}>
    {({ value, onChange }) => (
      <Select.Buttons value={value} onChange={onChange}>
        {SHAPES.map(({ key, name }) => (
          <Select.Item key={key} itemKey={key}>
            {name}
          </Select.Item>
        ))}
      </Select.Buttons>
    )}
  </Base.Field>
);

export const GaugeForm = (props: FormProps): ReactElement => (
  <Gauge.GaugeForm {...props}>
    <ShapeField />
    <Base.SwitchField
      path={path.scaleVisible}
      label="Scale"
      padHelpText={false}
      visible={VisGauge.takesNumbers(Base.useFieldValue(path.size))}
    />
  </Gauge.GaugeForm>
);
