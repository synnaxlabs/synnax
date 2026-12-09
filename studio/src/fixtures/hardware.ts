// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  ethercat,
  labjack,
  modbus,
  ni,
  rack,
  type resource,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { sleep, TimeSpan } from "@synnaxlabs/x";

import { connect, type ConnectionOptions } from "@/fixtures/client";

interface Simulated<T extends string, R> {
  type: T;
  key: string;
  name: string;
  /** Identifier a user gives the device when they configure it. */
  identifier?: string;
  /** Message of the device status. Defaults to "Device present". */
  message?: string;
  /** Fields of the typed record, other than its rack, key, name, and identifier. */
  record: R;
}

type Fields<N> = Omit<N, "rack" | "key" | "name" | "identifier">;

/** A device the simulated Driver reports on the rack it is created on. */
export type SimulatedDevice =
  | Simulated<"ni", Fields<ni.device.New>>
  | Simulated<"labjack", Fields<labjack.device.New>>
  | Simulated<"modbus", Fields<modbus.server.New>>
  | (Simulated<"ethercat", Omit<Fields<ethercat.slave.New>, "master">> & {
      /** Network interface of the master that holds the slave. */
      network: string;
    });

/** An NI USB-6343 the Driver found but nobody has configured yet. */
export const NI_USB_6343: SimulatedDevice = {
  type: "ni",
  key: "4c1f0a52-8d3b-4e6f-9a17-01f5a3c20001",
  name: "NI USB-6343",
  record: {
    serial: "01F5A3C2",
    model: "USB-6343",
    resourceName: "Dev1",
    alias: "Dev1",
    hardware: {
      // Inputs 0 to 7 and 16 to 23 each pair with the input 8 above for Diff.
      analogInputs: Array.from({ length: 32 }, (_, port) =>
        port % 16 < 8
          ? {
              port,
              terminalConfigs: ["RSE", "NRSE", "Diff"],
              defaultTerminalConfig: "Diff",
              negative: port + 8,
            }
          : {
              port,
              terminalConfigs: ["RSE", "NRSE"],
              defaultTerminalConfig: "RSE",
            },
      ),
      analogOutputs: [0, 1, 2, 3].map((port) => ({ port })),
      counterInputs: [0, 1, 2, 3].map((port) => ({ port })),
      digitalPorts: [
        { port: 0, lines: 32, input: true, output: true },
        { port: 1, lines: 8, input: true, output: true },
        { port: 2, lines: 8, input: true, output: true },
      ],
      terminals: Array.from({ length: 16 }, (_, i) => `PFI${i}`),
      aiMaxSingleChannelRate: 500_000,
      aiMaxMultiChannelRate: 500_000,
    },
  },
};

/** A LabJack T7 on USB that nobody has configured yet. */
export const LABJACK_T7: SimulatedDevice = {
  type: "labjack",
  key: "7a3e5b10-2c4d-4f8e-b6a1-470018422000",
  name: "LJM_dtT7-8422",
  record: {
    serial: 470018422,
    model: "t7",
    connection: "LJM_ctUSB",
    ports: { model: "t7" },
  },
};

/** A Modbus TCP server connected by hand. */
export const MODBUS_PLC: SimulatedDevice = {
  type: "modbus",
  key: "5b0f2d7e-6a1c-4f43-9a2e-1d6b8c4f9e21",
  name: "Pump skid PLC",
  message: "Device connected",
  record: {
    connection: { transport: "tcp", address: { host: "192.168.1.20", port: 502 } },
  },
};

interface Entry {
  name: string;
  pdoIndex: number;
  index: number;
  subIndex: number;
  bitLength: number;
  dataType: string;
}

const entry = (
  pdoIndex: number,
  index: number,
  subIndex: number,
  name: string,
  dataType: string,
  bitLength: number,
): Entry => ({ name, pdoIndex, index, subIndex, bitLength, dataType });

/** The input entries of one EL3102 channel in its standard PDOs. */
const el3102Standard = (status: number, compact: number, index: number): Entry[] => [
  entry(status, index, 0x01, "Status__Underrange", "uint8", 1),
  entry(status, index, 0x02, "Status__Overrange", "uint8", 1),
  entry(status, index, 0x03, "Status__Limit 1", "uint8", 2),
  entry(status, index, 0x05, "Status__Limit 2", "uint8", 2),
  entry(status, index, 0x07, "Status__Error", "uint8", 1),
  entry(status, index, 0x0e, "Status__Sync error", "uint8", 1),
  entry(status, index, 0x0f, "Status__TxPDO State", "uint8", 1),
  entry(status, index, 0x10, "Status__TxPDO Toggle", "uint8", 1),
  entry(status, index, 0x11, "Value", "int16", 16),
  entry(compact, index, 0x11, "Value", "int16", 16),
];

