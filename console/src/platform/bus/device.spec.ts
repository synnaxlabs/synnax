// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { Bus } from "@/platform/bus";

const client = createTestClient();

let READ: udp.socket.Socket["reads"];
let A: number;
let B: number;
let C: number;

beforeAll(async () => {
  const [index, flow, a, b, c] = await client.channels.create([
    { name: uniqueName("udp_time"), dataType: "timestamp", isIndex: true },
    { name: uniqueName("udp_flow"), dataType: "float64", virtual: true },
    { name: uniqueName("udp_cmd_a"), dataType: "float64", virtual: true },
    { name: uniqueName("udp_cmd_b"), dataType: "float64", virtual: true },
    { name: uniqueName("udp_cmd_c"), dataType: "float64", virtual: true },
  ]);
  READ = {
    "entry_1#message": { index: index.key, channels: { "/flow_rate": flow.key } },
  };
  [A, B, C] = [a.key, b.key, c.key];
});

const createSocket = async (
  writes: udp.socket.Socket["writes"] = {},
): Promise<udp.socket.Socket> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const socket = await client.udp.sockets.create({
    rack: rack.key,
    name: uniqueName("socket"),
    local: { port: 5032 },
  });
  await client.udp.sockets.dispatch(socket.key, [
    udp.socket.set({ path: ["reads"], value: READ }),
    udp.socket.set({ path: ["writes"], value: writes }),
  ]);
  return await client.udp.sockets.retrieve({ key: socket.key });
};

const createStore = () => {
  const set = vi.fn(
    async (c: Synnax, key: string, changed: Partial<Bus.RecordChannels>) => {
      const actions: udp.socket.Action[] = [];
      if (changed.reads != null)
        actions.push(udp.socket.set({ path: ["reads"], value: changed.reads }));
      if (changed.writes != null)
        actions.push(udp.socket.set({ path: ["writes"], value: changed.writes }));
      await c.udp.sockets.dispatch(key, actions);
    },
  );
  const store = Bus.createRecordChannels<udp.socket.Socket>({
    retrieve: async (c, key) => await c.udp.sockets.retrieve({ key }),
    set,
  });
  return { store, set };
};

describe("Bus.createRecordChannels", () => {
  it("should hold the channels of each written field as bare keys", async () => {
    const socket = await createSocket({ "target_1#field_1": { channel: A } });
    const { store } = createStore();
    expect(store.of(socket)).toEqual({
      read: READ,
      write: { "target_1#field_1": A },
    });
  });

  it("should retrieve the record with its name, rack, and channels", async () => {
    const socket = await createSocket({ "target_1#field_1": { channel: A } });
    const { store } = createStore();
    expect(await store.retrieve(client, socket.key)).toEqual({
      key: socket.key,
      name: socket.name,
      rack: socket.rack,
      read: READ,
      write: { "target_1#field_1": A },
    });
  });

  it("should store the written fields as channel objects", async () => {
    const socket = await createSocket();
    const { store } = createStore();
    const holder = await store.retrieve(client, socket.key);
    const before = { read: holder.read, write: holder.write };
    await store.store(client, { ...holder, write: { "target_1#field_1": A } }, before);
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    expect(stored.writes).toEqual({ "target_1#field_1": { channel: A } });
    expect(stored.reads).toEqual(READ);
  });

  it("should replace only the map that changed", async () => {
    const socket = await createSocket();
    const { store, set } = createStore();
    const holder = await store.retrieve(client, socket.key);
    const before = { read: holder.read, write: holder.write };
    await store.store(client, { ...holder, write: { "t#f": B } }, before);
    expect(set).toHaveBeenCalledWith(client, socket.key, {
      writes: { "t#f": { channel: B } },
    });
  });

  it("should write nothing when no channel changed", async () => {
    const socket = await createSocket();
    const { store, set } = createStore();
    const holder = await store.retrieve(client, socket.key);
    await store.store(client, holder, { read: holder.read, write: holder.write });
    expect(set).not.toHaveBeenCalled();
  });

  it("should keep the channels that a concurrent deploy stored", async () => {
    const socket = await createSocket();
    const { store } = createStore();
    const holder = await store.retrieve(client, socket.key);
    const before = { read: holder.read, write: holder.write };
    await client.udp.sockets.dispatch(
      socket.key,
      udp.socket.set({ path: ["writes"], value: { "other#f": { channel: C } } }),
    );
    await store.store(client, { ...holder, write: { "t#f": B } }, before);
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    expect(stored.writes).toEqual({
      "other#f": { channel: C },
      "t#f": { channel: B },
    });
  });
});
