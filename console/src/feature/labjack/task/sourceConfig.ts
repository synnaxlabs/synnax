// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack } from "@synnaxlabs/client";

import { Device } from "@/feature/labjack/device";
import { devicePorts } from "@/feature/labjack/task/devicePorts";
import { connectorOf, terminal } from "@/feature/labjack/task/ports";
import { WRITE_TYPE } from "@/feature/labjack/task/types";
import type { Device as PlatformDevice } from "@/platform/device";

const kindOf = ({
  address,
  taskType,
}: PlatformDevice.AddressKindArgs): Device.PortType => {
  if (Device.AIN_PORT_REGEX.test(address)) return Device.AI_PORT_TYPE;
  if (Device.DAC_PORT_REGEX.test(address)) return Device.AO_PORT_TYPE;
  return taskType === WRITE_TYPE ? Device.DO_PORT_TYPE : Device.DI_PORT_TYPE;
};

/** The first input of a T4 that shares its terminal with a digital port. */
const T4_FIRST_LOW_VOLTAGE_INPUT = 4;

const noteOf = (
  model: labjack.device.Model,
  { key, type }: Device.Port,
): string | undefined =>
  model === "t4" &&
  type === Device.AI_PORT_TYPE &&
  Number(key.replace("AIN", "")) >= T4_FIRST_LOW_VOLTAGE_INPUT
    ? "0 to 2.5 V"
    : undefined;

/** The ports of LabJack devices, which channels can move between. */
export const SOURCE_CONFIG = {
  List: Device.TYPED_SOURCE.List,
  label: "Port",
  addresses: {
    retrieve: async (client, key, tasks) => {
      const device = await client.labjack.devices.retrieve({ key });
      const used = devicePorts(device, tasks)?.used;
      const ports: Device.Port[] = Object.values(
        Device.PORTS[Device.MODELS[device.model]],
      ).flat();
      return ports.map((port) => ({
        address: port.key,
        terminal: terminal(port),
        connector: connectorOf(port) ?? undefined,
        note: noteOf(device.model, port),
        kind: port.type,
        free: used?.has(terminal(port)) !== true,
      }));
    },
    kindOf,
  },
} satisfies PlatformDevice.SourceConfig;