/**
 * An EL3102 module that the Driver found on the en5 port but nobody has configured yet,
 * with the PDOs SOEM discovery reads from the ESI catalog.
 */
export const EL3102 = {
  type: "ethercat",
  key: "0e5c7d21-3b4a-4c8d-9f10-203305042002",
  name: "EL3102",
  network: "en5",
  message: "Discovered (28 inputs, 0 outputs)",
  record: {
    vendorId: 2,
    productCode: 0x0c1e3052,
    revision: 0x00140000,
    pdos: {
      inputs: [
        entry(0x1a00, 0x3101, 0x01, "Status", "uint8", 8),
        entry(0x1a00, 0x3101, 0x02, "Value", "int16", 16),
        entry(0x1a01, 0x3102, 0x01, "Status", "uint8", 8),
        entry(0x1a01, 0x3102, 0x02, "Value", "int16", 16),
        ...el3102Standard(0x1a02, 0x1a03, 0x6000),
        ...el3102Standard(0x1a04, 0x1a05, 0x6010),
        entry(0x1a07, 0x6001, 0x11, "Value", "int32", 32),
        entry(0x1a09, 0x6011, 0x11, "Value", "int32", 32),
        entry(0x1a10, 0x3101, 0x02, "Channel 1", "int16", 16),
        entry(0x1a10, 0x3102, 0x02, "Channel 2", "int16", 16),
      ],
      outputs: [],
    },
  },
} satisfies SimulatedDevice;

/** The output entry of one EL2004 channel, in its standard PDO. */
const el2004Output = (channel: number): Entry =>
  entry(0x1600 + channel, 0x7000 + channel * 0x10, 0x01, "Output", "uint8", 1);

/**
 * An EL2004 digital output module that the Driver found on the en5 port, after the
 * EL3102, with the PDOs SOEM discovery reads from the ESI catalog.
 */
export const EL2004 = {
  type: "ethercat",
  key: "6f2a9b43-1d5e-4a7c-8b20-131346514003",
  name: "EL2004",
  network: "en5",
  message: "Discovered (0 inputs, 4 outputs)",
  record: {
    vendorId: 2,
    productCode: 0x07d43052,
    revision: 0x00110000,
    pdos: { inputs: [], outputs: [0, 1, 2, 3].map(el2004Output) },
  },
} satisfies SimulatedDevice;

/** configured returns the device as a user leaves it after configuring it. */
export const configured = (
  dev: SimulatedDevice,
  name: string,
  identifier: string,
): SimulatedDevice => ({ ...dev, name, identifier });

/** rackStatus returns the status a Driver writes for its rack while it runs. */
export const rackStatus = ({ key, name }: { key: rack.Key; name: string }) => ({
  owner: rack.resourceID(key),
  name,
  variant: "success" as const,
  message: "Driver is running",
  details: { running: true },
});

/**
 * niDeviceStatus returns the status a Driver on `rackKey` writes for an NI device it
 * found.
 */
export const niDeviceStatus = (
  rackKey: rack.Key,
  { key, name }: { key: ni.device.Key; name: string },
) => ({
  owner: ni.device.resourceID(key),
  name,
  variant: "success" as const,
  message: "Device present",
  details: { rack: rackKey, device: key, connected: true },
});

/**
 * createDevice creates `dev` on `rackKey`, under the EtherCAT master of `masters` for
 * its network, and writes the status a Driver writes for a found device.
 */
