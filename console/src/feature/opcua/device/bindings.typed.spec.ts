// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { OPCUA } from "@/feature/opcua";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedOPCUAServers: true } };
});

const client = createTestClient();
const NODE = "nsu=urn:bench;s=Temperature";

describe("OPCUA.Device bindings with typed servers", async () => {
  const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
  const create = async () =>
    await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
  const createChannel = async (isIndex: boolean, index?: number): Promise<number> =>
    (
      await client.channels.create({
        name: uniqueName("opcua_ch"),
        dataType: isIndex ? "timestamp" : "float32",
        isIndex,
        index,
      })
    ).key;

  it("should store reads with their index and writes on the typed server", async () => {
    const server = await create();
    const target = await OPCUA.Device.retrieveTarget(client, server.key);
    expect(target.name).toBe(server.name);
    expect(target.rack).toBe(rack.key);
    const index = await createChannel(true);
    const temperature = await createChannel(false, index);
    const pressure = await createChannel(false, index);
    const cmd = await createChannel(false, await createChannel(true));
    const after = deep.copy(target.bindings);
    after.read.channels[NODE] = temperature;
    after.read.fields.push({ nodeId: "i=2258", field: "Pressure", channel: pressure });
    after.write.channels[NODE] = cmd;
    await OPCUA.Device.writeBindings(client, server.key, target.bindings, after);
    const stored = await client.opcua.servers.retrieve({ key: server.key });
    expect(stored.reads).toEqual(
      expect.arrayContaining([
        {
          key: String(temperature),
          node: NODE,
          field: "",
          index,
          channel: temperature,
        },
        {
          key: String(pressure),
          node: "i=2258",
          field: "Pressure",
          index,
          channel: pressure,
        },
      ]),
    );
    expect(stored.writes).toEqual([{ key: String(cmd), node: NODE, channel: cmd }]);
    const reread = await OPCUA.Device.retrieveTarget(client, server.key);
    expect(reread.bindings).toEqual({
      ...after,
      read: { ...after.read, indexes: [index] },
    });
  });

  it("should bind an index channel to its own node", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const index = await createChannel(true);
    const after = deep.copy(bindings);
    after.read.channels[NODE] = index;
    await OPCUA.Device.writeBindings(client, server.key, bindings, after);
    const stored = await client.opcua.servers.retrieve({ key: server.key });
    expect(stored.reads).toEqual([
      { key: String(index), node: NODE, field: "", index, channel: index },
    ]);
  });

  it("should park a node that names its namespace by index as unresolved", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const index = await createChannel(true);
    const ch = await createChannel(false, index);
    const after = deep.copy(bindings);
    after.read.channels["ns=2;s=Tag"] = ch;
    await OPCUA.Device.writeBindings(client, server.key, bindings, after);
    const stored = await client.opcua.servers.retrieve({ key: server.key });
    expect(stored.reads).toEqual([]);
    expect(stored.unresolved).toEqual([
      {
        kind: "read",
        key: String(ch),
        node: "ns=2;s=Tag",
        field: "",
        index,
        channel: ch,
      },
    ]);
    const reread = await OPCUA.Device.retrieveTarget(client, server.key);
    expect(reread.bindings.read.channels).toEqual({ "ns=2;s=Tag": ch });
  });

  it("should keep a binding that another write stored", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const index = await createChannel(true);
    const [a, b] = await Promise.all([0, 1].map(() => createChannel(false, index)));
    const first = deep.copy(bindings);
    first.read.channels["nsu=urn:bench;s=A"] = a;
    await OPCUA.Device.writeBindings(client, server.key, bindings, first);
    const second = deep.copy(bindings);
    second.read.channels["nsu=urn:bench;s=B"] = b;
    await OPCUA.Device.writeBindings(client, server.key, bindings, second);
    const { reads } = await client.opcua.servers.retrieve({ key: server.key });
    expect(reads.map(({ channel }) => channel).sort()).toEqual([a, b].sort());
  });

  it("should replace the read of a node that binds another channel", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const index = await createChannel(true);
    const [a, b] = await Promise.all([0, 1].map(() => createChannel(false, index)));
    const first = deep.copy(bindings);
    first.read.channels[NODE] = a;
    await OPCUA.Device.writeBindings(client, server.key, bindings, first);
    const second = deep.copy(first);
    second.read.channels[NODE] = b;
    await OPCUA.Device.writeBindings(client, server.key, first, second);
    const { reads } = await client.opcua.servers.retrieve({ key: server.key });
    expect(reads).toEqual([
      { key: String(b), node: NODE, field: "", index, channel: b },
    ]);
  });

  it("should send nothing when no binding changes", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const dispatch = vi.spyOn(client.opcua.servers, "dispatch");
    await OPCUA.Device.writeBindings(client, server.key, bindings, deep.copy(bindings));
    expect(dispatch).not.toHaveBeenCalled();
    dispatch.mockRestore();
  });

  it("should find a read whose node the Core rewrote by its channel", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const index = await createChannel(true);
    const ch = await createChannel(false, index);
    const source = { nodeId: "ns=0;I=2258", field: "", channel: 0 };
    const after = deep.copy(bindings);
    OPCUA.Device.bindRead(after, source, ch);
    await OPCUA.Device.writeBindings(client, server.key, bindings, after);
    const reread = await OPCUA.Device.retrieveTarget(client, server.key);
    expect(reread.bindings.read.channels).toEqual({ "i=2258": ch });
    const held = { ...source, channel: ch };
    expect(OPCUA.Device.readChannel(reread.bindings, held)).toBe(ch);
    const rebound = deep.copy(reread.bindings);
    OPCUA.Device.bindRead(rebound, held, ch);
    const dispatch = vi.spyOn(client.opcua.servers, "dispatch");
    await OPCUA.Device.writeBindings(client, server.key, reread.bindings, rebound);
    expect(dispatch).not.toHaveBeenCalled();
    dispatch.mockRestore();
  });

  it("should replace a read that the scan task resolved", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const index = await createChannel(true);
    const [old, next] = await Promise.all(
      [0, 1].map(() => createChannel(false, index)),
    );
    const source = { nodeId: "ns=2;s=Tag", field: "", channel: 0 };
    const parked = deep.copy(bindings);
    OPCUA.Device.bindRead(parked, source, old);
    await OPCUA.Device.writeBindings(client, server.key, bindings, parked);
    const resolved = "nsu=urn:bench;s=Tag";
    await client.opcua.servers.dispatch(server.key, [
      {
        type: "remove",
        remove: { path: ["unresolved"], key: String(old), guards: [] },
      },
      {
        type: "insert",
        insert: {
          path: ["reads"],
          value: { key: String(old), node: resolved, field: "", index, channel: old },
          guards: [],
        },
      },
    ]);
    const reread = await OPCUA.Device.retrieveTarget(client, server.key);
    const held = { ...source, channel: old };
    expect(OPCUA.Device.readChannel(reread.bindings, held)).toBe(old);
    const after = deep.copy(reread.bindings);
    OPCUA.Device.bindRead(after, held, next);
    await OPCUA.Device.writeBindings(client, server.key, reread.bindings, after);
    const stored = await client.opcua.servers.retrieve({ key: server.key });
    expect(stored.reads).toEqual([]);
    expect(stored.unresolved).toEqual([
      {
        kind: "read",
        key: String(next),
        node: "ns=2;s=Tag",
        field: "",
        index,
        channel: next,
      },
    ]);
  });

  it("should find and replace a command by its channel", async () => {
    const server = await create();
    const { bindings } = await OPCUA.Device.retrieveTarget(client, server.key);
    const [old, next] = await Promise.all(
      [0, 1].map(async () => await createChannel(false, await createChannel(true))),
    );
    const source = { nodeId: "ns=0;I=85", cmdChannel: 0 };
    const first = deep.copy(bindings);
    OPCUA.Device.bindCommand(first, source, old);
    await OPCUA.Device.writeBindings(client, server.key, bindings, first);
    const reread = await OPCUA.Device.retrieveTarget(client, server.key);
    expect(reread.bindings.write.channels).toEqual({ "i=85": old });
    const held = { ...source, cmdChannel: old };
    expect(OPCUA.Device.commandChannel(reread.bindings, held)).toBe(old);
    const after = deep.copy(reread.bindings);
    OPCUA.Device.bindCommand(after, held, next);
    await OPCUA.Device.writeBindings(client, server.key, reread.bindings, after);
    const { writes } = await client.opcua.servers.retrieve({ key: server.key });
    expect(writes).toEqual([{ key: String(next), node: "i=85", channel: next }]);
  });
});
