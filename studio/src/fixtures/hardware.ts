// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  device,
  ethercat,
  labjack,
  modbus,
  ni,
  rack,
  type resource,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { caseconv, sleep, TimeSpan } from "@synnaxlabs/x";

import { connect, type ConnectionOptions } from "@/fixtures/client";

/** A device the simulated Driver reports, minus the rack it is created on. */
export interface SimulatedDevice extends Omit<device.New, "rack"> {
  /** Message of the device status. Defaults to "Device present". */
  message?: string;
  /** The prefix of the id of the device's tree item. Defaults to `device:`. */
  treePrefix?: string;
  /** The tree item between the rack and the device, such as an EtherCAT master. */
  treeParent?: TreeParent;
  /**
   * Creates the device in the table of its type, not as a generic device. Returns the
   * resource that owns the status of the device and the details that the status of its
   * type requires beyond the rack, such as the key of the device.
   */
  create?: (
    client: Synnax,
    rack: rack.Key,
    dev: SimulatedDevice,
  ) => Promise<TypedStatus>;
}

/** A tree item that holds devices, found by the prefix of its id and its name. */
export interface TreeParent {
  prefix: string;
  name: string;
}

/** The owner and extra details of the status of a typed device. */
export interface TypedStatus {
  owner: resource.ID;
  details: Record<string, string>;
}

const identifier = ({ properties }: SimulatedDevice): string => {
  const id = properties?.identifier;
  return typeof id === "string" ? id : "";
};

/** An NI USB-6343 the Driver found but nobody has configured yet. */
export const NI_USB_6343: SimulatedDevice = {
  key: "01f5a3c2-6343-4c1a-9a2e-5b0f2d7e9e21",
  name: "NI USB-6343",
  make: "NI",
  model: "USB-6343",
  location: "Dev1",
  properties: {
    is_simulated: false,
    resource_name: "Dev1",
    is_chassis: false,
    hardware: {
      // Inputs 0 to 7 and 16 to 23 each pair with the input 8 above for Diff.
      analog_inputs: Array.from({ length: 32 }, (_, port) =>
        port % 16 < 8
          ? {
              port,
              terminal_configs: ["RSE", "NRSE", "Diff"],
              default_terminal_config: "Diff",
              negative: port + 8,
            }
          : {
              port,
              terminal_configs: ["RSE", "NRSE"],
              default_terminal_config: "RSE",
            },
      ),
      analog_outputs: [0, 1, 2, 3].map((port) => ({ port })),
      counter_inputs: [0, 1, 2, 3].map((port) => ({ port })),
      digital_ports: [
        { port: 0, lines: 32, input: true, output: true },
        { port: 1, lines: 8, input: true, output: true },
        { port: 2, lines: 8, input: true, output: true },
      ],
      terminals: Array.from({ length: 16 }, (_, i) => `PFI${i}`),
      ai_max_single_channel_rate: 500_000,
      ai_max_multi_channel_rate: 500_000,
    },
  },
  treePrefix: "ni_device:",
  create: async (client, rack, dev) => {
    const d = await client.ni.devices.create({
      key: dev.key,
      rack,
      name: dev.name,
      resourceName: "Dev1",
      model: dev.model,
      identifier: identifier(dev) || undefined,
      hardware: ni.device.hardwareZ.parse(
        caseconv.snakeToCamel(dev.properties?.hardware),
      ),
    });
    return { owner: ni.device.resourceID(d.key), details: { device: d.key } };
  },
};

/** A LabJack T7 on USB that nobody has configured yet. */
export const LABJACK_T7: SimulatedDevice = {
  key: "470018422",
  name: "LJM_dtT7-8422",
  make: "LabJack",
  model: "LJM_dtT7",
  location: "LJM_ctUSB",
  properties: { identifier: "" },
  treePrefix: "labjack_device:",
  create: async (client, rack, dev) => {
    const d = await client.labjack.devices.create({
      rack,
      name: dev.name,
      serial: 470018422,
      connection: "LJM_ctUSB",
      identifier: identifier(dev),
      model: "t7",
      ports: { model: "t7" },
    });
    return { owner: labjack.device.resourceID(d.key), details: { device: d.key } };
  },
};

