// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { kafka } from "@/kafka";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  createTestClient,
  expectClientCertificateSet,
  expectGroupMove,
  expectLive,
  expectProjectMove,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const token = (): string => `k${Math.random().toString(36).slice(2, 12)}`;

describe("Kafka cluster", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({
    name: "kafka-cluster-test",
    integrations: ["kafka"],
  });
  const create = async (name = uniqueName("Plant")): Promise<kafka.cluster.Cluster> =>
    await client.kafka.clusters.create({
      rack: rack.key,
      name,
      brokers: [{ host: "kafka.example.com" }],
    });

  describe("create", () => {
    it("should mint a key and store the cluster with its defaults", async () => {
      const b = await create();
      expect(b.key).not.toHaveLength(0);
      expect(b.transport).toEqual({ type: "plaintext" });
      expect(b.auth).toEqual({ mechanism: "none" });
      const retrieved = await client.kafka.clusters.retrieve({ key: b.key });
      expect(retrieved).toEqual(b);
    });

    it("should create several clusters", async () => {
      const [a, b] = [uniqueName("A"), uniqueName("B")];
      const clusters = await client.kafka.clusters.create([
        { rack: rack.key, name: a, brokers: [{ host: "a.example.com" }] },
        { rack: rack.key, name: b, brokers: [{ host: "b.example.com" }] },
      ]);
      expect(clusters.map(({ name }) => name)).toEqual([a, b]);
    });

    it("should throw a ValidationError for a rack that does not run Kafka", async () => {
      const plain = await client.racks.create({ name: "kafka-cluster-plain" });
      await expect(
        client.kafka.clusters.create({
          rack: plain.key,
          name: "Bad",
          brokers: [{ host: "kafka.example.com" }],
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic cluster when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.kafka.clusters.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            brokers: [{ host: "o.example.com" }],
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.kafka.clusters.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the cluster when a delete fails", async () => {
      const b = await create();
      await expect(
        client.kafka.clusters.delete(b.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.kafka.clusters.watch(b.key).getCached()).name).toBe(
        b.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the cluster", async () => {
      const b = await create();
      const retrieved = await client.kafka.clusters.retrieve({
        key: b.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(kafka.cluster.resourceID(b.key));
      expect(retrieved.status?.details.cluster).toBe(b.key);
    });

    it("should update the status of a cached cluster", async () => {
      const b = await create();
      const params = { key: b.key, includeStatus: true };
      onTestFinished(client.kafka.clusters.watch(params).onChange(() => {}));
      await client.kafka.clusters.retrieve(params);
      await client.statuses.set({
        owner: kafka.cluster.resourceID(b.key),
        name: b.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, cluster: b.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.kafka.clusters.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should filter clusters by rack", async () => {
      const b = await create();
      const clusters = await client.kafka.clusters.retrieve({ rack: rack.key });
      expect(clusters.map(({ key }) => key)).toContain(b.key);
    });

    it("should throw a NotFoundError for a missing cluster", async () => {
      await expect(
        client.kafka.clusters.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should set and clear the client certificate in both sessions", async () => {
      const b = await create();
      await client.kafka.clusters.dispatch(
        b.key,
        kafka.cluster.set({
          path: ["transport"],
          value: { type: "tls", server_trust: { type: "system_roots" } },
        }),
      );
      await other.kafka.clusters.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      await expectClientCertificateSet({
        client,
        set: (value) =>
          client.kafka.clusters.dispatch(
            b.key,
            kafka.cluster.set({ path: ["transport", "client_certificate"], value }),
          ),
        local: client.kafka.clusters.watch(b.key),
        remote: other.kafka.clusters.watch(b.key),
      });
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const name = uniqueName("Renamed");
      const b = await create();
      await client.kafka.clusters.dispatch(
        b.key,
        kafka.cluster.set({ path: ["name"], value: name }),
      );
      await client.kafka.clusters.dispatch(
        b.key,
        kafka.cluster.set({
          path: ["transport"],
          value: { type: "tls", server_trust: { type: "system_roots" } },
        }),
      );
      const retrieved = await client.kafka.clusters.retrieve({ key: b.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.transport).toMatchObject({ type: "tls" });
      expect(retrieved.brokers).toEqual(b.brokers);
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const name = uniqueName("Remote");
      const b = await create();
      await other.kafka.clusters.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      await client.kafka.clusters.dispatch(
        b.key,
        kafka.cluster.set({ path: ["name"], value: name }),
      );
      await expect
        .poll(async () => (await other.kafka.clusters.retrieve({ key: b.key })).name)
        .toBe(name);
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const b = await create();
      await expect(
        client.kafka.clusters.dispatch(
          b.key,
          kafka.cluster.set({ path: ["brokers"], value: [] }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing cluster", async () => {
      await expect(
        client.kafka.clusters.dispatch(
          uuid.create(),
          kafka.cluster.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should restore the cached cluster when a dispatch fails", async () => {
      const b = await create();
      await expect(
        client.kafka.clusters.dispatch(
          b.key,
          kafka.cluster.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.kafka.clusters.watch(b.key).getCached()).name).toBe(
        b.name,
      );
    });

    it("should throw before sending a set of the key", async () => {
      const b = await create();
      await expect(
        client.kafka.clusters.dispatch(b.key, [
          kafka.cluster.set({ path: ["name"], value: "Unsent" }),
          kafka.cluster.set({ path: ["key"], value: uuid.create() }),
        ]),
      ).rejects.toThrow('no editable field at "key"');
      expect((await client.kafka.clusters.retrieve({ key: b.key })).name).toBe(b.name);
    });

    it("should throw before sending a remove of a field the cluster requires", async () => {
      const b = await create();
      await expect(
        client.kafka.clusters.dispatch(
          b.key,
          kafka.cluster.remove({ path: [], key: "transport" }),
        ),
      ).rejects.toThrow();
      expect((await client.kafka.clusters.retrieve({ key: b.key })).name).toBe(b.name);
    });
  });

  describe("delete", () => {
    it("should delete the cluster", async () => {
      const b = await create();
      await client.kafka.clusters.delete(b.key);
      await expect(client.kafka.clusters.retrieve({ key: b.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a cluster another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.kafka.clusters.onSet((b) => seen.push(b.key));
      const b = await create();
      await expect.poll(() => seen).toContain(b.key);
      stop();
    });

    it("should drop a cluster another client deletes", async () => {
      const b = await create();
      await other.kafka.clusters.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.kafka.clusters.onDelete((key) => deleted.push(key));
      await client.kafka.clusters.delete(b.key);
      await expect.poll(() => deleted).toContain(b.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a cluster in a subscribed search", async () => {
      const name = token();
      const b = await create(name);
      const types: resource.Type[] = ["kafka_cluster"];
      const list = await subscribeSearch(client, { searchTerm: name, types });
      await client.kafka.clusters.dispatch(
        b.key,
        kafka.cluster.set({ path: ["name"], value: `${name} renamed` }),
      );
      const key = resource.idToString(kafka.cluster.resourceID(b.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${name} renamed`);
    });
  });

  describe("group", () => {
    it("should move a cluster into a group of its rack and back out", async () => {
      const { key } = await create();
      await expectGroupMove({
        client,
        rack: rack.key,
        records: client.kafka.clusters,
        key,
        id: kafka.cluster.resourceID(key),
      });
    });
  });

  describe("project", () => {
    it("should move a cluster into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.kafka.clusters, key });
    });
  });
});