const createDevice = async (
  client: Synnax,
  rackKey: rack.Key,
  masters: Map<string, ethercat.master.Key>,
  dev: SimulatedDevice,
): Promise<void> => {
  const { key, name, identifier = "", message = "Device present" } = dev;
  const base = { rack: rackKey, key, name };
  let owner: resource.ID;
  let field: string;
  switch (dev.type) {
    case "ni":
      await client.ni.devices.create({ ...dev.record, ...base, identifier });
      owner = ni.device.resourceID(key);
      field = "device";
      break;
    case "labjack":
      await client.labjack.devices.create({ ...dev.record, ...base, identifier });
      owner = labjack.device.resourceID(key);
      field = "device";
      break;
    case "modbus":
      await client.modbus.servers.create({ ...dev.record, ...base });
      owner = modbus.server.resourceID(key);
      field = "server";
      break;
    case "ethercat": {
      let master = masters.get(dev.network);
      if (master == null) {
        ({ key: master } = await client.ethercat.masters.create({
          rack: rackKey,
          name: dev.network,
          interface: dev.network,
        }));
        masters.set(dev.network, master);
      }
      await client.ethercat.slaves.create({
        ...dev.record,
        ...base,
        identifier,
        master,
      });
      owner = ethercat.slave.resourceID(key);
      field = "slave";
      break;
    }
  }
  await client.statuses.set({
    owner,
    name,
    variant: "success",
    message,
    details: { rack: rackKey, [field]: key, connected: true },
  });
};

/**
 * taskStatus returns the status a Driver on `rackKey` writes once it starts or stops
 * a task. `cmd` is the key of the command it answers, if any.
 */
export const taskStatus = (
  rackKey: rack.Key,
  t: task.Task,
  running: boolean,
  cmd?: string,
) => ({
  owner: task.resourceID(t.key),
  name: t.name,
  variant: "success" as const,
  message: running ? "Started task" : "Stopped task",
  details: {
    running,
    ...(cmd != null && { cmd }),
    configHash: t.configHash,
    rack: rackKey,
  },
});

export interface DriverOptions extends ConnectionOptions {
  /** Devices to create on the Driver's rack, with a status for each. */
  devices?: SimulatedDevice[];
  /** Integrations the Driver's rack claims. */
  integrations?: string[];
  /** Types of the scanner tasks to create on the Driver's rack. */
  scanners?: string[];
  /** Interval between "Driver is running" heartbeats. */
  periodMs?: number;
}

export interface DriverFixture {
  /** The Driver's rack, which the devices and tasks live on. */
  rack: rack.Key;
  /** Stops the heartbeat and the command loop and closes the client. */
  stop: () => Promise<void>;
}

/**
 * simulatedDriver stands in for the Driver on a capture core started with
 * `--no-driver`. Such a Core has no Driver rack, so it creates one with the Driver's
 * name. It creates the devices on that rack, writes the rack's "Driver is running"
 * status every `periodMs`, and answers each start and stop command with the status the
 * real Driver writes on success. Nothing reads or writes hardware, so read tasks
 * produce no samples. The connect dialogs find no Driver for an integration that the
 * rack does not claim.
 */
export const simulatedDriver = async ({
  devices = [],
  integrations = [],
  scanners = [],
  periodMs = 1000,
  ...opts
}: DriverOptions = {}): Promise<DriverFixture> => {
  const client = connect(opts);
  const embedded = await client.racks.create({
    name: "Node 1 Embedded Driver",
    integrations,
  });
  await client.statuses.set(rackStatus(embedded));

  if (scanners.length > 0)
    await client.tasks.create(
      scanners.map((type) => ({
        name: type,
        type,
        rack: embedded.key,
        internal: true,
        config: {},
      })),
    );

  const masters = new Map<string, ethercat.master.Key>();
  for (const dev of devices) await createDevice(client, embedded.key, masters, dev);

  const streamer = await client.openStreamer([task.COMMAND_CHANNEL_NAME]);
  const answer = (async () => {
    for await (const frame of streamer)
      for (const cmd of frame.get(task.COMMAND_CHANNEL_NAME).parseJSON(task.commandZ)) {
        if (cmd.type !== "start" && cmd.type !== "stop") continue;
        const t = await client.tasks.retrieve({ key: cmd.task });
        await client.statuses.set(
          taskStatus(embedded.key, t, cmd.type === "start", cmd.key),
        );
      }
  })();

  let running = true;
  const heartbeat = (async () => {
    while (running) {
      await sleep.sleep(TimeSpan.milliseconds(periodMs));
      if (running) await client.statuses.set(rackStatus(embedded));
    }
  })();

  return {
    rack: embedded.key,
    stop: async () => {
      running = false;
      streamer.close();
      await Promise.all([answer, heartbeat]);
      await client.close();
    },
  };
};
