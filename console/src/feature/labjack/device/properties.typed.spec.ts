// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { LabJack } from "@/feature/labjack";
import { createAsyncSynnaxWrapper } from "@/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedLabJackDevices: true } };
});

const client = createTestClient();
const NONE = LabJack.Device.ZERO_PROPERTIES;

describe("LabJack.Device properties with typed devices", async () => {
  const rack = await client.racks.create({ name: uniqueName("labjack_rack") });
  let serial = rack.key * 1000 + 500;
  const create = async (model: "t4" | "t7" = "t7") =>
    await client.labjack.devices.create({
      rack: rack.key,
      name: "Bench",
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model,
      identifier: "bench",
      ports: { model },
    });
  const createChannel = async (isIndex: boolean, index?: number): Promise<number> =>
    (
      await client.channels.create({
        name: uniqueName("labjack_ch"),
        dataType: isIndex ? "timestamp" : "float32",
        isIndex,
        index,
      })
    ).key;

  it("should store read and write channels on the typed device", async () => {
    const dev = await create();
    const target = await LabJack.Device.retrieveTarget(client, dev.key);
    expect(target.configured).toBe(true);
    expect(target.rack).toBe(rack.key);
    const readIndex = await createChannel(true);
    const ain0 = await createChannel(false, readIndex);
    const stateIndex = await createChannel(true);
    const cmd = await createChannel(false, readIndex);
    const state = await createChannel(false, stateIndex);
    const after = {
      ...target.properties,
      readIndex,
      writeStateIndex: stateIndex,
      AI: { channels: { AIN0: ain0 } },
      DO: { channels: { DIO4: { command: cmd, state } } },
    };
    await LabJack.Device.writeProperties(client, dev.key, target.properties, after);
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.readIndex).toBe(readIndex);
    expect(stored.writeStateIndex).toBe(stateIndex);
    expect(stored.ports.analogInput).toEqual({ AIN0: ain0 });
    expect(stored.ports.digitalOutput).toEqual({ DIO4: { command: cmd, state } });
    const reread = await LabJack.Device.retrieveTarget(client, dev.key);
    expect(reread.properties).toEqual(after);
  });

  it("should keep a channel that another write stored", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const [a, b] = await Promise.all([0, 1].map(() => createChannel(false, index)));
    const add = async (port: string, key: number) =>
      await LabJack.Device.writeProperties(client, dev.key, properties, {
        ...properties,
        readIndex: index,
        AI: { channels: { [port]: key } },
      });
    await add("AIN0", a);
    await add("AIN1", b);
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.ports.analogInput).toEqual({ AIN0: a, AIN1: b });
  });

  it("should give a pin to the port that a later write maps", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const [input, cmd] = await Promise.all(
      [0, 1].map(() => createChannel(false, index)),
    );
    const read = { ...properties, readIndex: index, DI: { channels: { DIO4: input } } };
    await LabJack.Device.writeProperties(client, dev.key, properties, read);
    await LabJack.Device.writeProperties(client, dev.key, read, {
      ...read,
      DO: { channels: { DIO4: { command: cmd, state: 0 } } },
    });
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.ports.digitalInput).toEqual({});
    expect(stored.ports.digitalOutput).toEqual({ DIO4: { command: cmd } });
  });

  it("should store the state index without a pair that has no command", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const stateIndex = await createChannel(true);
    const state = await createChannel(false, stateIndex);
    await LabJack.Device.writeProperties(client, dev.key, properties, {
      ...properties,
      writeStateIndex: stateIndex,
      DO: { channels: { DIO4: { command: 0, state } } },
    });
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.writeStateIndex).toBe(stateIndex);
    expect(stored.ports.digitalOutput).toEqual({});
  });

  it("should attach a Mux80 when a T7 maps one of its ports", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const ain48 = await createChannel(false, index);
    await LabJack.Device.writeProperties(client, dev.key, properties, {
      ...properties,
      readIndex: index,
      AI: { channels: { AIN48: ain48 } },
    });
    const { ports } = await client.labjack.devices.retrieve({ key: dev.key });
    expect(ports).toMatchObject({ mux80Attached: true, analogInput: { AIN48: ain48 } });
  });

  it("should take the Mux80 address lines when a T7 maps a Mux80 port", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const dio20 = await createChannel(false, index);
    const withLine = {
      ...properties,
      readIndex: index,
      DI: { channels: { DIO20: dio20 } },
    };
    await LabJack.Device.writeProperties(client, dev.key, properties, withLine);
    const ain48 = await createChannel(false, index);
    await LabJack.Device.writeProperties(client, dev.key, withLine, {
      ...withLine,
      AI: { channels: { AIN48: ain48 } },
    });
    const { ports } = await client.labjack.devices.retrieve({ key: dev.key });
    expect(ports).toMatchObject({ mux80Attached: true });
    expect(ports.digitalInput).toEqual({});
  });

  it("should refuse an address line that the same write maps with a Mux80 port", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const [ain48, dio21] = await Promise.all(
      [0, 1].map(() => createChannel(false, index)),
    );
    await expect(
      LabJack.Device.writeProperties(client, dev.key, properties, {
        ...properties,
        readIndex: index,
        AI: { channels: { AIN48: ain48 } },
        DI: { channels: { DIO21: dio21 } },
      }),
    ).rejects.toThrow("DIO21 addresses the attached Mux80");
    const { ports } = await client.labjack.devices.retrieve({ key: dev.key });
    expect(ports).toMatchObject({ mux80Attached: false, analogInput: {} });
    expect(ports.digitalInput).toEqual({});
  });

  it("should detach the Mux80 when a later write maps an address line", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const [ain0, ain48, dio21] = await Promise.all(
      [0, 1, 2].map(() => createChannel(false, index)),
    );
    const withMux80 = {
      ...properties,
      readIndex: index,
      AI: { channels: { AIN0: ain0, AIN48: ain48 } },
    };
    await LabJack.Device.writeProperties(client, dev.key, properties, withMux80);
    await LabJack.Device.writeProperties(client, dev.key, withMux80, {
      ...withMux80,
      DO: { channels: { DIO21: { command: dio21, state: 0 } } },
    });
    const { ports } = await client.labjack.devices.retrieve({ key: dev.key });
    expect(ports).toMatchObject({
      mux80Attached: false,
      analogInput: { AIN0: ain0 },
      digitalOutput: { DIO21: { command: dio21 } },
    });
    expect(ports.analogInput).not.toHaveProperty("AIN48");
  });

  it("should give a T4 analog input the pin of its digital port", async () => {
    const dev = await create("t4");
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const [dio, ain] = await Promise.all([0, 1].map(() => createChannel(false, index)));
    const digital = {
      ...properties,
      readIndex: index,
      DI: { channels: { DIO4: dio } },
    };
    await LabJack.Device.writeProperties(client, dev.key, properties, digital);
    await LabJack.Device.writeProperties(client, dev.key, digital, {
      ...digital,
      AI: { channels: { AIN4: ain } },
    });
    const { ports } = await client.labjack.devices.retrieve({ key: dev.key });
    expect(ports.digitalInput).toEqual({});
    expect(ports.analogInput).toEqual({ AIN4: ain });
  });

  it("should remove the pairs that a write clears", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const cmd = await createChannel(false, index);
    const mapped = {
      ...properties,
      writeStateIndex: index,
      AO: { channels: { DAC0: { command: cmd, state: 0 } } },
    };
    await LabJack.Device.writeProperties(client, dev.key, properties, mapped);
    await LabJack.Device.writeProperties(client, dev.key, mapped, {
      ...mapped,
      AO: { channels: {} },
    });
    const { ports } = await client.labjack.devices.retrieve({ key: dev.key });
    expect(ports.analogOutput).toEqual({});
  });

  it("should take back a channel whose name exists with the same index", async () => {
    const index = await createChannel(true);
    const name = uniqueName("labjack_port");
    const [first] = await LabJack.Device.createChannels(
      client,
      [{ name, dataType: "float32", index }],
      NONE,
    );
    const [again] = await LabJack.Device.createChannels(
      client,
      [{ name, dataType: "float32", index }],
      NONE,
    );
    expect(again.key).toBe(first.key);
  });

  it("should take back an index channel whose name exists", async () => {
    const name = uniqueName("labjack_time");
    const index = { name, dataType: "timestamp", isIndex: true };
    const [first] = await LabJack.Device.createChannels(client, [index], NONE);
    const [again] = await LabJack.Device.createChannels(client, [index], NONE);
    expect(again.key).toBe(first.key);
  });

  it("should refuse a name that exists with another index", async () => {
    const name = uniqueName("labjack_port");
    const [a, b] = await Promise.all([0, 1].map(() => createChannel(true)));
    await LabJack.Device.createChannels(
      client,
      [{ name, dataType: "float32", index: a }],
      NONE,
    );
    await expect(
      LabJack.Device.createChannels(
        client,
        [{ name, dataType: "float32", index: b }],
        NONE,
      ),
    ).rejects.toThrow(`Channel ${name} already exists`);
  });

  it("should refuse a channel that another port holds", async () => {
    const index = await createChannel(true);
    const name = uniqueName("labjack_port");
    const ch = { name, dataType: "float32", index };
    const [first] = await LabJack.Device.createChannels(client, [ch], NONE);
    const mapped = {
      ...NONE,
      AI: { channels: { AIN0: first.key } },
    };
    await expect(LabJack.Device.createChannels(client, [ch], mapped)).rejects.toThrow(
      `Channel ${name} already belongs to another port`,
    );
  });

  it("should read the properties of a typed device in a hook", async () => {
    const dev = await create();
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => LabJack.Device.useProperties(dev.key), {
      wrapper,
    });
    await waitFor(() => expect(result.current?.identifier).toBe("bench"));
    expect(result.current?.AI.channels).toEqual({});
  });
});
