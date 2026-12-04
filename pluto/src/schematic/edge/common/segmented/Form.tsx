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
import type { ReactElement, ReactNode } from "react";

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

export interface RouteSectionProps {
  /** Whether a person drew or dragged any part of the path. Absent when mixed. */
  manual?: boolean;
  /** Called when the person resets the path so that the router draws it. */
  onReset: () => void;
  /** Shown in the header before the reset button. */
  note?: ReactNode;
}

/** Tells whether the router draws the path of one or more lines, and resets it. */
export const RouteSection = ({
  manual,
  onReset,
  note,
}: RouteSectionProps): ReactElement => (
  <Base.Section
    title="Route"
    actions={
      <>
        {note}
        {manual !== false && (
          <Button.Button
            variant="text"
            size="small"
            onClick={onReset}
            tooltip="Let the router draw the path"
          >
            <Icon.Reset />
            Reset
          </Button.Button>
        )}
      </>
    }
  >
    <Input.Item label="Path" padHelpText={false}>
      <Text.Text level="p" className={CSS.BE("schematic-edge-form", "route")}>
        {manual == null ? "Mixed" : manual ? "Manual" : "Automatic"}
      </Text.Text>
    </Input.Item>
  </Base.Section>
);

const Route = (): ReactElement => {
  const { set } = Base.useContext();
  const drawn = Base.useFieldValue(path.bends).length > 0;
  const dragged = Base.useFieldValue(path.segments).length > 0;
  const handleReset = () => {
    set(path.bends, []);
    set(path.segments, []);
  };
  return <RouteSection manual={drawn || dragged} onReset={handleReset} />;
};

/** Edits a line: its type, color, and width, its label, and its path. */
export const Form = (): ReactElement => (
  <Base.Sections x>
    <Base.Section title="Style">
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
    </Base.Section>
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
    <Route />
  </Base.Sections>
);
