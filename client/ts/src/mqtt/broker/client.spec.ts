// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { group } from "@/group";
import { NotFoundError, ValidationError } from "@/index";
import { mqtt } from "@/mqtt";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  CERTIFICATE,
  createTestClient,
  expectLive,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const token = (): string => `m${Math.random().toString(36).slice(2, 12)}`;

describe("MQTT broker", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({
    name: "mqtt-broker-test",
    integrations: ["mqtt"],
  });
  const create = async (name = "Plant"): Promise<mqtt.broker.Broker> =>
    await client.mqtt.brokers.create({
      rack: rack.key,
      name,
      address: { host: "mqtt.example.com" },
    });

  describe("create", () => {
    it("should mint a key and store the broker with its defaults", async () => {
      const b = await create();
      expect(b.key).not.toHaveLength(0);
      expect(b.transport).toEqual({ type: "plaintext" });
      expect(b.auth).toEqual({ type: "none" });
      const retrieved = await client.mqtt.brokers.retrieve({ key: b.key });
      expect(retrieved).toEqual(b);
    });

    it("should create several brokers", async () => {
      const brokers = await client.mqtt.brokers.create([
        { rack: rack.key, name: "A", address: { host: "a.example.com" } },
        { rack: rack.key, name: "B", address: { host: "b.example.com" } },
      ]);
      expect(brokers.map(({ name }) => name)).toEqual(["A", "B"]);
    });

    it("should throw a ValidationError for a rack that does not run MQTT", async () => {
      const plain = await client.racks.create({ name: "mqtt-broker-plain" });
      await expect(
        client.mqtt.brokers.create({
          rack: plain.key,
          name: "Bad",
          address: { host: "mqtt.example.com" },
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic broker when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.mqtt.brokers.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            address: { host: "o.example.com" },
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.mqtt.brokers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the broker when a delete fails", async () => {
      const b = await create();
      await expect(
        client.mqtt.brokers.delete(b.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.mqtt.brokers.watch(b.key).getCached()).name).toBe(
        b.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the broker", async () => {
      const b = await create();
      const retrieved = await client.mqtt.brokers.retrieve({
        key: b.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(mqtt.broker.resourceID(b.key));
      expect(retrieved.status?.details.broker).toBe(b.key);
    });

    it("should update the status of a cached broker", async () => {
      const b = await create();
      const params = { key: b.key, includeStatus: true };
      onTestFinished(client.mqtt.brokers.watch(params).onChange(() => {}));
      await client.mqtt.brokers.retrieve(params);
      await client.statuses.set({
        owner: mqtt.broker.resourceID(b.key),
        name: b.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, broker: b.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.mqtt.brokers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should filter brokers by rack", async () => {
      const b = await create();
      const brokers = await client.mqtt.brokers.retrieve({ rack: rack.key });
      expect(brokers.map(({ key }) => key)).toContain(b.key);
    });

    it("should throw a NotFoundError for a missing broker", async () => {
      await expect(
        client.mqtt.brokers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should set and clear the port of the address in both sessions", async () => {
      const b = await create();
      await other.mqtt.brokers.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      const local = client.mqtt.brokers.watch(b.key);
      const remote = other.mqtt.brokers.watch(b.key);
      const setPort = async (port: number | null | undefined): Promise<void> => {
        await client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["address", "port"], value: port }),
        );
        const expected = { host: b.address.host, port: port ?? undefined };
        expect(expectLive(local.getCached()).address).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).address)
          .toEqual(expected);
      };
      await setPort(8883);
      await setPort(undefined);
      await setPort(1884);
      await setPort(null);
    });

    it.each([0, 65536])(
      "should refuse a port of %d and keep the cached address",
      async (port) => {
        const b = await create();
        const live = client.mqtt.brokers.watch(b.key);
        const sent = client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["address", "port"], value: port }),
        );
        expect(expectLive(live.getCached()).address).toEqual(b.address);
        await expect(sent).rejects.toThrow("Failed to parse address");
        expect(expectLive(live.getCached()).address).toEqual(b.address);
      },
    );

    it("should set and clear the client certificate in both sessions", async () => {
      const b = await create();
      const certificate = await client.certificates.create({
        name: "Client",
        source: "stored",
        ...CERTIFICATE,
      });
      await client.mqtt.brokers.dispatch(
        b.key,
        mqtt.broker.set({
          path: ["transport"],
          value: { type: "tls", server_trust: { type: "system_roots" } },
        }),
      );
      await other.mqtt.brokers.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      const local = client.mqtt.brokers.watch(b.key);
      const remote = other.mqtt.brokers.watch(b.key);
      const setCertificate = async (
        value: string | null | undefined,
      ): Promise<void> => {
        await client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["transport", "client_certificate"], value }),
        );
        const expected = {
          type: "tls",
          serverTrust: { type: "system_roots" },
          clientCertificate: value ?? undefined,
        };
        expect(expectLive(local.getCached()).transport).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).transport)
          .toEqual(expected);
      };
      await setCertificate(certificate.key);
      await setCertificate(undefined);
      await setCertificate(certificate.key);
      await setCertificate(null);
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const b = await create();
      await client.mqtt.brokers.dispatch(
        b.key,
        mqtt.broker.set({ path: ["name"], value: "Renamed" }),
      );
      await client.mqtt.brokers.dispatch(
        b.key,
        mqtt.broker.set({
          path: ["transport"],
          value: { type: "tls", server_trust: { type: "system_roots" } },
        }),
      );
      const retrieved = await client.mqtt.brokers.retrieve({ key: b.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.transport).toMatchObject({ type: "tls" });
      expect(retrieved.address).toEqual(b.address);
    });

    it("should set and clear the client ID in both sessions", async () => {
      const b = await create();
      await other.mqtt.brokers.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      const local = client.mqtt.brokers.watch(b.key);
      const remote = other.mqtt.brokers.watch(b.key);
      const setID = async (value: string | null | undefined): Promise<void> => {
        await client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["client_id"], value }),
        );
        const expected = value ?? undefined;
        expect(expectLive(local.getCached()).clientId).toBe(expected);
        await expect.poll(() => expectLive(remote.getCached()).clientId).toBe(expected);
      };
      await setID("broker-reader");
      await setID(undefined);
      await setID("broker-writer");
      await setID(null);
    });

    it("should set and clear the password in both sessions", async () => {
      const b = await create();
      const password = await client.secrets.create({
        name: "MQTT password",
        source: "stored",
        value: "broker-password",
      });
      await client.mqtt.brokers.dispatch(
        b.key,
        mqtt.broker.set({
          path: ["auth"],
          value: { type: "username", username: "reader" },
        }),
      );
      await other.mqtt.brokers.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      const local = client.mqtt.brokers.watch(b.key);
      const remote = other.mqtt.brokers.watch(b.key);
      const setPassword = async (value: string | null | undefined): Promise<void> => {
        await client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["auth", "password"], value }),
        );
        const expected = {
          type: "username",
          username: "reader",
          password: value ?? undefined,
        };
        expect(expectLive(local.getCached()).auth).toEqual(expected);
        await expect.poll(() => expectLive(remote.getCached()).auth).toEqual(expected);
      };
      await setPassword(password.key);
      await setPassword(undefined);
      await setPassword(password.key);
      await setPassword(null);
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const b = await create();
      await other.mqtt.brokers.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      await client.mqtt.brokers.dispatch(
        b.key,
        mqtt.broker.set({ path: ["name"], value: "Remote" }),
      );
      await expect
        .poll(async () => (await other.mqtt.brokers.retrieve({ key: b.key })).name)
        .toBe("Remote");
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const b = await create();
      await expect(
        client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["address", "host"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing broker", async () => {
      await expect(
        client.mqtt.brokers.dispatch(
          uuid.create(),
          mqtt.broker.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should restore the cached broker when a dispatch fails", async () => {
      const b = await create();
      await expect(
        client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.mqtt.brokers.watch(b.key).getCached()).name).toBe(
        b.name,
      );
    });

    it("should throw before sending a set of the key", async () => {
      const b = await create();
      await expect(
        client.mqtt.brokers.dispatch(b.key, [
          mqtt.broker.set({ path: ["name"], value: "Unsent" }),
          mqtt.broker.set({ path: ["key"], value: uuid.create() }),
        ]),
      ).rejects.toThrow('no editable field at "key"');
      expect((await client.mqtt.brokers.retrieve({ key: b.key })).name).toBe(b.name);
    });

    it("should throw before sending a remove of a field the broker requires", async () => {
      const b = await create();
      await expect(
        client.mqtt.brokers.dispatch(
          b.key,
          mqtt.broker.remove({ path: [], key: "keep_alive" }),
        ),
      ).rejects.toThrow();
      expect((await client.mqtt.brokers.retrieve({ key: b.key })).name).toBe(b.name);
    });
  });

  describe("delete", () => {
    it("should delete the broker", async () => {
      const b = await create();
      await client.mqtt.brokers.delete(b.key);
      await expect(client.mqtt.brokers.retrieve({ key: b.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a broker another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.mqtt.brokers.onSet((b) => seen.push(b.key));
      const b = await create();
      await expect.poll(() => seen).toContain(b.key);
      stop();
    });

    it("should drop a broker another client deletes", async () => {
      const b = await create();
      await other.mqtt.brokers.retrieve({ key: b.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.mqtt.brokers.onDelete((key) => deleted.push(key));
      await client.mqtt.brokers.delete(b.key);
      await expect.poll(() => deleted).toContain(b.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a broker in a subscribed search", async () => {
      const name = token();
      const b = await create(name);
      const types: resource.Type[] = ["mqtt_broker"];
      const list = client.resources.watch({ searchTerm: name, types });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.mqtt.brokers.dispatch(
        b.key,
        mqtt.broker.set({ path: ["name"], value: `${name} renamed` }),
      );
      const key = resource.idToString(mqtt.broker.resourceID(b.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${name} renamed`);
    });
  });

  describe("group", () => {
    it("should move a broker into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = mqtt.broker.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.mqtt.brokers.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.mqtt.brokers.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.mqtt.brokers.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.mqtt.brokers.retrieve({ key })).group).toBeUndefined();
    });
  });
});
