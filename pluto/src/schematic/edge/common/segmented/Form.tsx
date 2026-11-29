// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/common/segmented/Segmented.css";

import type { color, schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { deep, type xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Variant } from "@/schematic/edge/registry";
import { Form as NodeForm } from "@/schematic/node/common/form";

const path = deep.path<{
  strokeColor?: color.Ref;
  strokeWidth: number;
  variant: Variant;
  bends: xy.XY[];
  segments: schematic.Segment[];
  label: schematic.EdgeLabel;
}>();

const LABEL_INPUT_PROPS: Partial<Input.TextProps> = { selectOnFocus: true };

/** Props for the input of a line's width. */
export const WIDTH_INPUT_PROPS: Partial<Input.NumericProps> = {
  dragScale: { y: 0.1, x: 0.02 },
  bounds: { lower: 1, upper: 20 },
  integer: true,
  endContent: "px",
};

export interface SelectVariantProps extends Omit<
  Select.SingleSimpleProps<Variant>,
  "children" | "resourceName"
> {}

/** Selects the type of a line. */
export const SelectVariant = (props: SelectVariantProps): ReactElement => (
  <Select.Simple<Variant>
    {...props}
    resourceName="line type"
    className={CSS.BE("schematic-edge-form", "type")}
  >
    <Select.Item itemKey="pipe">Pipe</Select.Item>
    <Select.Item itemKey="hose">Hose</Select.Item>
    <Select.Item itemKey="jacketed">Jacketed</Select.Item>
    <Select.Item itemKey="connection">Connection</Select.Item>
    <Select.Item itemKey="capillary">Capillary</Select.Item>
    <Select.Item itemKey="electric">Electric signal</Select.Item>
    <Select.Item itemKey="pneumatic">Pneumatic signal</Select.Item>
    <Select.Item itemKey="hydraulic">Hydraulic signal</Select.Item>
    <Select.Item itemKey="data">Data</Select.Item>
  </Select.Simple>
);

export interface RouteFieldProps {
  /** Whether a person drew or dragged any part of the path. Absent when mixed. */
  manual?: boolean;
}

/** Tells whether the router draws a line's path. */
export const RouteField = ({ manual }: RouteFieldProps): ReactElement => (
  <Input.Item label="Path" padHelpText={false}>
    <Text.Text level="p" className={CSS.BE("schematic-edge-form", "route")}>
      {manual == null ? "Mixed" : manual ? "Manual" : "Automatic"}
    </Text.Text>
  </Input.Item>
);

export interface ResetRouteProps {
  onClick: () => void;
}

/** Drops the drawn path of a line, so that the router draws it. */
export const ResetRoute = ({ onClick }: ResetRouteProps): ReactElement => (
  <Button.Button
    variant="text"
    size="small"
    onClick={onClick}
    tooltip="Let the router draw the path"
  >
    <Icon.Reset />
    Reset
  </Button.Button>
);

/** A section that holds the style of lines: their type, color, and width. Its controls
 * are as wide as a text field. */
export const StyleSection = ({
  className,
  ...rest
}: Base.SectionProps): ReactElement => (
  <Base.Section
    className={CSS.cls(CSS.BE("schematic-edge-form", "style"), className)}
    {...rest}
  />
);

const RouteSection = (): ReactElement => {
  const { set } = Base.useContext();
  const drawn = Base.useFieldValue(path.bends).length > 0;
  const dragged = Base.useFieldValue(path.segments).length > 0;
  const manual = drawn || dragged;
  const handleReset = () => {
    set(path.bends, []);
    set(path.segments, []);
  };
  return (
    <Base.Section
      title="Route"
      actions={manual && <ResetRoute onClick={handleReset} />}
    >
      <RouteField manual={manual} />
    </Base.Section>
  );
};

/** Edits a line: its type, color, and width, its label, and its path. */
export const Form = (): ReactElement => (
  <Base.Sections x>
    <StyleSection title="Style">
      <Base.Field path={path.variant} label="Type" padHelpText={false}>
        {(p) => <SelectVariant {...p} />}
      </Base.Field>
      <NodeForm.ColorField path={path.strokeColor} label="Color" />
      <Base.NumericField
        path={path.strokeWidth}
        label="Width"
        padHelpText={false}
        inputProps={WIDTH_INPUT_PROPS}
      />
    </StyleSection>
    <Base.Section title="Label">
      <Base.TextField
        path={path.label.text}
        label="Text"
        padHelpText={false}
        inputProps={LABEL_INPUT_PROPS}
      />
      <Base.Field path={path.label.level} label="Size" padHelpText={false}>
        {({ value, onChange }) => (
          <Select.Text.Level value={value} onChange={onChange} />
        )}
      </Base.Field>
    </Base.Section>
    <RouteSection />
  </Base.Sections>
);
