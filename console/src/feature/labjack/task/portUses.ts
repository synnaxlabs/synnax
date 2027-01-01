// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack } from "@synnaxlabs/client";

import { Device } from "@/feature/labjack/device";
import {
  getReadInitialValues,
  getWriteInitialValues,
} from "@/feature/labjack/task/create";
import {
  createReadChannelOn,
  createWriteChannelOn,
  fitsPort,
} from "@/feature/labjack/task/createChannelOn";
import { terminal } from "@/feature/labjack/task/ports";
import {
  READ_SCHEMAS,
  READ_TYPE,
  type ReadChannel,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteChannel,
} from "@/feature/labjack/task/types";
import { Device as PlatformDevice } from "@/platform/device";

/**
 * Returns the ways that a task can use the port on the terminal, such as FIO4 on a T4,
 * which takes an analog input, a digital input, or a digital output.
 */
export const portUses = (
  { key: device, model }: Pick<labjack.device.Device, "key" | "model">,
  name: string,
): PlatformDevice.PortUse[] => {
  const ports = Device.PORTS[Device.MODELS[model]];
  const isNamed = (port: Device.Port): boolean => terminal(port) === name;
  const input = (label: string, port: Device.AIPort | Device.DIPort) =>
    PlatformDevice.createPortUse<ReadChannel, typeof READ_SCHEMAS>({
      label,
      taskType: READ_TYPE,
      address: port.key,
      output: false,
      device,
      config: READ_SCHEMAS.config,
      getInitialValues: getReadInitialValues,
      fits: fitsPort(port),
      copies: port.type === Device.AI_PORT_TYPE,
      create: (copied) => createReadChannelOn(port, copied),
    });
  const output = (
    label: string,
    type: WriteChannel["type"],
    port: Device.AOPort | Device.DOPort,
  ) =>
    PlatformDevice.createPortUse<WriteChannel, typeof WRITE_SCHEMAS>({
      label,
      taskType: WRITE_TYPE,
      address: port.key,
      output: true,
      device,
      config: WRITE_SCHEMAS.config,
      getInitialValues: getWriteInitialValues,
      fits: (channel) => channel.type === type,
      copies: false,
      create: () => createWriteChannelOn(port),
    });
  return [
    ...ports[Device.AI_PORT_TYPE]
      .filter(isNamed)
      .map((port) => input("Analog input", port)),
    ...ports[Device.DI_PORT_TYPE]
      .filter(isNamed)
      .map((port) => input("Digital input", port)),
    ...ports[Device.DO_PORT_TYPE]
      .filter(isNamed)
      .map((port) => output("Digital output", "digital", port)),
    ...ports[Device.AO_PORT_TYPE]
      .filter(isNamed)
      .map((port) => output("Analog output", "analog", port)),
  ];
};
