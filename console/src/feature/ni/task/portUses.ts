// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array } from "@synnaxlabs/x";

import type { Device } from "@/feature/ni/device";
import { Channel } from "@/feature/ni/task/channel";
import {
  getAnalogReadInitialValues,
  getAnalogWriteInitialValues,
  getCounterReadInitialValues,
  getDigitalReadInitialValues,
  getDigitalWriteInitialValues,
} from "@/feature/ni/task/create";
import {
  ANALOG_INPUT,
  ANALOG_OUTPUT,
  COUNTER_INPUT,
  digitalPorts,
  lineName,
} from "@/feature/ni/task/ports";
import {
  type AIChannel,
  ANALOG_READ_SCHEMAS,
  ANALOG_READ_TYPE,
  ANALOG_WRITE_SCHEMAS,
  ANALOG_WRITE_TYPE,
  type AOChannel,
  channelPort,
  type CIChannel,
  COUNTER_READ_SCHEMAS,
  COUNTER_READ_TYPE,
  type DIChannel,
  DIGITAL_READ_SCHEMAS,
  DIGITAL_READ_TYPE,
  DIGITAL_WRITE_SCHEMAS,
  DIGITAL_WRITE_TYPE,
  type DOChannel,
  isGenerated,
} from "@/feature/ni/task/types";
import { Device as PlatformDevice } from "@/platform/device";

/** Returns the ways that a task can use the port with the name, such as "ai3". */
export const portUses = (view: Device.View, name: string): PlatformDevice.PortUse[] => {
  const { key: device, hardware } = view;
  if (hardware == null) return [];
  const devices = [view];
  const portOn = (
    kind: typeof ANALOG_INPUT | typeof ANALOG_OUTPUT | typeof COUNTER_INPUT,
  ) => kind.ports(hardware).find(({ port }) => `${kind.prefix}${port}` === name)?.port;
  const lineOn = (direction: "input" | "output"): Channel.LinePlacement | undefined => {
    for (const { port, lines } of digitalPorts(hardware, direction))
      for (let line = 0; line < lines; line++)
        if (lineName(port, line) === name) return { device, port, line };
    return undefined;
  };
  const uses: PlatformDevice.PortUse[] = [];
  const ai = portOn(ANALOG_INPUT);
  if (ai != null)
    uses.push(
      PlatformDevice.createPortUse<AIChannel, typeof ANALOG_READ_SCHEMAS>({
        label: "Analog input",
        taskType: ANALOG_READ_TYPE,
        address: name,
        output: false,
        device,
        config: ANALOG_READ_SCHEMAS.config,
        getInitialValues: getAnalogReadInitialValues,
        // The built-in temperature sensor has no port.
        fits: (channel) => channelPort(channel) != null,
        create: (copied) =>
          Channel.createNextAI(array.toArray(copied), { device, port: ai }, devices),
      }),
    );
  const ci = portOn(COUNTER_INPUT);
  if (ci != null)
    uses.push(
      PlatformDevice.createPortUse<CIChannel, typeof COUNTER_READ_SCHEMAS>({
        label: "Counter input",
        taskType: COUNTER_READ_TYPE,
        address: name,
        output: false,
        device,
        config: COUNTER_READ_SCHEMAS.config,
        getInitialValues: getCounterReadInitialValues,
        create: (copied) =>
          Channel.createNextCI(array.toArray(copied), { device, port: ci }, devices),
      }),
    );
  const inputLine = lineOn("input");
  if (inputLine != null)
    uses.push(
      PlatformDevice.createPortUse<DIChannel, typeof DIGITAL_READ_SCHEMAS>({
        label: "Digital input",
        taskType: DIGITAL_READ_TYPE,
        address: name,
        output: false,
        device,
        config: DIGITAL_READ_SCHEMAS.config,
        getInitialValues: getDigitalReadInitialValues,
        create: (copied) =>
          Channel.createNextDI(array.toArray(copied), inputLine, devices),
      }),
    );
  const outputLine = lineOn("output");
  if (outputLine != null)
    uses.push(
      PlatformDevice.createPortUse<DOChannel, typeof DIGITAL_WRITE_SCHEMAS>({
        label: "Digital output",
        taskType: DIGITAL_WRITE_TYPE,
        address: name,
        output: true,
        device,
        config: DIGITAL_WRITE_SCHEMAS.config,
        getInitialValues: getDigitalWriteInitialValues,
        create: (copied) =>
          Channel.createNextDO(array.toArray(copied), outputLine, devices),
      }),
    );
  const ao = portOn(ANALOG_OUTPUT);
  if (ao != null)
    uses.push(
      PlatformDevice.createPortUse<AOChannel, typeof ANALOG_WRITE_SCHEMAS>({
        label: "Analog output",
        taskType: ANALOG_WRITE_TYPE,
        address: name,
        output: true,
        device,
        config: ANALOG_WRITE_SCHEMAS.config,
        getInitialValues: getAnalogWriteInitialValues,
        // A function generator takes no command.
        fits: (channel) => !isGenerated(channel),
        create: (copied) =>
          Channel.createNextAO(array.toArray(copied), { device, port: ao }, devices),
      }),
    );
  return uses;
};
