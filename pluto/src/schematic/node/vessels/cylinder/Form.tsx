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
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form } from "@/schematic/node/common/form";
import { Orientation } from "@/schematic/node/common/orientation";
import type { FormProps } from "@/schematic/node/spec";

const path = deep.path<schematic.CylinderNodeConfig>();
export const CylinderForm = ({ places }: FormProps): ReactElement => (
  <Base.Sections x>
    <Form.LabelSection places={places} />
    <Base.Section title="Appearance">
      <Form.ColorField path={path.strokeColor} label="Stroke" />
      <Form.FillField />
      <Orientation.Field path={path.orientation} />
    </Base.Section>
    <Base.Section title="Dimensions">
      <Base.NumericField
        path={path.dimensions.width}
        label="Width"
        inputProps={Form.DIMENSIONS_INPUT_PROPS}
      />
      <Base.NumericField
        path={path.dimensions.height}
        label="Height"
        inputProps={Form.DIMENSIONS_INPUT_PROPS}
      />
    </Base.Section>
  </Base.Sections>
);
