// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Creates LabJack devices and tasks on an empty preview Core, so reviewers see the
// LabJack Console views without hardware. Each device has a typed record and a generic
// record with the same key. Run it once per Core.
//
// Usage: node scripts/create_labjack_devices.ts [PORT | URL]. The default is 9090.

import {
  type channel,
  DataType,
  type device,
  labjack,
  type rack,
  Synnax,
} from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";

import { parse } from "./coreURL.ts";

const client = new Synnax({
  ...parse(process.argv[2] ?? process.env.SYNNAX_TEST_PORT ?? "9090"),
  username: "synnax",
  password: "seldon",
});

const createIndex = async (name: string): Promise<channel.Key> =>
  (await client.channels.create({ name, dataType: DataType.TIMESTAMP, isIndex: true }))
    .key;

const createData = async (
  name: string,
  index: channel.Key,
  dataType: DataType = DataType.FLOAT32,
): Promise<channel.Key> =>
  (await client.channels.create({ name, dataType, index })).key;

interface Pair {
  command: channel.Key;
  state: channel.Key;
}

const createPair = async (
  name: string,
  stateIndex: channel.Key,
  dataType: DataType,
): Promise<Pair> => {
  const cmdIndex = await createIndex(`${name}_cmd_time`);
  return {
    command: await createData(`${name}_cmd`, cmdIndex, dataType),
    state: await createData(`${name}_state`, stateIndex, dataType),
  };
};

const GENERIC_MODELS: Record<labjack.device.Model, string> = {
  t4: "LJM_dtT4",
  t7: "LJM_dtT7",
  t8: "LJM_dtT8",
};

interface Spec {
  typed: labjack.device.New;
  location: string;
  properties: Record<string, unknown>;
  connected: boolean;
}

const createDevice = async (
  { typed, location, properties, connected }: Spec,
  rackKey: rack.Key,
): Promise<labjack.device.Device> => {
  const dev = await client.labjack.devices.create({ ...typed, rack: rackKey });
  const generic: device.New = {
    key: dev.key,
    rack: rackKey,
    location,
    make: "LabJack",
    model: GENERIC_MODELS[dev.model],
    name: dev.name,
    configured: dev.identifier !== "",
    properties,
  };
  await client.devices.create(generic);
  if (dev.status != null)
    await client.statuses.set({
      ...dev.status,
      time: TimeStamp.now(),
      variant: connected ? "success" : "error",
      message: connected ? "Device connected" : "Device disconnected",
    });
  return dev;
};

const genericProperties = (
  identifier: string,
  readIndex: channel.Key,
  writeStateIndex: channel.Key,
  ai: Record<string, channel.Key>,
  ao: Record<string, Pair>,
  di: Record<string, channel.Key>,
  dout: Record<string, Pair>,
): Record<string, unknown> => ({
  identifier,
  readIndex,
  thermocoupleIndex: 0,
  writeStateIndex,
  AI: { channels: ai },
  AO: { channels: ao },
  DI: { channels: di },
  DO: { channels: dout },
});

const labjackRack = await client.racks.create({
  name: "LabJack bench",
  integrations: ["labjack"],
});

const t7Time = await createIndex("t7_time");
const t7StateTime = await createIndex("t7_state_time");
const t7AI = {
  AIN0: await createData("t7_ain_0", t7Time),
  AIN1: await createData("t7_ain_1", t7Time),
  AIN2: await createData("t7_ain_2", t7Time),
};
const t7DI = { DIO4: await createData("t7_dio_4", t7Time, DataType.UINT8) };
const t7AO = { DAC0: await createPair("t7_dac_0", t7StateTime, DataType.FLOAT32) };
const t7DO = { DIO5: await createPair("t7_dio_5", t7StateTime, DataType.UINT8) };

const t4Time = await createIndex("t4_time");
const t4AI = { AIN0: await createData("t4_ain_0", t4Time) };

const t7 = await createDevice(
  {
    typed: {
      rack: labjackRack.key,
      name: "Thrust stand T7",
      serial: 470012345,
      connection: "LJM_ctETHERNET",
      identifier: "t7",
      readIndex: t7Time,
      writeStateIndex: t7StateTime,
      model: "t7",
      ports: {
        model: "t7",
        analogInput: t7AI,
        analogOutput: t7AO,
        digitalInput: t7DI,
        digitalOutput: t7DO,
      },
    },
    location: "192.168.1.207",
    properties: genericProperties("t7", t7Time, t7StateTime, t7AI, t7AO, t7DI, t7DO),
    connected: true,
  },
  labjackRack.key,
);

const t4 = await createDevice(
  {
    typed: {
      rack: labjackRack.key,
      name: "Valve box T4",
      serial: 440010021,
      connection: "LJM_ctUSB",
      identifier: "t4",
      readIndex: t4Time,
      model: "t4",
      ports: { model: "t4", analogInput: t4AI },
    },
    location: "440010021",
    properties: genericProperties("t4", t4Time, 0, t4AI, {}, {}, {}),
    connected: true,
  },
  labjackRack.key,
);

await createDevice(
  {
    typed: {
      rack: labjackRack.key,
      name: "LabJack T8",
      serial: 480000412,
      connection: "LJM_ctUSB",
      model: "t8",
      ports: { model: "t8" },
    },
    location: "480000412",
    properties: genericProperties("", 0, 0, {}, {}, {}, {}),
    connected: true,
  },
  labjackRack.key,
);

await createDevice(
  {
    typed: {
      rack: labjackRack.key,
      name: "Spare T7",
      serial: 470019876,
      connection: "LJM_ctWIFI",
      identifier: "spare",
      model: "t7",
      ports: { model: "t7" },
    },
    location: "192.168.1.214",
    properties: genericProperties("spare", 0, 0, {}, {}, {}, {}),
    connected: false,
  },
  labjackRack.key,
);

await labjackRack.createTask({
  name: "Thrust stand read",
  type: "labjack_read",
  config: labjack.readConfigZ.parse({
    device: t7.key,
    sampleRate: 100,
    streamRate: 25,
    channels: [
      { type: "analog", port: "AIN0", channel: t7AI.AIN0, range: 10 },
      { type: "analog", port: "AIN1", channel: t7AI.AIN1, range: 1 },
      { type: "analog", port: "AIN2", channel: t7AI.AIN2, range: 10 },
      { type: "digital", port: "DIO4", channel: t7DI.DIO4 },
    ],
  }),
});

await labjackRack.createTask({
  name: "Thrust stand write",
  type: "labjack_write",
  config: labjack.writeConfigZ.parse({
    device: t7.key,
    stateRate: 10,
    channels: [
      {
        type: "analog",
        port: "DAC0",
        cmdChannel: t7AO.DAC0.command,
        stateChannel: t7AO.DAC0.state,
      },
      {
        type: "digital",
        port: "DIO5",
        cmdChannel: t7DO.DIO5.command,
        stateChannel: t7DO.DIO5.state,
      },
    ],
  }),
});

await labjackRack.createTask({
  name: "Valve box read",
  type: "labjack_read",
  config: labjack.readConfigZ.parse({
    device: t4.key,
    sampleRate: 10,
    streamRate: 5,
    channels: [{ type: "analog", port: "AIN0", channel: t4AI.AIN0, range: 10 }],
  }),
});

await client.close();
