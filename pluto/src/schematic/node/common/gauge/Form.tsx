// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { color, deep } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Form as NodeForm } from "@/schematic/node/common/form";
import type { Config } from "@/schematic/node/common/gauge/Gauge";
import type { ColorFallbacks, FormProps as NodeFormProps } from "@/schematic/node/spec";
import { Properties } from "@/vis/properties";
import { Readout } from "@/vis/readout";

const path = deep.path<Config>();

export const colorFallbacks = {
  // The quiet fill of a value with no color.
  barColor: (t) => t.colors.gray.l9,
} satisfies ColorFallbacks;

const WIDTH_INPUT_PROPS: Partial<Input.NumericProps> = {
  bounds: { lower: 1, upper: 50 },
  dragScale: { x: 0.1, y: 0.1 },
  endContent: "px",
  integer: true,
};

const NOTE = "6e63e43e-025b-432c-97ff-b6c4ec14578a";
const HEADING = "d0db7361-03b0-458d-9949-a09db6eee12a";

// The built-in text style of the name at each size.
const NAME_STYLES: Record<Component.Size, string | undefined> = {
  tiny: NOTE,
  small: NOTE,
  medium: undefined,
  large: HEADING,
  huge: HEADING,
};

const nameStyleOf = (size: Component.Size): schematic.LabelConfig["textStyle"] => {
  const key = NAME_STYLES[size];
  return key == null
    ? schematic.labelConfigZ.parse({}).textStyle
    : { type: "named", key };
};

// The name grows with the symbol until a person picks a style for it.
const SizeField = (): ReactElement => {
  const handleChange = (
    next: Component.Size,
    { get, set }: Base.ContextValue,
  ): void => {
    const last = nameStyleOf(get(path.size).value);
    if (deep.equal(get(path.label.textStyle).value, last))
      set(path.label.textStyle, nameStyleOf(next));
  };
  return <NodeForm.SizeField onChange={handleChange} />;
};

// Each track has its own width, so a width shows only while its track does.
const WidthFields = (): ReactElement => {
  const banded = Base.useFieldValue(path.redline.bands).length > 0;
  const barColor = Base.useFieldValue(path.barColor, { optional: true }) ?? undefined;
  const [c] = Color.useValues([barColor]);
  const colored = c != null && color.opacity(c) > 0;
  return (
    <>
      <NodeForm.AutoWidthField
        path={path.barWidth}
        label="Bar width"
        visible={colored || !banded}
        inputProps={WIDTH_INPUT_PROPS}
      />
      <NodeForm.AutoWidthField
        path={path.redlineWidth}
        label="Redline width"
        visible={banded}
        inputProps={WIDTH_INPUT_PROPS}
      />
    </>
  );
};

const TargetField = (): ReactElement => {
  const { value, onChange } = Base.useField(path.targetChannel);
  return (
    <Input.Item label="Channel" padHelpText={false}>
      <Channel.SelectSingle
        value={value}
        query={Readout.NUMBER_CHANNEL_QUERY}
        onChange={(key: channel.Key | null) => onChange(key ?? 0)}
        allowNone
      />
    </Input.Item>
  );
};

export interface TelemFormProps {
  /** Whether the symbol draws a target now. */
  targetVisible?: boolean;
}

/** TelemForm edits what a value on a track reads: its channel, its range, and its
 * target. */
export const TelemForm = ({ targetVisible = true }: TelemFormProps): ReactElement => (
  <Base.Sections x>
    <Readout.TelemForm>
      <Base.Section title="Range">
        <NodeForm.RangeField path={path.bounds} unordered />
      </Base.Section>
      {targetVisible && (
        <Base.Section title="Target">
          <TargetField />
        </Base.Section>
      )}
    </Readout.TelemForm>
  </Base.Sections>
);

export interface FormProps extends NodeFormProps {
  /** The fields of the shape and of what shows, which go before the colors. */
  children: ReactNode;
}

/** Form edits what a gauge and a scale share. */
export const Form = ({
  places,
  tab,
  onTabChange,
  children,
}: FormProps): ReactElement => (
  <Properties.Tabs
    tabs={["telemetry", "style", "label", "redline"]}
    tab={tab}
    onTabChange={onTabChange}
  >
    <Tabs.Content itemKey="style">
      <Base.Sections x>
        <Base.Section title="Display">
          <SizeField />
          {children}
        </Base.Section>
        <Base.Section title="Appearance">
          <NodeForm.ColorField
            path={path.barColor}
            label="Color"
            fallback={colorFallbacks.barColor}
          />
          <WidthFields />
        </Base.Section>
      </Base.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="label">
      <NodeForm.LabelSections places={places} />
    </Tabs.Content>
    <Tabs.Content itemKey="telemetry">
      <TelemForm />
    </Tabs.Content>
    <Tabs.Content itemKey="redline">
      <Readout.RedlineForm path={path.redline} />
    </Tabs.Content>
  </Properties.Tabs>
);
