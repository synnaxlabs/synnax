// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/common/segmented/Segmented.css";

import type { color } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as Base } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import type { Variant } from "@/schematic/edge/registry";

const path = deep.path<{
  strokeColor?: color.Ref;
  strokeWidth: number;
  variant: Variant;
}>();

const SELECT_STYLE: CSSProperties = { width: "25rem" };

const STROKE_WIDTH_INPUT_PROPS: Partial<Input.NumericProps> = {
  dragScale: { y: 0.1, x: 0.02 },
  bounds: { lower: 1, upper: 20 },
  integer: true,
  endContent: "px",
};

interface SelectVariantProps extends Omit<
  Select.SingleSimpleProps<Variant>,
  "children" | "resourceName"
> {}

const SelectVariant = (props: SelectVariantProps): ReactElement => (
  <Select.Simple<Variant> {...props} resourceName="edge type" style={SELECT_STYLE}>
    <Select.Item itemKey="pipe">Pipe</Select.Item>
    <Select.Item itemKey="hose">Hose</Select.Item>
    <Select.Item itemKey="jacketed">Jacketed</Select.Item>
    <Select.Item itemKey="connection">Connection</Select.Item>
    <Select.Item itemKey="capillary">Capillary</Select.Item>
    <Select.Item itemKey="electric">Electrical</Select.Item>
    <Select.Item itemKey="hydraulic">Hydraulic</Select.Item>
    <Select.Item itemKey="pneumatic">Pneumatic</Select.Item>
    <Select.Item itemKey="data">Data</Select.Item>
  </Select.Simple>
);

export const Form = (): ReactElement => {
  const theme = Theming.use();
  return (
    <Flex.Box className={CSS.B("schematic-edge-form")} align="start" x>
      <Color.Field
        path={path.strokeColor}
        label="Stroke"
        fallback={theme.colors.gray.l11}
      />
      <Base.NumericField
        path={path.strokeWidth}
        label="Stroke width"
        padHelpText={false}
        inputProps={STROKE_WIDTH_INPUT_PROPS}
      />
      <Base.Field path={path.variant} label="Variant" padHelpText={false}>
        {(p) => <SelectVariant {...p} />}
      </Base.Field>
    </Flex.Box>
  );
};
