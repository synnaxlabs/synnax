// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type device,
  type modbus,
  type rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Device } from "@/feature/modbus/device";

type TCPConnection = Omit<modbus.server.TCPConnection, "address">;
type RTUConnection = modbus.server.RtuConnection;

/** Connection fields to set. A serial connection names its transport. */
type ConnectionOverrides =
  | (Partial<TCPConnection> & {
      address?: Partial<modbus.server.TCPConnection["address"]>;
    })
  | (Partial<RTUConnection> & Pick<RTUConnection, "transport">);

const connectionOf = (
  overrides: ConnectionOverrides = {},
): modbus.server.New["connection"] =>
  overrides.transport === "rtu"
    ? { serialPort: "/dev/ttyUSB0", ...overrides }
    : {
        ...overrides,
        transport: "tcp",
        address: { host: "localhost", port: 502, ...overrides.address },
      };

export interface CreateModbusServerOptions {
  /** The rack of the server. A new rack when absent. */
  rack?: rack.Key;
  /**
   * Connection fields to set. Fields left out keep the defaults of the connection's
   * transport.
   */
  connection?: ConnectionOverrides;
}

/** Creates a Modbus server on the live Core, on a new rack unless one is given. */
export const createModbusServer = async (
  client: Synnax,
  { rack, connection }: CreateModbusServerOptions = {},
): Promise<modbus.server.Server> =>
  await client.modbus.servers.create({
    rack: rack ?? (await client.racks.create({ name: uniqueName("rack") })).key,
    name: uniqueName("modbus_server"),
    connection: connectionOf(connection),
  });

/**
 * Creates a Modbus server on the live Core, and a legacy device under the same key and
 * name for the menus of the device tree.
 */
export const createModbusDevice = async (client: Synnax): Promise<device.Device> => {
  const server = await createModbusServer(client);
  return await client.devices.create({
    key: server.key,
    name: server.name,
    rack: server.rack,
    location: "localhost:502",
    make: Device.MAKE,
    model: "Modbus",
    configured: true,
    properties: {},
  });
};

/**
 * Saves each channel in the config of a task, by its key, as the Console form saves an
 * edit. Resolves once the Core holds the edits.
 */
export const saveTaskChannels = async (
  client: Synnax,
  key: task.Key,
  channels: { key: string }[],
): Promise<void> => {
  await client.tasks.retrieve({ key });
  await client.tasks.dispatch(
    key,
    channels.map((value) =>
      task.set({ path: ["config", "channels", value.key], value }),
    ),
  );
  await client.tasks.settled(key);
};
