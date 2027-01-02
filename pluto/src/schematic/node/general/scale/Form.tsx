// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form } from "@/schematic/node/common/form";
import { Gauge } from "@/schematic/node/common/gauge";
import type { FormProps } from "@/schematic/node/spec";
import { Gauge as VisGauge } from "@/vis/gauge";

const path = deep.path<schematic.ScaleNodeConfig>();
const LENGTH_INPUT_PROPS = {
  ...Form.DIMENSIONS_INPUT_PROPS,
  bounds: { lower: 1, upper: 2000 },
};

export const ScaleForm = (props: FormProps): ReactElement => (
  <Gauge.Form {...props}>
    <Base.NumericField
      path={path.length}
      label="Length"
      padHelpText={false}
      inputProps={LENGTH_INPUT_PROPS}
    />
    <Form.NegatedSwitchField
      path={path.readoutHidden}
      label="Readout"
      padHelpText={false}
    />
    <Form.NegatedSwitchField
      path={path.scaleHidden}
      label="Scale"
      padHelpText={false}
      visible={VisGauge.takesNumbers(Base.useFieldValue(path.size))}
    />
  </Gauge.Form>
);
