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
import type { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";

const path = deep.path<schematic.LineNodeConfig>();

const STROKE_WIDTH_INPUT_PROPS: Partial<Input.NumericProps> = {
  ...Form.STROKE_WIDTH_INPUT_PROPS,
  bounds: { lower: 1, upper: 20 },
};

export const LineForm = (): ReactElement => (
  <Base.Sections x>
    <Base.Section title="Appearance">
      <Label.NameField />
      <Form.ColorField path={path.strokeColor} label="Stroke" />
      <Base.NumericField
        path={path.strokeWidth}
        label="Stroke width"
        padHelpText={false}
        inputProps={STROKE_WIDTH_INPUT_PROPS}
      />
    </Base.Section>
  </Base.Sections>
);
