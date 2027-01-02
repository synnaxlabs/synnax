// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni, Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Device } from "@/feature/ni/device";
import { Channel } from "@/feature/ni/task/channel";
import {
  ANALOG_READ_TYPE,
  ANALOG_WRITE_TYPE,
  analogReadConfigZ,
  type AnalogReadSchemas,
  analogWriteConfigZ,
  type AnalogWriteSchemas,
  COUNTER_READ_TYPE,
  counterReadConfigZ,
  type CounterReadSchemas,
  DIGITAL_READ_TYPE,
  DIGITAL_WRITE_TYPE,
  type DigitalChannel,
  digitalReadConfigZ,
  type DigitalReadSchemas,
  digitalWriteConfigZ,
  type DigitalWriteSchemas,
} from "@/feature/ni/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

const retrieveDevices: Task.CreateUseCreateParams["retrieveDevices"] = async (
  client,
  { rack },
) =>
  (await client.ni.devices.retrieve(rack == null ? {} : { rack })).map(
    ({ key, project, identifier }) => ({
      key,
      project,
      configured: identifier != null,
    }),
  );

export const getAnalogReadInitialValues: Task.GetInitialValues<
  AnalogReadSchemas
> = async ({ client, deviceKeys, config }) => {
  const cfg = analogReadConfigZ.parse(config ?? {});
  if (config == null && deviceKeys.length === 0)
    cfg.channels = [Channel.createNextAI([])];
  else if (config == null) {
    const devices = await Device.retrieveViews(client, deviceKeys);
    // No channel copies another, so each takes the voltage range of its own device.
    cfg.channels = deviceKeys.map((device) =>
      Channel.createNextAI([], { device }, devices),
    );
  }
  return { name: "NI analog read task", type: ANALOG_READ_TYPE, config: cfg };
};

export const useCreateAnalogRead = Task.createUseCreate({
  getInitialValues: getAnalogReadInitialValues,
  retrieveDevices,
});

export const AnalogReadSelectable: Selector.Selectable = {
  type: ANALOG_READ_TYPE,
  title: "NI analog read task",
  label: "Analog read",
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateAnalogRead,
};

export const getAnalogWriteInitialValues: Task.GetInitialValues<AnalogWriteSchemas> = ({
  deviceKey,
  config,
}) => {
  const cfg = analogWriteConfigZ.parse(config ?? {});
  if (config == null) cfg.channels = [Channel.createNextAO([], { device: deviceKey })];
  return { name: "NI analog write task", type: ANALOG_WRITE_TYPE, config: cfg };
};

export const useCreateAnalogWrite = Task.createUseCreate({
  getInitialValues: getAnalogWriteInitialValues,
  retrieveDevices,
});

export const AnalogWriteSelectable: Selector.Selectable = {
  type: ANALOG_WRITE_TYPE,
  title: "NI analog write task",
  label: "Analog write",
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateAnalogWrite,
};

export const getCounterReadInitialValues: Task.GetInitialValues<CounterReadSchemas> = ({
  deviceKeys,
  config,
}) => {
  const cfg = counterReadConfigZ.parse(config ?? {});
  if (config == null) {
    cfg.channels = [];
    if (deviceKeys.length === 0) cfg.channels.push(Channel.createNextCI([]));
    for (const device of deviceKeys)
      cfg.channels.push(Channel.createNextCI(cfg.channels, { device }));
  }
  return { name: "NI counter read task", type: COUNTER_READ_TYPE, config: cfg };
};

export const useCreateCounterRead = Task.createUseCreate({
  getInitialValues: getCounterReadInitialValues,
  retrieveDevices,
});

export const CounterReadSelectable: Selector.Selectable = {
  type: COUNTER_READ_TYPE,
  title: "NI counter read task",
  label: "Counter read",
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateCounterRead,
};

// One channel on each device the task is created for, so later rows copy its device.
const createFirstChannels = async <C extends DigitalChannel>(
  client: Synnax,
  deviceKeys: ni.device.Key[],
  createNext: (
    channels: C[],
    placement: Channel.LinePlacement,
    devices: Device.View[],
  ) => C,
): Promise<C[]> => {
  if (deviceKeys.length === 0) return [createNext([], {}, [])];
  const devices = await Device.retrieveViews(client, deviceKeys);
  const channels: C[] = [];
  for (const device of deviceKeys)
    channels.push(createNext(channels, { device }, devices));
  return channels;
};

export const getDigitalReadInitialValues: Task.GetInitialValues<
  DigitalReadSchemas
> = async ({ client, deviceKeys, config }) => {
  const cfg = digitalReadConfigZ.parse(config ?? {});
  if (config == null)
    cfg.channels = await createFirstChannels(client, deviceKeys, Channel.createNextDI);
  return { name: "NI digital read task", type: DIGITAL_READ_TYPE, config: cfg };
};

export const useCreateDigitalRead = Task.createUseCreate({
  getInitialValues: getDigitalReadInitialValues,
  retrieveDevices,
});

export const DigitalReadSelectable: Selector.Selectable = {
  type: DIGITAL_READ_TYPE,
  title: "NI digital read task",
  label: "Digital read",
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateDigitalRead,
};

export const getDigitalWriteInitialValues: Task.GetInitialValues<
  DigitalWriteSchemas
> = async ({ client, deviceKeys, config }) => {
  const cfg = digitalWriteConfigZ.parse(config ?? {});
  if (config == null)
    cfg.channels = await createFirstChannels(client, deviceKeys, Channel.createNextDO);
  return { name: "NI digital write task", type: DIGITAL_WRITE_TYPE, config: cfg };
};

export const useCreateDigitalWrite = Task.createUseCreate({
  getInitialValues: getDigitalWriteInitialValues,
  retrieveDevices,
});

export const DigitalWriteSelectable: Selector.Selectable = {
  type: DIGITAL_WRITE_TYPE,
  title: "NI digital write task",
  label: "Digital write",
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateDigitalWrite,
};