/** A Modbus TCP server connected by hand. */
export const MODBUS_PLC: SimulatedDevice = {
  key: "5b0f2d7e-6a1c-4f43-9a2e-1d6b8c4f9e21",
  name: "Pump skid PLC",
  make: "Modbus",
  model: "Modbus",
  location: "192.168.1.20:502",
  configured: true,
  message: "Device connected",
  properties: {
    connection: {
      host: "192.168.1.20",
      port: 502,
      swap_bytes: false,
      swap_words: false,
    },
    read: { index: 0, channels: {} },
    write: { channels: {} },
  },
  treePrefix: "modbus_server:",
  create: async (client, rack, { name }) => {
    const server = await client.modbus.servers.create({
      rack,
      name,
      connection: { transport: "tcp", address: { host: "192.168.1.20", port: 502 } },
    });
    return {
      owner: modbus.server.resourceID(server.key),
      details: { server: server.key },
    };
  },
};

interface Entry {
  name: string;
  pdo_index: number;
  index: number;
  sub_index: number;
  bit_length: number;
  data_type: string;
}

const entry = (
  pdo_index: number,
  index: number,
  sub_index: number,
  name: string,
  data_type: string,
  bit_length: number,
): Entry => ({ name, pdo_index, index, sub_index, bit_length, data_type });

/** The key of the EtherCAT master on the en5 port that the slave fixtures share. */
const EN5_MASTER = "0e7c3a51-5e1d-4f2b-9c7a-2a6b8d4e1f05";

/** The network of the EtherCAT slave fixtures, which names their master. */
const EN5 = "en5";

const en5Master = async (
  client: Synnax,
  rack: rack.Key,
): Promise<ethercat.master.Master> => {
  const [found] = await client.ethercat.masters.retrieve({
    where: { key: { eq: EN5_MASTER } },
  });
  if (found != null) return found;
  const master = await client.ethercat.masters.create({
    key: EN5_MASTER,
    rack,
    name: EN5,
    interface: EN5,
    networkName: EN5,
  });
  await client.statuses.set({
    owner: ethercat.master.resourceID(master.key),
    name: EN5,
    variant: "success",
    message: "Network present",
    details: { rack, master: master.key },
  });
  // An EK1100 coupler holds slot 1 of the bus, as on a real en5 network.
  const coupler = await client.ethercat.slaves.create({
    rack,
    master: master.key,
    name: "EK1100",
    vendorId: 2,
    productCode: 0x044c2c52,
    revision: 0x00110000,
  });
  await setOperational(client, rack, coupler);
  await client.ethercat.masters.dispatch(
    master.key,
    ethercat.master.set({ path: ["slaves"], value: [coupler.key] }),
  );
  return await client.ethercat.masters.retrieve({ key: master.key });
};

const setOperational = async (
  client: Synnax,
  rack: rack.Key,
  { key, name }: ethercat.slave.Slave,
): Promise<void> => {
  await client.statuses.set({
    owner: ethercat.slave.resourceID(key),
    name,
    variant: "success",
    message: "Operational",
    details: { rack, slave: key, connected: true },
  });
};

/**
 * placeOnBus puts the slave in the bus order of the master at the slot that `position`
 * names, or at the end of the bus when the slots before it are empty.
 */
const placeOnBus = async (
  client: Synnax,
  master: ethercat.master.Key,
  slave: ethercat.slave.Key,
  position: number,
): Promise<void> => {
  const { slaves } = await client.ethercat.masters.retrieve({ key: master });
  const order = [...slaves];
  order.splice(Math.min(position - 1, order.length), 0, slave);
  await client.ethercat.masters.dispatch(
    master,
    ethercat.master.set({ path: ["slaves"], value: order }),
  );
};

/**
 * createEtherCATSlave creates the slave on the bus of the en5 master, from the
 * properties that SOEM discovery writes.
 */
const createEtherCATSlave = async (
  client: Synnax,
  rack: rack.Key,
  dev: SimulatedDevice,
): Promise<TypedStatus> => {
  const master = await en5Master(client, rack);
  const props = caseconv.snakeToCamel(dev.properties ?? {});
  const slave = await client.ethercat.slaves.create({
    rack,
    master: master.key,
    name: dev.name,
    identifier: identifier(dev),
    vendorId: Number(props.vendorId),
    productCode: Number(props.productCode),
    revision: Number(props.revision),
    serial: Number(props.serial ?? 0),
    pdos: ethercat.slave.pdOsZ.parse(props.pdos),
    // The Driver drops a zero SYNC0 cycle, which means one bus cycle.
    opModes: ethercat.slave.opModeZ
      .array()
      .parse(props.opModes ?? [])
      .map(({ sync0Cycle, ...m }) => (sync0Cycle === 0 ? m : { ...m, sync0Cycle })),
  });
  await placeOnBus(client, master.key, slave.key, Number(props.position));
  return {
    owner: ethercat.slave.resourceID(slave.key),
    details: { slave: slave.key },
  };
};

