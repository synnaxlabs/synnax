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

import { UDP } from "@/feature/udp";
import { createSocket } from "@/feature/udp/testutil";

const client = createTestClient();

describe("UDP.Socket.CHANNELS", async () => {
  const rack = await client.racks.create({ name: uniqueName("udp_rack") });
  const [index, field, a, b] = await createOldChannels(client, [
    { name: uniqueName("udp_time"), dataType: "timestamp", isIndex: true },
    { name: uniqueName("udp_field"), dataType: "float64", virtual: true },
    { name: uniqueName("udp_a"), dataType: "float64", virtual: true },
    { name: uniqueName("udp_b"), dataType: "float64", virtual: true },
  ]);
  const reads = { "e#m": { index: index.key, channels: { "/a_b": field.key } } };

  it("should retrieve the name, rack, and channels of a socket", async () => {
    const socket = await createSocket(client, rack.key);
    const holder = await UDP.Socket.CHANNELS.retrieve(client, socket.key);
    expect(holder).toEqual({
      key: socket.key,
      name: socket.name,
      rack: rack.key,
      read: {},
      write: {},
    });
  });

  it("should store the channels that a deploy made", async () => {
    const socket = await createSocket(client, rack.key);
    const holder = await UDP.Socket.CHANNELS.retrieve(client, socket.key);
    const before = { read: holder.read, write: holder.write };
    await UDP.Socket.CHANNELS.store(
      client,
      {
        ...holder,
        read: reads,
        write: { "t#f": a.key },
      },
      before,
    );
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    // The record stores no index: each channel holds its own.
    expect(stored.reads).toEqual({ "e#m": { channels: { "/a_b": field.key } } });
    expect(stored.writes).toEqual({ "t#f": { channel: a.key } });
  });

  it("should keep the channels that a concurrent deploy stored", async () => {
    const socket = await createSocket(client, rack.key);
    const holder = await UDP.Socket.CHANNELS.retrieve(client, socket.key);
    const before = { read: holder.read, write: holder.write };
    await UDP.Socket.CHANNELS.store(
      client,
      { ...holder, write: { other: a.key } },
      before,
    );
    await UDP.Socket.CHANNELS.store(
      client,
      { ...holder, write: { mine: b.key } },
      before,
    );
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    expect(stored.writes).toEqual({
      other: { channel: a.key },
      mine: { channel: b.key },
    });
  });

  it("should return the command channels as keys", async () => {
    const socket = await client.udp.sockets.create({
      rack: rack.key,
      name: uniqueName("udp_socket"),
      local: { port: 5032 },
      writes: { "t#f": { channel: a.key } },
    });
    expect(UDP.Socket.CHANNELS.of(socket).write).toEqual({ "t#f": a.key });
    expect((await UDP.Socket.CHANNELS.retrieve(client, socket.key)).write).toEqual({
      "t#f": a.key,
    });
  });

  it("should remove a channel that a deploy dropped", async () => {
    const socket = await createSocket(client, rack.key);
    const holder = await UDP.Socket.CHANNELS.retrieve(client, socket.key);
    await UDP.Socket.CHANNELS.store(
      client,
      { ...holder, write: { a: a.key, b: b.key } },
      { read: {}, write: {} },
    );
    await UDP.Socket.CHANNELS.store(
      client,
      { ...holder, write: { a: a.key } },
      { read: {}, write: { a: a.key, b: b.key } },
    );
    const stored = await client.udp.sockets.retrieve({ key: socket.key });
    expect(stored.writes).toEqual({ a: { channel: a.key } });
  });
});
