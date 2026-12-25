// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { kafka } from "@synnaxlabs/client";
import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import { DataType, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Kafka } from "@/feature/kafka";
import { createKafkaCluster } from "@/feature/kafka/testutil";

const client = createTestClient();

const MESSAGE = uuid.create();

const read = (overrides: Partial<kafka.cluster.Read> = {}): kafka.cluster.Read => ({
  topic: "plant",
  message: MESSAGE,
  pointer: "/v",
  channel: 2,
  ...overrides,
});

describe("Kafka.Task.storedOf", () => {
  it("should hold the reads of a message by its record and pointer", () => {
    const stored = Kafka.Task.storedOf({
      reads: [
        read(),
        read({ pointer: "/w", channel: 3 }),
        read({ recordKey: "pump-1", channel: 4 }),
      ],
    });
    expect(stored).toEqual({
      [`plant##${MESSAGE}`]: { channels: { "/v": 2, "/w": 3 } },
      [`plant#pump-1#${MESSAGE}`]: { channels: { "/v": 4 } },
    });
  });

  it("should keep the first read of a pointer", () => {
    const stored = Kafka.Task.storedOf({ reads: [read(), read({ channel: 7 })] });
    expect(stored[`plant##${MESSAGE}`].channels).toEqual({ "/v": 2 });
  });
});

describe("Kafka.Task.bind", () => {
  const binding = (
    channel: number,
    overrides: Partial<Kafka.Task.ReadBinding> = {},
  ): Kafka.Task.ReadBinding => ({
    topic: "plant",
    recordKey: "",
    message: MESSAGE,
    pointer: "/v",
    channel,
    ...overrides,
  });

  it("should store a read of its channel", async () => {
    const cluster = await createKafkaCluster(client);
    const data = await newStoredChannel(client);
    await Kafka.Task.bind(client, cluster, [binding(data.key)]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads).toEqual([
      {
        topic: "plant",
        message: MESSAGE,
        pointer: "/v",
        channel: data.key,
      },
    ]);
  });

  it("should store a read after a person deletes the channel of another", async () => {
    const cluster = await createKafkaCluster(client);
    const gone = await newStoredChannel(client);
    const data = await newStoredChannel(client);
    const retrieve = async () =>
      await client.kafka.clusters.retrieve({ key: cluster.key });
    await Kafka.Task.bind(client, cluster, [binding(gone.key, { pointer: "/old" })]);
    expect((await retrieve()).reads).toHaveLength(1);
    await client.channels.delete(gone.key);
    await expect.poll(async () => (await retrieve()).reads).toEqual([]);
    await Kafka.Task.bind(client, cluster, [binding(data.key)]);
    expect((await retrieve()).reads.map(({ channel }) => channel)).toEqual([data.key]);
  });

  it("should store the record key of a keyed read", async () => {
    const cluster = await createKafkaCluster(client);
    const data = await newStoredChannel(client);
    await Kafka.Task.bind(client, cluster, [
      binding(data.key, { recordKey: "pump-1" }),
    ]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads[0].recordKey).toBe("pump-1");
  });

  it("should replace the stored read of a pointer", async () => {
    const old = await newStoredChannel(client);
    const data = await newStoredChannel(client);
    const cluster = await createKafkaCluster(client, {
      reads: [read({ channel: old.key })],
    });
    await Kafka.Task.bind(client, cluster, [binding(data.key)]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads.map(({ channel }) => channel)).toEqual([data.key]);
  });

  it("should keep the stored reads of other pointers", async () => {
    const other = await newStoredChannel(client);
    const data = await newStoredChannel(client);
    const cluster = await createKafkaCluster(client, {
      reads: [read({ pointer: "/w", channel: other.key })],
    });
    await Kafka.Task.bind(client, cluster, [binding(data.key)]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads.map(({ channel }) => channel)).toEqual([other.key, data.key]);
  });

  it("should store a read of a virtual channel", async () => {
    const cluster = await createKafkaCluster(client);
    const virtual = await client.channels.create({
      name: uniqueName("virtual"),
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    await Kafka.Task.bind(client, cluster, [binding(virtual.key)]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads.map(({ channel }) => channel)).toEqual([virtual.key]);
  });

  it("should skip a deleted channel and a second read of a channel", async () => {
    const cluster = await createKafkaCluster(client);
    const deleted = await newStoredChannel(client);
    await client.channels.delete(deleted.key);
    const data = await newStoredChannel(client);
    await Kafka.Task.bind(client, cluster, [
      binding(deleted.key),
      binding(data.key, { pointer: "/w" }),
      binding(data.key, { pointer: "/x" }),
    ]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads.map(({ pointer }) => pointer)).toEqual(["/w"]);
  });

  it("should keep a read that another deploy stored after the form loaded", async () => {
    const cluster = await createKafkaCluster(client);
    const other = await newStoredChannel(client);
    await Kafka.Task.bind(client, cluster, [binding(other.key, { pointer: "/w" })]);
    const data = await newStoredChannel(client);
    await Kafka.Task.bind(client, cluster, [binding(data.key)]);
    const { reads } = await client.kafka.clusters.retrieve({ key: cluster.key });
    expect(reads.map(({ channel }) => channel)).toEqual([other.key, data.key]);
  });
});