/** The tree item of the master that holds the EtherCAT slave fixtures. */
const EN5_TREE_PARENT: TreeParent = { prefix: "ethercat_master:", name: EN5 };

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
 * with the properties SOEM discovery writes from the ESI catalog.
 */
export const EL3102: SimulatedDevice = {
  key: "ethercat_en5_2_203305042_2",
  name: "EL3102",
  make: "ethercat",
  model: "slave",
  location: "en5.Slot 2",
  message: "Discovered (28 inputs, 0 outputs)",
  treePrefix: "ethercat_slave:",
  treeParent: EN5_TREE_PARENT,
  create: createEtherCATSlave,
  properties: {
    vendor_id: 2,
    product_code: 0x0c1e3052,
    revision: 0x00140000,
    serial: 0,
    name: "EL3102",
    network: "en5",
    network_name: "en5",
    position: 2,
    input_bits: 48,
    output_bits: 0,
    pdo_order_reliable: true,
    enabled: true,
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
};

/** The output entry of one EL2004 channel, in its standard PDO. */
const el2004Output = (channel: number): Entry =>
  entry(0x1600 + channel, 0x7000 + channel * 0x10, 0x01, "Output", "uint8", 1);

/**
 * An EL2004 digital output module that the Driver found on the en5 port, after the
 * EL3102, with the properties SOEM discovery writes from the ESI catalog.
 */
export const EL2004: SimulatedDevice = {
  key: "ethercat_en5_2_131346514_3",
  name: "EL2004",
  make: "ethercat",
  model: "slave",
  location: "en5.Slot 3",
  message: "Discovered (0 inputs, 4 outputs)",
  treePrefix: "ethercat_slave:",
  treeParent: EN5_TREE_PARENT,
  create: createEtherCATSlave,
  properties: {
    vendor_id: 2,
    product_code: 0x07d43052,
    revision: 0x00110000,
    serial: 0,
    name: "EL2004",
    network: "en5",
    network_name: "en5",
    position: 3,
    input_bits: 0,
    output_bits: 4,
    pdo_order_reliable: true,
    enabled: true,
    pdos: { inputs: [], outputs: [0, 1, 2, 3].map(el2004Output) },
  },
};

/** configured returns the device as a user leaves it after configuring it. */
export const configured = (
  dev: SimulatedDevice,
  name: string,
  identifier: string,
): SimulatedDevice => ({
  ...dev,
  name,
  configured: true,
  properties: { ...dev.properties, identifier },
});

/** rackStatus returns the status a Driver writes for its rack while it runs. */
export const rackStatus = ({ key, name }: { key: rack.Key; name: string }) => ({
  owner: rack.resourceID(key),
  name,
  variant: "success" as const,
  message: "Driver is running",
  details: { running: true },
});

/** deviceStatus returns the status a Driver on `rackKey` writes for a found device. */
export const deviceStatus = (
  rackKey: rack.Key,
  { key, name }: { key: string; name: string },
  message = "Device present",
) => ({
  owner: device.resourceID(key),
  name,
  variant: "success" as const,
  message,
  details: { rack: rackKey, connected: true },
});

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

  const generic = devices.filter((dev) => dev.create == null);
  if (generic.length > 0)
    await client.devices.create(
      generic.map(
        ({ message, treePrefix: _, treeParent: __, create: ___, ...dev }) => ({
          ...dev,
          rack: embedded.key,
          status: deviceStatus(embedded.key, dev, message),
        }),
      ),
    );
  for (const dev of devices) {
    if (dev.create == null) continue;
    const { owner, details } = await dev.create(client, embedded.key, dev);
    const base = deviceStatus(embedded.key, dev, dev.message);
    await client.statuses.set({
      ...base,
      owner,
      details: { ...base.details, ...details },
    });
  }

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
