// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep, type direction, location, notation, strings } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { Channel } from "@/channel";
import { Notation } from "@/notation";
import { Form as NodeForm } from "@/schematic/node/common/form";
import type { Config } from "@/schematic/node/common/scale/config";
import type { ColorFallback, ColorFallbacks } from "@/schematic/node/spec";
import { Text } from "@/text";
import { Unit } from "@/unit";
import { Scale } from "@/vis/scale";
import { Staleness } from "@/vis/staleness";

const root = deep.path<Config>();

export const colorFallbacks = {
  textColor: Scale.textColorFallback,
} satisfies ColorFallbacks;

const WINDOW_SIZE_INPUT_PROPS: Partial<Input.NumericProps> = {
  bounds: { lower: 1, upper: 100 },
  integer: true,
};

const PrecisionNumeric = ({
  value,
  onChange,
}: Input.Control<number | undefined>): ReactElement => (
  <Input.Numeric
    value={value ?? 2}
    onChange={onChange}
    integer
    bounds={notation.PRECISION_BOUNDS}
  />
);

const PrecisionInput = Component.renderProp(PrecisionNumeric);

const NotationSelectInput = ({
  value,
  onChange,
}: Input.Control<notation.Notation>): ReactElement => (
  <Notation.Select value={value} onChange={onChange} />
);

const NotationSelect = Component.renderProp(NotationSelectInput);

const SIDES: readonly location.Outer[] = [
  ...location.Y_LOCATIONS,
  ...location.X_LOCATIONS,
];

interface SideFieldProps {
  path: deep.Target<location.Outer>;
  label: string;
  /** The sides to offer. A symbol with a fixed axis offers only the two it can use. */
  sides: readonly location.Outer[];
}

// A field on the other axis takes the side facing the same way as the default.
const SideField = ({ path, label, sides }: SideFieldProps): ReactElement => (
  <Form.Field path={path} label={label} padHelpText={false}>
    {({ value, onChange }) => (
      <Select.Buttons value={value} onChange={onChange}>
        {sides.map((side) => (
          <Select.Item key={side} itemKey={side}>
            {strings.capitalize(side)}
          </Select.Item>
        ))}
      </Select.Buttons>
    )}
  </Form.Field>
);

export interface TelemFormProps {
  /** When true, the channel can be cleared, which unbinds the scale. */
  allowNone?: boolean;
}

/** TelemForm renders telemetry sections; place it inside `Form.Sections`. */
export const TelemForm = ({ allowNone = false }: TelemFormProps): ReactElement => {
  const { set } = Form.useContext();
  const { value, onChange } = Form.useField(root);
  const { channel } = value;
  const handleChannelChange = (key: channel.Key | null): void =>
    set(root.channel, key ?? 0);
  return (
    <>
      <Form.Section title="Source">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            value={channel}
            onChange={handleChannelChange}
            allowNone={allowNone}
          />
        </Input.Item>
        <Form.NumericField
          path={root.rollingAverage}
          label="Averaging window"
          padHelpText={false}
          inputProps={WINDOW_SIZE_INPUT_PROPS}
        />
      </Form.Section>
      <Form.Section title="Range">
        <NodeForm.RangeField path={root.bounds} unordered />
      </Form.Section>
      <Form.Section title="Format">
        <Form.Field path={root.notation} label="Notation" padHelpText={false}>
          {NotationSelect}
        </Form.Field>
        <Form.Field path={root.precision} label="Precision" padHelpText={false}>
          {PrecisionInput}
        </Form.Field>
        <Unit.Field channel={channel} settings={value} onChange={onChange} />
      </Form.Section>
      <Form.Section title="Staleness">
        <Staleness.TimeoutField />
      </Form.Section>
    </>
  );
};

export interface DisplayFieldsProps extends PropsWithChildren {
  /** The axis the bar fills along, which the ticks must sit clear of. */
  axis?: direction.Direction;
}

/**
 * Which parts of the scale are drawn, and the sides the ticks and readout sit on. The
 * children are the value and scale switches, which each symbol stores its own way.
 */
export const DisplayFields = ({
  axis = "y",
  children,
}: DisplayFieldsProps): ReactElement => (
  <>
    <NodeForm.NegatedSwitchField
      path={root.levelHidden}
      label="Fill"
      padHelpText={false}
    />
    {children}
    <SideField path={root.caretSide} label="Value side" sides={SIDES} />
    <SideField
      path={root.side}
      label="Scale side"
      sides={axis === "y" ? location.X_LOCATIONS : location.Y_LOCATIONS}
    />
  </>
);

export interface StyleFieldsProps {
  /** The color of a level that has none. Defaults to the first series color. */
  levelFallback?: ColorFallback;
}

/** Colors of the level and the axis, and the text style and color of the labels. */
export const StyleFields = ({
  levelFallback = Scale.levelColorFallback,
}: StyleFieldsProps): ReactElement => (
  <>
    <NodeForm.ColorField
      path={root.levelColor}
      label="Level"
      fallback={levelFallback}
    />
    <NodeForm.ColorField
      path={root.axisColor}
      label="Axis"
      fallback={Scale.axisColorFallback}
    />
    <Text.FormFields
      name="Text"
      path={root}
      fallback={colorFallbacks.textColor(Theming.use())}
    />
  </>
);
