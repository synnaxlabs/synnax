// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack, task } from "@synnaxlabs/client";

import { Device } from "@/feature/labjack/device";
import { connectorOf, split, terminalOf } from "@/feature/labjack/task/ports";
import {
  READ_SCHEMAS,
  READ_TYPE,
  type ReadChannel,
  WRITE_SCHEMAS,
  WRITE_TYPE,
} from "@/feature/labjack/task/types";
import { Device as PlatformDevice } from "@/platform/device";

const banksOf = (model: Device.Model): PlatformDevice.PortBank[] => {
  const banks = new Map<string, PlatformDevice.PortBank>();
  const ports: Device.Port[] = Object.values(Device.PORTS[model]).flat();
  ports.forEach((port) => {
    const [prefix, number] = split(port);
    const connector = connectorOf(port) ?? undefined;
    const key = `${connector ?? ""}/${prefix}`;
    const bank = banks.get(key);
    if (bank == null) banks.set(key, { prefix, numbers: [number], connector });
    // Ports of two types can share a terminal.
    else if (!bank.numbers.includes(number)) bank.numbers.push(number);
  });
  return [...banks.values()];
};

// A differential input also holds the port it reads against, and a thermocouple can
// take its reference temperature from a port. A ground or an internal sensor names none.
const portsRead = (channel: ReadChannel): string[] => {
  const ports = [channel.port];
  if ("negChan" in channel && channel.negChan != null)
    ports.push(`AIN${channel.negChan}`);
  if ("cjcSource" in channel) ports.push(channel.cjcSource);
  return ports;
};

/**
 * Returns the ports of the device and the ones that the tasks use. The ports of a Mux80
 * connector count only once a task uses one of them.
 */
export const devicePorts = (
  { model: name, ports }: Pick<labjack.device.Device, "model" | "ports">,
  tasks: Pick<task.Task, "type" | "config">[],
): PlatformDevice.Ports | null => {
  const model = Device.MODELS[name];
  const terminals = (ports: string[]) => ports.map((port) => terminalOf(model, port));
  const used = PlatformDevice.readUsedPorts(tasks, {
    [READ_TYPE]: PlatformDevice.createReadPorts(READ_SCHEMAS.config, (c) =>
      terminals(portsRead(c)),
    ),
    [WRITE_TYPE]: PlatformDevice.createReadPorts(WRITE_SCHEMAS.config, ({ port }) =>
      terminals([port]),
    ),
  });
  if (used == null) return null;
  const banks = banksOf(model).filter(
    ({ prefix, numbers, connector }) =>
      connector == null || numbers.some((n) => used.has(`${prefix}${n}`)),
  );
  const mux80 =
    ("mux80Attached" in ports && ports.mux80Attached) ||
    banks.some(({ connector }) => connector != null);
  if (mux80) terminals(Device.MUX80_ADDRESS_LINES).forEach((line) => used.add(line));
  return { banks, used };
};
