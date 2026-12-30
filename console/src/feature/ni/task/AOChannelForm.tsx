// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import { createTypeFields } from "@/feature/ni/task/createTypeFields";
import { MinMaxValueFields } from "@/feature/ni/task/MinMaxValueFields";
import { PortField } from "@/feature/ni/task/PortField";
import { ANALOG_OUTPUT, analogOutputStateName } from "@/feature/ni/task/ports";
import { aoDeviceRanges, aoRangeUnits } from "@/feature/ni/task/rangeUnits";
import {
  channelTypeItems,
  SelectAOChannelTypeField,
} from "@/feature/ni/task/SelectAOChannelTypeField";
import {
  AO_CHANNEL_TYPES,
  AO_CURRENT_CHAN_TYPE,
  AO_FUNC_GEN_CHAN_TYPE,
  AO_VOLTAGE_CHAN_TYPE,
  type AOChannel,
  type AOChannelType,
  isGenerated,
  type WaveType,
} from "@/feature/ni/task/types";
import { allowedTypes, useChannelDevice } from "@/feature/ni/task/usePort";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

interface SelectWaveTypeProps extends Select.ButtonsProps<WaveType> {}

const SelectWaveType = (props: SelectWaveTypeProps) => (
  <Select.Buttons<WaveType> {...props}>
    <Select.Item<WaveType> itemKey="Sine">
      <Icon.Wave.Sine />
      Sine
    </Select.Item>
    <Select.Item<WaveType> itemKey="Triangle">
      <Icon.Wave.Triangle />
      Triangle
    </Select.Item>
    <Select.Item<WaveType> itemKey="Square">
      <Icon.Wave.Square />
      Square
    </Select.Item>
    <Select.Item<WaveType> itemKey="Sawtooth">
      <Icon.Wave.Sawtooth />
      Sawtooth
    </Select.Item>
  </Select.Buttons>
);

type Variant<K extends AOChannelType> = Extract<AOChannel, { type: K }>;

interface FormProps<K extends AOChannelType = AOChannelType> {
  path: deep.Path<Variant<K>>;
}

const CurrentRangeFields: FC<FormProps<typeof AO_CURRENT_CHAN_TYPE>> = ({ path }) => {
  const channel = Form.useFieldValue(path);
  const device = useChannelDevice(path);
  return (
    <MinMaxValueFields
      path={path}
      {...aoRangeUnits(channel)}
      ranges={aoDeviceRanges(channel, device?.hardware)}
    />
  );
};

const VoltageRangeFields: FC<FormProps<typeof AO_VOLTAGE_CHAN_TYPE>> = ({ path }) => {
  const channel = Form.useFieldValue(path);
  const device = useChannelDevice(path);
  return (
    <MinMaxValueFields
      path={path}
      {...aoRangeUnits(channel)}
      ranges={aoDeviceRanges(channel, device?.hardware)}
    />
  );
};

const CHANNEL_FORMS: { [K in AOChannelType]: FC<FormProps<K>> } = {
  [AO_CURRENT_CHAN_TYPE]: CurrentRangeFields,
  [AO_FUNC_GEN_CHAN_TYPE]: ({ path }) => (
    <>
      <Form.Field path={path.waveType} label="Wave">
        {selectWaveType}
      </Form.Field>
      <Form.NumericField
        path={path.frequency}
        label="Frequency"
        inputProps={HZ_END_CONTENT_INPUT_PROPS}
      />
      <Form.NumericField
        path={path.amplitude}
        label="Amplitude"
        inputProps={V_END_CONTENT_INPUT_PROPS}
      />
      <Form.NumericField
        path={path.offset}
        label="Offset"
        inputProps={V_END_CONTENT_INPUT_PROPS}
      />
    </>
  ),
  [AO_VOLTAGE_CHAN_TYPE]: VoltageRangeFields,
};

const HZ_END_CONTENT_INPUT_PROPS = { endContent: "Hz", unit: "Hz" } as const;

const V_END_CONTENT_INPUT_PROPS = { endContent: "V", unit: "V" } as const;

const selectWaveType = Component.renderProp(SelectWaveType);

export interface AOChannelFormProps {
  type: AOChannelType;
  path: deep.Path<AOChannel>;
  /** The path of the task's channels. */
  channelsPath: deep.Target<AOChannel[]>;
}

const TypeFields = createTypeFields<AOChannel>(CHANNEL_FORMS);

const deviceOf = (c: AOChannel) => c.device;

/** The command and state channels of the output at path. A waveform has neither. */
const Channels = ({ path }: Pick<AOChannelFormProps, "path">) => {
  const output = Form.useFieldValue(path);
  const device = useChannelDevice(path);
  if (isGenerated(output)) return null;
  const commanded = deep.variant(path, "type", output.type);
  const unnamed = { ...output, cmdChannelName: "", stateChannelName: "" };
  return (
    <>
      <Form.Section title="Command channel">
        <Task.ChannelField
          path={commanded.cmdChannel}
          namePath={commanded.cmdChannelName}
          defaultName={device == null ? "" : ANALOG_OUTPUT.name(unnamed, device)}
        />
      </Form.Section>
      <Form.Section title="State channel">
        <Task.ChannelField
          path={commanded.stateChannel}
          namePath={commanded.stateChannelName}
          defaultName={device == null ? "" : analogOutputStateName(unnamed, device)}
        />
      </Form.Section>
    </>
  );
};

/** The scale of the output at path. A generated waveform follows no command. */
const Scaling = ({ path, channelsPath }: Omit<AOChannelFormProps, "type">) => {
  const output = Form.useFieldValue(path);
  const scales = Scale.keysOf(Form.useFieldValue(channelsPath));
  const device = useChannelDevice(path);
  if (isGenerated(output)) return null;
  return (
    <Scale.Section
      path={deep.variant(path, "type", output.type).scale}
      channel={output.cmdChannel}
      stateChannel={output.stateChannel}
      defaultName={
        device == null ? output.cmdChannelName : ANALOG_OUTPUT.name(output, device)
      }
      unit={aoRangeUnits(output).units}
      range={output.range}
      scales={scales}
    />
  );
};

export const AOChannelForm = ({ type, path, channelsPath }: AOChannelFormProps) => {
  const device = useChannelDevice(path);
  const port = Form.useFieldValue(path.port);
  const entry = device?.hardware?.analogOutputs.find((p) => p.port === port);
  const types = allowedTypes(AO_CHANNEL_TYPES, type, entry);
  return (
    <Form.Sections>
      <Form.Section title="Source">
        <Device.Select path={path.device} />
        <PortField
          path={path}
          channelsPath={channelsPath}
          device={device}
          kind={ANALOG_OUTPUT}
          deviceOf={deviceOf}
        />
      </Form.Section>
      <Form.Section title="Signal">
        <SelectAOChannelTypeField
          path={path}
          hardware={device?.hardware}
          inputProps={{ children: channelTypeItems(types) }}
        />
        <TypeFields type={type} path={path} />
      </Form.Section>
      <Channels path={path} />
      <Scaling path={path} channelsPath={channelsPath} />
    </Form.Sections>
  );
};
