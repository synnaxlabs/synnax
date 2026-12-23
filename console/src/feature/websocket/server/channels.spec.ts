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
import { describe, expect, it } from "vitest";

import { WebSocket } from "@/feature/websocket";
import { createServer } from "@/feature/websocket/testutil";

const client = createTestClient();

describe("WebSocket.Server.CHANNELS", async () => {
  const rack = await client.racks.create({ name: uniqueName("websocket_rack") });
  const [index, field, a, b] = await createOldChannels(client, [
    { name: uniqueName("websocket_time"), dataType: "timestamp", isIndex: true },
    { name: uniqueName("websocket_field"), dataType: "float64", virtual: true },
    { name: uniqueName("websocket_a"), dataType: "float64", virtual: true },
    { name: uniqueName("websocket_b"), dataType: "float64", virtual: true },
  ]);
  const reads = { "e#m": { index: index.key, channels: { "/a_b": field.key } } };

  it("should retrieve the name, rack, and channels of a server", async () => {
    const server = await createServer(client, rack.key);
    const holder = await WebSocket.Server.CHANNELS.retrieve(client, server.key);
    expect(holder).toEqual({
      key: server.key,
      name: server.name,
      rack: rack.key,
      read: {},
      write: {},
    });
  });

  it("should store the channels that a deploy made", async () => {
    const server = await createServer(client, rack.key);
    const holder = await WebSocket.Server.CHANNELS.retrieve(client, server.key);
    const before = { read: holder.read, write: holder.write };
    await WebSocket.Server.CHANNELS.store(
      client,
      {
        ...holder,
        read: reads,
        write: { "t#f": a.key },
      },
      before,
    );
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    // The record stores no index: each channel holds its own.
    expect(stored.reads).toEqual({ "e#m": { channels: { "/a_b": field.key } } });
    expect(stored.writes).toEqual({ "t#f": { channel: a.key } });
  });

  it("should keep the channels of two deploys saved together", async () => {
    const server = await createServer(client, rack.key);
    const holder = await WebSocket.Server.CHANNELS.retrieve(client, server.key);
    const before = { read: holder.read, write: holder.write };
    await Promise.all([
      WebSocket.Server.CHANNELS.store(
        client,
        { ...holder, write: { a: a.key } },
        before,
      ),
      WebSocket.Server.CHANNELS.store(
        client,
        { ...holder, write: { b: b.key } },
        before,
      ),
    ]);
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.writes).toEqual({ a: { channel: a.key }, b: { channel: b.key } });
  });

  it("should keep the channels that a concurrent deploy stored", async () => {
    const server = await createServer(client, rack.key);
    const holder = await WebSocket.Server.CHANNELS.retrieve(client, server.key);
    const before = { read: holder.read, write: holder.write };
    await WebSocket.Server.CHANNELS.store(
      client,
      { ...holder, write: { other: a.key } },
      before,
    );
    await WebSocket.Server.CHANNELS.store(
      client,
      { ...holder, write: { mine: b.key } },
      before,
    );
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.writes).toEqual({
      other: { channel: a.key },
      mine: { channel: b.key },
    });
  });

  it("should return the command channels as keys", async () => {
    const server = await client.websocket.servers.create({
      rack: rack.key,
      name: uniqueName("websocket_server"),
      address: { host: "127.0.0.1", port: 8765 },
      writes: { "t#f": { channel: a.key } },
    });
    expect(WebSocket.Server.CHANNELS.of(server).write).toEqual({ "t#f": a.key });
    expect(
      (await WebSocket.Server.CHANNELS.retrieve(client, server.key)).write,
    ).toEqual({
      "t#f": a.key,
    });
  });

  it("should remove a channel that a deploy dropped", async () => {
    const server = await createServer(client, rack.key);
    const holder = await WebSocket.Server.CHANNELS.retrieve(client, server.key);
    await WebSocket.Server.CHANNELS.store(
      client,
      { ...holder, write: { a: a.key, b: b.key } },
      { read: {}, write: {} },
    );
    await WebSocket.Server.CHANNELS.store(
      client,
      { ...holder, write: { a: a.key } },
      { read: {}, write: { a: a.key, b: b.key } },
    );
    const stored = await client.websocket.servers.retrieve({ key: server.key });
    expect(stored.writes).toEqual({ a: { channel: a.key } });
  });
});
