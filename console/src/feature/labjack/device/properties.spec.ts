// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOldChannels, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";
import { Task } from "@/platform/task";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();
const NONE: LabJack.Device.Properties = {
  identifier: "",
  AI: { channels: {} },
  AO: { channels: {} },
  DI: { channels: {} },
  DO: { channels: {} },
};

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
      await createOldChannels(client, [
        {
          name: uniqueName("labjack_ch"),
          dataType: isIndex ? "timestamp" : "float32",
          isIndex,
          index,
        },
      ])
    )[0].key;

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
      AI: { channels: { AIN0: ain0 } },
      DO: { channels: { DIO4: { command: cmd, state } } },
    };
    await LabJack.Device.writeProperties(client, dev.key, target.properties, after);
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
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
    const read = { ...properties, DI: { channels: { DIO4: input } } };
    await LabJack.Device.writeProperties(client, dev.key, properties, read);
    await LabJack.Device.writeProperties(client, dev.key, read, {
      ...read,
      DO: { channels: { DIO4: { command: cmd, state: 0 } } },
    });
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.ports.digitalInput).toEqual({});
    expect(stored.ports.digitalOutput).toEqual({ DIO4: { command: cmd } });
  });

  it("should not store a pair that has no command", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const stateIndex = await createChannel(true);
    const state = await createChannel(false, stateIndex);
    await LabJack.Device.writeProperties(client, dev.key, properties, {
      ...properties,
      DO: { channels: { DIO4: { command: 0, state } } },
    });
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.ports.digitalOutput).toEqual({});
  });

  it("should attach a Mux80 when a T7 maps one of its ports", async () => {
    const dev = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, dev.key);
    const index = await createChannel(true);
    const ain48 = await createChannel(false, index);
    await LabJack.Device.writeProperties(client, dev.key, properties, {
      ...properties,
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

  const createPort = async (name: string, defaultName: string, properties = NONE) =>
    await Task.withNewChannels(
      client,
      async (create) =>
        await LabJack.Device.createChannels(
          client,
          create,
          [{ name, defaultName, dataType: "float32" }],
          properties,
        ),
    );

  it("should create a channel with no index", async () => {
    const name = uniqueName("labjack_port");
    const [{ key }] = await createPort("", name);
    const ch = await client.channels.retrieve(key);
    expect([ch.isIndex, ch.index, ch.virtual]).toEqual([false, 0, false]);
  });

  it("should take back a channel that has the default name", async () => {
    const name = uniqueName("labjack_port");
    const [first] = await createPort("", name);
    const [again] = await createPort("", name);
    expect(again.key).toBe(first.key);
  });

  it("should take back a channel on an index that has the default name", async () => {
    const index = await createChannel(true);
    const name = uniqueName("labjack_port");
    const [old] = await createOldChannels(client, [
      { name, dataType: "float32", index },
    ]);
    const [again] = await createPort("", name);
    expect(again.key).toBe(old.key);
  });

  it("should refuse a name that the user gave when a channel has it", async () => {
    const name = uniqueName("labjack_port");
    await createPort("", name);
    await expect(createPort(name, uniqueName("labjack_port"))).rejects.toThrow(name);
  });

  it("should refuse a channel that another port holds", async () => {
    const name = uniqueName("labjack_port");
    const [first] = await createPort("", name);
    const mapped = { ...NONE, AI: { channels: { AIN0: first.key } } };
    await expect(createPort("", name, mapped)).rejects.toThrow(
      `Channel ${name} already belongs to another port`,
    );
  });

  it("should refuse a default name whose channel another device holds", async () => {
    const other = await create();
    const { properties } = await LabJack.Device.retrieveTarget(client, other.key);
    const name = uniqueName("labjack_port");
    const [{ key }] = await createPort("", name);
    await LabJack.Device.writeProperties(client, other.key, properties, {
      ...properties,
      AI: { channels: { AIN0: key } },
    });
    await expect(createPort("", name)).rejects.toThrow(
      `Channel ${name} already belongs to the device ${other.name}. Give this port ` +
        "another channel name, or change the identifier of one device.",
    );
  });

  it("should create no channel when another port holds one of the names", async () => {
    const [free, held] = [uniqueName("labjack_port"), uniqueName("labjack_port")];
    const [{ key }] = await createPort("", held);
    const mapped = { ...NONE, AI: { channels: { AIN0: key } } };
    await expect(
      LabJack.Device.createChannels(
        client,
        async (channels) => await client.channels.create(channels),
        [free, held].map((defaultName) => ({
          name: "",
          defaultName,
          dataType: "float32",
        })),
        mapped,
      ),
    ).rejects.toThrow(`Channel ${held} already belongs to another port`);
    expect(await client.channels.retrieve({ where: { name: { eq: free } } })).toEqual(
      [],
    );
  });

  it("should return kept and new channels in the order of the ports", async () => {
    const names = [1, 2, 3].map(() => uniqueName("labjack_port"));
    const [kept] = await createPort("", names[1]);
    const made = await Task.withNewChannels(
      client,
      async (create) =>
        await LabJack.Device.createChannels(
          client,
          create,
          names.map((name, i) => ({
            name: i === 2 ? name : "",
            defaultName: name,
            dataType: "float32",
          })),
          NONE,
        ),
    );
    expect(made.map(({ name }) => name)).toEqual(names);
    expect(made[1].key).toBe(kept.key);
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
