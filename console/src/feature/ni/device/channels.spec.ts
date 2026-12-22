// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const EMPTY: NI.Device.ReadChannels = { channels: {} };

const createDevice = async (configured = true) => {
  const rack = await client.racks.create({ name: uniqueName("ni_rack") });
  return await client.ni.devices.create({
    rack: rack.key,
    name: uniqueName("ni_dev"),
    resourceName: id.create(),
    model: "PXIe-4300",
    identifier: configured ? "dev1" : undefined,
    alias: "cDAQ1Mod1",
  });
};

const createIndex = async (): Promise<number> =>
  (
    await client.channels.create({
      name: uniqueName("ni_time"),
      dataType: "timestamp",
      isIndex: true,
    })
  ).key;

const createData = async (index: number): Promise<number> =>
  (
    await client.channels.create({
      name: uniqueName("ni_data"),
      dataType: "float32",
      index,
    })
  ).key;

describe("NI.Device read channels with typed devices", () => {
  it("should store analog input channels and the built-in sensor on the device", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const [ai0, ai3, temp] = await Promise.all([1, 2, 3].map(() => createData(index)));
    const channels = { "0": ai0, "3": ai3, [NI.Device.BUILTIN_TEMP_KEY]: temp };
    await NI.Device.writeChannels(client, dev.key, "analogInput", EMPTY, {
      channels,
    });
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.analogInput).toEqual({
      temperature: temp,
      channels: { 0: ai0, 3: ai3 },
    });
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "analogInput");
    expect(target.configured).toBe(true);
    expect(target.channels).toEqual({ channels });
  });

  it("should store each counter's channel", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const ctr1 = await createData(index);
    await NI.Device.writeChannels(client, dev.key, "counterInput", EMPTY, {
      channels: { "1": ctr1 },
    });
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.counterInput).toEqual({ 1: { channel: ctr1 } });
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "counterInput");
    expect(target.channels).toEqual({ channels: { "1": ctr1 } });
  });

  it("should keep the other configuration fields of the device", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const [ctr0, ai0] = await Promise.all([1, 2].map(() => createData(index)));
    await NI.Device.writeChannels(client, dev.key, "counterInput", EMPTY, {
      channels: { "0": ctr0 },
    });
    await NI.Device.writeChannels(client, dev.key, "analogInput", EMPTY, {
      channels: { "0": ai0 },
    });
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.name).toBe(dev.name);
    expect(stored.identifier).toBe("dev1");
    expect(stored.counterInput).toEqual({ 0: { channel: ctr0 } });
  });

  it("should keep both kinds when two kinds are written at once", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const [ctr0, ai0] = await Promise.all([1, 2].map(() => createData(index)));
    await Promise.all([
      NI.Device.writeChannels(client, dev.key, "counterInput", EMPTY, {
        channels: { "0": ctr0 },
      }),
      NI.Device.writeChannels(client, dev.key, "analogInput", EMPTY, {
        channels: { "0": ai0 },
      }),
    ]);
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.counterInput).toEqual({ 0: { channel: ctr0 } });
    expect(stored.analogInput.channels).toEqual({ 0: ai0 });
  });

  it("should give the stored alias as the location of a target", async () => {
    const dev = await createDevice();
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "analogInput");
    expect(target.location).toBe("cDAQ1Mod1");
  });

  it("should report a device without an identifier as unconfigured", async () => {
    const dev = await createDevice(false);
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "analogInput");
    expect(target.configured).toBe(false);
  });

  it("should keep the channels another write stored since the snapshot", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const [ai0, ai1] = await Promise.all([1, 2].map(() => createData(index)));
    await NI.Device.writeChannels(client, dev.key, "analogInput", EMPTY, {
      channels: { "0": ai0 },
    });
    await NI.Device.writeChannels(
      client,
      dev.key,
      "analogInput",
      { channels: {} },
      { channels: { "1": ai1 } },
    );
    const { analogInput } = await client.ni.devices.retrieve({ key: dev.key });
    expect(analogInput.channels).toEqual({ 0: ai0, 1: ai1 });
  });

  it("should delete a created index when no counter holds a channel on it", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    await NI.Device.writeChannels(
      client,
      dev.key,
      "counterInput",
      EMPTY,
      { channels: {} },
      index,
    );
    await expect(client.channels.retrieve(index)).rejects.toThrow(NotFoundError);
  });

  it("should keep a created index that a channel of the kind sits on", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const ai0 = await createData(index);
    await NI.Device.writeChannels(
      client,
      dev.key,
      "analogInput",
      EMPTY,
      { channels: { "0": ai0 } },
      index,
    );
    expect((await client.channels.retrieve(index)).key).toBe(index);
  });

  it("should keep an index that the write did not create", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    await NI.Device.writeChannels(client, dev.key, "digitalInput", EMPTY, EMPTY);
    expect((await client.channels.retrieve(index)).key).toBe(index);
  });

  it("should store digital input lines by port", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const [p0l1, p1l2] = await Promise.all([1, 2].map(() => createData(index)));
    const channels = { "0l1": p0l1, "1l2": p1l2 };
    await NI.Device.writeChannels(client, dev.key, "digitalInput", EMPTY, {
      channels,
    });
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.digitalInput).toEqual({
      0: { lines: { 1: p0l1 } },
      1: { lines: { 2: p1l2 } },
    });
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "digitalInput");
    expect(target.channels).toEqual({ channels });
  });

  it("should store analog output commands and states", async () => {
    const dev = await createDevice();
    const [command, state] = await Promise.all(
      [1, 2].map(async () => await createData(await createIndex())),
    );
    const channels = { "2": { command, state } };
    await NI.Device.writeChannels(
      client,
      dev.key,
      "analogOutput",
      { channels: {} },
      { channels },
    );
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.analogOutput).toEqual({ 2: { command, state } });
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "analogOutput");
    expect(target.channels).toEqual({ channels });
  });

  it("should keep a command and state pair another write stored since the snapshot", async () => {
    const dev = await createDevice();
    const stateIndex = await createIndex();
    const [a, b, c] = await Promise.all(
      [1, 2, 3].map(async () => ({
        command: await createData(await createIndex()),
        state: await createData(stateIndex),
      })),
    );
    const empty: NI.Device.WriteChannels = { channels: {} };
    const snapshot = { channels: { "0": a } };
    await NI.Device.writeChannels(client, dev.key, "analogOutput", empty, snapshot);
    await NI.Device.writeChannels(client, dev.key, "analogOutput", snapshot, {
      channels: { "0": b },
    });
    await NI.Device.writeChannels(client, dev.key, "analogOutput", snapshot, {
      channels: { "0": { ...a }, "1": c },
    });
    const { analogOutput } = await client.ni.devices.retrieve({ key: dev.key });
    expect(analogOutput).toEqual({ 0: b, 1: c });
  });

  it("should delete a created state index when no line holds a state on it", async () => {
    const dev = await createDevice();
    const stateIndex = await createIndex();
    const command = await createData(await createIndex());
    await NI.Device.writeChannels(
      client,
      dev.key,
      "digitalOutput",
      { channels: {} },
      { channels: { "0l3": { command, state: 0 } } },
      stateIndex,
    );
    await expect(client.channels.retrieve(stateIndex)).rejects.toThrow(NotFoundError);
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.digitalOutput).toEqual({ 0: { lines: { 3: { command } } } });
  });

  it("should store digital output lines by port", async () => {
    const dev = await createDevice();
    const [command, state] = await Promise.all(
      [1, 2].map(async () => await createData(await createIndex())),
    );
    const channels = { "0l3": { command, state } };
    await NI.Device.writeChannels(
      client,
      dev.key,
      "digitalOutput",
      { channels: {} },
      { channels },
    );
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.digitalOutput).toEqual({
      0: { lines: { 3: { command, state } } },
    });
    const [target] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "digitalOutput",
    );
    expect(target.channels).toEqual({ channels });
  });

  it("should drop a digital output line with no command channel", async () => {
    const dev = await createDevice();
    const state = await createData(await createIndex());
    await NI.Device.writeChannels(
      client,
      dev.key,
      "digitalOutput",
      { channels: {} },
      { channels: { "0l3": { command: 0, state } } },
    );
    const stored = await client.ni.devices.retrieve({ key: dev.key });
    expect(stored.digitalOutput[0]?.lines ?? {}).toEqual({});
  });
});

describe("NI.Device.useTargets with typed devices", () => {
  it("should return undefined for no keys", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client: null });
    const { result } = renderHook(() => NI.Device.useTargets([], "analogInput"), {
      wrapper,
    });
    expect(result.current).toBeUndefined();
  });

  it("should map the analog input channels of each typed device", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const ai2 = await createData(index);
    const after = { channels: { "2": ai2 } };
    await NI.Device.writeChannels(client, dev.key, "analogInput", EMPTY, after);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => NI.Device.useTargets([dev.key], "analogInput"),
      { wrapper },
    );
    await waitFor(() => expect(result.current).toHaveLength(1));
    expect(result.current?.[0].channels).toEqual(after);
  });

  it("should map the counter input channels of each typed device", async () => {
    const dev = await createDevice();
    const index = await createIndex();
    const ctr0 = await createData(index);
    const after = { channels: { "0": ctr0 } };
    await NI.Device.writeChannels(client, dev.key, "counterInput", EMPTY, after);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => NI.Device.useTargets([dev.key], "counterInput"),
      { wrapper },
    );
    await waitFor(() => expect(result.current).toHaveLength(1));
    expect(result.current?.[0].channels).toEqual(after);
  });
});
