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

describe("LabJack.Device properties with typed devices", async () => {
  const rack = await client.racks.create({ name: uniqueName("labjack_rack") });
  let serial = rack.key * 10 + 5;
  const create = async () =>
    await client.labjack.devices.create({
      rack: rack.key,
      name: "Bench",
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model: "t7",
      identifier: "bench",
      ports: { model: "t7" },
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
