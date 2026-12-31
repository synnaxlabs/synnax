// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Device } from "@/feature/ni/device";
import { devicePorts } from "@/feature/ni/task/devicePorts";
import {
  ANALOG_INPUT,
  ANALOG_OUTPUT,
  COUNTER_INPUT,
  digitalPorts,
  lineName,
} from "@/feature/ni/task/ports";
import { DIGITAL_WRITE_TYPE } from "@/feature/ni/task/types";
import type { Device as PlatformDevice } from "@/platform/device";

const NUMBERED = [ANALOG_INPUT, ANALOG_OUTPUT, COUNTER_INPUT];

const kindOf = ({ address, taskType }: PlatformDevice.AddressKindArgs): string => {
  const numbered = NUMBERED.find(({ prefix }) => address.startsWith(prefix));
  if (numbered != null) return numbered.prefix;
  return taskType === DIGITAL_WRITE_TYPE ? "output" : "input";
};

/** The ports of NI devices, which channels can move between. */
export const SOURCE_CONFIG = {
  List: Device.TYPED_SOURCE.List,
  label: "Port",
  addresses: {
    retrieve: async (client, key, tasks) => {
      const device = await client.ni.devices.retrieve(key);
      const { hardware } = device;
      if (hardware == null) return undefined;
      const used = devicePorts(device, tasks)?.used;
      const portOf = (address: string, kind: string): PlatformDevice.DeviceAddress => ({
        address,
        terminal: address,
        kind,
        free: used?.has(address) !== true,
      });
      return [
        ...NUMBERED.flatMap(({ prefix, ports }) =>
          ports(hardware).map(({ port }) => portOf(`${prefix}${port}`, prefix)),
        ),
        ...(["input", "output"] as const).flatMap((direction) =>
          digitalPorts(hardware, direction).flatMap(({ port, lines }) =>
            Array.from({ length: lines }, (_, line) =>
              portOf(lineName(port, line), direction),
            ),
          ),
        ),
      ];
    },
    kindOf,
  },
} satisfies PlatformDevice.SourceConfig;
